package store

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func scanFixtureR32(valid int) *bytes.Buffer {
	var buf bytes.Buffer
	buf.WriteString("*2\r\n$1\r\n7\r\n*3\r\n+myurl:helper\r\n+invalid.key\r\n+myurl:helper\r\n")
	for i := 0; i < valid; {
		count := min(valid-i, 1000)
		next := 0
		if i+count < valid {
			next = 7
		}
		fmt.Fprintf(&buf, "*2\r\n$1\r\n%d\r\n*%d\r\n", next, count)
		for j := 0; j < count; j++ {
			fmt.Fprintf(&buf, "+item%06d\r\n", i+j)
		}
		i += count
	}
	return &buf
}

func TestR32RedisMigrationAtCapacity(t *testing.T) {
	const entryCount = 100_000
	wire := scanFixtureR32(entryCount)
	const data = "+string\r\n$20\r\nhttps://example.test\r\n"
	wire.WriteString(data + redisModernExpiryProbe + ":-1\r\n")
	wire.WriteString(strings.Repeat(data+":-1\r\n", entryCount-1))
	entries, skipped, err := dumpFromRedis(struct {
		io.Reader
		io.Writer
	}{wire, io.Discard}, "", false)
	if err != nil || len(entries) != entryCount || skipped != 2 {
		t.Fatalf("%d retained, %d skipped: %v", len(entries), skipped, err)
	}
	if entries[0].Code != "item000000" || entries[entryCount-1].Code != "item099999" || wire.Len() != 0 {
		t.Fatal("missing key or response")
	}
	db, err := Open(filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n, err := db.ImportLegacyLinks(entries); err != nil || n != entryCount {
		t.Fatalf("imported %d of %d: %v", n, entryCount, err)
	}
}

func TestR32RedisScanLimits(t *testing.T) {
	check := func(input io.Reader, want string) {
		t.Helper()
		_, _, err := scanRedisKeys(io.Discard, bufio.NewReader(input), false)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("expected %s, got %v", want, err)
		}
	}
	check(scanFixtureR32(100_001), "candidate")
	// Repeated and ignored keys count toward the raw work limit, not the retained set.
	page := "*2\r\n+1\r\n*1000\r\n" + strings.Repeat("+myurl:duplicate\r\n", 1000)
	check(strings.NewReader(strings.Repeat(page, maxRedisScanItems/1000+1)), "scan item")
	check(strings.NewReader(strings.Repeat("*2\r\n+1\r\n*0\r\n", 100000)), "page count")
}

func TestR32LegacyTSVBOM(t *testing.T) {
	const bom = "\ufeff"
	const row = "first\thttps://example.test/one\t4102444800123"
	for _, nl := range []string{"\n", "\r\n"} {
		for _, prefix := range []string{"", bom} {
			in := prefix + row + nl + "second\thttps://example.test/two" + nl
			got, err := ParseLegacyTSVWithExpiryUnit(strings.NewReader(in), "milliseconds")
			if err != nil || len(got) != 2 || got[0].Code != "first" || got[0].ExpiresAtMS != 4102444800123 || got[1].Code != "second" {
				t.Fatalf("prefix %q newline %q: %v, err %v", prefix, nl, got, err)
			}
		}
		for _, in := range []string{bom + bom + row, nl + bom + row, row + nl + bom + row, "first\t" + bom + "https://example.test/one"} {
			if got, err := ParseLegacyTSV(strings.NewReader(in)); err == nil || got != nil {
				t.Errorf("accepted misplaced BOM in %q", in)
			}
		}
	}
}
