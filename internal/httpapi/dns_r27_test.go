package httpapi

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/inspect"
)

func TestNativeEmptyPrimaryDNS(t *testing.T) {
	for _, target := range []string{"clash", "stash"} {
		for _, pool := range []string{"fallback: [192.0.2.11]", "direct-nameserver: [192.0.2.11]", "nameserver-policy: {'+.example': 192.0.2.11}"} {
			for _, enable := range []string{"", "  enable: false\n", "  enable: true\n"} {
				t.Run(target+"/"+strings.Split(pool, ":")[0]+"/"+strings.TrimSpace(enable), func(t *testing.T) {
					get := textDNSRequest(t, target, enable+"  nameserver: []\n  "+pool+"\n")
					for _, strict := range []string{"", "&strict=1"} {
						out := get(strict)
						var cfg struct{ DNS map[string]any }
						if out.Code != 200 || yaml.Unmarshal(out.Body.Bytes(), &cfg) != nil || cfg.DNS["enable"] != true || !strings.Contains(out.Body.String(), "192.0.2.11") {
							t.Fatalf("strict=%q: status=%d dns=%v", strict, out.Code, cfg.DNS)
						}
						if _, present := cfg.DNS["nameserver"]; present {
							t.Errorf("explicit primary pool in %v", cfg.DNS)
						}
						diag := get(strict + "&inspect=1")
						var report inspect.Report
						if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil || report.DNSStatus != "translated" || out.Header().Get("Warning") != "" {
							t.Fatalf("strict=%q: status=%d dns=%s", strict, diag.Code, report.DNSStatus)
						}
						warnings := strings.Join(report.Warnings, " ")
						if !strings.Contains(warnings, "nameserver") || strings.Contains(warnings, "enable") != (enable != "  enable: true\n") {
							t.Errorf("unexpected warnings: %v", report.Warnings)
						}
					}
				})
			}
		}
	}
}

func TestNativePrimarySequenceRequired(t *testing.T) {
	for _, target := range []string{"clash", "stash", "singbox"} {
		get := textDNSRequest(t, target, "  nameserver: 192.0.2.53\n  fallback: [192.0.2.54]\n")
		for _, params := range []string{"", "&inspect=1", "&strict=1", "&strict=1&inspect=1"} {
			if out := get(params); out.Code != 422 || !strings.Contains(out.Body.String(), "dns_incompatible") {
				t.Errorf("%s %s: invalid scalar accepted, status=%d", target, params, out.Code)
			}
		}
		if get("&preserve=0").Code != 200 || get("&list=1").Code != 200 {
			t.Error("DNS validation applied to omitted source DNS")
		}
	}
}

