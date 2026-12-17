package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

// TestR39Fixture exercises synthetic, redistributable examples. Setting
// SUBWEB_R39_DUMP writes the generated configurations and diagnostics for
// the offline real-kernel replay alongside the rest of the R39 corpus.
func TestR39Fixture(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("testdata", "r39", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	first, second := read("chains.yaml"), read("source-two.yaml")
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox} {
		t.Run(string(target), func(t *testing.T) {
			f := dialerFetcher{"https://one.example/sub": first, "https://two.example/sub": second}
			e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
			opts := ir.ConversionOptions{Target: target, SourceURLs: []string{"https://one.example/sub", "https://two.example/sub"}, Preserve: true, Sort: true, AppendType: true}
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			diag, err := e.Inspect(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			dumpR39(t, "01-fixture", target, out, diag)
			warnings := strings.Join(out.Meta.Warnings, " ")
			if !strings.Contains(warnings, "Broken39") || !strings.Contains(warnings, "dialer-proxy") || !strings.Contains(string(diag.Body), "Broken39") {
				t.Errorf("broken dependency not named: %s", warnings)
			}
			if target == ir.TargetClash || target == ir.TargetStash || target == ir.TargetClashR {
				// Use a map for hyphenated dialer-proxy keys.
				var doc map[string]any
				if err := yaml.Unmarshal(out.Body, &doc); err != nil {
					t.Fatal(err)
				}
				if target == ir.TargetClashR && (strings.Contains(string(out.Body), "rule-set:missing39") || !out.Meta.DNSRuleSetDropped) {
					t.Error("ClashR dangling rule-set")
				}
				if target == ir.TargetClash || target == ir.TargetStash {
					groups, ok := doc["proxy-groups"].([]any)
					if !ok {
						t.Fatal("missing groups")
					}
					owners := map[string][]string{}
					for _, v := range groups {
						g := v.(map[string]any)
						name, _ := g["name"].(string)
						for _, m := range g["proxies"].([]any) {
							owners[name] = append(owners[name], m.(string))
						}
					}
					proxies := doc["proxies"].([]any)
					refs := map[string]string{}
					nodes := map[string]string{}
					for _, v := range proxies {
						p := v.(map[string]any)
						name, _ := p["name"].(string)
						host, _ := p["server"].(string)
						nodes[host] = name
						if d, ok := p["dialer-proxy"].(string); ok {
							refs[host] = d
						}
					}
					one, two := refs["group-chain.example"], refs["second-exit.example"]
					if one == "" || two == "" || one == two || nodes["entry.example"] == "" || nodes["second-entry.example"] == "" || !slices.Contains(owners[one], nodes["entry.example"]) || !slices.Contains(owners[two], nodes["second-entry.example"]) {
						t.Errorf("group refs crossed sources: %v %v %v", refs, owners, nodes)
					}
					if target == ir.TargetClash && refs["node-chain.example"] != nodes["entry.example"] {
						t.Error("node reference lost after renaming")
					}
					if target == ir.TargetStash && !strings.Contains(warnings, "NodeChain39") {
						t.Error("Stash node loss not named")
					}
				}
			} else {
				var doc map[string]any
				if err := json.Unmarshal(out.Body, &doc); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(warnings, "GroupChain39") {
					t.Error("sing-box group loss not named")
				}
			}
			opts.StrictDNS = true
			_, err = e.Convert(t.Context(), opts)
			var ce Error
			if !errors.As(err, &ce) || ce.Status != 422 {
				t.Errorf("strict must reject synthetic losses: %v", err)
			}
		})
	}
}
