package managedlinks

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/services/gateway/internal/conversion"
	"github.com/keleyaa/subweb/services/gateway/internal/policy"
	"github.com/keleyaa/subweb/services/gateway/internal/privacy"
	"github.com/keleyaa/subweb/services/gateway/internal/ratelimit"
)

const api = "https://api.example.test"
const source = api + "/sub?target=clash&url=https%3A%2F%2Fexample.test%2Fsecret"

var adminKey = strings.Repeat("a", 64)

func testHandler(t *testing.T, allow bool, upstream http.Handler) *Handler {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	h, err := Open(dir, adminKey, "api.example.test", allow, upstream, func(data []byte) bool { return bytes.Contains(data, []byte("proxies:")) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func manage(t *testing.T, h *Handler, input action, want int) state {
	t.Helper()
	body, _ := json.Marshal(input)
	r := httptest.NewRequest(http.MethodPost, "/managed-api/links", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("manage %s => %d, want %d", input.Action, w.Code, want)
	}
	var out state
	if w.Code < 300 && json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatal("expected JSON state")
	}
	return out
}

func pull(t *testing.T, h *Handler, link string, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, link, nil))
	if w.Code != want {
		t.Fatalf("pull => %d, want %d", w.Code, want)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("response can be cached")
	}
	return w
}

func TestManagedLinkLifecycle(t *testing.T) {
	h := testHandler(t, false, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sub" || r.URL.Query().Get("url") != "https://example.test/secret" {
			t.Fatal("invalid internal request")
		}
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	manage(t, h, action{Action: "create", ConversionURL: source}, 403)
	manage(t, h, action{Action: "create", AdminToken: adminKey, ConversionURL: "https://other.test/sub?target=clash&url=x"}, 400)
	manage(t, h, action{Action: "create", AdminToken: adminKey, ConversionURL: source, KeepSnapshot: true}, 400)
	item := manage(t, h, action{Action: "create", AdminToken: adminKey, ConversionURL: source}, 201)
	parsed, err := url.Parse(item.URL)
	if err != nil || item.OwnerToken == strings.TrimPrefix(parsed.Path, "/managed/") || item.LastResult != "never" {
		t.Fatal("capabilities are not independent")
	}
	manage(t, h, action{Action: "rotate", OwnerToken: strings.TrimPrefix(parsed.Path, "/managed/")}, 404)
	manage(t, h, action{Action: "revoke", OwnerToken: strings.Repeat("b", 64)}, 404)
	pull(t, h, item.URL, 200)
	live := manage(t, h, action{Action: "status", OwnerToken: item.OwnerToken}, 200)
	if live.LastResult != "live" || live.LastSuccess == 0 || live.OwnerToken != "" {
		t.Fatal("invalid refresh status")
	}
	var storedLen int
	if err := h.db.QueryRow(`SELECT COALESCE(length(snapshot),0) FROM subscriptions`).Scan(&storedLen); err != nil || storedLen != 0 {
		t.Fatal("stored a disabled snapshot")
	}
	rotated := manage(t, h, action{Action: "rotate", OwnerToken: item.OwnerToken}, 200)
	pull(t, h, item.URL, 404)
	pull(t, h, rotated.URL, 200)
	if revoke := manage(t, h, action{Action: "revoke", OwnerToken: item.OwnerToken}, 200); !revoke.Revoked {
		t.Fatal("not revoked")
	}
	pull(t, h, rotated.URL, 404)
}

func TestSnapshotAndExpiryRequireOptInAndCurrentCapability(t *testing.T) {
	mode := 200
	h := testHandler(t, true, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(mode)
		_, _ = w.Write([]byte("#!MANAGED-CONFIG https://api.example.test/sub?url=secret interval=3600\nproxies: []\n"))
	}))
	item := manage(t, h, action{Action: "create", AdminToken: adminKey, ConversionURL: source, KeepSnapshot: true}, 201)
	mode = 502
	pull(t, h, item.URL, 502)
	mode = 200
	live := pull(t, h, item.URL, 200)
	if strings.Contains(live.Body.String(), "url=secret") || !strings.Contains(live.Body.String(), item.URL) {
		t.Fatal("managed profile escaped the managed URL")
	}
	mode = 429
	pull(t, h, item.URL, 429)
	mode = 502
	cached := pull(t, h, item.URL, 200)
	if cached.Header().Get("X-Subscription-Status") != "stale" {
		t.Fatal("snapshot not clearly indicated")
	}
	rotated := manage(t, h, action{Action: "rotate", OwnerToken: item.OwnerToken}, 200)
	pull(t, h, item.URL, 404)
	if w := pull(t, h, rotated.URL, 200); !strings.Contains(w.Body.String(), rotated.URL) {
		t.Fatal("snapshot refresh target was not rotated")
	}
	h.now = func() time.Time { return time.Unix(item.ExpiresAt, 0) }
	pull(t, h, rotated.URL, 404)
	manage(t, h, action{Action: "status", OwnerToken: item.OwnerToken}, 404)
}

