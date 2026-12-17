package store

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const redisModernExpiryProbe = "*1\r\n*2\r\n$11\r\npexpiretime\r\n*1\r\n+fixture\r\n"

func TestRedisMigrationVerifiesTLS(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	addr := "rediss://" + server.Listener.Addr().String()
	_, err := DumpFromLiveRedisContext(t.Context(), addr, "", time.Second)
	var untrusted x509.UnknownAuthorityError
	if !errors.As(err, &untrusted) {
		t.Fatalf("expected TLS to reject an untrusted certificate, got %v", err)
	}
	_, err = DumpFromLiveRedisContext(t.Context(), "192.0.2.53:6379", "", time.Second)
	if err == nil || !strings.Contains(err.Error(), "requires rediss://") {
		t.Fatalf("remote plaintext migration returned %v", err)
	}
}

func TestRedisMigrationScansAllPages(t *testing.T) {
	const replies = "*2\r\n$1\r\n7\r\n*0\r\n" +
		"*2\r\n$1\r\n0\r\n*3\r\n$4\r\ncode\r\n$9\r\nbull:jobs\r\n$4\r\ncode\r\n" +
		"+string\r\n$20\r\nhttps://example.test\r\n" + redisModernExpiryProbe + ":-1\r\n"
	var commands bytes.Buffer
	conn := struct {
		io.Reader
		io.Writer
	}{strings.NewReader(replies), &commands}
	entries, skipped, err := dumpFromRedis(conn, "", false)
	if err != nil || len(entries) != 1 || entries[0].Code != "code" || skipped != 1 {
		t.Fatalf("unexpected migration entries: %v, %v", entries, err)
	}
	if strings.Count(commands.String(), "\r\nSCAN\r\n") != 2 || strings.Count(commands.String(), "\r\nGET\r\n") != 1 {
		t.Fatalf("expected two SCAN pages and one GET: %q", commands.String())
	}
	conn.Reader = strings.NewReader(replies)
	if entries, _, err := dumpFromRedis(conn, "", true); err == nil || entries != nil {
		t.Fatal("strict migration accepted an unrelated key")
	}
}

func TestMigrationRejectsNegativeExpiryOtherThanPersistent(t *testing.T) {
	for _, value := range []string{"-2", "-3", "-9223372036854775808"} {
		if _, err := ParseLegacyTSV(strings.NewReader("code\thttps://example.test\t" + value + "\n")); err == nil {
			t.Errorf("accepted expiry %s", value)
		}
	}
	for _, value := range []string{"-1", "0"} {
		entries, err := ParseLegacyTSV(strings.NewReader("code\thttps://example.test\t" + value + "\n"))
		if err != nil || len(entries) != 1 || entries[0].ExpiresAtMS != 0 {
			t.Errorf("persistent expiry %s: %v, %v", value, entries, err)
		}
	}
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entries := []LegacyLinkEntry{
		{Code: "good", URL: "https://example.test/good"},
		{Code: "bad1", URL: "https://example.test/bad", ExpiresAtMS: -2},
	}
	if count, err := db.ImportLegacyLinks(entries); err == nil || count != 0 {
		t.Fatalf("invalid batch imported %d entries: %v", count, err)
	}
	if _, err := db.ResolveShortLink("good"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("valid entry before invalid expiry was not rolled back: %v", err)
	}
}

func TestTSVExpiryUnitDisambiguatesSmallTimestamps(t *testing.T) {
	const input = "code\thttps://example.test\t31536000000\n"
	if _, err := ParseLegacyTSVWithExpiryUnit(strings.NewReader(input), "auto"); err == nil {
		t.Fatal("auto accepted an ambiguous 11-digit expiry")
	}
	for unit, want := range map[string]int64{"seconds": 31536000000000, "milliseconds": 31536000000} {
		entries, err := ParseLegacyTSVWithExpiryUnit(strings.NewReader(input), unit)
		if err != nil || len(entries) != 1 || entries[0].ExpiresAtMS != want {
			t.Errorf("%s: got %v, %v; want %d", unit, entries, err, want)
		}
	}
	if _, err := ParseLegacyTSVWithExpiryUnit(strings.NewReader(input), "invalid"); err == nil {
		t.Error("accepted an unknown expiry unit")
	}
	if _, err := ParseLegacyTSVWithExpiryUnit(strings.NewReader("code\thttps://example.test\t9223372036854775807\n"), "seconds"); err == nil {
		t.Error("accepted seconds that overflow Unix milliseconds")
	}
}

func TestMigrationRejectsUnrepresentableExpiry(t *testing.T) {
	const lastRepresentable = int64(253402300799999)
	if !ValidLegacyExpiry(lastRepresentable) || ValidLegacyExpiry(lastRepresentable+1) {
		t.Fatal("legacy expiry validation has an incorrect year boundary")
	}
	if _, err := ParseLegacyTSV(strings.NewReader("code\thttps://example.test\t253402300800000\n")); err == nil {
		t.Fatal("accepted a TSV expiry that cannot be written as JSON")
	}
	response := "*2\r\n$1\r\n0\r\n*1\r\n$4\r\ncode\r\n+string\r\n$20\r\nhttps://example.test\r\n" + redisModernExpiryProbe + ":253402300800000\r\n"
	conn := struct {
		io.Reader
		io.Writer
	}{strings.NewReader(response), new(bytes.Buffer)}
	if _, _, err := dumpFromRedis(conn, "", false); err == nil {
		t.Fatal("accepted a Redis expiry that cannot be written as JSON")
	}
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entries := []LegacyLinkEntry{
		{Code: "good", URL: "https://example.test/good"},
		{Code: "bad1", URL: "https://example.test/bad", ExpiresAtMS: lastRepresentable + 1},
	}
	if count, err := db.ImportLegacyLinks(entries); err == nil || count != 0 {
		t.Fatalf("unrepresentable expiry imported %d entries: %v", count, err)
	}
	if _, err := db.ResolveShortLink("good"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed import retained an earlier entry: %v", err)
	}
}

