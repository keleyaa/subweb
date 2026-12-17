package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestR40DNSPolicyKeys(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		for _, field := range []string{"nameserver-policy", "proxy-server-nameserver-policy"} {
			for _, mode := range []bool{false, true} {
				for i, tc := range []struct{ pattern, keep, missing string }{
					{"+.a,rule-set:cn", "+.a", "cn"},
					{"rule-set:cn,geosite-cn", "", "cn geosite-cn"},
					{"+.a,+.b,rule-set:cn,rule-set:geosite-cn", "+.a,+.b", "cn geosite-cn"},
					{"rule-set:geosite-cn,cn", "", "geosite-cn cn"},
				} {
					id := fmt.Sprintf("02-%s-%t-%d", field, mode, i)
					t.Run(id+"/"+string(target), func(t *testing.T) {
						opts := dnsOptions(target)
						opts.RuleSetMode = mode
						// The default rules emit geosite-cn, but never the inline cn.
						if mode && strings.Contains(tc.pattern, "geosite-cn") {
							tc.missing = "cn"
							tc.keep = strings.TrimPrefix(tc.keep+",rule-set:geosite-cn", ",")
						}
						src := r38DNS + "  proxy-server-nameserver: [223.5.5.5]\n  " + field + ": {'" + tc.pattern + "': [1.1.1.1]}\n"
						out, report := convertR40(t, id, src, opts)
						var cfg struct {
							DNS       map[string]any
							Providers map[string]any `yaml:"rule-providers"`
						}
						if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
							t.Fatal(err)
						}
						if (cfg.Providers["geosite-cn"] != nil) != mode || cfg.Providers["cn"] != nil {
							t.Fatalf("unexpected providers: %v", cfg.Providers)
						}
						records, _ := cfg.DNS[field].(map[string]any)
						if tc.keep == "" && cfg.DNS[field] != nil || tc.keep != "" && (len(records) != 1 || fmt.Sprint(records[tc.keep]) != "[1.1.1.1]") {
							t.Errorf("remaining policies: %v", records)
						}
						if !out.Meta.DNSRuleSetDropped || report.DNSStatus != "dns_policy_dropped" {
							t.Errorf("drop=%v status=%v", out.Meta.DNSRuleSetDropped, report.DNSStatus)
						}
						missing := strings.Fields(tc.missing)
						for _, name := range missing {
							for _, warnings := range [][]string{out.Meta.Warnings, report.Warnings} {
								if !strings.Contains(strings.Join(warnings, " "), `"`+name+`"`) {
									t.Errorf("missing warning for %q in %v", name, warnings)
								}
							}
						}
						checkR40Strict(t, fidelityEngine(src), opts, "dns_incompatible", `"`+missing[0]+`"`)
					})
				}
			}
		}
	}
}

type dnsConfig40 struct {
	Route struct {
		Resolver struct{ Server string } `json:"default_domain_resolver"`
	}
	DNS struct {
		Final   string
		Servers []struct {
			Tag, Type, Server, Detour, Path string
			Resolver                        string `json:"domain_resolver"`
		}
	}
	Outbounds []struct {
		Tag, Server string
		Resolver    string `json:"domain_resolver"`
	}
}

func TestR40DependentMain(t *testing.T) {
	for _, pool := range []bool{false, true} {
		id := fmt.Sprintf("04-pool-%t", pool)
		t.Run(id, func(t *testing.T) {
			opts := dnsOptions(ir.TargetSingBox)
			src := r32Clash + "dns:\n  enable: true\n  nameserver: ['https://doh.pub/dns-query#usable']\n"
			want := ""
			if pool {
				src += "  proxy-server-nameserver: [223.5.5.5]\n"
				want = "dns-proxy"
			}
			out, rep := convertR40(t, id, src, opts)
			var cfg dnsConfig40
			if err := json.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			if cfg.Route.Resolver.Server != "dns-bootstrap" || !out.DNSPoolApproximated || rep.DNSStatus != "dns_pool_approximated" {
				t.Errorf("default=%s approx=%v status=%s", cfg.Route.Resolver.Server, out.DNSPoolApproximated, rep.DNSStatus)
			}
			for _, warnings := range [][]string{out.Meta.Warnings, rep.Warnings} {
				s := strings.Join(warnings, " ")
				if !strings.Contains(s, "直连") || !strings.Contains(s, "规则集") || !strings.Contains(s, "引导解析器") || strings.Contains(s, "doh.pub") {
					t.Errorf("warnings=%q", s)
				}
			}
			found := false
			for _, n := range cfg.Outbounds {
				if n.Server == "ok.example" && n.Resolver == want {
					found = true
				}
			}
			if !found {
				t.Errorf("proxy resolver want %q, got %+v", want, cfg.Outbounds)
			}
			checkR40Strict(t, fidelityEngine(src), opts, "dns_incompatible")
		})
	}
}

