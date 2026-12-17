package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestShortURLPathSpaceR36(t *testing.T) {
	s := newTestServer(t, map[string]string{"CUSTOM_BACKEND_ENABLED": "true"})
	const raw = "https://api.example.com/a b/sub"
	const want = "https://api.example.com/a%20b/sub"
	u, ok := canonicalShortURL(raw, false)
	if !ok || !s.validTargetURL(u) || u.String() != want {
		t.Fatalf("unexpected canonical URL %v, parsed %v", u, ok)
	}
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	out := do(s, "POST", "app.example.com", "/short-api/links", `{"url":"`+raw+`"}`, headers)
	var created struct{ Code string }
	if out.Code != http.StatusCreated || json.Unmarshal(out.Body.Bytes(), &created) != nil || created.Code == "" {
		t.Fatalf("creation failed: %d", out.Code)
	}
	got := do(s, "GET", "s.example.com", "/"+created.Code, "", nil)
	if got.Code != http.StatusFound || got.Header().Get("Location") != want {
		t.Errorf("redirect changed encoded space: %d %q", got.Code, got.Header().Get("Location"))
	}
}
