package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

func checkDNSApproximation(t *testing.T, e *Engine, opts ir.ConversionOptions, want bool) {
	t.Helper()
	result, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var report inspect.Report
	if err := json.Unmarshal(result.Body, &report); err != nil {
		t.Fatal(err)
	}
	if (report.DNSStatus == "dns_group_approximated") != want || (want && len(report.Warnings) == 0) {
		t.Errorf("status=%s warnings=%v, want approximation=%t", report.DNSStatus, report.Warnings, want)
	}
	opts.StrictDNS = true
	_, err = e.Convert(t.Context(), opts)
	if !want {
		if err != nil {
			t.Errorf("strict conversion rejected preserved detour: %v", err)
		}
		return
	}
	var failure Error
	if !errors.As(err, &failure) || failure.Status != http.StatusUnprocessableEntity || failure.Code != "dns_incompatible" {
		t.Errorf("expected strict DNS rejection, got %v", err)
	}
}

func TestDNSDetourMemberEncoding(t *testing.T) {
	for _, name := range []string{"HK & TW", "line=one", "plain"} {
		for _, ref := range []struct{ kind, group, fragment string }{
			{"member", "G1", "G1"},
			{"node", "G1", name},
			{"group", name, name},
		} {
			node := name
			if ref.kind == "group" {
				node = "plain-member"
			}
			f := stubFetcher{fmt.Sprintf(`proxies:
  - {name: %q, type: trojan, server: node.example, port: 443, password: fixture}
proxy-groups:
  - {name: %q, type: select, proxies: [%q]}
dns:
  nameserver: ["https://dns.example/dns-query#%s"]
  proxy-server-nameserver: [223.5.5.5]
`, node, ref.group, node, ref.fragment)}
			for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash} {
				e := dnsFixtureEngine(f.body)
				if target == ir.TargetSingBox {
					e = dnsFixtureEngine(isolateProxyDNS(f.body))
				}
				t.Run(ref.kind+"/"+name+"/"+string(target), func(t *testing.T) {
					opts := ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}}
					out, err := e.Convert(t.Context(), opts)
					if err != nil {
						t.Fatal(err)
					}
					drop := target != ir.TargetSingBox && strings.ContainsAny(name, "&=")
					if target == ir.TargetSingBox {
						var cfg struct {
							DNS struct {
								Servers []struct{ Server, Detour string }
							}
						}
						if err := json.Unmarshal(out.Body, &cfg); err != nil {
							t.Fatal(err)
						}
						var got string
						for _, server := range cfg.DNS.Servers {
							if server.Server == "dns.example" {
								got = server.Detour
							}
						}
						if got != node {
							t.Errorf("detour=%q, want %q", got, node)
						}
					} else {
						var cfg struct{ DNS struct{ Nameserver []string } }
						if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
							t.Fatal(err)
						}
						want := "https://dns.example/dns-query"
						if !drop {
							want += "#" + node
						}
						if len(cfg.DNS.Nameserver) != 1 || cfg.DNS.Nameserver[0] != want {
							t.Errorf("nameservers=%v, want %q", cfg.DNS.Nameserver, want)
						}
					}
					if out.DNSGroupApproximated != drop {
						t.Errorf("approximation=%t want %t", out.DNSGroupApproximated, drop)
					}
					checkDNSApproximation(t, e, opts, drop)
				})
			}
		}
	}
}

func TestClashRDNSFragments(t *testing.T) {
	for _, tc := range []struct {
		fragment string
		lossy    bool
	}{
		{"", false},
		{"#DIRECT", false},
		{"#Direct", false},
		{"#direct", false},
		{"#%44IRECT", false},
		{"#G1", true},
		{"#node", true},
		{"#G1&h3=true", true},
		{"#RULES", true},
		{"#h3=true", true},
		{"#DIRECT&h3=true", true},
		{"#DIRECT&ecs=192.0.2.0/24", true},
	} {
		t.Run(tc.fragment, func(t *testing.T) {
			f := stubFetcher{fmt.Sprintf(`proxies:
  - {name: node, type: trojan, server: node.example, port: 443, password: fixture}
proxy-groups:
  - {name: G1, type: select, proxies: [node]}
dns:
  nameserver: ["https://dns.example/dns-query%s"]
`, tc.fragment)}
			e := New(f, ruleset.New(f, 8, 1<<20, 0))
			opts := ir.ConversionOptions{Target: ir.TargetClashR, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}}
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct{ DNS struct{ Nameserver []string } }
			if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			if len(cfg.DNS.Nameserver) != 1 || cfg.DNS.Nameserver[0] != "https://dns.example/dns-query" {
				t.Errorf("nameservers=%v", cfg.DNS.Nameserver)
			}
			if out.DNSGroupApproximated != tc.lossy {
				t.Errorf("approximation=%t want %t", out.DNSGroupApproximated, tc.lossy)
			}
			checkDNSApproximation(t, e, opts, tc.lossy)
		})
	}
}

