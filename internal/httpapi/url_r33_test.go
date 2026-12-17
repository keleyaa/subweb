package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestShortCreationFragmentR33(t *testing.T) {
	s := newTestServer(t)
	const base = "https://api.example.com/sub?target=clash&url=fixture"
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	for _, tail := range []string{"#frag", "#", "#%2f", "#%23", "%23name"} {
		data, _ := json.Marshal(map[string]string{"url": base + tail})
		out := do(s, "POST", "app.example.com", "/short-api/links", string(data), headers)
		if strings.HasPrefix(tail, "#") {
			if out.Code != http.StatusBadRequest || !strings.Contains(out.Body.String(), `"code":"invalid_url"`) {
				t.Errorf("fragment %q: %d", tail, out.Code)
			}
		} else if out.Code != http.StatusCreated {
			t.Errorf("encoded data: %d", out.Code)
		}
	}
	if count, err := s.db.ShortLinkCount(); err != nil || count != 1 {
		t.Errorf("unexpected count: %d %v", count, err)
	}
	for _, v := range []url.URL{{Scheme: "https", Host: "api.example.com", Path: "/sub", Fragment: "tag"}, {Scheme: "https", Host: "api.example.com", Path: "/sub", RawFragment: "%74ag"}} {
		if s.validTargetURL(&v) {
			t.Error("structured fragment accepted")
		}
	}
}

func TestShortPathBytesR34(t *testing.T) {
	s := newTestServer(t, map[string]string{"CUSTOM_BACKEND_ENABLED": "true"})
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	for _, part := range []string{"%FF", "%C3%28", "%41", "%E4%B8%AD", "%zz", "%FF/%2e%2e", "%FF%2F"} {
		target := "https://custom.example.com/" + part + "/sub?target=clash"
		data, _ := json.Marshal(map[string]string{"url": target})
		out := do(s, "POST", "app.example.com", "/short-api/links", string(data), headers)
		switch part {
		case "%zz", "%FF/%2e%2e", "%FF%2F":
			if out.Code != http.StatusBadRequest {
				t.Errorf("%s: expected rejected path, got %d", part, out.Code)
			}
		default:
			var created struct{ Code string }
			if out.Code != http.StatusCreated || json.Unmarshal(out.Body.Bytes(), &created) != nil || created.Code == "" {
				t.Fatalf("%s: creation failed, status %d", part, out.Code)
			}
			got := do(s, "GET", "s.example.com", "/"+created.Code, "", nil)
			if got.Code != http.StatusFound || got.Header().Get("Location") != target {
				t.Errorf("%s: redirect changed path, status %d", part, got.Code)
			}
		}
	}
}

func TestShortLengthR33(t *testing.T) {
	s := newTestServer(t, map[string]string{"CUSTOM_BACKEND_ENABLED": "true"})
	// Keep these encodings in sync with web/tests/urlRules.spec.ts.
	const prefix = "https://other.example:0443/"
	for part, encoded := range map[string]string{
		"|": "%7C", "%7C": "%7C", "[ab]": "[ab]", "a!%2F|": "a%21/%7C",
		"中文": "%E4%B8%AD%E6%96%87", "x^y": "x%5Ey", "%7c": "%7c",
		"%7C!": "%7C!", "|%2Fz": "%7C/z", "{}": "%7B%7D",
		"%FF": "%FF", "%C3%28": "%C3%28", "%FF中%41|": "%FF%E4%B8%ADA%7C", "a!%FF%2F|": "a%21%FF/%7C",
		"a b": "a%20b", "a%20b": "a%20b", "a b!%2Fz": "a%20b%21/z",
	} {
		want := prefix + encoded + "/sub?x=%27a%27"
		for _, size := range []int{8191, 8192, 8193} {
			padding := strings.Repeat("a", size-len(want))
			raw := prefix + part + "/sub?x='a'" + padding
			u, ok := canonicalShortURL(raw, false)
			if !ok || u.String() != want+padding || s.validTargetURL(u) != (size <= 8192) {
				t.Errorf("part=%s size=%d", part, size)
			}
		}
	}
}
