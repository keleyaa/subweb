package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

const dnsFragmentSource = `proxies:
  - {name: "My Node", type: trojan, server: one.example, port: 443, password: fixture}
  - {name: n2, type: trojan, server: two.example, port: 443, password: fixture}
proxy-groups:
  - {name: "🚀 节点选择", type: select, proxies: ["My Node", n2]}
dns:
  enable: true
  nameserver: [%s]
`

// isolateProxyDNS keeps group-detour fixtures focused on their tested behavior.
// R40-04 covers a proxy-dependent main resolver with and without a proxy pool.
// Give these group-only fixtures an independent main resolver as well.
func isolateProxyDNS(source string) string {
	if !strings.Contains(source, "proxy-server-nameserver:") {
		source = strings.Replace(source, "\ndns:\n", "\ndns:\n  proxy-server-nameserver: [223.5.5.5]\n", 1)
	}
	return strings.Replace(source, "\n  nameserver: [", "\n  nameserver: [192.0.2.53, ", 1)
}

func dnsFixtureEngine(source string) *Engine {
	f := stubFetcher{source}
	return New(f, ruleset.New(f, 8, 1<<20, 0))
}

func dnsOptions(target ir.Target) ir.ConversionOptions {
	return ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}}
}

func TestDNSFragmentTargets(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetClashR} {
		t.Run(string(target), func(t *testing.T) {
			for _, tag := range []string{"My Node", "🚀 节点选择", url.PathEscape("🚀 节点选择")} {
				source := fmt.Sprintf(dnsFragmentSource, `"https://dns.example/dns-query#`+tag+`"`)
				if target == ir.TargetSingBox {
					source = isolateProxyDNS(source)
				}
				e := dnsFixtureEngine(source)
				opts := dnsOptions(target)
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatalf("%q: %v", tag, err)
				}
				if target == ir.TargetClashR {
					var cfg struct{ DNS struct{ Nameserver []string } }
					if err := yaml.Unmarshal(out.Body, &cfg); err != nil || !slices.Equal(cfg.DNS.Nameserver, []string{"https://dns.example/dns-query"}) {
						t.Errorf("%q: nameserver=%v err=%v", tag, cfg.DNS.Nameserver, err)
					}
				} else {
					got, members := renderedDNSGroup(t, out.Body, target, "dns.example")
					if tag == "My Node" {
						if got != tag {
							t.Errorf("node detour=%q, want %q", got, tag)
						}
					} else if !slices.Equal(members, []string{"My Node", "n2"}) {
						t.Errorf("%q: detour=%q members=%v", tag, got, members)
					}
				}
				lossy := target == ir.TargetClashR || tag != "My Node"
				if out.DNSGroupApproximated != lossy {
					t.Errorf("approximation=%t want %t", out.DNSGroupApproximated, lossy)
				}
				checkDNSApproximation(t, e, opts, lossy)
			}
		})
	}
}

func TestClashRDNSRepeatedFragments(t *testing.T) {
	for _, tc := range []struct {
		first, second string
		lossy         bool
	}{
		{"#DIRECT", "#direct", false},
		{"#DIRECT", "#DIRECT&ecs=192.0.2.0/24", true},
		{"#DIRECT&ecs=192.0.2.0/24", "#DIRECT", true},
		{"", "#ecs=192.0.2.0/24", true},
	} {
		t.Run(tc.first+"+"+tc.second, func(t *testing.T) {
			const resolver = "https://dns.example/dns-query"
			source := fmt.Sprintf(dnsFragmentSource, fmt.Sprintf("%q, %q", resolver+tc.first, resolver+tc.second))
			e := dnsFixtureEngine(source)
			opts := dnsOptions(ir.TargetClashR)
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct{ DNS struct{ Nameserver []string } }
			if err := yaml.Unmarshal(out.Body, &cfg); err != nil || !slices.Equal(cfg.DNS.Nameserver, []string{resolver}) {
				t.Errorf("nameservers=%v err=%v", cfg.DNS.Nameserver, err)
			}
			checkDNSApproximation(t, e, opts, tc.lossy)
		})
	}
}

