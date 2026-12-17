package store

import (
	"bytes"
	"time"

	bolt "go.etcd.io/bbolt"
)

// A count is reusable only for the exact preceding committed transaction.
// Other writers (including migrations and the janitor) invalidate it without
// requiring a new on-disk counter or changes to older snapshots.
type shortCount struct {
	txID, active int
	at           time.Time
}

func (s *DB) reserveShortLink(tx *bolt.Tx, now time.Time) error {
	if s.shortMaxActive <= 0 {
		return nil
	}
	cursor := tx.Bucket(bucketShortExpiry).Cursor()
	cutoff := expiryKey(now.Add(time.Nanosecond), "")
	cached := s.shortCount.Load()
	active := 0
	if cached != nil && cached.txID == tx.ID()-1 && !now.Before(cached.at) {
		// Only visit entries that expired since the last count.
		active = cached.active
		start := expiryKey(cached.at.Add(time.Nanosecond), "")
		for k, _ := cursor.Seek(start); k != nil && bytes.Compare(k, cutoff) < 0; k, _ = cursor.Next() {
			active--
		}
	} else {
		for k, _ := cursor.Seek(cutoff); k != nil; k, _ = cursor.Next() {
			active++
		}
	}
	// Store the pre-write count for retries after rejection or rollback.
	s.shortCount.Store(&shortCount{tx.ID() - 1, active, now})
	if active >= s.shortMaxActive {
		return ErrShortCapacity
	}
	next := &shortCount{tx.ID(), active + 1, now}
	tx.OnCommit(func() { s.shortCount.Store(next) })
	return nil
}
