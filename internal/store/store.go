// Package store provides a single-file, zero-CGO ACID persistence engine backed
// by bbolt for short links and hosted subscriptions, with online streaming hot
// backups, SHA-256 verification, and zero-loss migration from legacy Redis.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
)

var (
	bucketShortLinks   = []byte("short_links_v1")
	bucketManagedLinks = []byte("managed_links_v1")
	bucketManagedIndex = []byte("managed_access_idx_v1")

	ErrShortCapacity    = errors.New("store: maximum active short links reached")
	ErrNotFound         = errors.New("store: record not found")
	ErrAliasUnavailable = errors.New("store: alias unavailable")
	ErrQuotaExceeded    = errors.New("store: maximum hosted links reached")
	ErrInvalidInput     = errors.New("store: invalid input")

	shortCodeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{4,32}$`)
)

const (
	shortAlphabet   = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	defaultCodeLen  = 22
	maxManagedCount = 256
	maxSnapshotSize = 512 << 10
	managedTTL      = 90 * 24 * time.Hour
)

// ShortLink represents a stored short-URL mapping.
type ShortLink struct {
	Code      string    `json:"code"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"` // Zero value means non-expiring
	Imported  bool      `json:"imported,omitempty"`
}

// ManagedRecord represents a hosted/synced subscription capability.
type ManagedRecord struct {
	OwnerHash        string                  `json:"ownerHash"`
	AccessToken      string                  `json:"accessToken"`
	Query            string                  `json:"query"`
	KeepSnapshot     bool                    `json:"keepSnapshot"`
	ExpiresAt        int64                   `json:"expiresAt"`
	LastResult       string                  `json:"lastResult"`
	LastChecked      int64                   `json:"lastChecked"`
	LastSuccess      int64                   `json:"lastSuccess"`
	SnapshotTooLarge bool                    `json:"snapshotTooLarge,omitempty"`
	SnapshotMIME     string                  `json:"snapshotMime,omitempty"`
	SnapshotPayload  []byte                  `json:"snapshotPayload,omitempty"`
	SnapshotHeaders  *ManagedSnapshotHeaders `json:"snapshotHeaders,omitempty"`
}

func (rec *ManagedRecord) clearSnapshot() {
	rec.SnapshotTooLarge = false
	rec.SnapshotMIME = ""
	rec.SnapshotPayload = nil
	rec.SnapshotHeaders = nil
}

// ManagedSnapshotHeaders stores the response metadata belonging to a snapshot.
type ManagedSnapshotHeaders struct {
	SubscriptionUserinfo  string `json:"subscriptionUserinfo,omitempty"`
	ProfileUpdateInterval string `json:"profileUpdateInterval,omitempty"`
	ContentDisposition    string `json:"contentDisposition,omitempty"`
}

// DB wraps a bbolt database with background expiration pruning.
type DB struct {
	db             *bolt.DB
	path           string
	now            func() time.Time
	stopCh         chan struct{}
	done           chan struct{}
	pathLock       *os.File
	log            *slog.Logger
	shortMaxActive int
	shortCount     atomic.Pointer[shortCount]
	closeOnce      sync.Once
	closeErr       error
}

// Open opens or initializes the single-file bbolt database at dbPath with mode 0600.
func Open(dbPath string) (*DB, error) {
	return OpenWithOptions(dbPath, OpenOptions{})
}

type OpenOptions struct {
	ShortLinkMaxActive int // Set by the serving process. Offline operations preserve all existing records.
	AllowEmptyDatabase bool
	Logger             *slog.Logger
}

