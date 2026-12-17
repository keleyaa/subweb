package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/ratelimit"
)

func TestManagedEarlyReturnKeepsReadDeadline(t *testing.T) {
	s := newTestServer(t)
	s.managedLim = ratelimit.NewLimiter(4, time.Minute, 1)
	for _, tc := range []struct {
		path, content, body string
		code                int
	}{
		{"/managed-api/links", "application/json", "{}", 401},
		{"/managed-api/links/status", "text/plain", "{}", 415},
		{"/managed-api/links/status", "application/json", "!", 400},
		{"/managed-api/links/status", "application/json", strings.Repeat(" ", 17<<10), 413},
		{"/managed-api/links/status", "application/json", "{}", 429},
		{"/short-api/links", "text/plain", "{}", 415},
		{"/short-api/links", "application/json", "!", 400},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		r.Host = s.cfg.AppDomain
		r.Header.Set("Origin", "https://"+r.Host)
		r.Header.Set("Content-Type", tc.content)
		w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder(), deadline: time.Now().Add(15 * time.Second)}
		s.ServeHTTP(w, r)
		if w.Code != tc.code || w.deadline.IsZero() {
			t.Errorf("%s: status %d (want %d), cleared deadline %v", tc.path, w.Code, tc.code, w.deadline.IsZero())
		}
	}
}

func TestManagedEarlyResponseAllowsShutdown(t *testing.T) {
	s := newTestServer(t)
	srv := httptest.NewUnstartedServer(s)
	srv.Config.ReadTimeout = 3 * time.Second
	srv.Start()
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer writer.Close()
	defer context.AfterFunc(ctx, func() { _ = writer.Close() })()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/managed-api/links", reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = s.cfg.AppDomain
	req.ContentLength = 100
	req.Header.Set("Origin", "https://"+req.Host)
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("early response before upload: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if err := srv.Config.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestManagedReadDeadlineEndsBeforeConversion(t *testing.T) {
	s := newTestServer(t, map[string]string{"CONVERSION_MAX_REQUEST_BYTES": "32768"})
	f := &blockingFetch{started: make(chan struct{}), release: make(chan struct{}), succeed: true}
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	srv := httptest.NewUnstartedServer(s)
	srv.Config.ReadTimeout = 150 * time.Millisecond
	srv.Start()
	defer srv.Close()
	body := `{"query":"target=clash&url=https%3A%2F%2Fa.example.com%2Fs&unused=` + strings.Repeat("x", 17<<10) + `"}`
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/managed-api/links", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = s.cfg.AppDomain
	req.Header.Set("Origin", "https://"+req.Host)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.ManagedLinksAdminToken)
	go func() {
		defer close(f.release)
		select {
		case <-f.started:
		case <-ctx.Done():
			return
		}
		select {
		case <-time.After(2 * srv.Config.ReadTimeout):
		case <-ctx.Done():
		}
	}()
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status %d after conversion", resp.StatusCode)
	}
}
