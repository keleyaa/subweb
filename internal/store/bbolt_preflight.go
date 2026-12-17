package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
)

const (
	// bbolt v2 on-disk format. Each metadata page starts with a 16-byte
	// page header, followed by 56 bytes of metadata and its FNV-1a checksum.
	boltPageHeaderSize      = 16
	boltElementSize         = 16
	boltLeafPage            = 2
	boltMetaChecksumAt      = 56
	boltMetaSize            = 64
	boltMinPageSize         = 256
	boltRecoveryMinPageSize = 1024
	boltMaxPageSize         = 16 << 20
	boltNoFreelist          = ^uint64(0)
)

type diskMeta struct {
	pageSize uint64
	root     uint64
	freelist uint64
	pages    uint64
	txid     uint64
}

func readDiskMeta(file *os.File, pageOffset uint64) (diskMeta, bool) {
	var buf [boltMetaSize]byte
	if _, err := file.ReadAt(buf[:], int64(pageOffset)+boltPageHeaderSize); err != nil {
		return diskMeta{}, false
	}
	order := binary.NativeEndian
	if order.Uint32(buf[:4]) != 0xed0cdaed || order.Uint32(buf[4:8]) != 2 {
		return diskMeta{}, false
	}
	hash := fnv.New64a()
	_, _ = hash.Write(buf[:boltMetaChecksumAt])
	if hash.Sum64() != order.Uint64(buf[boltMetaChecksumAt:]) {
		return diskMeta{}, false
	}
	return diskMeta{
		pageSize: uint64(order.Uint32(buf[8:12])),
		root:     order.Uint64(buf[16:24]),
		freelist: order.Uint64(buf[32:40]),
		pages:    order.Uint64(buf[40:48]),
		txid:     order.Uint64(buf[48:56]),
	}, true
}

// checkBboltExtent verifies the metadata bbolt will use before it maps the
// file. A checksum-invalid metadata copy can be ignored, just as in bbolt.
// Callers still need to prevent other processes from truncating an open file.
func checkBboltExtent(file *os.File, size int64) error {
	invalid := errors.New("database is truncated or has invalid bbolt metadata; preserve the file and restore a verified backup")
	fileSize := uint64(size)
	first, firstOK := readDiskMeta(file, 0)
	var selected diskMeta
	if firstOK {
		selected = first
		pageSize := first.pageSize
		if pageSize < boltMinPageSize || pageSize > boltMaxPageSize || pageSize&(pageSize-1) != 0 {
			return invalid
		}
		if second, ok := readDiskMeta(file, pageSize); ok {
			// bbolt prefers meta 0 on a tie. Conflicting roots for a single
			// transaction cannot both describe the committed tree.
			if second.txid == first.txid && second != first {
				return invalid
			}
			if second.txid > first.txid {
				if second.pageSize != pageSize {
					return invalid
				}
				selected = second
			}
		}
	} else {
		// The page size is stored inside the damaged copy. Follow bbolt's
		// power-of-two search for the second copy.
		for pageSize := uint64(boltRecoveryMinPageSize); pageSize <= boltMaxPageSize && pageSize+boltRecoveryMinPageSize < fileSize; pageSize *= 2 {
			if second, ok := readDiskMeta(file, pageSize); ok {
				if second.pageSize != pageSize {
					return invalid
				}
				selected = second
				break
			}
		}
	}
	pageSize := selected.pageSize
	if pageSize == 0 || fileSize < 4*pageSize ||
		selected.pages < 4 || selected.pages > fileSize/pageSize ||
		selected.root < 2 || selected.root >= selected.pages ||
		(selected.freelist != boltNoFreelist && (selected.freelist < 2 || selected.freelist >= selected.pages)) {
		return invalid
	}
	return checkBoltTree(file, selected)
}

// Cache the current on-disk block while walking nearby pages. Oversized
// element tables use the original reader directly. Memory stays independent
// of file size and we never map unchecked pages.
type boltBlockReader struct {
	source io.ReaderAt
	end    int64
	start  int64
	block  []byte
}

const boltBlockSize = 256 << 10

func (r *boltBlockReader) ReadAt(dest []byte, offset int64) (int, error) {
	if offset < 0 || offset > r.end || int64(len(dest)) > r.end-offset {
		return 0, io.EOF
	}
	if len(dest) == 0 {
		return 0, nil
	}
	start := offset - offset%boltBlockSize
	if offset-start+int64(len(dest)) > boltBlockSize {
		return r.source.ReadAt(dest, offset)
	}
	if r.start != start {
		r.block = r.block[:min(int64(boltBlockSize), r.end-start)]
		if _, err := r.source.ReadAt(r.block, start); err != nil {
			return 0, err
		}
		r.start = start
	}
	return copy(dest, r.block[offset-start:]), nil
}

// Each leaf position is relative to the element itself. Both normal and
// inline pages must keep keys and values beyond the entire element table.
func validateLeafElements(elements []byte, size uint64, inline bool) bool {
	order := binary.NativeEndian
	end := uint64(boltPageHeaderSize + len(elements))
	for i := 0; i < len(elements); i += boltElementSize {
		el := elements[i:]
		pos := uint64(boltPageHeaderSize+i) + uint64(order.Uint32(el[4:]))
		keyLen := uint64(order.Uint32(el[8:]))
		valueLen := uint64(order.Uint32(el[12:]))
		if pos < end || keyLen == 0 || pos+keyLen+valueLen > size {
			return false
		}
		// bbolt stores buckets with children on separate pages.
		if inline && order.Uint32(el)&1 != 0 {
			return false
		}
	}
	return true
}

