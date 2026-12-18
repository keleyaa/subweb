package parser

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR48YAMLBudget(t *testing.T) {
	flow := "[" + strings.Repeat("{},", 100_000) + "]"
	for _, tc := range []struct{ name, source string }{
		{"flow-map", "proxies: " + flow},
		{"flow-list", "proxies: [" + strings.Repeat("[],", 100_000) + "]"},
		{"flow-scalars", "proxies: [" + strings.Repeat("a,", 150_001) + "b]"},
		{"hosts", "hosts: {" + strings.Repeat("a: 1, ", 150_001) + "b: 1}"},
		{"base64", base64.StdEncoding.EncodeToString([]byte("proxies: " + flow))},
		{"bom", "\uFEFFproxies: " + flow},
		{"repair", "proxies:\n  \uFEFF" + flow},
		{"second-doc", "proxies: []\n---\nother: " + flow},
		{"doc-indicator", "---\t{\"proxies\":" + flow + "}"},
		{"indented-document", "---\n  {\"proxies\":" + flow + "}"},
		{"indented-after-bom", "\uFEFF---\r\n  {\"proxies\":" + flow + "}"},
		{"anchor", "proxies: &list " + flow},
		{"anchor-values", "proxies: [" + strings.Repeat("&a,", 150_001) + "b]"},
		{"tag", "proxies: !!seq " + flow},
		{"unicode-breaks", "# comment\u0085proxies:\u2028" + strings.Repeat("- a\u2029", 150_001)},
		{"multiline-plain", "name: text\n  'apostrophe\nproxies: " + flow},
		{"multiline-block", "name: |\n  'text\nproxies: " + flow},
		{"apostrophe", "name: don't skip\nproxies: " + flow},
		{"in-flow", "proxies: [don't, " + flow + "]"},
		{"block", "proxies:\n" + strings.Repeat("  - a\n", 150_001)},
		{"tabs", "proxies:\r" + strings.Repeat("-\ta\r", 150_001)},
		{"empty", "proxies:\r\n" + strings.Repeat("-\r\n", 150_001)},
		{"lines", "proxies: []\n" + strings.Repeat("k: v\n", 300_000)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParseSubscription([]byte(tc.source), ir.SourceMeta{})
			if err == nil || err.Error() != "YAML structure too complex" || p.Meta.Format != "" || len(p.Nodes) != 0 || p.RejectedCount != 0 {
				t.Fatalf("format=%q nodes=%d rejected=%d err=%.120v", p.Meta.Format, len(p.Nodes), p.RejectedCount, err)
			}
		})
	}
}

func TestR48YAMLBoundary(t *testing.T) {
	for _, text := range []string{
		"other: [" + strings.Repeat("{},", 99_999) + "]",
		"other: [" + strings.Repeat("a,", 150_000) + "b]",
		"other:\n" + strings.Repeat("- a\n", 150_000),
		strings.Repeat("key: value\n", 300_000),
	} {
		if err := precheckYAML(t.Context(), []byte(text)); err != nil {
			t.Errorf("boundary %.10q: %v", text, err)
		}
	}
}

func TestR48YAMLScalars(t *testing.T) {
	text := strings.Repeat("[]{}{},,", 80_000)
	const node = "\nproxies: [{name: ok, type: trojan, server: proxy.example, port: 443, password: p}]"
	for _, prefix := range []string{
		"# " + text, "a: b # " + text, "a: plain " + text,
		"a: [ 'one''s " + text + "' ]", "a: {b: \"escaped\\\" " + text + "\"}",
		"a: 'first\n  " + text + "'", "a: |-\n  " + text, "a: >\n  " + text,
		"a:\n- |\n  " + text, "a:\n- test: |\n    " + text,
		"a: !!str '" + text + "'", "a: plain\n  " + text,
		"rules:\n  - DOMAIN," + strings.Repeat("x,", 160_000) + "DIRECT",
	} {
		p, err := ParseSubscription([]byte(prefix+node), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Name != "ok" {
			t.Errorf("prefix %.12q: nodes=%d error=%.120v", prefix, len(p.Nodes), err)
		}
	}
}

func TestR48YAMLCanceled(t *testing.T) {
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &cancelDuringParse{Context: parent, cancel: cancel}
	data := []byte("proxies: [" + strings.Repeat("{},", 1_000_000) + "{}]")
	if _, err := ParseSubscriptionContext(ctx, data, ir.SourceMeta{}); !errors.Is(err, context.Canceled) || ctx.checks > 70 {
		t.Fatalf("cancellation: %v after %d checks", err, ctx.checks)
	}
}

func TestR48YAMLLarge(t *testing.T) {
	data := []byte("proxies: [" + strings.Repeat("{},", 1_398_090) + "{}]")
	t.Run("single", func(t *testing.T) { parseLarge48(t, data, 1, "YAML structure too complex") })
	t.Run("four", func(t *testing.T) { parseLarge48(t, data, 4, "YAML structure too complex") })
	t.Run("base64", func(t *testing.T) {
		raw := []byte("proxies: [" + strings.Repeat("{},", 1_048_560) + "{}]")
		parseLarge48(t, base64.StdEncoding.AppendEncode(nil, raw), 1, "YAML structure too complex")
	})
	t.Run("block", func(t *testing.T) {
		parseLarge48(t, []byte("proxies:\n"+strings.Repeat("- a\n", (MaxSubscriptionSize-9)/4)), 4, "YAML structure too complex")
	})
	t.Run("valid", func(t *testing.T) {
		var b strings.Builder
		b.Grow(MaxSubscriptionSize)
		b.WriteString("proxies:\n")
		for i := range maxNodes {
			fmt.Fprintf(&b, "  - {name: n%d, type: trojan, server: proxy.example, port: 443, password: p}\n", i)
		}
		b.WriteString("rules:\n")
		for i := range 59_999 {
			fmt.Fprintf(&b, "  - DOMAIN-SUFFIX,host%d.my-subscription.example.com,DIRECT\n", i)
		}
		b.WriteString("  - MATCH,DIRECT\n")
		parseLarge48(t, []byte(b.String()), 4, "")
	})
}