func TestDNSGroupSurvivingLeaves(t *testing.T) {
	const mihomo = `proxies:
  - {name: n1, type: trojan, server: one.example, port: 443, password: fixture}
  - {name: n2, type: trojan, server: two.example, port: 443, password: fixture}
  - {name: other, type: trojan, server: other.example, port: 443, password: fixture}
proxy-groups:
  - {name: proxy, type: select, proxies: [auto]}
  - {name: auto, type: url-test, proxies: [n1, n2]}
dns:
  enable: true
  nameserver: [192.0.2.53, "https://dns.example/dns-query#proxy"]
  proxy-server-nameserver: [223.5.5.5]
`
	const singbox = `{"outbounds":[
		{"type":"selector","tag":"proxy","outbounds":["auto"]},
		{"type":"urltest","tag":"auto","outbounds":["n1","n2"]},
		{"type":"trojan","tag":"n1","server":"one.example","server_port":443,"password":"fixture"},
		{"type":"trojan","tag":"n2","server":"two.example","server_port":443,"password":"fixture"},
		{"type":"trojan","tag":"other","server":"other.example","server_port":443,"password":"fixture"}
	],"dns":{"servers":[{"type":"https","tag":"remote","server":"dns.example","detour":"proxy"}],"final":"remote"}}`
	for source, input := range map[string]string{
		"mihomo":        mihomo,
		"url-test":      strings.Replace(mihomo, "#proxy", "#auto", 1),
		"overlap":       strings.Replace(mihomo, "[auto]", "[n1, auto, auto]", 1),
		"singbox":       singbox,
		"singbox-three": strings.Replace(singbox, `"tag":"auto","outbounds":["n1","n2"]`, `"tag":"auto","outbounds":["mid"]},{"type":"selector","tag":"mid","outbounds":["n1","n2"]`, 1),
		"urltest":       strings.Replace(singbox, `"detour":"proxy"`, `"detour":"auto"`, 1),
	} {
		f := stubFetcher{input}
		e := New(f, ruleset.New(f, 8, 1<<20, 0))
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
			for _, exclude := range []string{"", "^n2$", "^n[12]$"} {
				t.Run(source+"/"+string(target)+"/"+exclude, func(t *testing.T) {
					opts := ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}, Exclude: exclude}
					out, err := e.Convert(t.Context(), opts)
					if err != nil {
						t.Fatal(err)
					}
					tag, members := renderedDNSGroup(t, out.Body, target, "dns.example")
					if (source == "mihomo" || source == "overlap") && exclude != "^n[12]$" {
						// Follow both levels. Flattening a pristine URL test
						// discards its probe and is no longer acceptable.
						want := []string{"auto"}
						if source == "overlap" {
							want = []string{"n1", "auto"}
						}
						if tag != "proxy" || !slices.Equal(members, want) {
							t.Fatalf("detour=%q members=%v want %v", tag, members, want)
						}
						if exclude == "" {
							auto := group46(t, out, target, "auto")
							kind, key, interval := "url-test", "proxies", "300"
							if target == ir.TargetSingBox {
								kind, key, interval = "urltest", "outbounds", "300s"
							}
							if auto["type"] != kind || fmt.Sprint(auto[key]) != "[n1 n2]" || fmt.Sprint(auto["interval"]) != interval || len(out.Meta.Warnings) != 0 {
								t.Fatalf("probe, members or interval changed: %v warnings=%v", auto, out.Meta.Warnings)
							}
						} else {
							assertSelector46(t, out, target, "auto", "n1", "")
							if len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], "重建") {
								t.Fatalf("expected one warning for the lost probe: %v", out.Meta.Warnings)
							}
						}
						checkDNSApproximation(t, e, opts, exclude != "")
						return
					}
					warning := "主组"
					switch exclude {
					case "":
						warning = "重建"
						if !slices.Equal(members, []string{"n1", "n2"}) {
							t.Errorf("detour=%q members=%v, want source leaves", tag, members)
						}
					case "^n2$":
						warning = "唯一"
						if tag != "n1" {
							t.Errorf("detour=%q, want n1", tag)
						}
					default:
						if !slices.Contains(members, "other") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "主组") {
							t.Errorf("missing primary fallback: %q %v %v", tag, members, out.Meta.Warnings)
						}
					}
					if source == "urltest" && exclude == "" {
						assertURLTest45(t, out, target, tag)
						if tag != "auto" || out.DNSGroupApproximated {
							t.Fatalf("intact urltest marked lossy: %s %v", tag, out.Meta.Warnings)
						}
						if target == ir.TargetSingBox {
							if !out.DNSPoolApproximated || len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], "引导解析器") {
								t.Fatalf("missing dependent final warning: %v", out.Meta.Warnings)
							}
							checkR40Strict(t, e, opts, "dns_incompatible")
						} else {
							if len(out.Meta.Warnings) != 0 {
								t.Fatalf("unexpected warning: %v", out.Meta.Warnings)
							}
							checkDNSApproximation(t, e, opts, false)
						}
						return
					}
					if source == "url-test" && exclude == "" {
						if target == ir.TargetClash {
							g, _ := nativeGroup45(t, out)
							if g["type"] != "url-test" || g["interval"] != 300 {
								t.Errorf("native URL test was degraded: %v", g)
							}
						}
						if len(out.Meta.Warnings) != 0 || tag != "auto" {
							t.Errorf("intact url-test detour=%s warnings=%v", tag, out.Meta.Warnings)
						}
						checkDNSApproximation(t, e, opts, false)
						return
					}
					warnings := out.Meta.Warnings
					if target == ir.TargetSingBox && strings.HasPrefix(input, "{") {
						if len(warnings) != 2 || !out.DNSPoolApproximated || !strings.Contains(warnings[0], "引导解析器") {
							t.Fatalf("missing dependent final warning: %v", warnings)
						}
						warnings = warnings[1:]
					}
					if len(warnings) != 1 || !strings.Contains(warnings[0], warning) {
						t.Errorf("want one %q group warning, got %v", warning, warnings)
					}
					checkDNSApproximation(t, e, opts, true)
				})
			}
		}
	}
}
