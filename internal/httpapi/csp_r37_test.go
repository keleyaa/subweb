package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

func TestLoopbackCSPR37(t *testing.T) {
	for _, tc := range []struct {
		name, api, custom, want string
	}{
		{"default", "", "", "'self' https://api.example.com"},
		{"custom", "https://api.example.com", "true", "'self' https://api.example.com"},
		{"local", "http://localhost:18181", "true", "'self' http://localhost:18181"},
		{"ip", "http://127.0.0.1:19090", "", "'self' http://127.0.0.1:19090"},
		{"restricted", "http://localhost:18181", "false", "'self' http://localhost:18181"},
		{"remote", "https://api.example.com", "false", "'self' https://api.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t, map[string]string{"API_URL": tc.api, "CUSTOM_BACKEND_ENABLED": tc.custom})
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				res := do(s, method, "app.example.com", "/", "", nil)
				policy := res.Header().Get("Content-Security-Policy")
				_, rest, found := strings.Cut(policy, "connect-src ")
				got, _, _ := strings.Cut(rest, ";")
				if res.Code != http.StatusOK || !found || got != tc.want || strings.Count(policy, "connect-src ") != 1 {
					t.Errorf("%s %d: connect-src %q, want %q", method, res.Code, got, tc.want)
				}
			}
		})
	}
}
