package engine

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestR42WeakGroupNumbers(t *testing.T) {
	for i, tc := range []struct {
		kind, key, raw string
		want           any
	}{
		{"url-test", "interval", "'010'", 8},
		{"url-test", "interval", "'0x10'", 16},
		{"url-test", "interval", "'0b101'", 5},
		{"url-test", "interval", "'1_000'", 1000},
		{"url-test", "interval", "-1", -1},
		{"url-test", "interval", "1.5", 1},
		{"url-test", "interval", "0.9", 300},
		{"select", "interval", "-1", -1},
		{"fallback", "timeout", "-1", -1},
		{"url-test", "timeout", "3000000000", 3000000000},
		{"url-test", "timeout", "'010'", 8},
		{"url-test", "tolerance", "'0x10'", 16},
		{"url-test", "tolerance", "100.5", 100},
		{"url-test", "tolerance", "-1", 65535},
		{"url-test", "tolerance", "65536", nil},
		{"url-test", "tolerance", "65537", 1},
		{"select", "max-failed-times", "3.5", 3},
		{"select", "max-failed-times", "-3.5", -3},
		{"select", "max-failed-times", "'010'", 8},
		{"select", "hidden", "-3", true},
	} {
		id := fmt.Sprintf("07-%s-%d", tc.key, i)
		src := chain40 + "type: " + tc.kind + ", " + tc.key + ": " + tc.raw + "}\n"
		inputR42(t, id, src, ir.TargetClash)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				out := intactR42(t, id, src, dnsOptions(target))
				g, entry := chainGroup40(t, out)
				if g[tc.key] != tc.want || fmt.Sprint(g["proxies"]) != "["+entry+"]" {
					t.Errorf("%s=%s: want %v, got %v", tc.key, tc.raw, tc.want, g)
				}
			})
		}
	}
}

func TestR42InvalidGroupFields(t *testing.T) {
	for i, opt := range []string{"hidden: 'true'", "lazy: 'true'", "disable-udp: 'false'", "empty-fallback: [DIRECT]", "empty-fallback: [usable]", "expected-status: 200.0", "tolerance: '65536'", "tolerance: '-1'", "interval: '08'", "timeout: 'do-not-print'", "max-failed-times: '3.5'", "include-all-proxies: 'true'"} {
		key, _, _ := strings.Cut(opt, ":")
		id := fmt.Sprintf("07-invalid-%d", i)
		src := chain40 + "type: url-test, " + opt + "}\n"
		probeR42(t, id+"-input", src, ir.TargetClash)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out, rep := convertR42(t, id, src, opts)
				if rep.InputNodes != 2 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit39" || !strings.Contains(rep.FilteredNodes[0].Reason, key) || strings.Contains(string(out.Body), "exit.example") {
					t.Errorf("invalid %s: %v", opt, rep.FilteredNodes)
				}
				for _, w := range [][]string{rep.Warnings, out.Meta.Warnings} {
					if len(w) != 1 || !strings.Contains(w[0], key) || !strings.Contains(w[0], "Exit39") || strings.Contains(w[0], "do-not-print") {
						t.Errorf("invalid diagnostic: %v", w)
					}
				}
				checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit39", key)
			})
		}
	}
}

func TestR42GroupContract(t *testing.T) {
	doc, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"单元素列表也不合法", "selector` 的 `default", "urltest` 的 `url", "domain_resolver.strategy", "interface-name", "routing-mark", "Stash 产物仅用 Mihomo"} {
		if !strings.Contains(string(doc), text) {
			t.Errorf("missing group contract %q", text)
		}
	}
	for _, tc := range []struct{ kind, key string }{
		{"selector", "url"}, {"selector", "tolerance"}, {"selector", "interval"}, {"urltest", "default"},
	} {
		src := detour40("Proxy", `{"type":"`+tc.kind+`","tag":"Proxy","outbounds":["Entry"],"`+tc.key+`":null}`)
		id := "09-" + tc.kind + "-" + tc.key
		probeR42(t, id+"-input", src, ir.TargetSingBox)
		opts := dnsOptions(ir.TargetSingBox)
		_, rep := convertR42(t, id, src, opts)
		if len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit" || !strings.Contains(rep.FilteredNodes[0].Reason, tc.key) {
			t.Errorf("wrong reason %s %v", id, rep.FilteredNodes)
		}
		checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit", tc.key)
	}
}

func TestR42BlockDetour(t *testing.T) {
	for _, tc := range []struct{ id, ref, groups string }{
		{"leaf", "blk", `{"type":"block","tag":"blk"}`},
		{"only", "Proxy", `{"type":"selector","tag":"Proxy","outbounds":["blk"]},{"type":"block","tag":"blk"}`},
	} {
		src := detour40(tc.ref, tc.groups)
		id := "09-block-" + tc.id
		inputR42(t, id, src, ir.TargetSingBox)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				out := intactR42(t, id, src, dnsOptions(target))
				if tc.id == "only" {
					g, _ := chainGroup40(t, out)
					if fmt.Sprint(g["proxies"]) != "[REJECT]" {
						t.Errorf("missing reject member: %v", g)
					}
					return
				}
				var doc struct{ Proxies []map[string]any }
				if err := yaml.Unmarshal(out.Body, &doc); err != nil {
					t.Fatal(err)
				}
				for _, p := range doc.Proxies {
					if p["server"] == "exit.example" && p["dialer-proxy"] == "REJECT" {
						return
					}
				}
				t.Error("missing REJECT detour")
			})
		}
	}
}
