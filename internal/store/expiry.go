package store

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	bucketShortExpiry   = []byte("short_expiry_v1")
	bucketManagedExpiry = []byte("managed_expiry_v1")
	neverExpires        = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
)

const expiryPrefixSize = 12
const expiryBatchSize = 256

// Unix seconds separately from nanoseconds allows the full JSON timestamp range.
func expiryKey(at time.Time, identifier string) []byte {
	key := binary.BigEndian.AppendUint64(nil, uint64(at.Unix())^(uint64(1)<<63))
	key = binary.BigEndian.AppendUint32(key, uint32(at.Nanosecond()))
	return append(key, identifier...)
}

func shortExpiryKey(link ShortLink) []byte {
	expires := link.ExpiresAt
	if expires.IsZero() {
		expires = neverExpires
	}
	return expiryKey(expires, link.Code)
}

func managedExpiryKey(expiry int64, owner string) []byte {
	return expiryKey(time.Unix(expiry, 0), owner)
}

type managedExpiryRecord struct {
	OwnerHash string `json:"ownerHash"`
	ExpiresAt int64  `json:"expiresAt"`
}

// The short expiry bucket sequence records the transaction that maintained
// both indexes. A legacy writer advances the database transaction without
// updating this marker, so the next Open rebuilds both indexes.
func updateIndexed(db *bolt.DB, update func(*bolt.Tx) error) error {
	return db.Update(func(tx *bolt.Tx) error {
		if err := update(tx); err != nil {
			return err
		}
		return tx.Bucket(bucketShortExpiry).SetSequence(uint64(tx.ID()))
	})
}

func rebuildExpiryIndexes(tx *bolt.Tx) error {
	for _, name := range [][]byte{bucketShortExpiry, bucketManagedExpiry} {
		if tx.Bucket(name) != nil {
			if err := tx.DeleteBucket(name); err != nil {
				return err
			}
		}
		if _, err := tx.CreateBucket(name); err != nil {
			return err
		}
	}
	shortExpiry := tx.Bucket(bucketShortExpiry)
	if err := tx.Bucket(bucketShortLinks).ForEach(func(key, value []byte) error {
		var link ShortLink
		if json.Unmarshal(value, &link) == nil && link.Code == string(key) {
			return shortExpiry.Put(shortExpiryKey(link), nil)
		}
		return nil
	}); err != nil {
		return err
	}
	managedExpiry := tx.Bucket(bucketManagedExpiry)
	return tx.Bucket(bucketManagedLinks).ForEach(func(key, value []byte) error {
		var link managedExpiryRecord
		if json.Unmarshal(value, &link) == nil && link.ExpiresAt > 0 {
			return managedExpiry.Put(managedExpiryKey(link.ExpiresAt, string(key)), nil)
		}
		return nil
	})
}

func putIndexedShortLink(tx *bolt.Tx, link ShortLink, raw []byte) error {
	shortLinks := tx.Bucket(bucketShortLinks)
	index := tx.Bucket(bucketShortExpiry)
	key := []byte(link.Code)
	if existing := shortLinks.Get(key); existing != nil {
		var old ShortLink
		if json.Unmarshal(existing, &old) == nil && old.Code == link.Code {
			if err := index.Delete(shortExpiryKey(old)); err != nil {
				return err
			}
		}
	}
	if err := shortLinks.Put(key, raw); err != nil {
		return err
	}
	return index.Put(shortExpiryKey(link), nil)
}

var errCorruptExpiryRecord = errors.New("store: invalid record referenced by the expiry index")

type expirySweep struct {
	after   []byte
	done    bool
	skipped int
}

func (s *DB) purgeExpiredBatch(now time.Time, short, managed *expirySweep) error {
	return updateIndexed(s.db, func(tx *bolt.Tx) error {
		shortLinks := tx.Bucket(bucketShortLinks)
		managedLinks := tx.Bucket(bucketManagedLinks)
		shortExpiry := tx.Bucket(bucketShortExpiry)
		managedExpiry := tx.Bucket(bucketManagedExpiry)
		owners := make(map[string]bool)
		if err := purgeExpiryBatch(shortExpiry, now, short, func(code, indexKey string) error {
			raw := shortLinks.Get([]byte(code))
			if raw == nil {
				return nil
			}
			var link ShortLink
			if err := json.Unmarshal(raw, &link); err != nil || link.Code != code {
				return errCorruptExpiryRecord
			}
			key := shortExpiryKey(link)
			if link.ExpiresAt.IsZero() || link.ExpiresAt.After(now) {
				return shortExpiry.Put(key, nil)
			}
			if string(key) != indexKey {
				if err := shortExpiry.Delete(key); err != nil {
					return err
				}
			}
			return shortLinks.Delete([]byte(code))
		}); err != nil {
			return err
		}
		if err := purgeExpiryBatch(managedExpiry, now, managed, func(owner, indexKey string) error {
			raw := managedLinks.Get([]byte(owner))
			if raw == nil {
				return nil
			}
			var link managedExpiryRecord
			if err := json.Unmarshal(raw, &link); err != nil || link.OwnerHash != owner || link.ExpiresAt <= 0 {
				return errCorruptExpiryRecord
			}
			key := managedExpiryKey(link.ExpiresAt, owner)
			if time.Unix(link.ExpiresAt, 0).After(now) {
				return managedExpiry.Put(key, nil)
			}
			if string(key) != indexKey {
				if err := managedExpiry.Delete(key); err != nil {
					return err
				}
			}
			if err := managedLinks.Delete([]byte(owner)); err != nil {
				return err
			}
			owners[owner] = true
			return nil
		}); err != nil {
			return err
		}
		return deleteManagedAccessByOwner(tx.Bucket(bucketManagedIndex), owners)
	})
}

func purgeExpiryBatch(index *bolt.Bucket, now time.Time, sweep *expirySweep, remove func(id, indexKey string) error) error {
	if sweep.done {
		return nil
	}
	cutoff := expiryKey(now.Add(time.Nanosecond), "")
	cursor := index.Cursor()
	key, _ := cursor.First()
	if sweep.after != nil {
		key, _ = cursor.Seek(sweep.after)
		if bytes.Equal(key, sweep.after) {
			key, _ = cursor.Next()
		}
	}
	var keys []string
	for ; key != nil && bytes.Compare(key, cutoff) < 0 && len(keys) < expiryBatchSize; key, _ = cursor.Next() {
		keys = append(keys, string(key))
	}
	sweep.done = key == nil || bytes.Compare(key, cutoff) >= 0
	for _, key := range keys {
		sweep.after = []byte(key)
		if len(key) <= expiryPrefixSize {
			sweep.skipped++
			continue
		}
		if err := remove(key[expiryPrefixSize:], key); errors.Is(err, errCorruptExpiryRecord) {
			sweep.skipped++
			continue
		} else if err != nil {
			return err
		}
		if err := index.Delete([]byte(key)); err != nil {
			return err
		}
	}
	return nil
}
