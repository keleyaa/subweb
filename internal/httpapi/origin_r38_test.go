package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/config"
)

func TestOriginR38(t *testing.T) {
	s := newTestServer(t, map[string]string{"APP_ORIGIN": "https://app.example.com:8443"})
	cases := []struct {
		origin  string
		allowed bool
	}{
		{"https://app.example.com:8443", true},
		{"https://APP.EXAMPLE.COM.:8443", true},
		{"https://app.example.com", false},
		{"https://app.example.com:443", false},
		{"https://app.example.com.evil.com:8443", false},
		{"https://user@app.example.com:8443", false},
		{"https://[app.example.com]:8443", false},
		{"https://app.example.com:8443/", false},
		{"https://app.example.com:8443?", false},
		{"https://app.example.com:8443#", false},
	}
	for _, tc := range cases {
		t.Run(tc.origin, func(t *testing.T) {
			if got := s.isAllowedOrigin(tc.origin); got != tc.allowed {
				t.Errorf("allowed=%t want %t", got, tc.allowed)
			}
		})
	}
	hdr := map[string]string{"Origin": "https://app.example.com:8443", "Content-Type": "application/json"}
	if rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", `{"url":"https://api.example.com/sub?target=clash&url=https%3A%2F%2Fsource.example%2Fsub"}`, hdr); rr.Code != 201 {
		t.Errorf("short link status %d", rr.Code)
	}
	hdr["Authorization"] = "Bearer " + strings.Repeat("cd", 32)
	if rr := do(s, http.MethodPost, "app.example.com", "/managed-api/links", `{"query":"target=singbox&url=https%3A%2F%2Fsource.example%2Fsub"}`, hdr); rr.Code != 201 {
		t.Errorf("managed link status %d", rr.Code)
	}
	d := newTestServer(t)
	for _, o := range []string{"https://app.example.com:443", "https://APP.EXAMPLE.COM."} {
		if !d.isAllowedOrigin(o) {
			t.Errorf("default origin rejected %q", o)
		}
	}
}

func TestOriginConfigR38(t *testing.T) {
	env := map[string]string{"APP_DOMAIN": "app.example.com", "API_DOMAIN": "api.example.com", "SHORT_LINKS_ENABLED": "false"}
	for _, raw := range []string{"http://app.example.com", "https://evil.example.com", "https://app.example.com.", "https://user:pass@app.example.com", "https://app.example.com/", "https://app.example.com?", "https://app.example.com#", "https://app.example.com:0", "https://app.example.com:65536"} {
		env["APP_ORIGIN"] = raw
		if _, err := config.Load(func(k string) string { return env[k] }); err == nil {
			t.Errorf("accepted origin %q", raw)
		}
	}
	env["APP_ORIGIN"] = "https://APP.EXAMPLE.COM:8443"
	if _, err := config.Load(func(k string) string { return env[k] }); err != nil {
		t.Errorf("valid origin: %v", err)
	}
}
