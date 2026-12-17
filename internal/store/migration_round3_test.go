package store

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportLegacyLinksPreservesExactTargetsAndRejectsInvalidCodes(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const target = " https://example.com/path?x=1 "
	entry := LegacyLinkEntry{Code: "first", URL: target}
	if count, err := db.ImportLegacyLinks([]LegacyLinkEntry{entry}); err != nil || count != 1 {
		t.Fatalf("initial import = %d, %v", count, err)
	}
	if link, err := db.ResolveShortLink(entry.Code); err != nil || link.URL != target {
		t.Fatalf("target was not preserved = %q, %v", link.URL, err)
	}
	if count, err := db.ImportLegacyLinks([]LegacyLinkEntry{entry}); err != nil || count != 1 {
		t.Fatalf("repeat import = %d, %v", count, err)
	}
	for _, invalid := range []LegacyLinkEntry{
		{Code: " badcode ", URL: "https://example.com"},
		{Code: "badutf8", URL: "https://example.com/\xff"},
		{Code: "blankurl", URL: " \t"},
		{Code: entry.Code, URL: "https://example.com/path?x=1"},
	} {
		batch := []LegacyLinkEntry{{Code: "rolledback", URL: "https://example.com/new"}, invalid}
		if count, err := db.ImportLegacyLinks(batch); err == nil || count != 0 {
			t.Errorf("invalid import %q = %d, %v", invalid.Code, count, err)
		}
		if _, err := db.ResolveShortLink("rolledback"); err != ErrNotFound {
			t.Fatalf("batch preceding invalid entry was not rolled back: %v", err)
		}
	}
}

func TestLegacyInputsRejectLossyValuesBeforeContainerTransfer(t *testing.T) {
	for _, row := range []string{
		" invalid \thttps://example.com\n",
		"valid\thttps://example.com/\xff\n",
		"valid\t  \n",
	} {
		if entries, err := ParseLegacyTSV(strings.NewReader(row)); err == nil || entries != nil {
			t.Fatalf("invalid TSV row accepted: %v, %v", entries, err)
		}
	}

	response := "*2\r\n$1\r\n0\r\n*1\r\n$5\r\nvalid\r\n+string\r\n$1\r\n\xff\r\n"
	conn := struct {
		io.Reader
		io.Writer
	}{strings.NewReader(response), new(bytes.Buffer)}
	if entries, _, err := dumpFromRedis(conn, "", false); err == nil || entries != nil {
		t.Fatalf("non-UTF-8 Redis value accepted: %v, %v", entries, err)
	}
}