// OpenWithOptions permits explicitly approved initialization of a precreated file.
func OpenWithOptions(dbPath string, opts OpenOptions) (*DB, error) {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	if dbPath == "" {
		return nil, errors.New("store: database path is required")
	}
	dir := filepath.Dir(dbPath)
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("store: database directory must not be a symlink")
		}
	} else if os.IsNotExist(err) {
		if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
			return nil, fmt.Errorf("store: create directory: %w", mkErr)
		}
	} else {
		return nil, err
	}
	pathLock, err := LockDatabasePath(dbPath, 3*time.Second)
	if err != nil {
		return nil, err
	}
	keepLock := false
	defer func() {
		if !keepLock {
			_ = pathLock.Close()
		}
	}()
	info, err := os.Lstat(dbPath)
	newDatabase := os.IsNotExist(err)
	emptyFile := false
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, errors.New("store: database file must be a regular non-symlink file")
		}
		emptyFile = info.Size() == 0
		if emptyFile && !opts.AllowEmptyDatabase {
			return nil, errors.New("store: existing database is zero bytes and may be truncated; restore a verified backup, or set SUBWEB_ALLOW_EMPTY_DB=1 only for an intentionally empty file")
		}
	} else if !newDatabase {
		return nil, fmt.Errorf("store: stat database: %w", err)
	}

	options := &bolt.Options{Timeout: 3 * time.Second, OpenFile: func(path string, flags int, mode os.FileMode) (*os.File, error) {
		if newDatabase {
			flags |= os.O_EXCL
		} else {
			flags &^= os.O_CREATE
		}
		file, err := os.OpenFile(path, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, mode)
		if err != nil {
			return nil, err
		}
		opened, err := file.Stat()
		if err != nil {
			_ = file.Close()
			return nil, err
		}
		if !opened.Mode().IsRegular() || !newDatabase && (!os.SameFile(info, opened) || (opened.Size() == 0) != emptyFile) {
			_ = file.Close()
			return nil, errors.New("store: database file changed while opening")
		}
		if emptyFile {
			// Tighten permissions on the already-verified file descriptor before
			// bbolt can write records into a precreated file.
			if err := file.Chmod(0o600); err != nil {
				_ = file.Close()
				return nil, fmt.Errorf("store: restrict permissions on empty database: %w", err)
			}
		} else if opened.Mode().Perm()&0o077 != 0 {
			_ = file.Close()
			return nil, fmt.Errorf("store: database permissions %04o grant access to others; use chmod 0600", opened.Mode().Perm())
		}
		if emptyFile {
			log.Warn("initializing an explicitly allowed zero-byte database", "path", dbPath)
		} else if !newDatabase {
			if err := checkBboltExtent(file, opened.Size()); err != nil {
				_ = file.Close()
				return nil, err
			}
		}
		return file, nil
	}}
	bdb, err := bolt.Open(dbPath, 0o600, options)
	if err != nil {
		return nil, fmt.Errorf("store: open bbolt %s: %w", dbPath, err)
	}
	buckets := [][]byte{bucketShortLinks, bucketManagedLinks, bucketManagedIndex}
	var indexed bool
	if newDatabase || emptyFile {
		err = bdb.Update(func(tx *bolt.Tx) error {
			if key, _ := tx.Cursor().First(); key != nil {
				return errors.New("store: database gained records during initialization")
			}
			for _, name := range buckets {
				if _, err := tx.CreateBucket(name); err != nil {
					return err
				}
			}
			return nil
		})
	} else {
		err = bdb.View(func(tx *bolt.Tx) error {
			expiry := tx.Bucket(bucketShortExpiry)
			indexed = expiry != nil && tx.Bucket(bucketManagedExpiry) != nil && expiry.Sequence() == uint64(tx.ID())
			for _, name := range buckets {
				if tx.Bucket(name) == nil {
					if key, _ := tx.Cursor().First(); key == nil {
						return fmt.Errorf("store: existing database missing required bucket %s and contains no buckets; if first initialization was interrupted, move the file aside and restart, or restore a verified backup", name)
					}
					return fmt.Errorf("store: existing database missing required bucket %s; preserve the file and restore a verified backup", name)
				}
			}
			return nil
		})
	}
	if err != nil {
		_ = bdb.Close()
		return nil, err
	}

	if !indexed {
		err = updateIndexed(bdb, rebuildExpiryIndexes)
	}
	if err != nil {
		_ = bdb.Close()
		return nil, fmt.Errorf("store: rebuild expiry indexes: %w", err)
	}
	s := &DB{
		shortMaxActive: opts.ShortLinkMaxActive,
		db:             bdb,
		path:           dbPath,
		now:            time.Now,
		stopCh:         make(chan struct{}),
		done:           make(chan struct{}),
		pathLock:       pathLock,
		log:            log,
	}
	keepLock = true
	go s.janitorLoop()
	return s, nil
}

