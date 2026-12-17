package httpapi

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func shortRequest(t *testing.T, s *Server, ip, code string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if code == "" {
		r = httptest.NewRequest(http.MethodPost, "https://app.example.com/short-api/links", strings.NewReader(`{"url":"https://api.example.com/sub?target=clash&url=fixture"}`))
		r.Header.Set("Origin", "https://app.example.com")
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(http.MethodGet, "https://s.example.com/"+code, nil)
	}
	r.RemoteAddr = net.JoinHostPort(ip, "1234")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestShortCapacityIncludesLegacyLinks(t *testing.T) {
	s := newTestServer(t, map[string]string{"SHORT_LINK_MAX_ACTIVE": "2"})
	if _, err := s.db.CreateShortLink("https://api.example.com/sub", "OldCode", 0); err != nil {
		t.Fatal(err)
	}
	first := shortRequest(t, s, "192.0.2.1", "")
	var body struct{ Code string }
	if first.Code != 201 || json.Unmarshal(first.Body.Bytes(), &body) != nil || len(body.Code) < 22 {
		t.Errorf("short code length %d status %d", len(body.Code), first.Code)
	}
	if second := shortRequest(t, s, "192.0.2.2", ""); second.Code != 503 || !strings.Contains(second.Body.String(), "short_capacity") {
		t.Errorf("capacity status %d", second.Code)
	}
	for _, code := range []string{"OldCode", body.Code} {
		if w := shortRequest(t, s, "192.0.2.3", code); w.Code != 302 {
			t.Errorf("resolve returned %d", w.Code)
		}
	}
}

func TestShortIPv6Aggregate(t *testing.T) {
	for _, tc := range []struct {
		name            string
		allowed, status int
		code            string
	}{
		{"create", 20, 201, ""},
		{"resolve", 120, 302, "OldCode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			if _, err := s.db.CreateShortLink("https://api.example.com/sub", "OldCode", 0); err != nil {
				t.Fatal(err)
			}
			for i := range tc.allowed + 4 {
				w := shortRequest(t, s, fmt.Sprintf("2001:db8:1:%d::1", i%4), tc.code)
				if i < tc.allowed && w.Code != tc.status || i >= tc.allowed && (w.Code != 429 || w.Header().Get("Retry-After") == "") {
					t.Fatalf("request %d got %d", i+1, w.Code)
				}
			}
			if w := shortRequest(t, s, "2001:db8:2::1", tc.code); w.Code != tc.status {
				t.Errorf("separate /48 got %d", w.Code)
			}
		})
	}
}

func TestShortChecksBuiltinFiltersOnly(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want int
	}{
		{"https://api.example.com/sub?include=%5B", 400},
		{"https://api.example.com:443/sub?exclude=%28", 400},
		{"https://api.example.com/sub?include=%28%3Fi%29hk", 201},
		{"https://api.example.com/sub?exclude=%20%20", 201},
		{"https://api.example.com/sub?mode=provider&include=%5B", 201},
		{"https://custom.example.com/sub?include=%5B", 201},
	} {
		s := newTestServer(t, map[string]string{"CUSTOM_BACKEND_ENABLED": "true"})
		body, _ := json.Marshal(map[string]string{"url": tc.url})
		r := httptest.NewRequest(http.MethodPost, "https://app.example.com/short-api/links", strings.NewReader(string(body)))
		r.Header.Set("Origin", "https://app.example.com")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != tc.want || tc.want == 400 && !strings.Contains(w.Body.String(), `"invalid_regex"`) {
			t.Errorf("filter status for %s: got %d want %d", tc.url, w.Code, tc.want)
		}
	}
}

func TestInspectionExposesRetryAfter(t *testing.T) {
	s := newTestServer(t, nil)
	r := httptest.NewRequest(http.MethodGet, "https://api.example.com/sub?inspect=1", nil)
	r.Header.Set("Origin", "https://app.example.com")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if !strings.Contains(w.Header().Get("Access-Control-Expose-Headers"), "Retry-After") {
		t.Error("cross-origin clients cannot read Retry-After")
	}
}