func TestSingBoxResolverLoss(t *testing.T) {
	const (
		plain = `{"type":"udp","tag":"plain","server":"192.0.2.7"}`
		dhcp  = `{"type":"dhcp","tag":"office","interface":"en0"}`
		hosts = `{"type":"hosts","tag":"static","predefined":{"corp.example":["192.0.2.10","2001:db8::10"],"other.example":"192.0.2.12"}}`
	)
	for _, tc := range []struct {
		name, servers, final, status string
	}{
		{"explicit", plain + "," + dhcp, "office", "dns_resolver_replaced"},
		{"implicit", dhcp + "," + plain, "", "dns_resolver_replaced"},
		{"only DHCP", dhcp, "office", "dns_resolver_replaced"},
		{"only hosts", hosts, "static", "dns_resolver_replaced"},
		{"selected hosts", hosts + "," + plain, "static", "dns_resolver_replaced"},
		{"selected UDP", hosts + "," + plain, "plain", "translated"},
		{"unselected DHCP", dhcp + "," + plain, "plain", "dns_pool_approximated"},
		{"unselected fakeip", plain + `,{"type":"fakeip","tag":"fake"}`, "", "dns_pool_approximated"},
		{"unsupported transport", plain + `,{"type":"unknown","server":"192.0.2.123"}`, "", "dns_pool_approximated"},
		{"unknown tag", plain, "missing", "translated"},
	} {
		for _, target := range []string{"clash", "singbox", "surge6"} {
			t.Run(tc.name+"/"+target, func(t *testing.T) {
				source := dnsProfilePrefix + `{"servers":[` + tc.servers + `]`
				if tc.final != "" {
					source += `,"final":"` + tc.final + `"`
				}
				source += "}}"
				get := sourceDNSRequest(t, target, source)
				hasHosts := strings.Contains(tc.servers, hosts)
				status := tc.status
				warn := status != "translated"
				if hasHosts && target == "surge6" {
					status = "dns_hosts_dropped"
				}
				var report inspect.Report
				out, diag := get(""), get("&inspect=1")
				if out.Code != 200 || diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil || report.DNSStatus != status || (out.Header().Get("Warning") == poolWarning) != warn {
					t.Fatalf("convert=%d inspect=%d status=%q header=%q warnings=%v", out.Code, diag.Code, report.DNSStatus, out.Header().Get("Warning"), report.Warnings)
				}
				if status != "translated" {
					if len(report.Warnings) == 0 {
						t.Fatal("loss not reported")
					}
					checkStrictDNSLoss(t, get)
				} else if get("&strict=1").Code != 200 || get("&strict=1&inspect=1").Code != 200 {
					t.Fatal("strict rejected preserved DNS")
				}
				if tc.name == "unknown tag" && !strings.Contains(strings.Join(report.Warnings, " "), "不存在") {
					t.Error("missing final tag not distinguished")
				}
				if hasHosts && target != "surge6" {
					for _, v := range []string{"corp.example", "other.example", "192.0.2.10", "2001:db8::10", "192.0.2.12"} {
						if !strings.Contains(out.Body.String(), v) {
							t.Errorf("static answer %q missing", v)
						}
					}
				}
				if strings.Contains(tc.servers, plain) {
					switch target {
					case "clash":
						var cfg struct{ DNS struct{ Nameserver []string } }
						if yaml.Unmarshal(out.Body.Bytes(), &cfg) != nil || len(cfg.DNS.Nameserver) != 1 || cfg.DNS.Nameserver[0] != "192.0.2.7#DIRECT" {
							t.Errorf("unexpected primary %v", cfg.DNS.Nameserver)
						}
					case "singbox":
						var cfg struct {
							DNS struct {
								Final   string
								Servers []struct{ Tag, Server string }
							}
						}
						if err := json.Unmarshal(out.Body.Bytes(), &cfg); err != nil {
							t.Fatal(err)
						}
						var selected string
						for _, srv := range cfg.DNS.Servers {
							if srv.Tag == cfg.DNS.Final {
								selected = srv.Server
							}
						}
						if selected != "192.0.2.7" {
							t.Errorf("unexpected final %q", selected)
						}
					case "surge6":
						if !strings.Contains(out.Body.String(), "dns-server = 192.0.2.7") {
							t.Error("unexpected global DNS")
						}
					}
				}
			})
		}
	}
}

