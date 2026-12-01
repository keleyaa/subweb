package main

import (
	"bufio"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/services/gateway/internal/linkstore"
)

func TestWriteRESPSetEncodesExpiry(t *testing.T) {
	var builder strings.Builder
	writer := bufio.NewWriter(&builder)
	expiresAt := time.Unix(1_900_000_000, 0)

	if err := writeRESPSet(writer, linkstore.Link{Code: "abcd1234", URL: "https://example.com/a?b=c", ExpiresAt: expiresAt}); err != nil {
		t.Fatalf("writeRESPSet() error = %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}

	want := "*6\r\n$3\r\nSET\r\n$8\r\nabcd1234\r\n$25\r\nhttps://example.com/a?b=c\r\n$2\r\nNX\r\n$4\r\nPXAT\r\n$13\r\n1900000000000\r\n"
	if builder.String() != want {
		t.Fatalf("RESP = %q, want %q", builder.String(), want)
	}
}

func TestWriteRESPSetOmitsExpiryForPermanentLinks(t *testing.T) {
	var builder strings.Builder
	writer := bufio.NewWriter(&builder)

	if err := writeRESPSet(writer, linkstore.Link{Code: "abcd1234", URL: "https://example.com"}); err != nil {
		t.Fatalf("writeRESPSet() error = %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	if strings.Contains(builder.String(), "PXAT") {
		t.Fatalf("RESP = %q, want no expiry", builder.String())
	}
	if !strings.HasPrefix(builder.String(), "*4\r\n") {
		t.Fatalf("RESP = %q, want a four-element SET", builder.String())
	}
}

func TestReadOnlySnapshotWalk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "links.db")
	writable, err := linkstore.OpenSQLite(path)
	if err != nil {
		t.Fatalf("OpenSQLite() error = %v", err)
	}
	if _, err := writable.Create(context.Background(), "https://example.com/one", "keepone", time.Time{}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := writable.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	snapshot, err := linkstore.OpenSQLiteReadOnly(path)
	if err != nil {
		t.Fatalf("OpenSQLiteReadOnly() error = %v", err)
	}
	defer func() { _ = snapshot.Close() }()

	var codes []string
	if err := snapshot.Walk(context.Background(), func(link linkstore.Link) error {
		codes = append(codes, link.Code)
		if link.URL != "https://example.com/one" {
			t.Fatalf("Walk() url = %q", link.URL)
		}
		return nil
	}); err != nil {
		t.Fatalf("Walk() error = %v", err)
	}
	if len(codes) != 1 || codes[0] != "keepone" {
		t.Fatalf("Walk() codes = %v", codes)
	}
}

func TestImportableValidatesCodeAndTarget(t *testing.T) {
	cases := []struct {
		name   string
		code   string
		target string
		want   bool
	}{
		{"valid", "code1234", "https://example.com", true},
		{"empty code", "", "https://example.com", false},
		{"empty target", "code1234", "", false},
		{"minimum length code", "abc", "https://example.com", true},
		{"invalid character", "code 1234", "https://example.com", false},
		{"control character", "code1234", "https://example.com/\x01", false},
		{"newline in target", "code1234", "https://example.com/\n", false},
		{"oversized target", "code1234", "https://example.com/" + strings.Repeat("a", 4096), false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := importable(testCase.code, testCase.target); got != testCase.want {
				t.Fatalf("importable() = %v, want %v", got, testCase.want)
			}
		})
	}
}
