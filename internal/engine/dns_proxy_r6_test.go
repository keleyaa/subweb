package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

func TestMihomoDNSRulesCaseInsensitive(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
		var want string
		for _, tag := range []string{"RULES", "Rules", "rules"} {
			input := fmt.Sprintf(`proxies:
  - {name: hk, type: trojan, server: hk.example, port: 443, password: fixture}
dns:
  nameserver: ["https://dns.example/dns-query#%s&h3=true"]
  proxy-server-nameserver: [223.5.5.5]
`, tag)
			if target == ir.TargetSingBox {
				input = isolateProxyDNS(input)
			}
			f := stubFetcher{input}
			opts := ir.ConversionOptions{Target: target, Preserve: true, StrictDNS: true, SourceURLs: []string{"https://feed.example/sub"}}
			out, err := New(f, ruleset.New(f, 8, 1<<20, 0)).Convert(t.Context(), opts)
			if err != nil {
				t.Errorf("%s #%s: %v", target, tag, err)
				continue
			}
			if tag == "RULES" {
				want = string(out.Body)
			} else if string(out.Body) != want {
				t.Errorf("%s #%s differed from #RULES", target, tag)
			}
		}
	}
}

func TestMihomoDNSProxySelectorAcrossTargets(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
		for _, tag := range []string{"PROXY", "Proxy", "proxy"} {
			t.Run(string(target)+"/"+tag, func(t *testing.T) {
				input := fmt.Sprintf(`proxies:
  - {name: hk, type: trojan, server: hk.example, port: 443, password: fixture}
  - {name: jp, type: trojan, server: jp.example, port: 443, password: fixture}
dns:
  nameserver: ["https://dns.example/dns-query#%s"]
  proxy-server-nameserver: [223.5.5.5]
`, tag)
				if target == ir.TargetSingBox {
					input = isolateProxyDNS(input)
				}
				f := stubFetcher{input}
				opts := ir.ConversionOptions{Target: target, Preserve: true, StrictDNS: tag == "PROXY", SourceURLs: []string{"https://feed.example/sub"}}
				out, err := New(f, ruleset.New(f, 8, 1<<20, 0)).Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				var members []string
				if target == ir.TargetSingBox {
					var cfg struct {
						DNS struct {
							Servers []struct{ Server, Detour string }
						}
						Outbounds []struct {
							Tag, Type string
							Outbounds []string
						}
					}
					if err := json.Unmarshal(out.Body, &cfg); err != nil {
						t.Fatal(err)
					}
					var detour string
					for _, s := range cfg.DNS.Servers {
						if s.Server == "dns.example" {
							detour = s.Detour
						}
					}
					if detour != "proxy" {
						t.Fatalf("detour = %q", detour)
					}
					for _, g := range cfg.Outbounds {
						if g.Tag == detour && g.Type == "selector" {
							members = g.Outbounds
						}
					}
				} else {
					var cfg struct {
						DNS    struct{ Nameserver []string }
						Groups []struct {
							Name, Type string
							Proxies    []string
						} `yaml:"proxy-groups"`
					}
					if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
						t.Fatal(err)
					}
					if !slices.Contains(cfg.DNS.Nameserver, "https://dns.example/dns-query#PROXY") {
						t.Fatalf("nameserver = %v", cfg.DNS.Nameserver)
					}
					for _, g := range cfg.Groups {
						if g.Name == "PROXY" && g.Type == "select" {
							members = g.Proxies
						}
					}
				}
				if !slices.Equal(members, []string{"hk", "jp"}) {
					t.Fatalf("selector members = %v", members)
				}
			})
		}
	}
}