func TestSingBoxDNSDirectSelector(t *testing.T) {
	for _, tc := range []struct {
		kind, tag, extra, groupExtra string
		lossy                        bool
	}{
		{"selector", "direct", "", "", false},
		{"selector", "d", "", "", false},
		{"selector", "d", "", `,"default":"d"`, false},
		{"selector", "d", `,"override_address":"other.example"`, "", true},
		{"selector", "direct", `,"bind_interface":"en0"`, "", true},
		{"selector", "d", "", `,"interrupt_exist_connections":true`, true},
		{"urltest", "d", "", "", true},
	} {
		e := dnsFixtureEngine(fmt.Sprintf(`{"outbounds":[
			{"type":%q,"tag":"proxy","outbounds":[%q]%s},
			{"type":"direct","tag":%q%s},
			{"type":"trojan","tag":"n1","server":"one.example","server_port":443,"password":"x"}
		],"dns":{"servers":[{"type":"https","tag":"remote","server":"dns.example","detour":"proxy"}],"final":"remote"}}`, tc.kind, tc.tag, tc.groupExtra, tc.tag, tc.extra))
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetClashR} {
			t.Run(tc.kind+"/"+tc.tag+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out, err := e.Convert(t.Context(), opts)
				// R44 preserves a supported binding instead of collapsing it
				// to DIRECT. An invalid control must not open a direct path.
				if tc.extra != "" && target != ir.TargetClashR {
					if strings.Contains(tc.extra, "bind_interface") {
						if err != nil || len(out.Meta.Warnings) != 0 || out.DNSGroupApproximated {
							t.Fatalf("binding lost: %v %v", err, out.Meta.Warnings)
						}
						checkControl44(t, out, target, "dns.example", "direct", "en0", false, false)
						checkDNSApproximation(t, e, opts, false)
					} else {
						if target == ir.TargetSingBox {
							checkR40Error(t, err, 422, "dns_incompatible", "override_address")
						} else if err != nil || !out.DNSPoolApproximated || len(out.Meta.Warnings) != 1 ||
							!strings.Contains(out.Meta.Warnings[0], "override_address") || !strings.Contains(string(out.Body), "https://dns.example/dns-query#REJECT") {
							t.Fatalf("bad control not rejected: %v %v", err, out.Meta.Warnings)
						}
						checkR40Strict(t, e, opts, "dns_incompatible")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				wantLoss := tc.lossy
				// R45 preserves the URL test, explicit default and connection
				// options on the referenced group. Follow its direct member.
				if tc.groupExtra != "" || tc.kind == "urltest" {
					interrupt := strings.Contains(tc.groupExtra, "interrupt_exist_connections")
					loss := target == ir.TargetClashR || interrupt && target != ir.TargetSingBox
					if out.DNSGroupApproximated != loss || (len(out.Meta.Warnings) > 0) != loss {
						t.Errorf("loss=%t warnings=%v", loss, out.Meta.Warnings)
					}
					checkDNSApproximation(t, e, opts, loss)
					if target != ir.TargetClashR {
						tag, members := renderedDNSGroup(t, out.Body, target, "dns.example")
						want := "DIRECT"
						if target == ir.TargetSingBox {
							want = "direct"
						}
						if tag != "proxy" || !slices.Equal(members, []string{want}) {
							t.Fatalf("lost default direct %s %v", tag, members)
						}
						if tc.kind == "urltest" {
							assertURLTest45(t, out, target, tag)
						} else if target == ir.TargetSingBox {
							var doc struct {
								Outbounds []struct {
									Tag, Default string
									Interrupt    bool `json:"interrupt_exist_connections"`
								}
							}
							if err := json.Unmarshal(out.Body, &doc); err != nil {
								t.Fatal(err)
							}
							for _, ob := range doc.Outbounds {
								if ob.Tag == tag && (ob.Interrupt != interrupt || !interrupt && ob.Default != want) {
									t.Errorf("lost selector options: %v", ob)
								}
							}
						} else if !interrupt {
							g, _ := nativeGroup45(t, out)
							if g["default-selected"] != want {
								t.Errorf("lost default: %v", g)
							}
						}
						return
					}
					wantLoss = loss
				}
				if out.DNSGroupApproximated != wantLoss || (len(out.Meta.Warnings) > 0) != wantLoss {
					t.Errorf("expected lossy=%t, got approximation=%t warnings=%v", wantLoss, out.DNSGroupApproximated, out.Meta.Warnings)
				}
				if tc.extra != "" && (len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], "DNS 出站标记")) {
					t.Errorf("missing custom direct warning: %v", out.Meta.Warnings)
				}
				if target == ir.TargetSingBox {
					var cfg struct {
						DNS struct {
							Servers []struct{ Tag, Server, Detour string }
						}
					}
					if err := json.Unmarshal(out.Body, &cfg); err != nil {
						t.Fatal(err)
					}
					found := false
					for _, server := range cfg.DNS.Servers {
						if server.Tag == "dns-source-final" && server.Server == "dns.example" && server.Detour == "" {
							found = true
						}
					}
					if !found {
						t.Fatal("expected direct final DNS transport")
					}
				} else {
					var cfg struct{ DNS struct{ Nameserver []string } }
					want := "https://dns.example/dns-query"
					if target != ir.TargetClashR {
						want += "#DIRECT"
					}
					if err := yaml.Unmarshal(out.Body, &cfg); err != nil || !slices.Equal(cfg.DNS.Nameserver, []string{want}) {
						t.Errorf("nameserver=%v err=%v", cfg.DNS.Nameserver, err)
					}
				}
				checkDNSApproximation(t, e, opts, wantLoss)
			})
		}
	}
}