func TestSingBoxStaticHostTargets(t *testing.T) {
	const src = dnsProfilePrefix + `{"servers":[{"type":"udp","tag":"p","server":"192.0.2.7"},{"type":"hosts","tag":"h","predefined":{"*.example":"192.0.2.9","ok.example":"192.0.2.8"}}]}}`
	for _, target := range []string{"clash", "stash", "clashr", "singbox", "loon", "quanx"} {
		get := sourceDNSRequest(t, target, src)
		var rep inspect.Report
		if err := json.Unmarshal(get("&inspect=1").Body.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		out := get("")
		switch target {
		case "clash", "stash", "clashr":
			if !strings.Contains(out.Body.String(), "*.example") || !strings.Contains(out.Body.String(), "192.0.2.9") || get("&strict=1").Code != 200 {
				t.Errorf("%s lost hosts", target)
			}
		default:
			if rep.DNSStatus != "dns_hosts_dropped" || strings.Contains(out.Body.String(), "192.0.2.9") {
				t.Errorf("%s status=%s", target, rep.DNSStatus)
			}
			if target == "singbox" && !strings.Contains(out.Body.String(), "ok.example. IN A 192.0.2.8") {
				t.Error("predefined answer lost")
			}
			checkStrictDNSLoss(t, get)
		}
	}
}

func TestMergedDNSAuxiliaryPools(t *testing.T) {
	const (
		bootstrap = "  default-nameserver: [192.0.2.21]\n"
		proxy     = "  proxy-server-nameserver: [192.0.2.22]\n"
		direct    = "  direct-nameserver: [192.0.2.23]\n"
		full      = "  nameserver: [192.0.2.27]\n"
		header    = "dns:\n  enable: true\n"
		nodes     = "proxies:\n  - {name: n, type: trojan, server: n.example, port: 443, password: test}\n"
		first     = "https://one.example/sub"
		second    = "https://two.example/sub"
	)
	for _, tc := range []struct{ name, a, b, keep, status, warning string }{
		{"bootstrap", bootstrap, full, "192.0.2.21", "preserved", "未采用后续完整 DNS"},
		{"proxy", proxy, full, "192.0.2.22", "preserved", "未采用后续完整 DNS"},
		{"bootstrap-direct", bootstrap + direct, full, "192.0.2.27", "translated", "direct-nameserver"},
		{"proxy-direct", proxy + direct, full, "192.0.2.27", "translated", "direct-nameserver"},
		{"full-first", full, bootstrap, "192.0.2.27", "preserved", ""},
		{"direct", direct, full, "192.0.2.27", "translated", "direct-nameserver"},
		{"single", bootstrap + direct, "", "192.0.2.21", "preserved", ""},
	} {
		for _, target := range []string{"clash", "stash"} {
			t.Run(target+"/"+tc.name, func(t *testing.T) {
				s := newTestServer(t)
				src := dnsSources{first: dnsFixture(nodes + header + tc.a)}
				urls := first
				if tc.b != "" {
					src[second] = dnsFixture(header + tc.b)
					urls += "|" + second
				}
				s.eng = engine.New(src, nil)
				path := "/sub?target=" + target + "&url=" + url.QueryEscape(urls)
				for _, strict := range []string{"", "&strict=1"} {
					out := do(s, "GET", "api.example.com", path+strict, "", nil)
					if out.Code != 200 || len(out.Header().Values("Warning")) > 0 {
						t.Fatalf("%s status=%d warnings=%q", strict, out.Code, out.Header().Values("Warning"))
					}
					for _, addr := range []string{"192.0.2.21", "192.0.2.22", "192.0.2.23", "192.0.2.27"} {
						if strings.Contains(out.Body.String(), addr) != (addr == tc.keep || tc.b == "" && addr == "192.0.2.23") {
							t.Errorf("%s unexpected selection for %s", strict, addr)
						}
					}
					diag := do(s, "GET", "api.example.com", path+strict+"&inspect=1", "", nil)
					var r inspect.Report
					if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &r) != nil || r.DNSStatus != tc.status ||
						(tc.warning == "" && len(r.Warnings) != 0) || (tc.warning != "" && (len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], tc.warning))) {
						t.Errorf("%s inspection=%d status=%s warnings=%v", strict, diag.Code, r.DNSStatus, r.Warnings)
					}
				}
				for _, params := range []string{"&preserve=0", "&list=1"} {
					diag := do(s, "GET", "api.example.com", path+params+"&inspect=1", "", nil)
					var r inspect.Report
					if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &r) != nil || len(r.Warnings) > 0 {
						t.Errorf("%s unexpected warnings: %s", params, diag.Body)
					}
				}
			})
		}
	}
}
