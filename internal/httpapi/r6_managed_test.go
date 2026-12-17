package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
)

type partialSnapshotWriter struct{ *httptest.ResponseRecorder }

func (w partialSnapshotWriter) Write(b []byte) (int, error) {
	return w.ResponseRecorder.Write(b[:len(b)/2])
}

func TestManagedSnapshotFallbackRecordsSuccess(t *testing.T) {
	for _, mode := range []string{"GET", "HEAD", "partial"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newTestServer(t)
				s.cfg.ManagedSnapshotsEnabled = true
				f := &snapshotFetch{}
				s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
				_, rec, err := s.db.CreateManaged("target=clash&url=https%3A%2F%2Fa.example.com%2Fs", true)
				if err != nil {
					t.Fatal(err)
				}
				path := "/managed/" + rec.AccessToken
				if live := do(s, "GET", "api.example.com", path, "", nil); live.Code != 200 {
					t.Fatal(live.Code)
				}
				f.fail.Store(true)
				time.Sleep(time.Minute) // Advance the virtual clock to a distinct refresh.
				method := "GET"
				if mode == "HEAD" {
					method = "HEAD"
				}
				req := httptest.NewRequest(method, path, nil)
				req.Host = "api.example.com"
				req.RemoteAddr = "203.0.113.9:1234"
				rr := httptest.NewRecorder()
				var w http.ResponseWriter = rr
				if mode == "partial" {
					w = partialSnapshotWriter{rr}
				}
				s.ServeHTTP(w, req)
				if rr.Code != 200 || rr.Header().Get("X-Subweb-Snapshot") != "stale" {
					t.Fatalf("fallback status=%d headers=%v", rr.Code, rr.Header())
				}
				for i := range 7 {
					release, _ := s.convGate.TryAcquire(fmt.Sprint(i))
					if release == nil {
						t.Fatal(i)
					}
					defer release()
				}
				release, _ := s.convGate.TryAcquire(s.clientKey(req))
				if release != nil {
					release()
				}
				if (release != nil) != (mode == "GET") {
					t.Fatalf("returning access after %s = %t", mode, release != nil)
				}
			})
		})
	}
}

type countingManagedFetcher struct{ calls atomic.Int64 }

func (f *countingManagedFetcher) Fetch(context.Context, string, string) (netguard.FetchResult, error) {
	f.calls.Add(1)
	return netguard.FetchResult{Body: []byte("proxies:\n  - {name: test, type: trojan, server: node.example, port: 443, password: fixture}\n"), SubscriptionUserinfo: "upload=1; total=10", ProfileTitle: "test"}, nil
}

func TestManagedOwnerCheckedBeforeFiltersAndUpstream(t *testing.T) {
	s := newTestServer(t)
	fetch := &countingManagedFetcher{}
	s.eng = engine.New(fetch, ruleset.New(fetch, 8, 1<<20, time.Minute))
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	const query = "target=clash&url=https%3A%2F%2Fsource.example%2Fsub"
	for _, suffix := range []string{"", "&include=%28", "&mode=provider"} {
		body := fmt.Sprintf(`{"query":%q,"ownerToken":%q}`, query+suffix, strings.Repeat("ab", 32))
		start := time.Now()
		rr := do(s, "POST", "app.example.com", "/managed-api/links/rotate", body, headers)
		t.Logf("owner check %q took %v, upstream calls=%d", suffix, time.Since(start), fetch.calls.Load())
		if rr.Code != http.StatusNotFound || fetch.calls.Load() != 0 {
			t.Errorf("rotation %q: status=%d upstream calls=%d", suffix, rr.Code, fetch.calls.Load())
		}
	}
}

