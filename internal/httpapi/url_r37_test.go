package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestShortURLUnicodePathSpaceR37(t *testing.T) {
	s := newTestServer(t, map[string]string{"CUSTOM_BACKEND_ENABLED": "true"})
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	for _, tc := range []struct{ space, encoded string }{
		{"\u0085", "%C2%85"}, {"\u00a0", "%C2%A0"}, {"\u3000", "%E3%80%80"},
	} {
		raw := "https://custom.example.com/a" + tc.space + "b/sub?x="
		want := "https://custom.example.com/a" + tc.encoded + "b/sub?x="
		u, ok := canonicalShortURL(raw, false)
		if !ok || !s.validTargetURL(u) || u.String() != want {
			t.Fatalf("path %q: parsed %v, result %v", tc.space, ok, u)
		}
		data, _ := json.Marshal(map[string]string{"url": raw})
		out := do(s, "POST", "app.example.com", "/short-api/links", string(data), headers)
		var created struct{ Code string }
		if out.Code != http.StatusCreated || json.Unmarshal(out.Body.Bytes(), &created) != nil || created.Code == "" {
			t.Fatalf("path %q: creation status %d", tc.space, out.Code)
		}
		got := do(s, "GET", "s.example.com", "/"+created.Code, "", nil)
		if got.Code != http.StatusFound || got.Header().Get("Location") != want {
			t.Errorf("path %q: redirect %d %q", tc.space, got.Code, got.Header().Get("Location"))
		}
		for _, size := range []int{8191, 8192, 8193} {
			padding := strings.Repeat("a", size-len(want))
			v, valid := canonicalShortURL(raw+padding, false)
			if !valid || v.String() != want+padding || s.validTargetURL(v) != (size <= 8192) {
				t.Errorf("path %q: size %d", tc.space, size)
			}
		}
	}
}