func (s *DB) janitorLoop() {
	defer close(s.done)
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.runExpiryJanitor()
		case <-s.stopCh:
			return
		}
	}
}

func (s *DB) runExpiryJanitor() {
	if err := s.PurgeExpired(); err != nil {
		s.log.Warn("expiry cleanup encountered an error", "err", err)
	}
}

// Close stops background pruning and closes the bbolt file cleanly.
func (s *DB) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		close(s.stopCh)
		<-s.done
		s.closeErr = errors.Join(s.db.Close(), s.pathLock.Close())
	})
	return s.closeErr
}

// Ping verifies database health.
func (s *DB) Ping() error {
	if s == nil || s.db == nil {
		return errors.New("store: closed")
	}
	return s.db.View(func(tx *bolt.Tx) error {
		for _, bucket := range [][]byte{bucketShortLinks, bucketManagedLinks, bucketManagedIndex} {
			if tx.Bucket(bucket) == nil {
				return fmt.Errorf("store: bucket %s missing", bucket)
			}
		}
		return nil
	})
}

// ValidShortCode checks whether code matches [A-Za-z0-9_-]{4,32} and is not a reserved route.
func ValidShortCode(code string) bool {
	if !shortCodeRe.MatchString(code) {
		return false
	}
	switch strings.ToLower(code) {
	case "sub", "healthz", "readyz", "assets", "conf", "short-api", "managed", "managed-api", "robots.txt", "sitemap.xml", "favicon.svg":
		return false
	}
	return true
}

// CreateShortLink stores targetURL under an optional custom alias or random 22-char code.
func (s *DB) CreateShortLink(targetURL, alias string, ttl time.Duration) (ShortLink, error) {
	return s.CreateShortLinkContext(context.Background(), targetURL, alias, ttl)
}

// CreateShortLinkContext respects cancellation until the transaction is ready to commit.
func (s *DB) CreateShortLinkContext(ctx context.Context, targetURL, alias string, ttl time.Duration) (ShortLink, error) {
	if strings.TrimSpace(targetURL) == "" || !utf8.ValidString(targetURL) {
		return ShortLink{}, ErrInvalidInput
	}
	if alias != "" && !ValidShortCode(alias) {
		return ShortLink{}, ErrAliasUnavailable
	}

	var created ShortLink
	err := s.updateContext(ctx, func(tx *bolt.Tx) error {
		now := s.now().UTC().Round(0)
		if err := s.reserveShortLink(tx, now); err != nil {
			return err
		}
		var expiresAt time.Time
		if ttl > 0 {
			expiresAt = now.Add(ttl)
		}
		b := tx.Bucket(bucketShortLinks)
		code := alias
		if code != "" {
			if shortCodeTaken(b.Get([]byte(code)), code, now) {
				return ErrAliasUnavailable
			}
		} else {
			for attempt := 0; attempt < 16; attempt++ {
				candidate, err := randomCode(defaultCodeLen)
				if err != nil {
					return err
				}
				if !ValidShortCode(candidate) {
					continue
				}
				if shortCodeTaken(b.Get([]byte(candidate)), candidate, now) {
					continue
				}
				code = candidate
				break
			}
			if code == "" {
				return errors.New("store: exhausted short-code generation")
			}
		}

		created = ShortLink{
			Code:      code,
			URL:       targetURL,
			CreatedAt: now,
			ExpiresAt: expiresAt,
		}
		raw, err := json.Marshal(created)
		if err != nil {
			return err
		}
		return putIndexedShortLink(tx, created, raw)
	})
	if err != nil {
		return ShortLink{}, err
	}
	return created, nil
}

func shortCodeTaken(raw []byte, code string, now time.Time) bool {
	if raw == nil {
		return false
	}
	var rec ShortLink
	return json.Unmarshal(raw, &rec) != nil || rec.Code != code || rec.ExpiresAt.IsZero() || rec.ExpiresAt.After(now)
}