func TestManagedCreateReusesValidationOnFirstGet(t *testing.T) {
	for _, snapshots := range []bool{false, true} {
		t.Run(fmt.Sprint(snapshots), func(t *testing.T) {
			s := newTestServer(t)
			s.cfg.ManagedSnapshotsEnabled = snapshots
			fetch := &countingManagedFetcher{}
			s.eng = engine.New(fetch, ruleset.New(fetch, 8, 1<<20, time.Minute))
			headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
			create := do(s, "POST", "app.example.com", "/managed-api/links", fmt.Sprintf(`{"query":"target=clash&url=https%%3A%%2F%%2Fsource.example%%2Fsub","keepSnapshot":%t}`, snapshots), headers)
			if create.Code != 201 {
				t.Fatalf("create: %d %s", create.Code, create.Body)
			}
			var result struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(create.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			token := result.URL[strings.LastIndex(result.URL, "/")+1:]
			rec, err := s.db.GetManagedByAccess(token)
			if err != nil || rec.LastResult != "never" || len(rec.SnapshotPayload) != 0 {
				t.Fatalf("creation saved snapshot or refresh telemetry: %q, %v", rec.LastResult, err)
			}
			if got := fetch.calls.Load(); got != 1 {
				t.Fatalf("create calls = %d", got)
			}
			head := do(s, "HEAD", "api.example.com", "/managed/"+token, "", nil)
			if head.Code != http.StatusOK || head.Body.Len() != 0 {
				t.Fatalf("HEAD = %d", head.Code)
			}
			get := do(s, "GET", "api.example.com", "/managed/"+token, "", nil)
			if get.Code != http.StatusOK || get.Body.Len() == 0 || get.Header().Get("Subscription-Userinfo") == "" {
				t.Fatalf("GET = %d, %s", get.Code, get.Body)
			}
			if got := fetch.calls.Load(); got != 1 {
				t.Errorf("first GET triggered another upstream request: %d", got)
			}
			rec, err = s.db.GetManagedByAccess(token)
			if err != nil || rec.LastResult != "live" {
				t.Fatalf("refresh telemetry: %q, %v", rec.LastResult, err)
			}
			if got := len(rec.SnapshotPayload) > 0; got != snapshots {
				t.Errorf("snapshot saved = %t, want %t", got, snapshots)
			}
			next := do(s, "GET", "api.example.com", "/managed/"+token, "", nil)
			if next.Code != http.StatusOK || fetch.calls.Load() != 2 {
				t.Errorf("subsequent fetch: status %d, requests %d", next.Code, fetch.calls.Load())
			}
		})
	}
}

func TestManagedFirstCacheRetainsOnlyDeliveryData(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cache managedFirstCache
		input := engine.Output{
			Body: append(make([]byte, 0, 1<<20), "body"...), ContentType: "text/plain",
			DNSPoolApproximated: true, DNSGroupApproximated: true,
			Meta: ir.SourceMeta{Format: "uri", SubscriptionUserinfo: "total=10", ProfileUpdateInterval: "12", ProfileTitle: "示例", ContentDisposition: "attachment"},
		}
		for i := range 160 {
			input.Meta.AddWarning(fmt.Sprintf("%d-%s", i, strings.Repeat("a", 1000)))
		}
		input.Meta.FinalizeWarnings()
		want := 0
		for i := range managedFirstMaxEntries {
			token := fmt.Sprint(i)
			cache.put(token, input)
			want += len(token) + len("body"+"text/plain"+"total=10"+"12"+"示例"+"attachment")
		}
		if cache.bytes != want || cache.order.Len() != managedFirstMaxEntries || len(input.Meta.Warnings) != 101 {
			t.Fatalf("bytes=%d want=%d entries=%d input warnings=%d", cache.bytes, want, cache.order.Len(), len(input.Meta.Warnings))
		}
		input.Body[0] = 'X'
		for _, consume := range []bool{false, true} {
			got, ok := cache.take(t.Context(), "0", consume)
			got.Meta.FinalizeWarnings()
			got.Meta.FinalizeWarnings()
			if !ok || string(got.Body) != "body" || cap(got.Body) != 4 || got.ContentType != input.ContentType ||
				!got.DNSGroupApproximated || !got.DNSPoolApproximated || got.Meta.Format != "" || len(got.Meta.Warnings) != 0 ||
				got.Meta.SubscriptionUserinfo != input.Meta.SubscriptionUserinfo || got.Meta.ProfileUpdateInterval != input.Meta.ProfileUpdateInterval ||
				got.Meta.ProfileTitle != input.Meta.ProfileTitle || got.Meta.ContentDisposition != input.Meta.ContentDisposition {
				t.Fatalf("invalid snapshot: consume=%v hit=%v body=%q warnings=%d", consume, ok, got.Body, len(got.Meta.Warnings))
			}
		}
		if _, ok := cache.take(t.Context(), "0", true); ok {
			t.Fatal("result consumed twice")
		}
		time.Sleep(managedFirstTTL)
		synctest.Wait()
		if cache.bytes != 0 || cache.order.Len() != 0 || len(cache.entries) != 0 {
			t.Fatal("expired snapshots retained")
		}
	})
}

func TestManagedFirstCacheChargesHeadersAndToken(t *testing.T) {
	var cache managedFirstCache
	out := engine.Output{Body: make([]byte, managedFirstMaxBytes-2), Meta: ir.SourceMeta{ProfileTitle: "xx"}}
	cache.put("a", out)
	if cache.bytes != 0 {
		t.Fatal("accepted an oversized snapshot")
	}
	out.Meta.ProfileTitle = "x"
	cache.put("a", out)
	if cache.bytes != managedFirstMaxBytes {
		t.Fatalf("at limit: %d bytes", cache.bytes)
	}
	cache.put("b", engine.Output{Body: []byte("x")})
	if _, ok := cache.take(t.Context(), "a", false); ok {
		t.Fatal("byte limit did not evict oldest entry")
	}
	if _, ok := cache.take(t.Context(), "b", true); !ok || cache.bytes != 0 {
		t.Fatal("expected only b")
	}
}

func TestManagedFirstCacheBoundedAndSingleUse(t *testing.T) {
	var cache managedFirstCache
	for i := range managedFirstMaxEntries + 1 {
		cache.put(fmt.Sprint(i), engine.Output{Body: []byte("test")})
	}
	if _, ok := cache.take(t.Context(), "0", true); ok {
		t.Fatal("oldest entry retained")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ok := cache.take(ctx, "1", true); ok {
		t.Fatal("canceled request took result")
	}
	var hits atomic.Int64
	done := make(chan struct{}, 8)
	for range 8 {
		go func() {
			if _, ok := cache.take(t.Context(), "1", true); ok {
				hits.Add(1)
			}
			done <- struct{}{}
		}()
	}
	for range 8 {
		<-done
	}
	if hits.Load() != 1 {
		t.Fatalf("cache hits %d", hits.Load())
	}
	cache.mu.Lock()
	for cache.order.Len() > 0 {
		cache.remove(cache.order.Front())
	}
	cache.mu.Unlock()
}