func TestRedisMigrationTimeoutAppliesToIdleOperations(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		for _, response := range []string{
			"*2\r\n$1\r\n0\r\n*1\r\n$4\r\ncode\r\n", "+string\r\n", "$20\r\nhttps://example.test\r\n", redisModernExpiryProbe, ":-1\r\n",
		} {
			if _, err := readRESP(reader); err != nil {
				serverDone <- err
				return
			}
			time.Sleep(80 * time.Millisecond)
			if _, err := io.WriteString(conn, response); err != nil {
				serverDone <- err
				return
			}
		}
		serverDone <- nil
	}()
	entries, err := DumpFromLiveRedisContext(t.Context(), listener.Addr().String(), "", 250*time.Millisecond)
	if err != nil || len(entries) != 1 || entries[0].URL != "https://example.test" {
		t.Fatalf("active transfer was interrupted: %v, %v", entries, err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

func TestRedisMigrationHonorsContextCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	started := make(chan struct{})
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := readRESP(bufio.NewReader(conn)); err != nil {
			return
		}
		close(started)
		_, _ = io.Copy(io.Discard, conn)
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := DumpFromLiveRedisContext(ctx, listener.Addr().String(), "", 10*time.Second)
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not interrupt the Redis read")
	}
	<-serverDone
}

func TestRedisMigrationBoundsResponseHeadersAndNesting(t *testing.T) {
	for _, response := range []string{
		"+" + strings.Repeat("x", 64<<10) + "\r\n",
		"*1\r\n*1\r\n*1\r\n+value\r\n",
	} {
		if _, err := readRESP(bufio.NewReader(strings.NewReader(response))); err == nil {
			t.Fatal("accepted an oversized or nested RESP response")
		}
	}
	response := "+" + strings.Repeat("x", 8192) + "\r\n"
	if value, err := readRESP(bufio.NewReader(strings.NewReader(response))); err != nil || len(value.(string)) != 8192 {
		t.Fatalf("valid header spanning multiple reads failed: %v", err)
	}
}

func TestRedisMigrationRejectsOversizeRESPBeforeReadingPayload(t *testing.T) {
	for _, tc := range []struct{ header, want string }{
		{"$1048577\r\n", "bulk length"},
		{"*100001\r\n", "array length"},
	} {
		if _, err := readRESP(bufio.NewReader(strings.NewReader(tc.header))); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("header %q returned %v, want %s error", tc.header, err, tc.want)
		}
	}
}

func TestRedisMigrationTimesOutWhenServerStopsResponding(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(io.Discard, conn)
	}()
	_, err = DumpFromLiveRedisContext(t.Context(), listener.Addr().String(), "", 100*time.Millisecond)
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("stalled migration returned %v, want a network timeout", err)
	}
	<-serverDone
}

func TestMigrationRejectsReservedShortCodesExplicitly(t *testing.T) {
	const replies = "*2\r\n$1\r\n0\r\n*2\r\n$4\r\ncode\r\n$4\r\nconf\r\n" +
		"+string\r\n$20\r\nhttps://example.test\r\n" + redisModernExpiryProbe + ":-1\r\n"
	for _, strict := range []bool{false, true} {
		conn := struct {
			io.Reader
			io.Writer
		}{strings.NewReader(replies), io.Discard}
		entries, _, err := dumpFromRedis(conn, "", strict)
		if err == nil || !strings.Contains(err.Error(), "reserved short code") || entries != nil {
			t.Errorf("strict=%v: entries=%v, error=%v", strict, entries, err)
		}
	}
	entries, err := ParseLegacyTSV(strings.NewReader("code\thttps://example.test\nconf\thttps://example.test\n"))
	if err == nil || !strings.Contains(err.Error(), "reserved short code") || entries != nil {
		t.Errorf("TSV: entries=%v, error=%v", entries, err)
	}
}

func TestLegacyTSVMigrationLimits(t *testing.T) {
	for _, tc := range []struct{ name, data, message string }{
		{"records", strings.Repeat("code\thttps://example.test\n", 100_001), "record count"},
		{"bytes", strings.Repeat("\n", (32<<20)+1), "byte limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries, err := ParseLegacyTSV(strings.NewReader(tc.data))
			if entries != nil || err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("limit not applied: records=%d, error=%v", len(entries), err)
			}
		})
	}
}

func TestLegacyTSVSeparatesRawAndEncodedLimits(t *testing.T) {
	var input strings.Builder
	input.Grow(33 << 20)
	for i := 0; i < 40000; i++ {
		fmt.Fprintf(&input, "code%05d\thttps://example.test/?%s\n", i, strings.Repeat("&", 790))
	}
	entries, err := ParseLegacyTSV(strings.NewReader(input.String()))
	if err != nil || len(entries) != 40000 {
		t.Fatalf("TSV below the raw byte limit rejected: %d entries, %v", len(entries), err)
	}
	db, err := Open(filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	imported, err := db.ImportLegacyLinks(entries)
	if err != nil || imported != len(entries) {
		t.Fatalf("local import: imported=%d, error=%v", imported, err)
	}
	var output bytes.Buffer
	err = WriteLegacyMigrationPayload(&output, entries)
	if err == nil || !strings.Contains(err.Error(), "encoded") || !strings.Contains(err.Error(), "raw") {
		t.Fatalf("encoded transfer limit should report encoded and raw sizes: %v", err)
	}
	if output.Len() != 0 {
		t.Fatal("invalid payload was partially written")
	}
}