// ResolveShortLink returns the active ShortLink for code, or ErrNotFound if missing/expired.
func (s *DB) ResolveShortLink(code string) (ShortLink, error) {
	if !ValidShortCode(code) {
		return ShortLink{}, ErrNotFound
	}
	var out ShortLink
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketShortLinks).Get([]byte(code))
		if raw == nil {
			return ErrNotFound
		}
		if err := json.Unmarshal(raw, &out); err != nil || out.Code != code {
			return ErrNotFound
		}
		if !out.ExpiresAt.IsZero() && !out.ExpiresAt.After(s.now().UTC().Round(0)) {
			return ErrNotFound
		}
		return nil
	})
	return out, err
}

// ShortLinkCount returns the number of active (non-expired) short links.
func (s *DB) ShortLinkCount() (int, error) {
	count := 0
	err := s.db.View(func(tx *bolt.Tx) error {
		cursor := tx.Bucket(bucketShortExpiry).Cursor()
		for key, _ := cursor.Seek(expiryKey(s.now().Add(time.Nanosecond), "")); key != nil; key, _ = cursor.Next() {
			count++
		}
		return nil
	})
	return count, err
}

// PurgeExpired removes expired short links and hosted subscriptions.
func (s *DB) PurgeExpired() error {
	now := s.now().UTC().Round(0)
	var short, managed expirySweep
	for !short.done || !managed.done {
		select {
		case <-s.stopCh:
			return nil
		default:
		}
		if err := s.purgeExpiredBatch(now, &short, &managed); err != nil {
			return err
		}
	}
	if total := short.skipped + managed.skipped; total > 0 {
		return fmt.Errorf("store: skipped %d corrupt records or keys during expiry cleanup", total)
	}
	return nil
}

func deleteManagedAccessByOwner(index *bolt.Bucket, owners map[string]bool) error {
	if len(owners) == 0 {
		return nil
	}
	var tokens []string
	if err := index.ForEach(func(token, owner []byte) error {
		if owners[string(owner)] {
			tokens = append(tokens, string(token))
		}
		return nil
	}); err != nil {
		return err
	}
	for _, token := range tokens {
		if err := index.Delete([]byte(token)); err != nil {
			return err
		}
	}
	return nil
}

// CreateManaged creates a new hosted subscription returning (ownerToken, ManagedRecord).
func (s *DB) CreateManaged(query string, keepSnapshot bool) (string, ManagedRecord, error) {
	return s.CreateManagedContext(context.Background(), query, keepSnapshot)
}

// CreateManagedContext creates a hosted subscription unless the request is canceled.
func (s *DB) CreateManagedContext(ctx context.Context, query string, keepSnapshot bool) (string, ManagedRecord, error) {
	if strings.TrimSpace(query) == "" || !utf8.ValidString(query) {
		return "", ManagedRecord{}, ErrInvalidInput
	}
	ownerToken, err := randomHex32()
	if err != nil {
		return "", ManagedRecord{}, err
	}
	accessToken, err := randomHex32()
	if err != nil {
		return "", ManagedRecord{}, err
	}
	ownerHash := hashHex(ownerToken)
	rec := ManagedRecord{
		OwnerHash:    ownerHash,
		AccessToken:  accessToken,
		Query:        query,
		KeepSnapshot: keepSnapshot,
		LastResult:   "never",
	}

	err = s.updateContext(ctx, func(tx *bolt.Tx) error {
		nowUnix := s.now().Unix()
		rec.ExpiresAt = nowUnix + int64(managedTTL.Seconds())
		mb := tx.Bucket(bucketManagedLinks)
		ib := tx.Bucket(bucketManagedIndex)
		expiryIndex := tx.Bucket(bucketManagedExpiry)
		if err := checkIndexedManagedQuota(nowUnix, expiryIndex); err != nil {
			return err
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if err := mb.Put([]byte(ownerHash), raw); err != nil {
			return err
		}
		if err := ib.Put([]byte(accessToken), []byte(ownerHash)); err != nil {
			return err
		}
		return expiryIndex.Put(managedExpiryKey(rec.ExpiresAt, ownerHash), nil)
	})
	if err != nil {
		return "", ManagedRecord{}, err
	}
	return ownerToken, rec, nil
}

func checkIndexedManagedQuota(nowUnix int64, index *bolt.Bucket) error {
	cursor := index.Cursor()
	active := 0
	for k, _ := cursor.Seek(managedExpiryKey(nowUnix+1, "")); k != nil; k, _ = cursor.Next() {
		active++
		if active == maxManagedCount {
			return ErrQuotaExceeded
		}
	}
	return nil
}

// GetManagedByOwner looks up an active hosted subscription by raw ownerToken.
func (s *DB) GetManagedByOwner(ownerToken string) (ManagedRecord, error) {
	ownerHash := hashHex(ownerToken)
	var rec ManagedRecord
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketManagedLinks).Get([]byte(ownerHash))
		if raw == nil {
			return ErrNotFound
		}
		if err := json.Unmarshal(raw, &rec); err != nil || rec.ExpiresAt <= s.now().Unix() {
			return ErrNotFound
		}
		if rec.OwnerHash != ownerHash || string(tx.Bucket(bucketManagedIndex).Get([]byte(rec.AccessToken))) != ownerHash {
			return errors.New("store: inconsistent managed access index")
		}
		return nil
	})
	return rec, err
}

