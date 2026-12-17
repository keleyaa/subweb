package store

import (
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestShortCapacityConcurrentAndExpiry(t *testing.T) {
	const target = "https://example.test/sub"
	const maxActive = 5
	path := filepath.Join(t.TempDir(), "db")
	db, err := OpenWithOptions(path, OpenOptions{ShortLinkMaxActive: maxActive})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var seconds atomic.Int64
	seconds.Store(time.Now().Unix())
	db.now = func() time.Time { return time.Unix(seconds.Load(), 0) }
	if _, err := db.CreateShortLink(target, "OldCode", time.Minute); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 32)
	for range cap(results) {
		go func() {
			_, err := db.CreateShortLink(target, "", 0)
			results <- err
		}()
	}
	ok := 0
	for range cap(results) {
		if err := <-results; err == nil {
			ok++
		} else if !errors.Is(err, ErrShortCapacity) {
			t.Fatal(err)
		}
	}
	if n, err := db.ShortLinkCount(); err != nil || n != maxActive || ok != maxActive-1 {
		t.Fatalf("success %d, count %d: %v", ok, n, err)
	}
	seconds.Add(60)
	if _, err := db.CreateShortLink(target, "OldCode", time.Minute); err != nil {
		t.Fatalf("expired alias: %v", err)
	}
	if _, err := db.CreateShortLink(target, "", 0); !errors.Is(err, ErrShortCapacity) {
		t.Fatalf("over quota: %v", err)
	}
	seconds.Add(61)
	if _, err := db.CreateShortLink(target, "newCode", 0); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeExpired(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateShortLink(target, "", 0); !errors.Is(err, ErrShortCapacity) {
		t.Fatalf("after cleanup: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenWithOptions(path, OpenOptions{ShortLinkMaxActive: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if link, err := reopened.ResolveShortLink("newCode"); err != nil || link.URL != target {
		t.Fatalf("lost old links: %v", err)
	}
	if _, err := reopened.CreateShortLink(target, "", 0); !errors.Is(err, ErrShortCapacity) {
		t.Fatalf("lowered capacity: %v", err)
	}
}

func TestShortCapacityAfterImportAndClockChange(t *testing.T) {
	db, err := OpenWithOptions(filepath.Join(t.TempDir(), "db"), OpenOptions{ShortLinkMaxActive: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var seconds atomic.Int64
	seconds.Store(time.Now().Unix())
	db.now = func() time.Time { return time.Unix(seconds.Load(), 0) }
	const target = "https://example.test/sub"
	if _, err := db.CreateShortLink(target, "OldCode", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ImportLegacyLinks([]LegacyLinkEntry{{Code: "legacy1", URL: target}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateShortLink(target, "", 0); !errors.Is(err, ErrShortCapacity) {
		t.Fatalf("ignored imported record: %v", err)
	}
	seconds.Add(61)
	if _, err := db.CreateShortLink(target, "", time.Minute); err != nil {
		t.Fatal(err)
	}
	seconds.Add(-60)
	if _, err := db.CreateShortLink(target, "", 0); !errors.Is(err, ErrShortCapacity) {
		t.Fatalf("clock moved backwards: %v", err)
	}
}