func TestR40NonMihomoResolver(t *testing.T) {
	const typed = `{"outbounds":[` + baseSB40 + `],"dns":{"final":"main","servers":[{"type":"udp","tag":"other","server":"192.0.2.53"},{"type":"https","tag":"main","server":"doh.pub","path":"/dns-query"`
	const ini = "[General]\n"
	for _, tc := range []struct {
		id, src, kind, server string
		dependent             bool
	}{
		{"surge-doh", ini + "encrypted-dns-server = https://doh.pub/dns-query\n" + r32Surge, "https", "doh.pub", false},
		{"surge-dot", ini + "encrypted-dns-server = tls://dns.example\n" + r32Surge, "tls", "dns.example", false},
		{"surge-udp", ini + "dns-server = 192.0.2.53\n" + r32Surge, "udp", "192.0.2.53", false},
		{"loon-doh", ini + "doh-server = https://dns.example/dns-query\n" + r32Surge, "https", "dns.example", false},
		{"singbox-first", `{"outbounds":[` + baseSB40 + `],"dns":{"servers":[{"type":"https","tag":"main","server":"doh.pub"}]}}`, "https", "doh.pub", false},
		{"singbox-final", typed + `}]}}`, "https", "doh.pub", false},
		{"singbox-dependent", typed + `,"detour":"Entry"}]}}`, "udp", "223.5.5.5", true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			opts := dnsOptions(ir.TargetSingBox)
			out, rep := convertR40(t, "05-"+tc.id, tc.src, opts)
			var cfg dnsConfig40
			if err := json.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			tag := cfg.Route.Resolver.Server
			found := false
			for _, s := range cfg.DNS.Servers {
				if s.Tag == tag && s.Type == tc.kind && s.Server == tc.server && s.Detour == "" {
					found = true
					if tc.kind != "udp" && s.Resolver != "dns-bootstrap" {
						t.Errorf("missing bootstrap for resolver host: %+v", s)
					}
				}
			}
			if !found || (tag == "dns-bootstrap") != tc.dependent || out.DNSPoolApproximated != tc.dependent || (rep.DNSStatus == "dns_pool_approximated") != tc.dependent {
				t.Errorf("resolver=%q want %s %q, status=%s warnings=%v", tag, tc.kind, tc.server, rep.DNSStatus, out.Meta.Warnings)
			}
			for _, ob := range cfg.Outbounds {
				if ob.Server != "" && ob.Resolver != "" && ob.Resolver != tag {
					t.Errorf("proxy used %q instead of %q", ob.Resolver, tag)
				}
			}
			code := ""
			if tc.dependent {
				code = "dns_incompatible"
				if !strings.Contains(strings.Join(out.Meta.Warnings, " "), "引导解析器") {
					t.Errorf("missing fallback warning: %v", out.Meta.Warnings)
				}
			}
			checkR40Strict(t, fidelityEngine(tc.src), opts, code)
		})
	}
}

func TestR40EmptyInspection(t *testing.T) {
	const dns = "dns:\n  nameserver: [223.5.5.5]\n"
	const missing = "源未指定 dns.enable，目标配置已启用 DNS"
	const bad = "  - {name: NoSSH, type: ssh, server: node.example, port: 22}\n"
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox} {
		t.Run(string(target), func(t *testing.T) {
			opts := dnsOptions(target)
			for _, preserve := range []bool{true, false} {
				opts.Preserve = preserve
				e := fidelityEngine("proxies:\n" + bad + dns)
				diag, err := e.Inspect(t.Context(), opts)
				var rep struct {
					Warnings                []string
					DNSStatus               string
					InputNodes, OutputNodes int
				}
				if err != nil || json.Unmarshal(diag.Body, &rep) != nil || rep.DNSStatus != "not_applicable" || rep.InputNodes != 1 || rep.OutputNodes != 0 {
					t.Fatalf("inspect: %+v %v", rep, err)
				}
				want := 0
				if preserve {
					want = 1
				}
				// No output exists here. Keep the source warning exactly once
				// and require that it makes no claim about a generated profile.
				if strings.Count(strings.Join(rep.Warnings, " "), "源未指定 dns.enable") != want || strings.Contains(strings.Join(rep.Warnings, " "), missing) || !strings.Contains(strings.Join(rep.Warnings, " "), "NoSSH") {
					t.Errorf("warnings: %v", rep.Warnings)
				}
				out, good := convertR40(t, fmt.Sprintf("13-preserve-%t", preserve), r32Clash+dns, opts)
				for _, w := range [][]string{out.Meta.Warnings, good.Warnings} {
					if strings.Count(strings.Join(w, " "), missing) != want {
						t.Errorf("duplicate or missing enable warning: %v", w)
					}
				}
			}
		})
	}
}
