package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/keleyaa/subweb/internal/ratelimit"
)

type r32Verifier func() error

func (v r32Verifier) Verify(context.Context, string, string) error { return v() }

func TestR32VerificationLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTestServer(t)
		s.cfg.TurnstileEnabled = true
		calls := 0
		s.verifier = r32Verifier(func() error { calls++; return errors.New("fixture") })
		for i := range 2*16384 + 1024 + 1 {
			if i == 30 || i == 60 {
				time.Sleep(time.Second)
			}
			w := shortRequest(t, s, fmt.Sprintf("2001:db8:1:%x::1", i), "")
			if i < 60 && w.Code != 403 || i >= 60 && (w.Code != 429 || w.Header().Get("Retry-After") == "") {
				t.Fatalf("step %d code %d calls %d", i, w.Code, calls)
			}
		}
		if calls != 60 || s.shortVerify.Evictions() != 0 {
			t.Fatalf("calls=%d evicted=%d", calls, s.shortVerify.Evictions())
		}
		s.verifier = okVerifier{}
		for _, ip := range []string{"2001:db8:2::1", "192.0.2.1"} {
			w := shortRequest(t, s, ip, "")
			var body struct{ Code string }
			if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Code == "" {
				t.Fatalf("unrelated creation %d", w.Code)
			}
			resolved := shortRequest(t, s, ip, body.Code)
			if resolved.Code != http.StatusFound || resolved.Header().Get("Location") != "https://api.example.com/sub?target=clash&url=fixture" {
				t.Errorf("unrelated resolution %d", resolved.Code)
			}
		}
	})
}

func TestR32VerificationGlobalRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTestServer(t)
		s.cfg.TurnstileEnabled = true
		calls := 0
		s.verifier = r32Verifier(func() error { calls++; return errors.New("fixture") })
		for i := range 31 {
			w := shortRequest(t, s, fmt.Sprintf("192.0.2.%d", i+1), "")
			if i == 30 && (w.Code != 429 || w.Header().Get("Retry-After") != "1") {
				t.Errorf("rate limit %d", w.Code)
			}
		}
		if calls != 30 {
			t.Errorf("calls=%d", calls)
		}
		time.Sleep(time.Second)
		if w := shortRequest(t, s, "192.0.2.31", ""); w.Code != 403 {
			t.Errorf("recovery %d", w.Code)
		}
	})
}

func TestR32VerificationConcurrent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTestServer(t)
		s.cfg.TurnstileEnabled = true
		var calls atomic.Int32
		wait := make(chan struct{})
		s.verifier = r32Verifier(func() error { calls.Add(1); <-wait; return errors.New("fixture") })
		var wg sync.WaitGroup
		var rejected atomic.Int32
		for i := range 14 {
			wg.Go(func() {
				w := shortRequest(t, s, fmt.Sprintf("192.0.2.%d", i+1), "")
				if w.Code == 429 && w.Header().Get("Retry-After") == "1" {
					rejected.Add(1)
				} else if w.Code != 403 {
					t.Errorf("unexpected %d", w.Code)
				}
			})
		}
		synctest.Wait()
		if calls.Load() != 8 || rejected.Load() != 6 {
			t.Errorf("calls=%d rejected=%d", calls.Load(), rejected.Load())
		}
		close(wait)
		wg.Wait()
		if w := shortRequest(t, s, "192.0.2.200", ""); w.Code != http.StatusForbidden {
			t.Errorf("leaked slot %d", w.Code)
		}
	})
}

func TestR32RejectedAggregateDoesNotAllocateClient(t *testing.T) {
	for _, op := range []string{"create", "resolve", "verify"} {
		t.Run(op, func(t *testing.T) {
			s := newTestServer(t)
			code := ""
			client := ratelimit.NewLimiter(1, time.Hour, 1)
			switch op {
			case "resolve":
				code = "OldCode"
				s.shortRes = client
				s.shortResNet = ratelimit.NewLimiter(1, time.Hour, 1)
			case "create":
				s.shortCreate = client
				s.shortDaily = ratelimit.NewLimiter(1, time.Hour, 1)
				s.shortCreateNet = ratelimit.NewLimiter(1, time.Hour, 1)
			case "verify":
				s.cfg.TurnstileEnabled = true
				s.shortVerify = client
				s.shortVerifyNet = ratelimit.NewLimiter(1, time.Hour, 1)
				s.verifier = verifierError{errors.New("fixture")}
			}
			shortRequest(t, s, "2001:db8:1:1::1", code)
			for i := 2; i < 6; i++ {
				w := shortRequest(t, s, fmt.Sprintf("2001:db8:1:%d::1", i), code)
				if w.Code != 429 {
					t.Fatalf("got %d", w.Code)
				}
			}
			if client.Evictions() != 0 || s.shortDaily.Evictions() != 0 {
				t.Fatalf("rejections created client entries")
			}
			key := s.hasher.Hash("2001:db8:1:2::/64")
			if ok, _ := client.Allow(key); !ok {
				t.Error("rejected /64 was charged")
			}
			if op == "create" {
				if ok, _ := s.shortDaily.Allow(key); !ok {
					t.Error("daily quota charged")
				}
			}
		})
	}
}