// GetManagedByAccess looks up an active hosted subscription by public 64-hex access token.
func (s *DB) GetManagedByAccess(accessToken string) (ManagedRecord, error) {
	var rec ManagedRecord
	err := s.db.View(func(tx *bolt.Tx) error {
		ownerHash := tx.Bucket(bucketManagedIndex).Get([]byte(accessToken))
		if ownerHash == nil {
			return ErrNotFound
		}
		raw := tx.Bucket(bucketManagedLinks).Get(ownerHash)
		if raw == nil {
			return ErrNotFound
		}
		if err := json.Unmarshal(raw, &rec); err != nil || rec.OwnerHash != string(ownerHash) || rec.AccessToken != accessToken || rec.ExpiresAt <= s.now().Unix() {
			return ErrNotFound
		}
		return nil
	})
	return rec, err
}

// RotateManaged issues a new public access token and optionally replaces the saved query.
func (s *DB) RotateManaged(ownerToken, newQuery string, updateQuery bool) (ManagedRecord, error) {
	return s.RotateManagedContext(context.Background(), ownerToken, newQuery, updateQuery)
}

// RotateManagedContext rotates a hosted subscription unless the request is canceled.
func (s *DB) RotateManagedContext(ctx context.Context, ownerToken, newQuery string, updateQuery bool) (ManagedRecord, error) {
	if updateQuery && !utf8.ValidString(newQuery) {
		return ManagedRecord{}, ErrInvalidInput
	}
	newAccess, err := randomHex32()
	if err != nil {
		return ManagedRecord{}, err
	}
	ownerHash := hashHex(ownerToken)
	var rec ManagedRecord
	err = s.updateContext(ctx, func(tx *bolt.Tx) error {
		nowUnix := s.now().Unix()
		mb := tx.Bucket(bucketManagedLinks)
		ib := tx.Bucket(bucketManagedIndex)
		raw := mb.Get([]byte(ownerHash))
		if raw == nil {
			return ErrNotFound
		}
		if err := json.Unmarshal(raw, &rec); err != nil || rec.ExpiresAt <= nowUnix {
			return ErrNotFound
		}
		if rec.OwnerHash != ownerHash || string(ib.Get([]byte(rec.AccessToken))) != ownerHash {
			return errors.New("store: inconsistent managed access index")
		}
		if err := ib.Delete([]byte(rec.AccessToken)); err != nil {
			return err
		}
		expiryIndex := tx.Bucket(bucketManagedExpiry)
		if err := expiryIndex.Delete(managedExpiryKey(rec.ExpiresAt, ownerHash)); err != nil {
			return err
		}
		rec.AccessToken = newAccess
		rec.ExpiresAt = nowUnix + int64(managedTTL.Seconds())
		if updateQuery && newQuery != "" && newQuery != rec.Query {
			rec.Query = newQuery
			rec.LastResult = "never"
			rec.LastChecked = 0
			rec.LastSuccess = 0
			rec.clearSnapshot()
		}
		encoded, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if err := mb.Put([]byte(ownerHash), encoded); err != nil {
			return err
		}
		if err := ib.Put([]byte(newAccess), []byte(ownerHash)); err != nil {
			return err
		}
		return expiryIndex.Put(managedExpiryKey(rec.ExpiresAt, ownerHash), nil)
	})
	if err != nil {
		return ManagedRecord{}, err
	}
	return rec, nil
}