func TestNestedDNSGroupGraph(t *testing.T) {
	const source = `proxies:
  - {name: n1, type: trojan, server: one.example, port: 443, password: x}
  - {name: n2, type: trojan, server: two.example, port: 443, password: x}
  - {name: other, type: trojan, server: three.example, port: 443, password: x}
proxy-groups:
%sdns:
  enable: true
  nameserver: ["https://dns.example/dns-query#root"]
`
	for _, tc := range []struct {
		name    string
		groups  []string
		want    []string
		warning string
	}{
		{"two", []string{"g1", "n1, n2"}, []string{"n1", "n2"}, "重建"},
		{"three", []string{"g1", "g2", "n1, n2"}, []string{"n1", "n2"}, "重建"},
		{"diamond", []string{"g1, g2", "g3, n1", "g3, n2", "n2"}, []string{"n2", "n1"}, "重建"},
		{"cycle with leaf", []string{"g1", "g2", "g1, root, n1"}, []string{"n1"}, "唯一"},
		{"empty cycle", []string{"g1", "g2", "g1"}, nil, "没有可用成员"},
		{"depth bound", []string{"g1", "g2", "g3", "g4", "g5", "g6", "g7", "n2"}, []string{"n2"}, "唯一"},
		{"over bound", []string{"g1", "g2", "g3", "g4", "g5", "g6", "g7", "g8", "n2"}, nil, "深度"},
		{"shorter path", []string{"g1, g7", "g2", "g3", "g4", "g5", "g6", "g7", "g8", "n2"}, []string{"n2"}, "唯一"},
	} {
		var groups strings.Builder
		for i, members := range tc.groups {
			name := fmt.Sprintf("g%d", i)
			if i == 0 {
				name = "root"
			}
			fmt.Fprintf(&groups, "  - {name: %s, type: select, proxies: [%s]}\n", name, members)
		}
		e := dnsFixtureEngine(isolateProxyDNS(fmt.Sprintf(source, groups.String())))
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				tag, members := renderedDNSGroup(t, out.Body, target, "dns.example")
				switch len(tc.want) {
				case 0:
					if !slices.Contains(members, "other") {
						t.Errorf("expected primary, got %q %v", tag, members)
					}
				case 1:
					if tag != tc.want[0] {
						t.Errorf("detour=%q want %q", tag, tc.want[0])
					}
				default:
					if !slices.Equal(members, tc.want) {
						t.Errorf("members=%v want %v", members, tc.want)
					}
				}
				if len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], tc.warning) {
					t.Errorf("expected %q warning, got %v", tc.warning, out.Meta.Warnings)
				}
				checkDNSApproximation(t, e, opts, true)
			})
		}
	}
}

