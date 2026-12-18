package netguard

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

type r50Resolver struct{ calls int }

func (r *r50Resolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	r.calls++
	return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
}
func TestR50InternalNames(t *testing.T) {
	r := new(r50Resolver)
	f := NewFetcher(Options{Resolver: r})
	for _, host := range []string{"redis", "localhost", "db.internal", "db.local", "db.localhost", "db.home.arpa", "home.arpa"} {
		_, _, _, err := f.ValidateURL(t.Context(), "https://"+host+"/sub")
		var e Error
		if !errors.As(err, &e) || e.Code != "url_not_allowed" {
			t.Fatalf("host %s error %v", host, err)
		}
	}
	if r.calls != 0 {
		t.Fatalf("DNS called %d times", r.calls)
	}
}
func TestR50Gzip(t *testing.T) {
	var valid, bomb bytes.Buffer
	g := gzip.NewWriter(&valid)
	g.Write([]byte("fixture"))
	g.Close()
	g = gzip.NewWriter(&bomb)
	g.Write(bytes.Repeat([]byte("a"), 200000))
	g.Close()
	// One gzip member with many empty stored blocks consumes wire bytes without producing output.
	stored := append([]byte{31, 139, 8, 0, 0, 0, 0, 0, 0, 255}, bytes.Repeat([]byte{0, 0, 0, 255, 255}, 20000)...)
	extra := append([]byte{31, 139, 8, 4, 0, 0, 0, 0, 0, 255, 255, 255}, bytes.Repeat([]byte{0}, 65535)...)
	for _, tc := range []struct {
		name string
		data []byte
		code string
	}{{"valid", valid.Bytes(), ""}, {"bomb", bomb.Bytes(), "response_too_large"}, {"stored", stored, "response_too_large"}, {"extra", extra, "response_too_large"}, {"bad", []byte("invalid"), "upstream_error"}, {"members", append(append([]byte{}, valid.Bytes()...), valid.Bytes()...), "upstream_error"}, {"trailing", append(append([]byte{}, valid.Bytes()...), 1), "upstream_error"}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Encoding", "gzip")
				w.Write(tc.data)
			}))
			defer srv.Close()
			res, err := NewFetcher(Options{AllowLoopbackHTTP: true, MaxResponse: 64 << 10}).Fetch(t.Context(), srv.URL, "")
			if tc.code == "" {
				if err != nil || string(res.Body) != "fixture" {
					t.Fatalf("%q %v", res.Body, err)
				}
			} else {
				var e Error
				if !errors.As(err, &e) || e.Code != tc.code {
					t.Fatalf("got %v want %s", err, tc.code)
				}
			}
		})
	}
}
