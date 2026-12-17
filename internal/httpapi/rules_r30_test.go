package httpapi

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestRemoteTextRuleFieldsAndReservedGroups(t *testing.T) {
	const source = "https://feed.example/sub"
	const config = "https://rules.example/config.ini"
	const rules = "https://rules.example/records.list"
	check := func(t *testing.T, target, group, rule string, status int, code string) {
		t.Helper()
		f := dnsSources{
			source: "proxies: [{name: n, type: trojan, server: edge.example, port: 443, password: fixture}]\n",
			config: dnsFixture("[custom]\ncustom_proxy_group=" + group + "\x60select\x60.*\nruleset=" + group + "," + rules + "\n"),
			rules:  dnsFixture(rule + "\n"),
		}
		s := newTestServer(t)
		s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, 0))
		query := url.Values{"target": {target}, "url": {source}, "config": {config}}
		got := do(s, http.MethodGet, "api.example.com", "/sub?"+query.Encode(), "", nil)
		if got.Code != status || !strings.Contains(got.Body.String(), code) {
			t.Errorf("%s %s %q: got %d, want %d %q", target, group, rule, got.Code, status, code)
		}
	}
	for _, target := range []string{"surge6", "surge4", "loon", "quanx", "surfboard"} {
		for _, rule := range []string{"DOMAIN-KEYWORD,foo#bar", "PROCESS-NAME,app;1", "DOMAIN-KEYWORD,foo//bar"} {
			check(t, target, "Main", rule, http.StatusUnprocessableEntity, "rule_incompatible")
		}
		check(t, target, "Main", "DOMAIN-KEYWORD,foo # comment", http.StatusOK, "foo")
	}
	for _, group := range []string{"Direct", "Reject", "reJeCT-DRop", "Reject-Tinygif", "PASS", "Compatible", "GLOBAL", "block"} {
		check(t, "singbox", group, "DOMAIN,example.org", http.StatusBadRequest, "config_invalid")
	}
	for _, sep := range []string{"\u2028", "\u2029"} {
		check(t, "clash", "Main", "DOMAIN-KEYWORD,foo"+sep+"bar", http.StatusBadRequest, "config_invalid")
	}
}
