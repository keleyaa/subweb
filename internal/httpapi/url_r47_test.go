package httpapi

import "testing"

// Keep the built-in short-link query checks in web/tests/urlRules.spec.ts
// aligned with the server. External services choose their own query syntax.
func TestR47ShortLinkQuery(t *testing.T) {
	s := newTestServer(t, map[string]string{"CUSTOM_BACKEND_ENABLED": "true"})
	for query, builtinValid := range map[string]bool{
		"x=%zz": false, "x=%": false, "x=%0": false, "x=1;y=2": false,
		";": false, "x=1&%gg=ok": false, "x=%20%q0": false,
		"x=%3B": true, "x=%25zz": true, "x=%FF": true, "%26=%00&x=+": true, "": true,
	} {
		for _, prefix := range []string{"https://api.example.com/sub", "https://api.example.com/prefix/sub", "https://custom.example/sub"} {
			u, ok := canonicalShortURL(prefix+"?"+query, false)
			want := prefix != "https://api.example.com/sub" || builtinValid
			if got := ok && s.validTargetURL(u); got != want {
				t.Errorf("%s?%s valid=%v want %v", prefix, query, got, want)
			}
		}
	}
}