type allowPublicURLPolicy struct{}

func (allowPublicURLPolicy) AuthorizeURL(_ context.Context, raw string) (policy.DialTarget, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return policy.DialTarget{}, err
	}
	return policy.DialTarget{
		URL:       parsed,
		Addresses: []netip.Addr{netip.MustParseAddr("93.184.216.34")},
	}, nil
}

func TestManagedLinksIsolateRateLimitsAcrossCapabilitiesAndAnonymousSubBehindSharedProxyIP(t *testing.T) {
	var seenRequestID string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenRequestID = r.Header.Get("X-Request-ID")
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	hasher, err := privacy.NewIPHasher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	limiter, err := ratelimit.NewRateLimiter(ratelimit.NewMemoryStore(), 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	sem, err := policy.NewSemaphore(4)
	if err != nil {
		t.Fatal(err)
	}
	ipGate, err := policy.NewInFlightGate(1)
	if err != nil {
		t.Fatal(err)
	}

	converter := &conversion.Service{
		Policy:      allowPublicURLPolicy{},
		RateLimiter: limiter,
		IPHasher:    hasher,
		Semaphore:   sem,
		IPGate:      ipGate,
		Upstream:    upstreamURL,
		Timeout:     2 * time.Second,
	}

	h := testHandler(t, true, converter)
	linkA := manage(t, h, action{Action: "create", AdminToken: adminKey, ConversionURL: source, KeepSnapshot: true}, 201)
	linkB := manage(t, h, action{Action: "create", AdminToken: adminKey, ConversionURL: source, KeepSnapshot: true}, 201)

	// Exhaust anonymous /sub rate limit (1/min) from shared reverse-proxy loopback peer 127.0.0.1.
	anonFirst := httptest.NewRequest(http.MethodGet, "/sub?target=clash&url=https%3A%2F%2Fexample.test%2Fsecret", nil)
	anonFirst.RemoteAddr = "127.0.0.1:10001"
	anonFirstRes := httptest.NewRecorder()
	converter.ServeHTTP(anonFirstRes, anonFirst)
	if anonFirstRes.Code != http.StatusOK {
		t.Fatalf("first anonymous /sub status = %d, want 200", anonFirstRes.Code)
	}

	anonSecond := httptest.NewRequest(http.MethodGet, "/sub?target=clash&url=https%3A%2F%2Fexample.test%2Fsecret", nil)
	anonSecond.RemoteAddr = "127.0.0.1:10002"
	anonSecondRes := httptest.NewRecorder()
	converter.ServeHTTP(anonSecondRes, anonSecond)
	if anonSecondRes.Code != http.StatusTooManyRequests {
		t.Fatalf("second anonymous /sub status = %d, want 429", anonSecondRes.Code)
	}

	// Managed link A on the exact same 127.0.0.1 peer still refreshes cleanly and forwards X-Request-ID.
	reqA1 := httptest.NewRequest(http.MethodGet, linkA.URL, nil)
	reqA1.RemoteAddr = "127.0.0.1:10003"
	reqA1.Header.Set("X-Request-ID", "req-managed-a1")
	resA1 := httptest.NewRecorder()
	h.ServeHTTP(resA1, reqA1)
	if resA1.Code != http.StatusOK {
		t.Fatalf("link A first pull status = %d, want 200", resA1.Code)
	}
	if seenRequestID != "req-managed-a1" {
		t.Fatalf("forwarded X-Request-ID = %q, want req-managed-a1", seenRequestID)
	}

	// Managed link A is still rate-limited on its second pull within the window (no snapshot bypass on 429).
	reqA2 := httptest.NewRequest(http.MethodGet, linkA.URL, nil)
	reqA2.RemoteAddr = "127.0.0.1:10004"
	resA2 := httptest.NewRecorder()
	h.ServeHTTP(resA2, reqA2)
	if resA2.Code != http.StatusTooManyRequests {
		t.Fatalf("link A second pull status = %d, want 429", resA2.Code)
	}

	// Managed link B on the same 127.0.0.1 peer (or empty RemoteAddr fallback) is isolated from link A.
	reqB1 := httptest.NewRequest(http.MethodGet, linkB.URL, nil)
	reqB1.RemoteAddr = ""
	resB1 := httptest.NewRecorder()
	h.ServeHTTP(resB1, reqB1)
	if resB1.Code != http.StatusOK {
		t.Fatalf("link B pull with empty RemoteAddr status = %d, want 200", resB1.Code)
	}
}
