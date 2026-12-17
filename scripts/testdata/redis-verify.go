// Verify a read-only bbolt snapshot created by the synthetic Redis gate.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"
)

func must(ok bool, reason string) {
	if !ok {
		panic(reason)
	}
}

func main() {
	must(len(os.Args) == 4, "usage: redis-verify DB COUNT EXPIRY_BASE_MS")
	n, err := strconv.Atoi(os.Args[2])
	must(err == nil && n >= 0, "count")
	base, err := strconv.ParseInt(os.Args[3], 10, 64)
	must(err == nil, "base")
	db, err := bolt.Open(os.Args[1], 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	must(err == nil, "open")
	defer db.Close()
	err = db.View(func(tx *bolt.Tx) error {
		for e := range tx.Check() {
			if e != nil {
				return e
			}
		}
		links := tx.Bucket([]byte("short_links_v1"))
		index := tx.Bucket([]byte("short_expiry_v1"))
		must(links != nil && index != nil && links.Stats().KeyN == n+1 && index.Stats().KeyN == n+1, "key count or index mismatch")
		permanent := 0
		for i := 0; i <= n; i++ {
			code := fmt.Sprintf("demo%05d", i)
			var link struct {
				Code, URL string
				Imported  bool
				ExpiresAt time.Time
			}
			must(json.Unmarshal(links.Get([]byte(code)), &link) == nil, "malformed/missing link")
			must(link.Code == code && link.Imported && link.URL == "https://fixture.example/"+code, "code or URL mismatch")
			when := link.ExpiresAt
			if i%4 == 0 {
				must(when.IsZero(), "permanent link became expiring")
				when = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
				permanent++
			} else {
				must(when.Equal(time.UnixMilli(base+int64(i))), "absolute expiry changed")
			}
			key := binary.BigEndian.AppendUint64(nil, uint64(when.Unix())^(1<<63))
			key = binary.BigEndian.AppendUint32(key, uint32(when.Nanosecond()))
			key = append(key, code...)
			found, _ := index.Cursor().Seek(key)
			must(bytes.Equal(found, key), "expiry index mismatch")
		}
		fmt.Printf("bbolt integrity passed, links=%d incl. existing sentinel, permanent=%d, TTL=%d, URL/expiry/index mismatches=0\n", n+1, permanent, n+1-permanent)
		return nil
	})
	must(err == nil, "integrity")
}
