package ruleset

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestGEOIPIdentifier(t *testing.T) {
	for _, value := range []string{"../x", "a/b", "a?b", "a#b", "a b", "-a", strings.Repeat("a", 65)} {
		for _, source := range []string{"[]GEOIP," + value, "https://example.com/list"} {
			f := mapFetcher{"https://example.com/config": "[custom]\ncustom_proxy_group=A`select`[]DIRECT\nruleset=A," + source + "\n", "https://example.com/list": "GEOIP," + value + "\n"}
			_, err := New(f, 8, 1<<20, 0).Compile(t.Context(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
			var e Error
			if !errors.As(err, &e) || e.Code != "config_invalid" {
				t.Errorf("%s: %v", value, err)
			}
		}
	}
	for _, id := range []string{"CN", "private", "foo-12", strings.Repeat("a", 64)} {
		if v, ok := normalizeRulePayload("GEOIP", id); !ok || v != id {
			t.Errorf("rejected %s", id)
		}
	}
}

func TestRemoteRulesetDeclarationsAndReuse(t *testing.T) {
	const header = "[custom]\ncustom_proxy_group=A`select`[]DIRECT\ncustom_proxy_group=B`select`[]DIRECT\n"
	const line = "ruleset=A,clash-domain:https://example.com/list\n"
	const config = "https://example.com/config"
	f := mapFetcher{config: header + strings.Repeat(line, 10000)}
	compile := func() (Result, error) {
		return New(f, 8, 1<<20, 0).Compile(t.Context(), ir.ConversionOptions{ConfigURL: config}, nil)
	}
	_, err := compile()
	var e Error
	if !errors.As(err, &e) || e.Code != "config_invalid" || !strings.Contains(e.Detail, "declarations") {
		t.Fatalf("must reject before fetching rules: %v", err)
	}
	f[config] = header + strings.Repeat(line, maxRemoteDeclarations-1) + strings.Replace(line, "=A,", "=B,", 1)
	f["https://example.com/list"] = "payload: ['+.example.com']\n"
	res, err := compile()
	if err != nil || len(res.Rules) != 3 || res.Rules[0].Target != "A" || res.Rules[1].Target != "B" || res.Rules[2].Type != "MATCH" {
		t.Fatalf("decoded rules were not reused correctly: %+v %v", res, err)
	}
	f[config] = header + line + "ruleset=A,[]FINAL\n" + line
	if _, err := compile(); !errors.As(err, &e) || !strings.Contains(e.Detail, "last routing rule") {
		t.Errorf("duplicate after FINAL: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := parseClashPayloadItems(ctx, []byte("payload: [example.com]")); !errors.Is(err, context.Canceled) {
		t.Errorf("cancellation lost: %v", err)
	}
}

func TestCommunityRulesWithBOM(t *testing.T) {
	const config = "https://example.com/rules.ini"
	f := mapFetcher{
		config:                           "\uFEFF[custom]\r\ncustom_proxy_group=A`select`[]DIRECT\r\nruleset=A,https://example.com/plain.list\nruleset=A,clash-domain:https://example.com/domains\nruleset=A,clash-ipcidr:https://example.com/ips\n",
		"https://example.com/plain.list": "\uFEFFDOMAIN,first.example\n\uFEFFDOMAIN,second.example\n",
		"https://example.com/domains":    "\uFEFF+.domain.example\n",
		"https://example.com/ips":        "\uFEFFpayload:\n  - 192.0.2.0/24\n",
	}
	res, err := New(f, 8, 1<<20, 0).Compile(t.Context(), ir.ConversionOptions{ConfigURL: config}, nil)
	if err != nil || len(res.Rules) != 5 {
		t.Fatalf("BOM: %+v %v", res.Rules, err)
	}
	for i, want := range []string{"first.example", "second.example", "domain.example", "192.0.2.0/24"} {
		if got := res.Rules[i].Payload; got != want {
			t.Errorf("rule %d: %q want %q", i, got, want)
		}
	}
	if _, err := parseClashPayloadItems(t.Context(), []byte("\uFEFFpayload: [unterminated")); err == nil {
		t.Error("invalid YAML with BOM accepted")
	}
}
