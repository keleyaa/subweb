package httpapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/keleyaa/subweb/internal/config"
)

func TestR39PublicOrigins(t *testing.T) {
	for _, tc := range []struct{ name, app, short, wantApp, wantShort string }{
		{"explicit", "https://app.example.com:8443", "https://s.example.com:9443", "https://app.example.com:8443", "https://s.example.com:9443"},
		{"default", "", "", "https://app.example.com", "https://s.example.com"},
		{"canonical", "https://APP.EXAMPLE.COM:443", "https://S.EXAMPLE.COM:443", "https://app.example.com", "https://s.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t, map[string]string{"APP_ORIGIN": tc.app, "SHORT_ORIGIN": tc.short})
			static := fstest.MapFS{}
			for _, file := range []struct{ asset, path string }{{"index.html", "../../web/index.html"}, {"robots.txt", "../../web/public/robots.txt"}, {"sitemap.xml", "../../web/public/sitemap.xml"}} {
				b, err := os.ReadFile(filepath.Clean(file.path))
				if err != nil {
					t.Fatal(err)
				}
				static[file.asset] = &fstest.MapFile{Data: b}
			}
			s.static = static
			for _, tcFile := range []struct {
				path    string
				targets []string
			}{
				{"/", []string{"rel=\"canonical\" href=\"" + tc.wantApp + "/\"", "property=\"og:url\" content=\"" + tc.wantApp + "/\"", "property=\"og:image\" content=\"" + tc.wantApp + "/icon-512.png\"", "name=\"twitter:image\" content=\"" + tc.wantApp + "/icon-512.png\"", "\"url\": \"" + tc.wantApp + "/\""}},
				{"/robots.txt", []string{"Sitemap: " + tc.wantApp + "/sitemap.xml"}},
				{"/sitemap.xml", []string{"<loc>" + tc.wantApp + "/</loc>"}},
			} {
				rr := do(s, "GET", "app.example.com", tcFile.path, "", nil)
				if rr.Code != 200 {
					t.Errorf("%s status=%d", tcFile.path, rr.Code)
				}
				for _, want := range tcFile.targets {
					if !strings.Contains(rr.Body.String(), want) {
						t.Errorf("%s missing %q", tcFile.path, want)
					}
				}
				if strings.Contains(rr.Body.String(), "__SUBWEB_PUBLIC_ORIGIN__") {
					t.Errorf("%s contains origin token", tcFile.path)
				}
			}
			hdr := map[string]string{"Origin": tc.wantApp, "Content-Type": "application/json"}
			rr := do(s, "POST", "app.example.com", "/short-api/links", `{"url":"https://api.example.com/sub?target=clash&url=https%3A%2F%2Fsource.example%2Fsub"}`, hdr)
			var got struct {
				Code     string `json:"code"`
				ShortURL string `json:"shortUrl"`
			}
			if rr.Code != 201 || json.Unmarshal(rr.Body.Bytes(), &got) != nil || got.Code == "" || got.ShortURL != tc.wantShort+"/"+got.Code {
				t.Errorf("short status=%d got=%q code=%q", rr.Code, got.ShortURL, got.Code)
			}
		})
	}
}

func TestR39ShortOriginConfig(t *testing.T) {
	env := map[string]string{"APP_DOMAIN": "app.example.com", "API_DOMAIN": "api.example.com", "SHORT_DOMAIN": "s.example.com", "TURNSTILE_ENABLED": "false", "IP_HASH_SECRET": strings.Repeat("ab", 32)}
	for _, raw := range []string{"http://s.example.com", "https://evil.example.com", "https://s.example.com.", "https://user:pass@s.example.com", "https://s.example.com/", "https://s.example.com?", "https://s.example.com#", "https://s.example.com:0", "https://s.example.com:65536"} {
		t.Run(raw, func(t *testing.T) {
			env["SHORT_ORIGIN"] = raw
			_, err := config.Load(func(k string) string { return env[k] })
			if err == nil || !strings.Contains(err.Error(), "SHORT_ORIGIN") {
				t.Errorf("bad short origin accepted %q, error=%v", raw, err)
			}
		})
	}
}
