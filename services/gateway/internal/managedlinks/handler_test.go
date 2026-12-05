package managedlinks

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