// RevokeManaged permanently deletes a hosted subscription.
func (s *DB) RevokeManaged(ownerToken string) error {
	return s.RevokeManagedContext(context.Background(), ownerToken)
}

// RevokeManagedContext deletes a hosted subscription unless the request is canceled.
func (s *DB) RevokeManagedContext(ctx context.Context, ownerToken string) error {
	ownerHash := hashHex(ownerToken)
	return s.updateContext(ctx, func(tx *bolt.Tx) error {
		nowUnix := s.now().Unix()
		mb := tx.Bucket(bucketManagedLinks)
		ib := tx.Bucket(bucketManagedIndex)
		raw := mb.Get([]byte(ownerHash))
		if raw == nil {
			return ErrNotFound
		}
		var rec ManagedRecord
		if err := json.Unmarshal(raw, &rec); err != nil || rec.ExpiresAt <= nowUnix {
			return ErrNotFound
		}
		if rec.OwnerHash != ownerHash {
			return errors.New("store: inconsistent managed owner")
		}
		if err := deleteManagedAccessByOwner(ib, map[string]bool{ownerHash: true}); err != nil {
			return err
		}
		if err := tx.Bucket(bucketManagedExpiry).Delete(managedExpiryKey(rec.ExpiresAt, ownerHash)); err != nil {
			return err
		}
		return mb.Delete([]byte(ownerHash))
	})
}

// RecordManagedFetch updates refresh telemetry and optional snapshot atomically.
func (s *DB) RecordManagedFetch(accessToken, result, mime string, snapshot []byte, headers *ManagedSnapshotHeaders, allowSnapshots bool) error {
	return s.RecordManagedFetchContext(context.Background(), accessToken, result, mime, snapshot, headers, allowSnapshots)
}

// RecordManagedFetchContext records a refresh unless the request is canceled.
func (s *DB) RecordManagedFetchContext(ctx context.Context, accessToken, result, mime string, snapshot []byte, headers *ManagedSnapshotHeaders, allowSnapshots bool) error {
	return s.updateContext(ctx, func(tx *bolt.Tx) error {
		ib := tx.Bucket(bucketManagedIndex)
		mb := tx.Bucket(bucketManagedLinks)
		ownerHash := ib.Get([]byte(accessToken))
		if ownerHash == nil {
			return ErrNotFound
		}
		raw := mb.Get(ownerHash)
		if raw == nil {
			return ErrNotFound
		}
		nowUnix := s.now().Unix()
		var rec ManagedRecord
		if err := json.Unmarshal(raw, &rec); err != nil || rec.OwnerHash != string(ownerHash) || rec.AccessToken != accessToken || rec.ExpiresAt <= nowUnix {
			return ErrNotFound
		}
		rec.LastResult = result
		rec.LastChecked = nowUnix
		if result == "live" {
			rec.LastSuccess = nowUnix
			switch {
			case !rec.KeepSnapshot || !allowSnapshots:
				rec.clearSnapshot()
			case len(snapshot) > maxSnapshotSize:
				// Keep the previous body, MIME and headers together for fallback.
				rec.SnapshotTooLarge = true
			default:
				rec.SnapshotTooLarge = false
				rec.SnapshotMIME = mime
				rec.SnapshotPayload = append([]byte(nil), snapshot...)
				rec.SnapshotHeaders = headers
			}
		}
		encoded, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		return mb.Put(ownerHash, encoded)
	})
}

