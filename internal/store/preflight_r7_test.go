package store

import (
	"bytes"
	"encoding/binary"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func smallBoltSnapshot(t *testing.T) []byte {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, code := range []string{"alpha", "beta"} {
		if _, err := db.CreateShortLink("https://example.test", code, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	var snapshot bytes.Buffer
	if _, err := db.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot.Bytes()
}

func checkBoltCopy(t *testing.T, data []byte, valid bool) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "copy.db")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	err = checkBboltExtent(file, int64(len(data)))
	file.Close()
	if (err == nil) != valid {
		t.Fatalf("preflight error = %v, want valid=%t", err, valid)
	}
	db, err := Open(path)
	if err == nil {
		db.Close()
		if !valid {
			t.Fatal("opened damaged copy")
		}
	} else if valid || !strings.Contains(err.Error(), "restore a verified backup") {
		t.Fatal(err)
	}
}

func TestBoltInlineBucketValidation(t *testing.T) {
	data := smallBoltSnapshot(t)
	checkBoltCopy(t, data, true)
	order := binary.NativeEndian
	pageSize := int(order.Uint32(data[24:]))
	root := int(order.Uint64(data[32:])) * pageSize
	page := data[root : root+pageSize]
	if order.Uint16(page[8:]) != 2 {
		t.Fatal("expected a leaf root")
	}
	var inline int
	for i := range int(order.Uint16(page[10:])) {
		element := boltPageHeaderSize + 16*i
		key := element + int(order.Uint32(page[element+4:]))
		value := key + int(order.Uint32(page[element+8:]))
		if bytes.Equal(page[key:value], bucketShortLinks) && order.Uint64(page[value:]) == 0 {
			inline = root + value + 16
			break
		}
	}
	if inline == 0 || order.Uint16(data[inline+10:]) != 2 {
		t.Fatal("expected two inline short links")
	}
	for name, damage := range map[string]func([]byte){
		"flags":         func(p []byte) { order.PutUint16(p[8:], 1) },
		"count":         func(p []byte) { order.PutUint16(p[10:], 0xffff) },
		"overflow":      func(p []byte) { order.PutUint32(p[12:], 1) },
		"position":      func(p []byte) { order.PutUint32(p[20:], 0x40000000) },
		"table overlap": func(p []byte) { order.PutUint32(p[36:], 1) },
		"key length":    func(p []byte) { order.PutUint32(p[24:], 0xffffffff) },
		"value length":  func(p []byte) { order.PutUint32(p[44:], 0xffffffff) },
		"subbucket":     func(p []byte) { order.PutUint32(p[16:], 1) },
	} {
		t.Run(name, func(t *testing.T) {
			copyData := bytes.Clone(data)
			damage(copyData[inline:])
			checkBoltCopy(t, copyData, false)
		})
	}
}

func TestBoltEqualMetadataTransactions(t *testing.T) {
	data := smallBoltSnapshot(t)
	order := binary.NativeEndian
	pageSize := int(order.Uint32(data[24:]))
	first := data[boltPageHeaderSize:][:boltMetaSize]
	for _, sameRoot := range []bool{true, false} {
		copyData := bytes.Clone(data)
		second := copyData[pageSize+boltPageHeaderSize:][:boltMetaSize]
		copy(second, first)
		if !sameRoot {
			// The two checksummed copies claim different trees for the same commit.
			// Give the second copy a valid root page so the tree walk alone passes.
			root := int(order.Uint64(first[16:])) * pageSize
			page := bytes.Clone(data[root : root+pageSize])
			newRoot := uint64(len(data) / pageSize)
			order.PutUint64(page, newRoot)
			order.PutUint64(second[16:], newRoot)
			order.PutUint64(second[40:], newRoot+1)
			hash := fnv.New64a()
			hash.Write(second[:boltMetaChecksumAt])
			order.PutUint64(second[boltMetaChecksumAt:], hash.Sum64())
			copyData = append(copyData, page...)
		}
		checkBoltCopy(t, copyData, sameRoot)
	}
}
