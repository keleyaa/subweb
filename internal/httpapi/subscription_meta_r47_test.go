package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/netguard"
)

type r47MetadataFetch struct{ netguard.FetchResult }

func (f r47MetadataFetch) Fetch(context.Context, string, string) (netguard.FetchResult, error) {
	return f.FetchResult, nil
}

func TestR47InlineSubscriptionHeaders(t *testing.T) {
	const userinfo = "upload=3; download=5; total=200"
	const path = "/sub?target=clash&url=https%3A%2F%2Fa.example.com%2Fs"
	for _, tc := range []struct {
		name, inline, interval string
		upstream               netguard.FetchResult
		wantInfo, wantInterval string
		used                   int64
	}{
		{"valid", userinfo, "12", netguard.FetchResult{}, userinfo, "12", 8},
		{"http-first", userinfo, "12", netguard.FetchResult{SubscriptionUserinfo: "upload=2; total=10", ProfileUpdateInterval: "24"}, "upload=2; total=10", "24", 2},
		{"too-long", userinfo + strings.Repeat("x", 256), "123456789", netguard.FetchResult{}, "", "", 0},
		{"quotes", userinfo + "; extra=\"foo\"", "12h", netguard.FetchResult{}, "", "", 0},
		{"unicode", userinfo + "; 注释", "１２", netguard.FetchResult{}, "", "", 0},
		{"control", userinfo + "\x7f", "0.5", netguard.FetchResult{}, "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := tc.upstream
			res.Body = []byte("# subscription-userinfo: " + tc.inline + "\n# profile-update-interval: " + tc.interval + "\n# profile-title: a/b;*?\"c\nvless://id@proxy.example:443#Node\n")
			s := newTestServer(t)
			s.eng = engine.New(r47MetadataFetch{res}, nil)
			for _, method := range []string{"GET", "HEAD"} {
				r := do(s, method, "api.example.com", path, "", nil)
				if r.Code != 200 || r.Header().Get("Subscription-Userinfo") != tc.wantInfo || r.Header().Get("Profile-Update-Interval") != tc.wantInterval || r.Header().Get("Content-Disposition") != "attachment; filename*=UTF-8''abc" {
					t.Errorf("%s: %d %v", method, r.Code, r.Header())
				}
			}
			diag := do(s, "GET", "api.example.com", path+"&inspect=1", "", nil)
			var report inspect.Report
			if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil || tc.used == 0 && report.Traffic != nil || tc.used > 0 && (report.Traffic == nil || report.Traffic.Used != tc.used) {
				t.Errorf("traffic: %d %+v", diag.Code, report.Traffic)
			}
		})
	}
}