// bbolt does not interrupt lock waits or a commit. Check cancellation after
// acquiring a write transaction and again before handing it back to commit.
func (s *DB) updateContext(ctx context.Context, update func(*bolt.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return updateIndexed(s.db, func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := update(tx); err != nil {
			return err
		}
		return ctx.Err()
	})
}

// BackupTo streams a consistent, lock-free MVCC snapshot of the database to w.
func (s *DB) BackupTo(w io.Writer) (int64, error) {
	return backupTo(s.db, w)
}

// BackupExisting snapshots a local database without creating or modifying it.
func BackupExisting(dbPath string, w io.Writer) error {
	info, err := os.Lstat(dbPath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("store: backup source must be a nonempty regular database file")
	}
	lock, err := LockDatabasePath(dbPath, 3*time.Second)
	if err != nil {
		return err
	}
	defer lock.Close()
	db, err := bolt.Open(dbPath, 0o400, &bolt.Options{ReadOnly: true, Timeout: 3 * time.Second,
		OpenFile: func(path string, _ int, _ os.FileMode) (*os.File, error) {
			return openCheckedBboltFile(path, info)
		},
	})
	if err != nil {
		return fmt.Errorf("store: open backup source: %w", err)
	}
	defer db.Close()
	// A restore can replace the path while bbolt waits for the old file lock.
	// Do not publish a consistent snapshot of the previous inode as a backup
	// of the newly restored database.
	checkSource := func() error {
		current, err := os.Lstat(dbPath)
		if err != nil {
			return fmt.Errorf("store: recheck backup source: %w", err)
		}
		if !current.Mode().IsRegular() || !os.SameFile(info, current) {
			return errors.New("store: backup source changed during backup")
		}
		return nil
	}
	if err := checkSource(); err != nil {
		return err
	}
	if _, err := backupTo(db, w); err != nil {
		return err
	}
	return checkSource()
}

func backupTo(db *bolt.DB, w io.Writer) (int64, error) {
	var written int64
	err := db.View(func(tx *bolt.Tx) error {
		n, err := tx.WriteTo(w)
		written = n
		if err == nil && n != tx.Size() {
			return io.ErrShortWrite
		}
		return err
	})
	return written, err
}

// VerifySnapshotFile validates a published snapshot and its required .sha256 sidecar.
func VerifySnapshotFile(snapshotPath string) error {
	expected, err := ReadSnapshotChecksum(snapshotPath)
	if err != nil {
		return err
	}
	return VerifySnapshotWithDigest(snapshotPath, expected)
}

// VerifySnapshotWithDigest verifies a snapshot using a previously recorded SHA-256 digest.
func VerifySnapshotWithDigest(snapshotPath, expected string) error {
	info, err := os.Lstat(snapshotPath)
	if err != nil {
		return err
	}
	f, err := openSnapshotFile(snapshotPath, info)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := VerifySnapshotDigest(f, expected); err != nil {
		return err
	}
	return verifySnapshotStructure(snapshotPath, info)
}

func openSnapshotFile(path string, info os.FileInfo) (*os.File, error) {
	if !info.Mode().IsRegular() {
		return nil, errors.New("store: snapshot and checksum must be regular non-symlink files")
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !os.SameFile(info, opened) {
		_ = file.Close()
		return nil, errors.New("store: snapshot or checksum changed while opening")
	}
	return file, nil
}

// ReadSnapshotChecksum reads a SHA-256 digest from the required sidecar.
func ReadSnapshotChecksum(snapshotPath string) (string, error) {
	path := snapshotPath + ".sha256"
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("checksum sidecar for %s: %w", snapshotPath, err)
	}
	file, err := openSnapshotFile(path, info)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(data))
	if len(data) > 4096 || len(fields) == 0 || !validHexToken(strings.ToLower(fields[0])) {
		return "", errors.New("store: invalid SHA-256 sidecar")
	}
	return fields[0], nil
}

// VerifySnapshotDigest checks a stream against the expected SHA-256 digest.
func VerifySnapshotDigest(input io.Reader, expected string) error {
	hash := sha256.New()
	if _, err := io.Copy(hash, input); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), expected) {
		return errors.New("backup snapshot SHA-256 mismatch")
	}
	return nil
}

