package store

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestDatabaseLockRetriesInterruptedFlock(t *testing.T) {
	start := time.Now()
	calls := 0
	err := waitDatabaseLock(10, time.Second, func(fd, flags int) error {
		if fd != 10 || flags != syscall.LOCK_EX|syscall.LOCK_NB {
			t.Fatalf("unexpected flock call: %d %d", fd, flags)
		}
		calls++
		if calls == 1 {
			return syscall.EINTR
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("interrupted flock attempted %d times: %v", calls, err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("interrupted flock retried without backoff: %s", elapsed)
	}
}

func TestCanceledWriteDoesNotCommitAfterWaitingForBoltWriter(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	owner, rec, err := db.CreateManaged("target=clash", true)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := db.db.Begin(true)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		_, err := db.RotateManagedContext(ctx, owner, "target=singbox", true)
		done <- err
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("rotation did not wait for the active writer: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	if err := writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("rotation returned %v after cancellation", err)
	}
	if got, err := db.GetManagedByAccess(rec.AccessToken); err != nil || got.Query != rec.Query {
		t.Fatalf("canceled rotation changed the original link: %+v, %v", got, err)
	}
}

func TestShortCodeRandomBytesHaveUniformMapping(t *testing.T) {
	var input [256]byte
	for i := range input {
		input[i] = byte(i + 248)
	}
	code, err := randomCodeFrom(bytes.NewReader(input[:]), 248)
	if err != nil {
		t.Fatal(err)
	}
	if code != strings.Repeat(shortAlphabet, 4) {
		t.Fatalf("random byte mapping was not uniform")
	}
}

func TestShortLinkCountAfterReopeningLegacySnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subweb.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := db.db.Update(func(tx *bolt.Tx) error {
		for code, expiry := range map[string]time.Time{"permanent": {}, "expired": now, "valid": now.Add(time.Nanosecond)} {
			data, err := json.Marshal(ShortLink{Code: code, URL: "https://example.test/sub", ExpiresAt: expiry})
			if err != nil {
				return err
			}
			if err := tx.Bucket(bucketShortLinks).Put([]byte(code), data); err != nil {
				return err
			}
		}
		return tx.DeleteBucket(bucketShortExpiry)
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
	db.now = func() time.Time { return now }
	if count, err := db.ShortLinkCount(); err != nil || count != 2 {
		t.Fatalf("active count (including permanent) = %d, %v", count, err)
	}
}

func TestExpiryPruningUsesBatches(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().Truncate(time.Second)
	db.now = func() time.Time { return now }
	for i := 0; i < 257; i++ {
		if _, err := db.CreateShortLink("https://example.test/sub", fmt.Sprintf("test%04d", i), time.Second); err != nil {
			t.Fatal(err)
		}
	}
	var short, managed expirySweep
	if err := db.purgeExpiredBatch(now.Add(time.Second), &short, &managed); err != nil || short.done {
		t.Fatalf("expected another purge batch: done=%t, %v", short.done, err)
	}
	if count, err := db.ShortLinkCount(); err != nil || count != 1 {
		t.Fatalf("expected exactly one remaining physical record: %d, %v", count, err)
	}
	if err := db.purgeExpiredBatch(now.Add(time.Second), &short, &managed); err != nil || !short.done {
		t.Fatalf("expected final purge batch: done=%t, %v", short.done, err)
	}
}

func BenchmarkManagedQuotaWithExpiredRecords(b *testing.B) {
	db, err := Open(filepath.Join(b.TempDir(), "subweb.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if err := db.db.Update(func(tx *bolt.Tx) error {
		links := tx.Bucket(bucketManagedLinks)
		index := tx.Bucket(bucketManagedExpiry)
		for i := 0; i < 100000; i++ {
			owner := fmt.Sprintf("%06d", i)
			if err := links.Put([]byte(owner), []byte(`{"expiresAt":99}`)); err != nil {
				return err
			}
			if err := index.Put(managedExpiryKey(99, owner), nil); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	b.Run("scan", func(b *testing.B) {
		for b.Loop() {
			if err := db.db.View(func(tx *bolt.Tx) error {
				return tx.Bucket(bucketManagedLinks).ForEach(func(_, value []byte) error {
					var link managedExpiryRecord
					return json.Unmarshal(value, &link)
				})
			}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("index", func(b *testing.B) {
		for b.Loop() {
			if err := db.db.View(func(tx *bolt.Tx) error {
				return checkIndexedManagedQuota(100, tx.Bucket(bucketManagedExpiry))
			}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestManagedQuotaIndexSkipsExpiredRecords(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.db.Update(func(tx *bolt.Tx) error {
		index := tx.Bucket(bucketManagedExpiry)
		for i := 0; i < maxManagedCount+1; i++ {
			if err := index.Put(managedExpiryKey(99, fmt.Sprintf("expired-%d", i)), nil); err != nil {
				return err
			}
			if i < maxManagedCount {
				if err := index.Put(managedExpiryKey(101, fmt.Sprintf("active-%d", i)), nil); err != nil {
					return err
				}
			}
		}
		if err := checkIndexedManagedQuota(100, index); !errors.Is(err, ErrQuotaExceeded) {
			t.Fatalf("active quota not enforced: %v", err)
		}
		if err := index.Delete(managedExpiryKey(101, "active-0")); err != nil {
			return err
		}
		return checkIndexedManagedQuota(100, index)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCanceledWriteDoesNotReturnUncommittedRecord(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	owner, original, err := db.CreateManaged("target=clash", true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db.now = func() time.Time {
		cancel()
		return time.Now()
	}
	got, err := db.RotateManagedContext(ctx, owner, "target=singbox", true)
	if !errors.Is(err, context.Canceled) || got.AccessToken != "" || got.Query != "" || got.OwnerHash != "" {
		t.Fatal("canceled rotation returned uncommitted record data")
	}
	if current, err := db.GetManagedByOwner(owner); err != nil || current.AccessToken != original.AccessToken {
		t.Fatalf("canceled rotation changed the original access token: %v", err)
	}
}

func TestManagedMutationsPreserveUnrelatedIndexWhenRecordIsInconsistent(t *testing.T) {
	for _, expired := range []bool{false, true} {
		t.Run(fmt.Sprintf("expired=%t", expired), func(t *testing.T) {
			db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			owner, first, err := db.CreateManaged("target=clash", false)
			if err != nil {
				t.Fatal(err)
			}
			_, second, err := db.CreateManaged("target=singbox", false)
			if err != nil {
				t.Fatal(err)
			}
			staleToken := first.AccessToken
			first.AccessToken = second.AccessToken
			if expired {
				first.ExpiresAt = time.Now().Add(-time.Hour).Unix()
			}
			raw, err := json.Marshal(first)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.db.Update(func(tx *bolt.Tx) error {
				if err := tx.Bucket(bucketManagedLinks).Put([]byte(first.OwnerHash), raw); err != nil {
					return err
				}
				if expired {
					return rebuildExpiryIndexes(tx)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.GetManagedByOwner(owner); err == nil {
				t.Error("read accepted an inconsistent record")
			}
			if _, err := db.RotateManaged(owner, "", false); err == nil {
				t.Error("rotation accepted an inconsistent record")
			}
			if expired {
				err = db.PurgeExpired()
			} else {
				err = db.RevokeManaged(owner)
			}
			if err != nil {
				t.Fatalf("failed to remove inconsistent record: %v", err)
			}
			if err := db.db.View(func(tx *bolt.Tx) error {
				if tx.Bucket(bucketManagedLinks).Get([]byte(first.OwnerHash)) != nil || tx.Bucket(bucketManagedIndex).Get([]byte(staleToken)) != nil {
					return errors.New("inconsistent record or stale index remained")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if got, err := db.GetManagedByAccess(second.AccessToken); err != nil || got.OwnerHash != second.OwnerHash {
				t.Fatalf("unrelated hosted link changed: %v", err)
			}
		})
	}
}

func TestRejectInvalidUTF8BeforeWriting(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	invalid := "https://example.com/\xff"
	if _, err := db.CreateShortLink(invalid, "example", time.Hour); err != ErrInvalidInput {
		t.Fatalf("invalid short-link target: %v", err)
	}
	if _, err := db.ResolveShortLink("example"); err != ErrNotFound {
		t.Fatalf("invalid short-link target was stored: %v", err)
	}
	if _, _, err := db.CreateManaged(invalid, false); err != ErrInvalidInput {
		t.Fatalf("invalid managed query: %v", err)
	}
	owner, record, err := db.CreateManaged("target=clash", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.RotateManaged(owner, invalid, true); err != ErrInvalidInput {
		t.Fatalf("invalid managed query during rotation: %v", err)
	}
	if got, err := db.GetManagedByAccess(record.AccessToken); err != nil || got.Query != record.Query {
		t.Fatalf("invalid rotation changed the subscription: %+v, %v", got, err)
	}
}

type shortMetadataWriter struct {
	writes int
}

func (w *shortMetadataWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 1 {
		return len(p) - 1, nil
	}
	return len(p), nil
}

func TestBackupRejectsShortMetadataWrite(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.BackupTo(&shortMetadataWriter{}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("backup did not report incomplete metadata write: %v", err)
	}
}

type backupWriterFunc func([]byte) (int, error)

func (w backupWriterFunc) Write(p []byte) (int, error) { return w(p) }

func TestBackupExistingRejectsSourceReplacedDuringCopy(t *testing.T) {
	dir := t.TempDir()
	path, replacement := filepath.Join(dir, "subweb.db"), filepath.Join(dir, "replacement.db")
	for _, filename := range []string{path, replacement} {
		db, err := Open(filename)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	replaced := false
	err := BackupExisting(path, backupWriterFunc(func(p []byte) (int, error) {
		if !replaced {
			if err := os.Rename(replacement, path); err != nil {
				t.Fatal(err)
			}
			replaced = true
		}
		return len(p), nil
	}))
	if err == nil || !strings.Contains(err.Error(), "backup source changed") {
		t.Fatalf("backup accepted the replaced source: %v", err)
	}
}

func TestBackupExistingRejectsSourceReplacedWhileWaitingForFileLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "subweb.db")
	old, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.CreateShortLink("https://example.test/old", "oldlink", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(dir, "replacement.db")
	newDB, err := Open(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newDB.CreateShortLink("https://example.test/new", "newlink", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := newDB.Close(); err != nil {
		t.Fatal(err)
	}
	locked, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Close()
	if err := syscall.Flock(int(locked.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- BackupExisting(path, io.Discard) }()
	select {
	case err := <-done:
		t.Fatalf("backup returned while the old database was locked: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := os.Rename(replacement, path); err != nil {
		_ = syscall.Flock(int(locked.Fd()), syscall.LOCK_UN)
		t.Fatal(err)
	}
	if err := syscall.Flock(int(locked.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "backup source changed") {
		t.Fatalf("backup accepted the replaced source: %v", err)
	}
}

func TestManagedExpiryIsCheckedAfterWaitingForWriter(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var seconds atomic.Int64
	seconds.Store(time.Now().Unix())
	db.now = func() time.Time { return time.Unix(seconds.Load(), 0) }
	owner, rec, err := db.CreateManaged("target=clash", false)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := db.db.Begin(true)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	done := make(chan error, 1)
	go func() {
		_, err := db.RotateManaged(owner, "", false)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("rotation did not wait for the active writer: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	seconds.Store(rec.ExpiresAt)
	if err := writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != ErrNotFound {
		t.Fatalf("rotation revived a record that expired while waiting: %v", err)
	}
}

func TestShortLinksManagedLinksBackupAndRedisMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "subweb.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer db.Close()

	// 1. Short link lifecycle
	link, err := db.CreateShortLink("https://api.example.com/sub?target=clash&url=abc", "myalias", time.Hour)
	if err != nil {
		t.Fatalf("CreateShortLink failed: %v", err)
	}
	if _, err := db.CreateShortLink("https://other.example", "myalias", time.Hour); err != ErrAliasUnavailable {
		t.Fatalf("expected ErrAliasUnavailable on duplicate alias, got %v", err)
	}
	resolved, err := db.ResolveShortLink(link.Code)
	if err != nil || resolved.URL != link.URL {
		t.Fatalf("ResolveShortLink = %+v, %v", resolved, err)
	}

	// 2. Managed subscription lifecycle
	owner, rec, err := db.CreateManaged("target=singbox&url=https%3A%2F%2Ffeed.example", true)
	if err != nil {
		t.Fatalf("CreateManaged failed: %v", err)
	}
	if err := db.RecordManagedFetch(rec.AccessToken, "live", "application/json", []byte(`{"outbounds":[]}`), nil, true); err != nil {
		t.Fatalf("RecordManagedFetch failed: %v", err)
	}
	fetched, err := db.GetManagedByAccess(rec.AccessToken)
	if err != nil || fetched.LastResult != "live" || string(fetched.SnapshotPayload) != `{"outbounds":[]}` {
		t.Fatalf("unexpected managed state: %+v, err=%v", fetched, err)
	}
	rotated, err := db.RotateManaged(owner, "", false)
	if err != nil || rotated.AccessToken == rec.AccessToken {
		t.Fatalf("RotateManaged failed: %+v, %v", rotated, err)
	}
	if _, err := db.GetManagedByAccess(rec.AccessToken); err != ErrNotFound {
		t.Fatalf("old access token must return ErrNotFound after rotate")
	}

	// 3. Legacy Redis TSV migration (24 links simulation)
	tsv := "code0001\thttps://api.example.com/sub?target=clash\t" + "4102444800\n" +
		"code0002\thttps://api.example.com/sub?target=singbox\t0\n"
	entries, err := ParseLegacyTSV(strings.NewReader(tsv))
	if err != nil {
		t.Fatalf("ParseLegacyTSV failed: %v", err)
	}
	n, err := db.ImportLegacyLinks(entries)
	if err != nil || n != 2 {
		t.Fatalf("ImportLegacyLinks = %d, %v", n, err)
	}
	if count, err := db.ShortLinkCount(); err != nil || count != 3 {
		t.Fatalf("ShortLinkCount = %d, %v, want 3", count, err)
	}

	// 4. Online streaming backup + checksum verification
	snapPath := filepath.Join(dir, "backup.db")
	f, err := os.OpenFile(snapPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.BackupTo(f); err != nil {
		_ = f.Close()
		t.Fatalf("BackupTo failed: %v", err)
	}
	_ = f.Close()
	snapBytes, _ := os.ReadFile(snapPath)
	sum := sha256.Sum256(snapBytes)
	_ = os.WriteFile(snapPath+".sha256", []byte(hex.EncodeToString(sum[:])+"  backup.db\n"), 0o600)

	if err := VerifySnapshotFile(snapPath); err != nil {
		t.Fatalf("VerifySnapshotFile failed: %v", err)
	}
}

func TestImportLegacyLinksRejectsConflictsAtomically(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	original := LegacyLinkEntry{Code: "existing", URL: "https://example.com/original"}
	if n, err := db.ImportLegacyLinks([]LegacyLinkEntry{original}); err != nil || n != 1 {
		t.Fatalf("initial import = %d, %v", n, err)
	}
	if got, err := db.ResolveShortLink(original.Code); err != nil || !got.Imported {
		t.Fatalf("imported record is not identifiable: %v", err)
	}
	if n, err := db.ImportLegacyLinks([]LegacyLinkEntry{original}); err != nil || n != 1 {
		t.Fatalf("idempotent import = %d, %v", n, err)
	}
	entries := []LegacyLinkEntry{
		{Code: "newlink", URL: "https://example.com/new"},
		{Code: "existing", URL: "https://example.com/different"},
	}
	if n, err := db.ImportLegacyLinks(entries); err == nil || n != 0 {
		t.Fatalf("conflicting import = %d, %v", n, err)
	}
	if _, err := db.ResolveShortLink("newlink"); err != ErrNotFound {
		t.Fatalf("first entry was not rolled back: %v", err)
	}
	if got, err := db.ResolveShortLink("existing"); err != nil || got.URL != original.URL {
		t.Fatalf("existing link changed: %+v, %v", got, err)
	}
	expiryConflict := original
	expiryConflict.ExpiresAtMS = time.Now().Add(time.Hour).UnixMilli()
	if _, err := db.ImportLegacyLinks([]LegacyLinkEntry{expiryConflict}); err == nil {
		t.Fatal("conflicting expiry accepted")
	}
}

func TestParseLegacyTSVRejectsExtraColumns(t *testing.T) {
	input := "good\thttps://example.com\t4102444800000\r\n\r\n" +
		"next\thttps://example.com\t0\t4102444800000\r\n"
	entries, err := ParseLegacyTSV(strings.NewReader(input))
	if entries != nil || err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("expected line 3 to invalidate the entire input, got %v, %v", entries, err)
	}
	entries, err = ParseLegacyTSV(strings.NewReader("good\thttps://example.com\r\nnext\thttps://example.com\t4102444800000\r\n"))
	if err != nil || len(entries) != 2 || entries[0].ExpiresAtMS != 0 || entries[1].ExpiresAtMS != 4102444800000 {
		t.Fatalf("valid legacy input: %v, %v", entries, err)
	}
}

func TestPurgeOnlyRemovesKnownExpiredRecords(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	db.now = func() time.Time { return now }
	if _, err := db.CreateShortLink("https://example.com", "expired", time.Second); err != nil {
		t.Fatal(err)
	}
	_, managed, err := db.CreateManaged("target=clash", false)
	if err != nil {
		t.Fatal(err)
	}
	malformed := []byte("incomplete record")
	if err := db.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketShortLinks).Put([]byte("damaged"), malformed)
	}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(managedTTL + time.Second)
	if err := db.PurgeExpired(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateShortLink("https://example.com/replacement", "damaged", time.Hour); err != ErrAliasUnavailable {
		t.Fatalf("uncertain alias must stay unavailable, got %v", err)
	}
	if err := db.db.View(func(tx *bolt.Tx) error {
		links := tx.Bucket(bucketShortLinks)
		if links.Get([]byte("expired")) != nil || tx.Bucket(bucketManagedLinks).Get([]byte(managed.OwnerHash)) != nil ||
			tx.Bucket(bucketManagedIndex).Get([]byte(managed.AccessToken)) != nil {
			t.Error("expired record remained in the database")
		}
		if !bytes.Equal(links.Get([]byte("damaged")), malformed) {
			t.Error("unrecognized record was changed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestManagedSnapshotFollowsCurrentQueryAndLatestFittingResult(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	owner, rec, err := db.CreateManaged("target=clash", true)
	if err != nil {
		t.Fatal(err)
	}
	headers := &ManagedSnapshotHeaders{SubscriptionUserinfo: "total=10", ContentDisposition: "attachment"}
	if err := db.RecordManagedFetch(rec.AccessToken, "live", "application/yaml", []byte("first"), headers, true); err != nil {
		t.Fatal(err)
	}
	saved, err := db.GetManagedByAccess(rec.AccessToken)
	if err != nil || saved.SnapshotHeaders == nil || *saved.SnapshotHeaders != *headers {
		t.Fatalf("snapshot metadata not saved: %+v, %v", saved, err)
	}
	headers.ContentDisposition = "changed by caller"
	reloaded, err := db.GetManagedByAccess(rec.AccessToken)
	if err != nil || reloaded.SnapshotHeaders == nil || reloaded.SnapshotHeaders.ContentDisposition != "attachment" {
		t.Fatalf("saved headers changed after mutating the caller's input: %v", err)
	}
	rotated, err := db.RotateManaged(owner, "target=singbox", true)
	if err != nil || len(rotated.SnapshotPayload) != 0 || rotated.SnapshotHeaders != nil || rotated.LastSuccess != 0 || rotated.LastResult != "never" {
		t.Fatalf("rotated subscription retained data from its prior query: %+v, %v", rotated, err)
	}
	body := bytes.Repeat([]byte("x"), maxSnapshotSize)
	if err := db.RecordManagedFetch(rotated.AccessToken, "live", "application/json", body, headers, true); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordManagedFetch(rotated.AccessToken, "live", "text/plain", make([]byte, maxSnapshotSize+1), nil, true); err != nil {
		t.Fatal(err)
	}
	current, err := db.GetManagedByAccess(rotated.AccessToken)
	if err != nil || current.LastResult != "live" || !bytes.Equal(current.SnapshotPayload, body) ||
		current.SnapshotMIME != "application/json" || current.SnapshotHeaders == nil || *current.SnapshotHeaders != *headers {
		t.Fatalf("oversized result replaced the last usable snapshot: %v", err)
	}
}

func TestRedisMigrationExpiryFailuresAreNotPermanent(t *testing.T) {
	base := "*2\r\n$1\r\n0\r\n*1\r\n$4\r\ncode\r\n+string\r\n$19\r\nhttps://example.com\r\n"
	tests := []struct {
		name       string
		replies    string
		wantErr    bool
		wantExpiry bool
	}{
		{"expiry denied", base + redisModernExpiryProbe + "-NOPERM denied\r\n", true, false},
		{"fallback denied", base + "*1\r\n*-1\r\n-NOPERM denied\r\n", true, false},
		{"fallback expiring", base + "*1\r\n*-1\r\n:4102444800456\r\n", false, true},
		{"fallback persistent", base + "*1\r\n*-1\r\n:-1\r\n", false, false},
		{"persistent", base + redisModernExpiryProbe + ":-1\r\n", false, false},
		{"ACL blocks discovery", base + "-NOPERM denied\r\n:-1\r\n", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			conn := struct {
				io.Reader
				io.Writer
			}{strings.NewReader(tc.replies), new(bytes.Buffer)}
			entries, _, err := dumpFromRedis(conn, "", false)
			if (err != nil) != tc.wantErr {
				t.Fatalf("dump error = %v", err)
			}
			if err == nil && (len(entries) != 1 || (entries[0].ExpiresAtMS > 0) != tc.wantExpiry) {
				t.Fatalf("entries = %+v", entries)
			}
		})
	}
}

func TestRedisMigrationLegacyExpiryUsesServerClock(t *testing.T) {
	responses := "*2\r\n$1\r\n0\r\n*1\r\n$4\r\ncode\r\n+string\r\n$19\r\nhttps://example.com\r\n" +
		"*1\r\n*-1\r\n:4102444800456\r\n"
	commands := new(bytes.Buffer)
	conn := struct {
		io.Reader
		io.Writer
	}{strings.NewReader(responses), commands}
	entries, _, err := dumpFromRedis(conn, "", false)
	if err != nil || len(entries) != 1 || entries[0].ExpiresAtMS != 4102444800456 {
		t.Fatalf("legacy expiry = %v, %v", entries, err)
	}
	if strings.Count(commands.String(), "\r\nCOMMAND\r\n") != 1 || !strings.Contains(commands.String(), "EVAL") || !strings.Contains(commands.String(), "redis.call('TIME')") || !strings.Contains(commands.String(), "redis.call('PTTL'") {
		t.Fatal("legacy expiry lookup did not use Redis server time")
	}
}

func TestRedisMigrationRejectsMalformedResponses(t *testing.T) {
	for _, response := range []string{
		"$-2\r\n",
		"*-2\r\n",
		"$3\r\nabcXY",
		"$3\r\nabc\r",
		"$1000000000\r\n",
		"*1000000000\r\n",
	} {
		if _, err := readRESP(bufio.NewReader(strings.NewReader(response))); err == nil {
			t.Fatalf("accepted malformed RESP %q", response)
		}
	}
	for _, response := range []string{"$-1\r\n", "*-1\r\n"} {
		value, err := readRESP(bufio.NewReader(strings.NewReader(response)))
		if err != nil || value != nil {
			t.Fatalf("valid null RESP %q returned %v, %v", response, value, err)
		}
	}
}

func TestVerifySnapshotRequiresRegularChecksum(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "snapshot.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := VerifySnapshotFile(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("verification accepted missing checksum: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	checksum := filepath.Join(dir, "checksum")
	if err := os.WriteFile(checksum, []byte(hex.EncodeToString(sum[:])), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(checksum, path+".sha256"); err != nil {
		t.Fatal(err)
	}
	if err := VerifySnapshotFile(path); err == nil {
		t.Error("verification followed a checksum symlink")
	}
}

func TestVerifySnapshotRejectsMissingManagedIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.db")
	bdb, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := bdb.Update(func(tx *bolt.Tx) error {
		for _, name := range [][]byte{bucketShortLinks, bucketManagedLinks} {
			if _, err := tx.CreateBucket(name); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := bdb.Close(); err != nil {
		t.Fatal(err)
	}
	if err := VerifySnapshotStructure(path); err == nil {
		t.Fatal("snapshot without access index accepted")
	}
}

func TestVerifySnapshotRejectsOrphanedManagedIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketManagedIndex).Put([]byte("orphan"), []byte("missing"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := VerifySnapshotStructure(path); err == nil {
		t.Fatal("snapshot with orphaned access index accepted")
	}
}

func TestPingRejectsMissingRequiredBucket(t *testing.T) {
	for _, name := range [][]byte{bucketShortLinks, bucketManagedLinks, bucketManagedIndex} {
		t.Run(string(name), func(t *testing.T) {
			db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := db.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(name) }); err != nil {
				t.Fatal(err)
			}
			if err := db.Ping(); err == nil {
				t.Fatalf("Ping accepted missing bucket %s", name)
			}
		})
	}
}

func TestOpenRejectsDatabaseWithInsecurePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subweb.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err == nil {
		_ = reopened.Close()
		t.Fatal("opened a database readable by other accounts")
	}
	if !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("unexpected open error: %v", err)
	}
}

func TestOpenInvalidDatabaseReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subweb.db")
	if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err == nil {
		_ = db.Close()
		t.Fatal("opened an invalid database")
	}
}

func TestOpenDoesNotRecreateMissingBuckets(t *testing.T) {
	for _, tc := range []struct {
		name    string
		buckets [][]byte
	}{
		{"short links", [][]byte{bucketShortLinks}},
		{"managed links", [][]byte{bucketManagedLinks}},
		{"managed index", [][]byte{bucketManagedIndex}},
		{"all", [][]byte{bucketShortLinks, bucketManagedLinks, bucketManagedIndex}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "subweb.db")
			db, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.db.Update(func(tx *bolt.Tx) error {
				for _, name := range tc.buckets {
					if err := tx.DeleteBucket(name); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(path)
			if err == nil {
				_ = reopened.Close()
				t.Fatal("opened a database missing required buckets")
			}
			if !strings.Contains(err.Error(), "missing required bucket") {
				t.Fatalf("unexpected open error: %v", err)
			}
			bdb, err := bolt.Open(path, 0o400, &bolt.Options{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer bdb.Close()
			if err := bdb.View(func(tx *bolt.Tx) error {
				for _, name := range tc.buckets {
					if tx.Bucket(name) != nil {
						t.Fatalf("missing bucket %s was recreated", name)
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOpenReportsRecoveryForInterruptedDatabaseInitialization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subweb.db")
	bdb, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := bdb.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err == nil {
		_ = db.Close()
		t.Fatal("initialized an existing empty database")
	}
	if !strings.Contains(err.Error(), "move") || !strings.Contains(err.Error(), "restore") {
		t.Fatalf("missing recovery direction: %v", err)
	}
}

func TestOpenRejectsTruncatedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subweb.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateShortLink("https://example.test", "sample", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err == nil {
		db.Close()
		t.Fatal("a truncated database was reinitialized")
	}
	info, statErr := os.Stat(path)
	if !strings.Contains(err.Error(), "restore") || statErr != nil || info.Size() != 0 {
		t.Fatalf("missing recovery guidance or file changed: %v, %v", err, statErr)
	}
}

func TestPartiallyTruncatedDatabaseHasRecoveryGuidance(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.db")
	db, err := Open(source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	entries := make([]LegacyLinkEntry, 2000)
	for i := range entries {
		entries[i] = LegacyLinkEntry{Code: fmt.Sprintf("code%d", i), URL: "https://example.test/" + strings.Repeat("x", 400)}
	}
	if _, err := db.ImportLegacyLinks(entries); err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if _, err := db.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}

	for _, extra := range []int{1, 3, 100, 1000, 4095} {
		t.Run(fmt.Sprintf("unused-tail-%d", extra), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "padded.db")
			data := append(bytes.Clone(snapshot.Bytes()), make([]byte, extra)...)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := VerifySnapshotStructure(path); err != nil {
				t.Fatal(err)
			}
			if err := BackupExisting(path, io.Discard); err != nil {
				t.Fatal(err)
			}
			opened, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
		})
	}
	for _, size := range []int{1, 4095, 4096, 8192, 16384, 32768, 65536, 262144} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "subweb.db")
			if size >= snapshot.Len() {
				t.Fatalf("fixture size %d does not exceed %d", snapshot.Len(), size)
			}
			if err := os.WriteFile(path, snapshot.Bytes()[:size], 0o600); err != nil {
				t.Fatal(err)
			}
			opened, err := Open(path)
			if err == nil {
				opened.Close()
				t.Fatal("opened the truncated database")
			}
			for name, err := range map[string]error{
				"open":     err,
				"snapshot": VerifySnapshotStructure(path),
				"backup":   BackupExisting(path, io.Discard),
			} {
				if err == nil || !strings.Contains(err.Error(), "truncated") || !strings.Contains(err.Error(), "restore a verified backup") {
					t.Errorf("%s: missing recovery guidance: %v", name, err)
				}
			}
		})
	}

	t.Run("one usable metadata copy", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "snapshot.db")
		partial := bytes.Clone(snapshot.Bytes())
		partial[boltPageHeaderSize+boltMetaChecksumAt] ^= 1
		if err := os.WriteFile(path, partial, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := VerifySnapshotStructure(path); err != nil {
			t.Fatal(err)
		}
	})
}

func TestOpenInitializesZeroLengthDatabaseOnlyWithOptIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subweb.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	db, err := OpenWithOptions(path, OpenOptions{
		AllowEmptyDatabase: true, Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.CreateShortLink("https://example.test", "sample", time.Hour); err != nil {
		t.Fatalf("initialized file does not accept short links: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("initialization did not restrict file permissions: %v, %v", info, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if reopened, err := OpenWithOptions(path, OpenOptions{AllowEmptyDatabase: true}); err == nil {
		reopened.Close()
		t.Fatal("allowed a nonempty database with broad permissions")
	}
	if !strings.Contains(logs.String(), `"level":"WARN"`) {
		t.Fatal("initialization was not logged")
	}
}

func TestSnapshotValidationRejectsUnusableRecords(t *testing.T) {
	for _, kind := range []string{"empty short URL", "unresolvable short code", "empty managed query", "invalid managed expiry"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "subweb.db")
			db, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.db.Update(func(tx *bolt.Tx) error {
				if strings.Contains(kind, "short") {
					rec := ShortLink{Code: "valid", URL: "https://example.com"}
					if kind == "empty short URL" {
						rec.URL = ""
					} else {
						rec.Code = "healthz"
					}
					raw, err := json.Marshal(rec)
					if err != nil {
						return err
					}
					return tx.Bucket(bucketShortLinks).Put([]byte(rec.Code), raw)
				}
				rec := ManagedRecord{OwnerHash: strings.Repeat("a", 64), AccessToken: strings.Repeat("b", 64), Query: "target=clash", ExpiresAt: time.Now().Add(time.Hour).Unix()}
				if kind == "empty managed query" {
					rec.Query = ""
				} else {
					rec.ExpiresAt = 0
				}
				raw, err := json.Marshal(rec)
				if err != nil {
					return err
				}
				if err := tx.Bucket(bucketManagedLinks).Put([]byte(rec.OwnerHash), raw); err != nil {
					return err
				}
				return tx.Bucket(bucketManagedIndex).Put([]byte(rec.AccessToken), []byte(rec.OwnerHash))
			}); err != nil {
				db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if err := VerifySnapshotStructure(path); err == nil {
				t.Fatal("snapshot containing an unusable record was accepted")
			}
		})
	}
}

func TestSnapshotValidationRejectsInvalidJSONStrings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bucket []byte
		suffix string
	}{
		{"short link with invalid UTF-8", bucketShortLinks, "\xff"},
		{"short link with unpaired surrogate", bucketShortLinks, `\ud800`},
		{"managed link with invalid UTF-8", bucketManagedLinks, "\xff"},
		{"managed link with unpaired surrogate", bucketManagedLinks, `\ud800`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "subweb.db")
			db, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.db.Update(func(tx *bolt.Tx) error {
				if bytes.Equal(tc.bucket, bucketShortLinks) {
					raw := []byte(`{"code":"broken","url":"https://example.com/` + tc.suffix + `"}`)
					return tx.Bucket(tc.bucket).Put([]byte("broken"), raw)
				}
				owner := strings.Repeat("a", 64)
				token := strings.Repeat("b", 64)
				raw := []byte(`{"ownerHash":"` + owner + `","accessToken":"` + token + `","query":"target=clash&x=` + tc.suffix + `","expiresAt":4102444800}`)
				if err := tx.Bucket(bucketManagedLinks).Put([]byte(owner), raw); err != nil {
					return err
				}
				return tx.Bucket(bucketManagedIndex).Put([]byte(token), []byte(owner))
			}); err != nil {
				db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if err := VerifySnapshotStructure(path); err == nil {
				t.Fatal("snapshot with an invalid JSON string was accepted")
			}
		})
	}
}

func TestPurgeRepairsStaleShortLinkExpiryIndex(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	link, err := db.CreateShortLink("https://example.test", "sample", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	wrongKey := expiryKey(time.Now().Add(-time.Hour), link.Code)
	if err := db.db.Update(func(tx *bolt.Tx) error {
		index := tx.Bucket(bucketShortExpiry)
		if err := index.Delete(shortExpiryKey(link)); err != nil {
			return err
		}
		return index.Put(wrongKey, nil)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeExpired(); err != nil {
		t.Fatal(err)
	}
	if count, err := db.ShortLinkCount(); err != nil || count != 1 {
		t.Fatalf("active link disappeared from its expiry index: count=%d, err=%v", count, err)
	}
	if _, err := db.ResolveShortLink(link.Code); err != nil {
		t.Fatalf("active link was deleted: %v", err)
	}
}

func TestJanitorCleansPastCorruptExpiryRecords(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	db, err := OpenWithOptions(filepath.Join(t.TempDir(), "subweb.db"), OpenOptions{Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	badKey := expiryKey(now.Add(-2*time.Hour), "invalid")
	if err := db.db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket(bucketShortLinks).Put([]byte("invalid"), []byte("{")); err != nil {
			return err
		}
		if err := tx.Bucket(bucketShortExpiry).Put(badKey, nil); err != nil {
			return err
		}
		for i := range expiryBatchSize + 1 {
			link := ShortLink{Code: fmt.Sprintf("code%04d", i), URL: "https://example.test", ExpiresAt: now.Add(-time.Hour)}
			raw, err := json.Marshal(link)
			if err != nil {
				return err
			}
			if err := putIndexedShortLink(tx, link, raw); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	db.runExpiryJanitor()
	if !strings.Contains(logs.String(), "skipped 1 corrupt") {
		t.Errorf("expected a summary of corrupt records, got %s", logs.String())
	}
	if err := db.db.View(func(tx *bolt.Tx) error {
		keys := tx.Bucket(bucketShortLinks)
		if keys.Stats().KeyN != 1 || string(keys.Get([]byte("invalid"))) != "{" {
			t.Error("janitor must preserve the damaged record and remove the healthy expired records")
		}
		key, _ := tx.Bucket(bucketShortExpiry).Cursor().First()
		if !bytes.Equal(key, badKey) {
			t.Error("janitor changed the damaged record index")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDatabaseNonblockingLockRetriesOnlyInterruptions(t *testing.T) {
	for _, tc := range []struct {
		first     error
		wantCalls int
		wantErr   error
	}{
		{syscall.EINTR, 2, nil},
		{syscall.EWOULDBLOCK, 1, syscall.EWOULDBLOCK},
	} {
		calls := 0
		err := waitDatabaseLock(10, 0, func(int, int) error {
			calls++
			if calls == 1 {
				return tc.first
			}
			return nil
		})
		if calls != tc.wantCalls || !errors.Is(err, tc.wantErr) {
			t.Errorf("flock error %v: %d calls, returned %v", tc.first, calls, err)
		}
	}
}

func TestStoreExternalPageSizes(t *testing.T) {
	for _, size := range []int{256, 512, 1024, 4096, 16384} {
		for _, noSync := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/noFreelistSync=%t", size, noSync), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "external.db")
				db, err := bolt.Open(path, 0600, &bolt.Options{PageSize: size, NoFreelistSync: noSync})
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Update(func(tx *bolt.Tx) error {
					for _, name := range [][]byte{bucketShortLinks, bucketManagedLinks, bucketManagedIndex} {
						if _, err := tx.CreateBucket(name); err != nil {
							return err
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				opened, err := Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer opened.Close()
				if opened.db.Info().PageSize != size {
					t.Fatal("page size changed")
				}
			})
		}
	}
}

func TestDeepVerifyCatchesCorruptBranch(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entries := make([]LegacyLinkEntry, 1000)
	for i := range entries {
		entries[i] = LegacyLinkEntry{Code: fmt.Sprintf("k%07d", i), URL: "https://test.example/sub"}
	}
	if _, err := db.ImportLegacyLinks(entries); err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if _, err := db.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}

	data := bytes.Clone(snapshot.Bytes())
	order := binary.NativeEndian
	pageSize := int(order.Uint32(data[24:28]))
	// Corrupt every branch in this private copy so a reachable branch is exercised.
	badChild := uint64(len(data) / pageSize)
	for offset := 2 * pageSize; offset+32 <= len(data); offset += pageSize {
		page := data[offset:]
		if order.Uint64(page) == uint64(offset/pageSize) && order.Uint16(page[8:]) == 1 {
			order.PutUint64(page[24:], badChild)
		}
	}
	path := filepath.Join(t.TempDir(), "invalid.db")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	preflightErr := checkBboltExtent(file, int64(len(data)))
	if preflightErr == nil {
		t.Fatal("accepted an out-of-range child page")
	}
	opened, openErr := Open(path)
	if openErr == nil {
		opened.Close()
		t.Fatal("opened invalid page tree")
	}
	for name, err := range map[string]error{
		"preflight": preflightErr,
		"open":      openErr,
		"snapshot":  VerifySnapshotStructure(path),
		"backup":    BackupExisting(path, io.Discard),
	} {
		if err == nil || !strings.Contains(err.Error(), "page structure") ||
			!strings.Contains(err.Error(), fmt.Sprintf("page %d", badChild)) ||
			strings.Contains(err.Error(), "metadata") || !strings.Contains(err.Error(), "restore a verified backup") {
			t.Errorf("%s: expected page structure error identifying page %d and recovery guidance, got %v", name, badChild, err)
		}
	}
}

func TestConcurrentCloseWaitsForJanitor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	const callers = 16
	start := make(chan struct{})
	results := make(chan error, callers)
	for range callers {
		go func() {
			<-start
			err := db.Close()
			select {
			case <-db.done:
			default:
				err = errors.New("close returned before janitor exited")
			}
			results <- err
		}()
	}
	close(start)
	for range callers {
		select {
		case err := <-results:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent close blocked")
		}
	}
	next, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
}

func TestPurgeExpiredHonorsJanitorStop(t *testing.T) {
	stop := make(chan struct{})
	close(stop)
	s := DB{now: time.Now, stopCh: stop}
	if err := s.PurgeExpired(); err != nil {
		t.Fatal(err)
	}
}

func TestRedisMigrationUnknownExpiryCommandAfterBlockedProbe(t *testing.T) {
	const keys = "*2\r\n$1\r\n0\r\n*2\r\n$4\r\ncode\r\n$4\r\nnext\r\n"
	const value = "+string\r\n$19\r\nhttps://example.com\r\n"
	const probe = "-NOPERM COMMAND denied\r\n"
	for _, tc := range []struct {
		name, reply string
		wantEval    int
		fail        bool
	}{
		{"unknown command", "-ERR unknown command 'PEXPIRETIME', with args beginning with: 'code'\r\n:4102444800456\r\n" + value + ":-1\r\n", 2, false},
		{"permission denied", "-NOPERM PEXPIRETIME denied\r\n", 0, true},
		{"script rejected", "-ERR unknown command 'pexpiretime'\r\n-NOPERM EVAL denied\r\n", 1, true},
		{"disconnected", "", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent bytes.Buffer
			conn := struct {
				io.Reader
				io.Writer
			}{strings.NewReader(keys + value + probe + tc.reply), &sent}
			entries, _, err := dumpFromRedis(conn, "", false)
			if (err != nil) != tc.fail || strings.Count(sent.String(), "\r\nEVAL\r\n") != tc.wantEval || strings.Count(sent.String(), "\r\nCOMMAND\r\n") != 1 {
				t.Fatalf("error=%v, commands=%q", err, sent.String())
			}
			if !tc.fail && (len(entries) != 2 || entries[0].ExpiresAtMS != 4102444800456 || entries[1].ExpiresAtMS != 0) {
				t.Fatalf("entries: %+v", entries)
			}
		})
	}
}
