package netguard

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
)

type r51CancelReader struct {
	*bytes.Reader
	cancel context.CancelFunc
}

func (r r51CancelReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if r.Len() == 0 {
		r.cancel()
	}
	return n, err
}
func TestR51GzipWireCancellation(t *testing.T) {
	var wire bytes.Buffer
	g := gzip.NewWriter(&wire)
	g.Write([]byte("ok"))
	g.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &Fetcher{opts: Options{MaxResponse: int64(wire.Len() - 1)}}
	resp := &http.Response{Body: io.NopCloser(r51CancelReader{bytes.NewReader(wire.Bytes()), cancel}), Header: http.Header{"Content-Encoding": []string{"gzip"}}}
	_, _, err := f.readResponse(ctx, resp)
	var e Error
	if !errors.As(err, &e) || e.Code != "response_too_large" {
		t.Fatalf("wire boundary cancellation returned %v", err)
	}
}
func TestR51ContentEncodings(t *testing.T) {
	for _, tc := range []struct {
		headers []string
		valid   bool
	}{
		{[]string{"identity", "gzip"}, true}, {[]string{"gzip", "identity"}, true}, {[]string{"gzip", "br"}, false}, {[]string{"gzip, gzip"}, false}, {[]string{"identity, gzip, identity"}, true},
	} {
		t.Run(http.CanonicalHeaderKey(tc.headers[0])+"/"+tc.headers[len(tc.headers)-1], func(t *testing.T) {
			var wire bytes.Buffer
			g := gzip.NewWriter(&wire)
			g.Write([]byte("ok"))
			g.Close()
			f := &Fetcher{opts: Options{MaxResponse: 1024}}
			resp := &http.Response{Body: io.NopCloser(bytes.NewReader(wire.Bytes())), Header: http.Header{"Content-Encoding": tc.headers}}
			got, _, err := f.readResponse(t.Context(), resp)
			if tc.valid {
				if err != nil || string(got.Body) != "ok" {
					t.Fatalf("%q %v", got.Body, err)
				}
			} else if err == nil {
				t.Fatal("unsupported encoding accepted")
			}
		})
	}
}