// VerifySnapshotStructure validates a private staging copy already authenticated by its caller.
func VerifySnapshotStructure(snapshotPath string) error {
	info, err := os.Lstat(snapshotPath)
	if err != nil {
		return err
	}
	return verifySnapshotStructure(snapshotPath, info)
}

func openCheckedBboltFile(path string, info os.FileInfo) (*os.File, error) {
	file, err := openSnapshotFile(path, info)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err == nil {
		err = checkBboltExtent(file, opened.Size())
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func verifySnapshotStructure(snapshotPath string, info os.FileInfo) error {
	tmpCheck, err := bolt.Open(snapshotPath, 0o400, &bolt.Options{ReadOnly: true, Timeout: 2 * time.Second,
		OpenFile: func(path string, _ int, _ os.FileMode) (*os.File, error) {
			return openCheckedBboltFile(path, info)
		},
	})
	if err != nil {
		return fmt.Errorf("store: invalid bbolt snapshot: %w", err)
	}
	defer tmpCheck.Close()
	return tmpCheck.View(func(tx *bolt.Tx) error {
		if tx.Bucket(bucketShortLinks) == nil || tx.Bucket(bucketManagedLinks) == nil || tx.Bucket(bucketManagedIndex) == nil {
			return errors.New("store: snapshot missing required buckets")
		}
		var firstErr error
		for err := range tx.Check() {
			if firstErr == nil {
				firstErr = err
			}
		}
		if firstErr != nil {
			return fmt.Errorf("store: snapshot consistency check failed: %w", firstErr)
		}
		shortLinks := tx.Bucket(bucketShortLinks)
		if err := shortLinks.ForEach(func(k, v []byte) error {
			var rec ShortLink
			if jsonv2.Unmarshal(v, &rec, jsonv2.MatchCaseInsensitiveNames(true)) != nil || rec.Code != string(k) || !ValidShortCode(rec.Code) || strings.TrimSpace(rec.URL) == "" {
				return errors.New("store: snapshot has an invalid short link")
			}
			return nil
		}); err != nil {
			return err
		}
		managed := tx.Bucket(bucketManagedLinks)
		index := tx.Bucket(bucketManagedIndex)
		if err := managed.ForEach(func(k, v []byte) error {
			var rec ManagedRecord
			if jsonv2.Unmarshal(v, &rec, jsonv2.MatchCaseInsensitiveNames(true)) != nil || rec.OwnerHash != string(k) || strings.TrimSpace(rec.Query) == "" || rec.ExpiresAt <= 0 ||
				!validHexToken(rec.OwnerHash) || !validHexToken(rec.AccessToken) || string(index.Get([]byte(rec.AccessToken))) != string(k) {
				return errors.New("store: snapshot has an invalid managed link or access index")
			}
			return nil
		}); err != nil {
			return err
		}
		return index.ForEach(func(k, v []byte) error {
			var rec ManagedRecord
			if json.Unmarshal(managed.Get(v), &rec) != nil || rec.AccessToken != string(k) {
				return errors.New("store: snapshot has an orphaned managed access index")
			}
			return nil
		})
	})
}

func validHexToken(token string) bool {
	decoded, err := hex.DecodeString(token)
	return err == nil && len(decoded) == 32 && token == strings.ToLower(token)
}

func randomCode(length int) (string, error) {
	return randomCodeFrom(rand.Reader, length)
}

func randomCodeFrom(random io.Reader, length int) (string, error) {
	const unbiasedLimit = 256 - 256%len(shortAlphabet)
	var buf [32]byte
	out := make([]byte, 0, length)
	for len(out) < length {
		chunk := buf[:min(len(buf), length-len(out))]
		if _, err := io.ReadFull(random, chunk); err != nil {
			return "", err
		}
		for _, b := range chunk {
			value := int(b)
			if value < unbiasedLimit {
				out = append(out, shortAlphabet[value%len(shortAlphabet)])
			}
		}
	}
	return string(out), nil
}

func randomHex32() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func hashHex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}