func TestRawDNSFragmentOptions(t *testing.T) {
	for _, tc := range []struct {
		fragment, want string
		lossy          bool
	}{
		{"HK%20%26%20TW", "", true},
		{"line%3Done", "", true},
		{"h3=true", "#h3=true", false},
		{"G1&h3=true", "#n2&h3=true", false},
		{"ecs=192.0.2.0/24", "#ecs=192.0.2.0/24", false},
		{"G2&h3=true", "#h3=true", true},
		{"HK & TW&h3=true", "#h3=true", true},
		{"line=one&h3=true", "#h3=true", true},
		{"HK&TW=one&h3=true", "#h3=true", true},
		{"h3=true&HK%20%26%20TW", "#h3=true", true},
		{"h3=true&US & JP&ecs=192.0.2.0/24", "#h3=true&ecs=192.0.2.0/24", true},
		{"custom=two&line%3Done&h3=true", "#custom=two&h3=true", true},
		{"custom=two&n2&h3=true", "#custom=two&n2&h3=true", false},
	} {
		f := fmt.Sprintf(`proxies:
  - {name: "HK & TW", type: trojan, server: one.example, port: 443, password: x}
  - {name: "line=one", type: trojan, server: two.example, port: 443, password: x}
  - {name: n2, type: trojan, server: three.example, port: 443, password: x}
  - {name: "h3=true", type: trojan, server: four.example, port: 443, password: x}
  - {name: "ecs=192.0.2.0/24", type: trojan, server: five.example, port: 443, password: x}
  - {name: "HK&TW=one", type: trojan, server: six.example, port: 443, password: x}
proxy-groups:
  - {name: G1, type: select, proxies: [n2]}
  - {name: G2, type: select, proxies: ["HK & TW"]}
  - {name: "US & JP", type: select, proxies: [n2]}
dns:
  nameserver: ["https://dns.example/dns-query#%s", "223.5.5.5"]
`, tc.fragment)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(tc.fragment+"/"+string(target), func(t *testing.T) {
				e := dnsFixtureEngine(f)
				opts := dnsOptions(target)
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				var cfg struct{ DNS struct{ Nameserver []string } }
				if err := yaml.Unmarshal(out.Body, &cfg); err != nil || !slices.Equal(cfg.DNS.Nameserver, []string{"https://dns.example/dns-query" + tc.want, "223.5.5.5"}) {
					t.Fatalf("nameserver=%v err=%v", cfg.DNS.Nameserver, err)
				}
				checkDNSApproximation(t, e, opts, tc.lossy)
			})
		}
	}
}

func TestMihomoDNSLiteralWithH3(t *testing.T) {
	for _, name := range []string{"HK & TW", "line=one", "HK&TW=one"} {
		for _, fragment := range []string{name + "&h3=true", "h3=true&" + name} {
			source := fmt.Sprintf(dnsFragmentSource, `"https://dns.example/dns-query#`+fragment+`"`)
			e := dnsFixtureEngine(isolateProxyDNS(strings.ReplaceAll(source, "My Node", name)))
			opts := dnsOptions(ir.TargetSingBox)
			opts.StrictDNS = true
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Errorf("%q: %v", fragment, err)
				continue
			}
			var cfg struct {
				DNS struct {
					Servers []struct{ Server, Type, Detour string }
				}
			}
			if err := json.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, server := range cfg.DNS.Servers {
				if server.Server == "dns.example" && server.Type == "h3" && server.Detour == name {
					found = true
				}
			}
			if !found {
				t.Errorf("%q: expected h3 resolver via %q", fragment, name)
			}
		}
	}
}

func TestNativeDirectDNSFragment(t *testing.T) {
	source := fmt.Sprintf(dnsFragmentSource, `"223.5.5.5"`) + `  direct-nameserver: ["https://dns.example/dns-query#line=one"]`
	e := dnsFixtureEngine(strings.ReplaceAll(source, "My Node", "line=one"))
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		opts := dnsOptions(target)
		out, err := e.Convert(t.Context(), opts)
		if err != nil || !out.DNSGroupApproximated || strings.Contains(string(out.Body), "dns-query#") {
			t.Errorf("%s: expected omitted direct-nameserver tag and warning, got %v, %v", target, out.DNSGroupApproximated, err)
		}
		checkDNSApproximation(t, e, opts, true)
	}
}

func TestMihomoDNSUnparseableResolvers(t *testing.T) {
	const invalid = `"https://private.example/invalid path#private-name"`
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetClashR} {
		t.Run(string(target), func(t *testing.T) {
			for _, mixed := range []bool{false, true} {
				resolvers := invalid
				if mixed {
					resolvers += `, "https://dns.example/dns-query"`
				}
				e := dnsFixtureEngine(fmt.Sprintf(dnsFragmentSource, resolvers))
				opts := dnsOptions(target)
				for _, strict := range []bool{false, true} {
					opts.StrictDNS = strict
					out, err := e.Convert(t.Context(), opts)
					diag, inspectErr := e.Inspect(t.Context(), opts)
					if !mixed || strict {
						for _, got := range []error{err, inspectErr} {
							var failure Error
							if !errors.As(got, &failure) || failure.Status != http.StatusUnprocessableEntity || failure.Code != "dns_incompatible" {
								t.Errorf("mixed=%t strict=%t expected DNS rejection, got %v", mixed, strict, got)
							}
						}
						continue
					}
					var report inspect.Report
					if err != nil || inspectErr != nil || json.Unmarshal(diag.Body, &report) != nil ||
						report.DNSStatus != "dns_pool_approximated" || len(report.Warnings) != 1 ||
						strings.Contains(string(diag.Body), "private") || strings.Contains(string(out.Body), "private") ||
						!strings.Contains(string(out.Body), "dns.example") {
						t.Errorf("mixed DNS: %v %v status=%s warnings=%v", err, inspectErr, report.DNSStatus, report.Warnings)
					}
				}
				opts.Preserve = false
				if _, err := e.Convert(t.Context(), opts); err != nil {
					t.Errorf("disabled preservation: %v", err)
				}
			}
		})
	}
}

