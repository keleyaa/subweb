package store

import (
	"encoding/json"
	"fmt"
	bolt "go.etcd.io/bbolt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type countingBoltReader struct {
	file  *os.File
	reads int
}

func (c *countingBoltReader) ReadAt(p []byte, offset int64) (int, error) {
	c.reads++
	return c.file.ReadAt(p, offset)
}

// A real large database must be checked with bounded I/O while every reachable
// branch and bucket is still visited.
func TestOpenLargeDatabaseIsCheap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	entries := make([]LegacyLinkEntry, 60000)
	for i := range entries {
		entries[i] = LegacyLinkEntry{Code: fmt.Sprintf("k%07d", i), URL: "https://example.test/" + strings.Repeat("x", 115)}
	}
	if count, err := db.ImportLegacyLinks(entries); err != nil || count != len(entries) {
		t.Fatalf("import %d: %v", count, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	db, err = Open(path)
	duration := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("open 60000 links took %v", duration)
	if duration >= 200*time.Millisecond {
		t.Errorf("Open took %v, want under 200ms", duration)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}

	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	first, ok := readDiskMeta(file, 0)
	if !ok {
		t.Fatal("missing metadata")
	}
	meta := first
	if second, ok := readDiskMeta(file, first.pageSize); ok && second.txid > first.txid {
		meta = second
	}
	reader := &countingBoltReader{file: file}
	start = time.Now()
	if err := checkBoltTree(reader, meta); err != nil {
		t.Fatal(err)
	}
	t.Logf("size=%d preflight=%v read calls=%d", info.Size(), time.Since(start), reader.reads)
	// One 256 KiB read per block plus room for revisiting branch or bucket pages.
	maxReads := int((meta.pages*meta.pageSize+boltBlockSize-1)/boltBlockSize)*4 + 16
	if reader.reads > maxReads {
		t.Errorf("preflight used %d reads; want at most %d", reader.reads, maxReads)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

}

// A rollback can update a link without updating either existing expiry index.
func TestOpenRepairsIndexAfterLegacyWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateShortLink("https://example.test/sub", "before", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := db.db.Update(func(tx *bolt.Tx) error {
		raw, err := json.Marshal(ShortLink{Code: "before", URL: "https://example.test/sub", ExpiresAt: time.Now().Add(-time.Hour)})
		if err != nil {
			return err
		}
		return tx.Bucket(bucketShortLinks).Put([]byte("before"), raw)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if count, err := db.ShortLinkCount(); err != nil || count != 0 {
		t.Fatalf("stale index count %d: %v", count, err)
	}
}
