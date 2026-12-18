package httpapi

import (
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestR52ManagedIPv6Readers(t *testing.T) {
	s := newTestServer(t)
	done := make(chan bool, 2)
	var writers []*io.PipeWriter
	for _, ip := range []string{"[2001:db8:1:1::1]:1234", "[2001:db8:1:2::1]:1234"} {
		r, w := io.Pipe()
		writers = append(writers, w)
		go func() {
			req := httptest.NewRequest("POST", "/managed-api/links/rotate", r)
			req.RemoteAddr = ip
			req.Header.Set("Content-Type", "application/json")
			done <- s.readManagedJSON(httptest.NewRecorder(), req, new(map[string]any), 1024, false)
		}()
		if _, err := w.Write([]byte("{")); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for _, w := range writers {
			w.Close()
		}
		for range 2 {
			<-done
		}
	}()
	// A third client on a third /64 in the same /48 is refused.
	req := httptest.NewRequest("POST", "/managed-api/links/status", strings.NewReader("{}"))
	req.RemoteAddr = "[2001:db8:1:3::1]:1234"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if s.readManagedJSON(w, req, new(map[string]any), 1024, false) || w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("same /48 status=%d", w.Code)
	}
	// A valid owner from another /48 and an independent administrator still work.
	owner, _, err := s.db.CreateManaged("target=clash&url=https://a.example/sub", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		path, ip, body string
		admin          bool
	}{
		{"/managed-api/links/status", "[2001:db8:2:1::1]:1234", fmt.Sprintf(`{"ownerToken":%q}`, owner), false},
		{"/managed-api/links", "[2001:db8:1:9::1]:1234", `{"query":"target=clash&url=https://a.example/sub"}`, true},
	} {
		req := httptest.NewRequest("POST", item.path, strings.NewReader(item.body))
		req.Host = "app.example.com"
		req.RemoteAddr = item.ip
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Content-Type", "application/json")
		if item.admin {
			req.Header.Set("Authorization", "Bearer "+strings.Repeat("cd", 32))
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code < 200 || w.Code >= 300 {
			t.Fatalf("%s status=%d body=%s", item.path, w.Code, w.Body)
		}
	}
}