func TestMihomoDNSInvalidListItems(t *testing.T) {
	for _, invalid := range []string{`null`, `""`, `"   "`, `42`, `{unexpected: value}`, `[192.0.2.1]`} {
		e := dnsFixtureEngine(fmt.Sprintf(dnsFragmentSource, invalid+`, "https://dns.example/dns-query"`))
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetClashR} {
			opts := dnsOptions(target)
			out, err := e.Convert(t.Context(), opts)
			if err != nil || len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], "无法解析") || !strings.Contains(string(out.Body), "dns.example") {
				t.Errorf("%s item %s: warnings=%v err=%v", target, invalid, out.Meta.Warnings, err)
			}
			opts.StrictDNS = true
			_, err = e.Convert(t.Context(), opts)
			var failure Error
			if !errors.As(err, &failure) || failure.Code != "dns_incompatible" || failure.Status != http.StatusUnprocessableEntity {
				t.Errorf("%s item %s: strict mode returned %v", target, invalid, err)
			}
		}
	}
}

func TestMihomoDNSEmptyScalar(t *testing.T) {
	for _, value := range []string{`""`, `"   "`} {
		e := dnsFixtureEngine(fmt.Sprintf(dnsFragmentSource, `"192.0.2.53"`) + "  fallback: " + value + "\n")
		opts := dnsOptions(ir.TargetClash)
		out, err := e.Convert(t.Context(), opts)
		if err != nil || len(out.Meta.Warnings) != 1 || strings.Contains(string(out.Body), "fallback:") {
			t.Errorf("invalid fallback %s: warnings=%v err=%v", value, out.Meta.Warnings, err)
		}
		opts.StrictDNS = true
		if _, err := e.Convert(t.Context(), opts); err == nil {
			t.Errorf("strict mode accepted invalid fallback %s", value)
		}
	}
}

func TestMihomoDNSUnusablePools(t *testing.T) {
	const invalid = `"https://private.example/bad path"`
	for _, resolvers := range []string{invalid, `""`, `"   "`, `null`, `{unexpected: value}`} {
		e := dnsFixtureEngine(fmt.Sprintf(dnsFragmentSource, resolvers) + "  fallback: [192.0.2.1]\n")
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetClashR} {
			opts := dnsOptions(target)
			for _, strict := range []bool{false, true} {
				opts.StrictDNS = strict
				_, err := e.Convert(t.Context(), opts)
				_, inspectErr := e.Inspect(t.Context(), opts)
				for _, got := range []error{err, inspectErr} {
					var failure Error
					if !errors.As(got, &failure) || failure.Status != http.StatusUnprocessableEntity || failure.Code != "dns_incompatible" {
						t.Errorf("%s strict=%t: unusable nameserver [%s] with valid fallback: %v", target, strict, resolvers, got)
					}
				}
			}
			opts.NodeListOnly = true
			if _, err := e.Convert(t.Context(), opts); err != nil {
				t.Errorf("%s: node list: %v", target, err)
			}
		}
	}

	for _, key := range []string{"default-nameserver", "fallback", "direct-nameserver", "proxy-server-nameserver"} {
		e := dnsFixtureEngine(fmt.Sprintf(dnsFragmentSource, `"192.0.2.53", null`) + "  " + key + ": [" + invalid + "]\n")
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			opts := dnsOptions(target)
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct{ DNS map[string]any }
			if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			ns, _ := cfg.DNS["nameserver"].([]any)
			if _, present := cfg.DNS[key]; present || len(ns) != 1 || ns[0] != "192.0.2.53" || len(out.Meta.Warnings) != 1 {
				t.Errorf("%s: expected %s to be omitted, nameserver=%v warnings=%v", target, key, ns, out.Meta.Warnings)
			}
			opts.StrictDNS = true
			if _, err := e.Convert(t.Context(), opts); err == nil {
				t.Errorf("%s strict accepted dropped %s", target, key)
			}
		}
	}
}
