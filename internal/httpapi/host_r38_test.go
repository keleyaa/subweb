package httpapi

import (
	"strings"
	"testing"
)

func TestHostR38(t *testing.T) {
	s := newTestServer(t)
	for _, h := range []string{"app.example.com", "api.example.com", "s.example.com"} {
		for _, suffix := range []string{".", ".:8443", ".."} {
			want := 200
			if suffix == ".." {
				want = 421
			}
			if resp := do(s, "GET", h+suffix, "/healthz", "", nil); resp.Code != want {
				t.Errorf("%s%s status=%d", h, suffix, resp.Code)
			}
		}
	}
}

func TestCSPR38(t *testing.T) {
	for _, custom := range []string{"true", "false"} {
		s := newTestServer(t, map[string]string{"CUSTOM_BACKEND_ENABLED": custom})
		for _, s.cfg.TurnstileEnabled = range []bool{false, true} {
			policy := do(s, "GET", "app.example.com", "/", "", nil).Header().Get("Content-Security-Policy")
			_, rest, _ := strings.Cut(policy, "connect-src ")
			got, _, _ := strings.Cut(rest, ";")
			want := "'self' https://api.example.com"
			if s.cfg.TurnstileEnabled {
				want += " https://challenges.cloudflare.com"
			}
			if got != want {
				t.Errorf("custom=%s got %q want %q", custom, got, want)
			}
		}
	}
}

func TestR39CSP(t *testing.T) {
	s := newTestServer(t)
	for _, s.cfg.ShortLinksEnabled = range []bool{false, true} {
		for _, s.cfg.TurnstileEnabled = range []bool{false, true} {
			policy := do(s, "GET", "app.example.com", "/", "", nil).Header().Get("Content-Security-Policy")
			for _, src := range []string{"script-src", "frame-src", "connect-src"} {
				want := "'self'"
				if src == "connect-src" {
					want += " https://api.example.com"
				}
				if s.cfg.ShortLinksEnabled && s.cfg.TurnstileEnabled {
					want += " https://challenges.cloudflare.com"
				}
				_, rest, found := strings.Cut(policy, src+" ")
				got, _, _ := strings.Cut(rest, ";")
				if !found || got != want || strings.Count(policy, src+" ") != 1 {
					t.Errorf("short=%t challenge=%t %s=%q want %q", s.cfg.ShortLinksEnabled, s.cfg.TurnstileEnabled, src, got, want)
				}
			}
		}
	}
}
