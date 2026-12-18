package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestR47ConfigLimitsHTTP(t *testing.T) {
	const source = "https://source.example/sub?token=private"
	const config = "https://rules.example/config.ini"
	const list = "https://rules.example/domains?key=private"
	const nodes = "proxies: [{name: n, type: trojan, server: node.example, port: 443, password: fixture}]\n"
	for _, tc := range []struct {
		name, feed, want string
		rules            bool
	}{
		{"mihomo", nodes + "dns:\n  nameserver-policy:\n    ? '" + strings.Repeat("a,", ir.MaxDNSPolicies) + "private'\n    : 1.1.1.1\n", ir.ErrTooManyDNSPolicies.Error(), false},
		{"singbox", `{"dns":{"rules":[{"domain":[` + strings.Repeat(`"a",`, ir.MaxDNSPolicies) + `"private"]}]}}`, ir.ErrTooManyDNSPolicies.Error(), false},
		{"rules", nodes, "单个远程规则集条目超过上限 60000", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := dnsSources{source: dnsFixture(tc.feed)}
			q := url.Values{"url": {source}, "target": {"singbox"}}
			if tc.rules {
				q.Set("config", config)
				f[config] = dnsFixture("[custom]\ncustom_proxy_group=A\x60select\x60[]DIRECT\nruleset=A,clash-domain:" + list + "\n")
				f[list] = dnsFixture("payload:\n" + strings.Repeat("  - a.b\n", 60001))
			}
			s := newTestServer(t)
			s.eng = engine.New(f, ruleset.New(f, 1, 1, 0))
			for _, inspect := range []string{"0", "1"} {
				q.Set("inspect", inspect)
				got := do(s, http.MethodGet, "api.example.com", "/sub?"+q.Encode(), "", nil)
				var body struct {
					Error struct{ Code, Message string }
				}
				if got.Code != http.StatusBadRequest || got.Body.Len() > 256 || json.Unmarshal(got.Body.Bytes(), &body) != nil ||
					body.Error.Code != "config_invalid" || body.Error.Message != tc.want || strings.Contains(got.Body.String(), "private") {
					t.Errorf("inspect=%s status=%d size=%d code=%s", inspect, got.Code, got.Body.Len(), body.Error.Code)
				}
			}
		})
	}
}
