package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestR50EstimatedRedisExpiry(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	item := LegacyLinkEntry{Code: "r50link", URL: "https://example.test/sub", ExpiresAtMS: time.Now().Add(time.Hour).UnixMilli()}
	if _, err := db.ImportLegacyLinks([]LegacyLinkEntry{item}); err != nil {
		t.Fatal(err)
	}
	for _, delta := range []int64{-3, -2, -1, 1, 2, 3} {
		for _, estimated := range []bool{false, true} {
			next := item
			next.ExpiresAtMS += delta
			next.ExpiryEstimated = estimated
			_, err := db.ImportLegacyLinks([]LegacyLinkEntry{next})
			wantOK := estimated && delta >= -2 && delta <= 2
			if (err == nil) != wantOK {
				t.Errorf("delta %d estimated %t err %v", delta, estimated, err)
			}
		}
	}
}
func TestR50CapacityWallClockRollback(t *testing.T) {
	db, err := OpenWithOptions(filepath.Join(t.TempDir(), "db"), OpenOptions{ShortLinkMaxActive: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	db.now = func() time.Time { return now }
	if _, err := db.CreateShortLink("https://example.test/sub", "expire", time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateShortLink("https://example.test/sub", "keep", 0); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	if _, err := db.CreateShortLink("https://example.test/sub", "third", 0); err != nil {
		t.Fatal(err)
	}
	now = now.Add(-2 * time.Second)
	if _, err := db.CreateShortLink("https://example.test/sub", "fourth", 0); !errors.Is(err, ErrShortCapacity) {
		t.Fatalf("rollback admitted above quota %v", err)
	}
	cached := db.shortCount.Load()
	if cached.at != cached.at.UTC().Round(0) || cached.active != 3 {
		t.Fatalf("invalid wall count %+v", cached)
	}
	now = now.Add(2 * time.Second)
	if _, err := db.CreateShortLink("https://example.test/sub", "fifth", 0); !errors.Is(err, ErrShortCapacity) {
		t.Fatalf("double expiry subtraction %v", err)
	}
	if db.shortCount.Load().active != 2 {
		t.Fatal("incorrect cached active")
	}
}
