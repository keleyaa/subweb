package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
	"github.com/keleyaa/subweb/internal/ratelimit"
)

type r51SlowFetcher struct {
	entered chan struct{}
	release chan struct{}
}

func (f r51SlowFetcher) Fetch(ctx context.Context, u, ua string) (netguard.FetchResult, error) {
	select {
	case f.entered <- struct{}{}:
	case <-ctx.Done():
		return netguard.FetchResult{}, ctx.Err()
	}
	select {
	case <-f.release:
		return fakeFetch{}.Fetch(ctx, u, ua)
	case <-ctx.Done():
		return netguard.FetchResult{}, ctx.Err()
	}
}
func TestR51ManagedReadersReleased(t *testing.T) {
	s := newTestServer(t)
	s.convGate = ratelimit.NewInFlightGate(16, 16)
	f := r51SlowFetcher{make(chan struct{}, 8), make(chan struct{})}
	unblock := sync.OnceFunc(func() { close(f.release) })
	defer unblock()
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, 0))
	owner, _, err := s.db.CreateManaged("target=clash&url=https://a.example/sub", false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 8)
	for i := range 8 {
		go func() {
			r := httptest.NewRequest("POST", "/managed-api/links", strings.NewReader(`{"query":"target=clash&url=https://a.example/sub"}`))
			r.Host = "app.example.com"
			r.RemoteAddr = fmt.Sprintf("203.0.113.%d:1234", i+1)
			r.Header.Set("Origin", "https://app.example.com")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+strings.Repeat("cd", 32))
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			done <- w
		}()
	}
	for range 8 {
		select {
		case <-f.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("conversions did not start")
		}
	}
	if len(s.managedAdminReadSlots) != 0 {
		t.Fatal("conversion retained a JSON reader")
	}
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	for _, method := range []string{"POST", "DELETE"} {
		path := "/managed-api/links/status"
		if method == "DELETE" {
			path = "/managed-api/links"
		}
		w := do(s, method, "app.example.com", path, fmt.Sprintf(`{"ownerToken":%q}`, owner), hdr)
		if w.Code < 200 || w.Code >= 300 {
			t.Fatalf("%s failed %d %s", method, w.Code, w.Body)
		}
	}
	// Release explicitly before joining the conversion goroutines.
	unblock()
	for range 8 {
		if w := <-done; w.Code != 201 {
			t.Errorf("create %d %s", w.Code, w.Body)
		}
	}
}
func TestR51ManagedReaderIsolation(t *testing.T) {
	s := newTestServer(t)
	done := make(chan bool, 2)
	pipes := make([]*io.PipeWriter, 0, 2)
	for range 2 {
		r, w := io.Pipe()
		pipes = append(pipes, w)
		go func() {
			req := httptest.NewRequest("POST", "/managed-api/links/rotate", r)
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "203.0.113.9:1234"
			done <- s.readManagedJSON(httptest.NewRecorder(), req, new(map[string]any), 1024, false)
		}()
		if _, err := w.Write([]byte("{")); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for _, p := range pipes {
			p.Close()
		}
		for range 2 {
			<-done
		}
	}()
	req := httptest.NewRequest("POST", "/managed-api/links/rotate", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.9:1234"
	w := httptest.NewRecorder()
	if s.readManagedJSON(w, req, new(map[string]any), 1024, false) || w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("busy quota %d %s", w.Code, w.Body)
	}
	for _, admin := range []bool{false, true} {
		req := httptest.NewRequest("DELETE", "/managed-api/links", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.9:1234"
		w := httptest.NewRecorder()
		if !s.readManagedJSON(w, req, new(map[string]any), 1024, admin) {
			t.Fatalf("priority reader blocked %d", w.Code)
		}
	}
}
func TestR51ManagedBoundary(t *testing.T) {
	for _, n := range []int{4096, 4097} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s := newTestServer(t)
			s.cfg.ConversionMaxRequestBytes = 4096
			q := "target=clash&url=https://a.example.com/sub&padding="
			q += strings.Repeat("a", n-len(q))
			b, _ := json.Marshal(map[string]string{"query": q})
			w := do(s, "POST", "app.example.com", "/managed-api/links", string(b), map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)})
			want := 201
			if n == 4097 {
				want = 413
			}
			if w.Code != want {
				t.Fatalf("want %d got %d %s", want, w.Code, w.Body)
			}
		})
	}
}
