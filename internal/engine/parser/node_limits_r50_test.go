package parser

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestR50NodeYAMLKeyAndHeaderBudgets(t *testing.T) {
	for _, body := range []string{
		"proxies:\n- extra:\n    ? '" + strings.Repeat("k", (64<<10)+1) + "'\n    : x\n",
		"proxies:\n- http-headers:\n    X-Test: [" + strings.Repeat("x,", 32) + "x]\n",
	} {
		var root yaml.Node
		if err := yaml.Unmarshal([]byte(body), &root); err != nil {
			t.Fatal(err)
		}
		if rejected, err := filterYAMLNodeFields(t.Context(), &root); err != nil || !rejected[0] {
			t.Fatal("oversized node collection passed")
		}
	}
}

func TestR50NodeYAMLFlowPrecheck(t *testing.T) {
	for _, body := range []string{
		"proxies: [{alpn: [" + strings.Repeat("h2,", 1025) + "]}]",
		"{\"proxies\": [{\"extra\": [" + strings.Repeat("1.5,", 1025) + "]}]}",
		"proxies:\n- extra: &values [" + strings.Repeat("1.5,", 1025) + "]",
	} {
		if err := precheckYAML(t.Context(), []byte(body)); err == nil {
			t.Fatal("oversized flow field reached the AST decoder")
		}
	}
	for _, body := range []string{
		"proxies: [{alpn: [" + strings.Repeat("h2,", 32) + "]}]",
		"proxies: [{alpn: [" + strings.Repeat("h2,", 32) + " # trailing comment\n]}]",
		"proxies:\n- alpn: [" + strings.Repeat("h2,", 32) + "]",
		"proxies: [{extra: [" + strings.Repeat("1.5,", 512) + "]}]",
		"proxies: []\nmetadata: {extra: [" + strings.Repeat("1.5,", 1000) + "]}",
		"proxies: []\nextra: [" + strings.Repeat("1.5,", 1000) + "]",
		"proxies: []\nmetadata: {proxies: [{extra: [" + strings.Repeat("1.5,", 1000) + "]}]}",
		"proxies: []\nmetadata:\n  proxies: [{extra: [" + strings.Repeat("1.5,", 1000) + "]}]",
	} {
		if err := precheckYAML(t.Context(), []byte(body)); err != nil {
			t.Fatalf("legal flow boundary rejected: %v", err)
		}
	}
}
