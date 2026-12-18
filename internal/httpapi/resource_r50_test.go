package httpapi

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestR50NetworkIsolation(t *testing.T) {
	s := newTestServer(t)
	_, rec, err := s.db.CreateManaged("target=clash&url=https://a.example.com/sub", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, host, path string }{{"GET", "api.example.com", "/sub"}, {"POST", "app.example.com", "/managed-api/links"}, {"GET", "api.example.com", "/managed/" + rec.AccessToken}} {
		for i := range 2500 {
			r := httptest.NewRequest(route.method, route.path, nil)
			r.Host = route.host
			r.Header.Set("Origin", "https://app.example.com")
			r.RemoteAddr = fmt.Sprintf("[2001:4860:1234:%x::1]:1234", i)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if i > 100 && w.Code != 429 {
				t.Fatalf("unbounded network admission %d", w.Code)
			}
		}
		for _, ip := range []string{"203.0.113.8:1234", "[2001:4860:5678::1]:1234"} {
			r := httptest.NewRequest(route.method, route.path, nil)
			r.Host = route.host
			r.Header.Set("Origin", "https://app.example.com")
			r.RemoteAddr = ip
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code == 429 || w.Code == 503 {
				t.Fatalf("independent network denied %d", w.Code)
			}
		}
	}
}
func TestR50ManagedLowLimit(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ConversionMaxRequestBytes = 4096
	w := do(s, "POST", "app.example.com", "/managed-api/links/rotate", `{"query":"`+strings.Repeat("a", 4097)+`","ownerToken":"x"}`, map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"})
	if w.Code != 413 {
		t.Fatalf("lowered limit ignored %d %s", w.Code, w.Body)
	}
}
