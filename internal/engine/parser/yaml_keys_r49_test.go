package parser

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const duplicateYAMLError = "invalid YAML: duplicate mapping key"

func TestR49YAMLDuplicateBudget(t *testing.T) {
	for _, tc := range []struct {
		name             string
		n, size, workers int
		encoded          bool
	}{
		{"n500", 500, 3025, 1, false},
		{"n1000", 1000, 6025, 1, false},
		{"n2000", 2000, 12025, 1, false},
		{"base64", 1500, 12034, 1, true},
		{"base64-four", 1500, 12034, 4, true},
		{"remote", 8000, 48025, 1, false},
		{"remote-four", 8000, 48025, 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("proxies: []\nmap: {\n" + strings.Repeat(" a: 1,", tc.n) + " b: 2}")
			if tc.encoded {
				data = base64.RawURLEncoding.AppendEncode(nil, data)
			}
			if len(data) != tc.size {
				t.Fatalf("fixture size=%d, want %d", len(data), tc.size)
			}
			checkParseBudget(t, data, tc.workers, duplicateYAMLError)
		})
	}
}

func TestR49YAMLKeys(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"root", "proxies: []\n'proxies': []"},
		{"proxy", "proxies: [{name: n, type: trojan, password: p, password: q}]"},
		{"dns", "dns: {nameserver: [], nameserver: []}"},
		{"policy", "dns:\n  nameserver-policy:\n    private.example: a\n    'private.example': b"},
		{"proxy policy", "dns: {proxy-server-nameserver-policy: {a: x, a: y}}"},
		{"hosts", "hosts: {private.example: a, \"private\\u002eexample\": b}"},
		{"rules", "proxies: []\nrules: [{nested: [{a: 1, a: 2}]}]"},
		{"explicit", "proxies: []\n? 'quoted key'\n: first\nquoted key: second"},
		{"mixed tags", "proxies: []\nmetadata: {1: a, '1': b}"},
		{"merge", "defaults: &d {a: 1}\nproxies: []\nmap: {<<: *d, <<: *d}"},
		{"anchor", "proxies: []\ndefaults: &d {a: 1, a: 2}\nmap: {<<: *d}"},
		{"BOM repaired", "proxies: []\nhosts:\n  \uFEFFa: first\n  a: second"},
		{"BOM raw only", "proxies: []\nhosts:\n  \uFEFFa: first\n  \"\\uFEFFa\": second"},
		{"BOM original", "proxies: []\nnote: |-\n  \uFEFFtext\nmap: {a: 1, a: 2}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.body)
			for _, data := range [][]byte{raw, base64.StdEncoding.AppendEncode(nil, raw)} {
				p, err := ParseSubscriptionContext(t.Context(), data, ir.SourceMeta{})
				if err == nil || err.Error() != duplicateYAMLError || p.Meta.Format != "" || len(p.Nodes) != 0 {
					t.Errorf("format=%q nodes=%d err=%.100v", p.Meta.Format, len(p.Nodes), err)
				}
			}
		})
	}
}

func TestR49YAMLMergeOverride(t *testing.T) {
	const body = `defaults: &d {name: default, type: trojan, server: proxy.example, port: 443, password: p}
proxies:
  - {<<: *d, name: one}
  - <<: *d
    ? 'name'
    : two
other: {name: three}
`
	// Exercise the exact byte limit as well as the near-limit 5,000-node R48 fixture.
	data := body + "#" + strings.Repeat("x", MaxSubscriptionSize-len(body)-1)
	p, err := ParseSubscription([]byte(data), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 2 || p.Nodes[0].Name != "one" || p.Nodes[1].Name != "two" || p.RejectedCount != 0 {
		t.Fatalf("merge or explicit key not preserved: nodes=%d rejected=%d err=%v", len(p.Nodes), p.RejectedCount, err)
	}
}

func TestR49YAMLComplexKeys(t *testing.T) {
	for _, key := range []string{"[a, b]", "{a: 1}", "*sequence"} {
		data := []byte("proxies: []\nlist: &sequence [a, b]\n? " + key + "\n: 1")
		if _, err := ParseSubscription(data, ir.SourceMeta{}); err == nil || err.Error() != "invalid YAML: unsupported complex mapping key" {
			t.Errorf("complex key %q: %.100v", key, err)
		}
	}
}