func validInlineBucket(file *boltBlockReader, offset int64, size uint64) bool {
	var header [boltPageHeaderSize]byte
	if size < boltPageHeaderSize {
		return false
	}
	if _, err := file.ReadAt(header[:], offset); err != nil {
		return false
	}
	order := binary.NativeEndian
	if order.Uint64(header[:]) != 0 || order.Uint16(header[8:]) != boltLeafPage || order.Uint32(header[12:]) != 0 {
		return false
	}
	tableSize := uint64(order.Uint16(header[10:])) * boltElementSize
	if boltPageHeaderSize+tableSize > size {
		return false
	}
	elements := make([]byte, tableSize)
	if _, err := file.ReadAt(elements, offset+boltPageHeaderSize); err != nil {
		return false
	}
	return validateLeafElements(elements, size, true)
}

func invalidBoltPage(id uint64, reason string) error {
	return fmt.Errorf("database page structure is invalid (page %d %s); preserve the file and restore a verified backup", id, reason)
}

// Read page headers and element tables before bbolt can follow pointers in
// the mmap. Bucket roots are stored in leaf values, not branch elements.
func checkBoltTree(source io.ReaderAt, meta diskMeta) error {
	end := int64(meta.pages * meta.pageSize)
	file := boltBlockReader{source: source, end: end, start: -1, block: make([]byte, min(end, boltBlockSize))}

	const (
		branch   = 1
		freelist = 16
	)
	order := binary.NativeEndian
	pending := []uint64{meta.root}
	if meta.freelist != boltNoFreelist {
		pending = append(pending, meta.freelist)
	}
	seen := make(map[uint64]bool)
	var header [boltPageHeaderSize]byte
	var table []byte
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if id < 2 || id >= meta.pages {
			return invalidBoltPage(id, "is outside the committed data pages")
		}
		if seen[id] {
			return invalidBoltPage(id, "is referenced more than once")
		}
		seen[id] = true
		offset := int64(id * meta.pageSize)
		if _, err := file.ReadAt(header[:], offset); err != nil || order.Uint64(header[:]) != id {
			return invalidBoltPage(id, "has an unreadable or mismatched header")
		}
		flags := order.Uint16(header[8:])
		count := uint64(order.Uint16(header[10:]))
		span := 1 + uint64(order.Uint32(header[12:]))
		if span > meta.pages-id {
			return invalidBoltPage(id, "extends beyond the committed extent")
		}
		size := span * meta.pageSize
		if id == meta.freelist {
			if flags != freelist {
				return invalidBoltPage(id, "has invalid freelist flags")
			}
			if count == 0xffff {
				var extended [8]byte
				if _, err := file.ReadAt(extended[:], offset+boltPageHeaderSize); err != nil {
					return invalidBoltPage(id, "has an unreadable freelist length")
				}
				count = order.Uint64(extended[:])
				size -= 8
			}
			if count > (size-boltPageHeaderSize)/8 {
				return invalidBoltPage(id, "has an excessive freelist length")
			}
			continue
		}
		if flags != branch && flags != boltLeafPage || flags == branch && count == 0 {
			return invalidBoltPage(id, "has invalid flags or an empty branch")
		}
		end := boltPageHeaderSize + count*boltElementSize
		if end > size {
			return invalidBoltPage(id, "has an oversized element table")
		}
		if cap(table) < int(count)*boltElementSize {
			table = make([]byte, count*boltElementSize)
		}
		elements := table[:count*boltElementSize]
		if _, err := file.ReadAt(elements, offset+boltPageHeaderSize); err != nil {
			return invalidBoltPage(id, "has an unreadable element table")
		}
		if flags == boltLeafPage && !validateLeafElements(elements, size, false) {
			return invalidBoltPage(id, "has an invalid leaf element")
		}
		for i := range count {
			el := elements[i*boltElementSize:]
			start := boltPageHeaderSize + i*boltElementSize
			if flags == branch {
				pos := start + uint64(order.Uint32(el))
				keyLen := uint64(order.Uint32(el[4:]))
				if pos < end || pos+keyLen > size {
					return invalidBoltPage(id, "has an out-of-bounds branch key")
				}
				pending = append(pending, order.Uint64(el[8:]))
				continue
			}
			if order.Uint32(el)&1 == 0 {
				continue
			}
			value := start + uint64(order.Uint32(el[4:])) + uint64(order.Uint32(el[8:]))
			length := uint64(order.Uint32(el[12:]))
			var bucket [16]byte
			if length < 16 {
				return invalidBoltPage(id, "has a short bucket header")
			}
			if _, err := file.ReadAt(bucket[:], offset+int64(value)); err != nil {
				return invalidBoltPage(id, "has an unreadable bucket header")
			}
			if root := order.Uint64(bucket[:]); root != 0 {
				pending = append(pending, root)
			} else if !validInlineBucket(&file, offset+int64(value)+16, length-16) {
				return invalidBoltPage(id, "has an invalid inline bucket")
			}
		}
	}
	return nil
}
