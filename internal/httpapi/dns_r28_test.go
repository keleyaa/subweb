package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

func TestTextDNSDetourDiagnostics(t *testing.T) {
	const src = `proxies:
  - {name: myNode, udp: true, type: trojan, server: n.example, port: 443, password: test}
dns:
  nameserver: ['https://dns.example/dns-query#FRAGMENT']
`
	const sb = `{"outbounds":[{"tag":"myNode","type":"trojan","server":"n.example","server_port":443,"password":"test","tls":{"enabled":true}}],"dns":{"servers":[{"type":"https","server":"dns.example","tag":"remote","detour":"myNode"}],"final":"remote"}}`
	for _, target := range []string{"surge6", "surge4", "surfboard", "loon", "quanx"} {
		for _, frag := range []string{"myNode", "PROXY", "RULES", "eth0", "skip-cert-verify=true", "custom=1", "singbox"} {
			t.Run(target+"/"+frag, func(t *testing.T) {
				source := strings.ReplaceAll(src, "FRAGMENT", frag)
				if frag == "singbox" {
					source = sb
				}
				get := sourceDNSRequest(t, target, source)
				out := get("&strict=0")
				if out.Code != http.StatusOK || !slices.Contains(out.Header().Values("Warning"), groupWarning) {
					t.Errorf("status=%d warnings=%v", out.Code, out.Header().Values("Warning"))
				}
				diag := get("&strict=0&inspect=1")
				var report inspect.Report
				if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil || !strings.Contains(strings.Join(report.Warnings, " "), "DNS 出站标记") || report.DNSStatus == "translated" {
					t.Errorf("diagnosis=%d %+v", diag.Code, report)
				}
				checkStrictDNSLoss(t, get)
			})
		}
		for _, frag := range []string{"DIRECT", "h3=true", "ecs=192.0.2.0/24&ecs-override=true"} {
			get := sourceDNSRequest(t, target, strings.ReplaceAll(src, "FRAGMENT", frag))
			diag := get("&inspect=1")
			if diag.Code != http.StatusOK || strings.Contains(diag.Body.String(), "DNS 出站标记") {
				t.Errorf("%s %s: %s", target, frag, diag.Body)
			}
		}
	}
	for _, target := range []string{"surge4", "surfboard"} {
		get := textDNSRequest(t, target, "  default-nameserver: ['192.0.2.53#ecs=192.0.2.0/24']\n")
		if diag := get("&inspect=1"); diag.Code != http.StatusOK || !strings.Contains(diag.Body.String(), "ECS") {
			t.Errorf("%s missing ECS: %s", target, diag.Body)
		}
		checkStrictDNSLoss(t, get)
	}
}

func TestMihomoDNSPolicyProvidersAndDirect(t *testing.T) {
	for _, key := range []string{"nameserver-policy", "proxy-server-nameserver-policy"} {
		dns := "  nameserver: [192.0.2.53]\n  " + key + ": {'rule-set:corp': [192.0.2.54]}\n"
		for _, target := range []string{"clash", "stash", "clashr"} {
			get := textDNSRequest(t, target, dns)
			checkStrictDNSLoss(t, get)
			out, diag := get("&strict=0"), get("&strict=0&inspect=1")
			var r inspect.Report
			if out.Code != 200 || strings.Contains(out.Body.String(), "rule-set:corp") || diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &r) != nil || r.DNSStatus != "dns_policy_dropped" {
				t.Errorf("%s %s: %d %d %s", target, key, out.Code, diag.Code, r.DNSStatus)
			}
			if target != "clashr" && (!strings.Contains(strings.Join(r.Warnings, " "), "corp") || !strings.Contains(get("&strict=1").Body.String(), "corp")) {
				t.Errorf("%s missing provider name for %s", target, key)
			}
		}
	}
	for _, target := range []string{"clash", "stash"} {
		get := sourceDNSRequest(t, target, `proxies:
  - {name: direct, type: trojan, server: n.example, port: 443, password: pw}
dns:
  nameserver: ['https://dns.example/dns-query#direct']
  nameserver-policy: {'+.example': 'https://dns.example/alt#dIrEcT'}
`)
		out := get("&strict=1")
		if out.Code != 200 || strings.Count(out.Body.String(), "#DIRECT") != 2 || strings.Contains(out.Body.String(), "#direct") {
			t.Errorf("%s: %d %s", target, out.Code, out.Body)
		}
	}
}

func TestDNSLossWithNoGeneralPool(t *testing.T) {
	const hosts = `{"type":"hosts","tag":"static","predefined":{"corp.example":"192.0.2.11"}},`
	const dhcp = `{"type":"dhcp","tag":"office","interface":"en0"}`
	const first, second = "https://one.example/sub", "https://two.example/sub"
	for _, extra := range []string{"", hosts} {
		source := dnsProfilePrefix + `{"servers":[` + extra + dhcp + `],"final":"missing"}}`
		for _, target := range []string{"clash", "singbox"} {
			for _, pool := range []string{"", "nameserver", "direct-nameserver"} {

				for _, urls := range []string{first, first + "|" + second, second + "|" + first} {
					if (pool == "") != (urls == first) {
						continue
					}
					s := newTestServer(t)
					f := dnsSources{first: dnsFixture(source), second: dnsFixture("dns:\n  " + pool + ": [192.0.2.54]\n")}
					s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, 0))
					get := func(params string) *httptest.ResponseRecorder {
						return do(s, "GET", "api.example.com", "/sub?target="+target+"&url="+url.QueryEscape(urls)+params, "", nil)
					}
					out, diag := get(""), get("&inspect=1")
					var r inspect.Report
					if out.Code != 200 || diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &r) != nil || (r.DNSStatus != "dns_resolver_replaced" && r.DNSStatus != "dns_pool_approximated") || !slices.Contains(out.Header().Values("Warning"), poolWarning) || !strings.Contains(strings.Join(r.Warnings, " "), "已省略无法解析") {
						t.Errorf("%s hosts=%v %s %s: %d %d %s %v", target, extra != "", pool, urls, out.Code, diag.Code, r.DNSStatus, r.Warnings)
					}
					if extra != "" && !strings.Contains(out.Body.String(), "192.0.2.11") {
						t.Error("lost static answer")
					}
					if pool == "nameserver" && !strings.Contains(out.Body.String(), "192.0.2.54") {
						t.Error("lost usable resolver")
					}
					checkStrictDNSLoss(t, get)
				}
			}
		}
	}
	for _, target := range []string{"clash", "singbox"} {
		get := textDNSRequest(t, target, "  nameserver-policy: {'+.example': 192.0.2.53}\n  default-nameserver: [192.0.2.54, 'bad!!']\n")
		out, diag := get(""), get("&inspect=1")
		if out.Code != 200 || !strings.Contains(out.Body.String(), "192.0.2.53") || diag.Code != 200 || !strings.Contains(diag.Body.String(), "dns_pool_approximated") {
			t.Errorf("%s: %d %s", target, out.Code, diag.Body)
		}
		checkStrictDNSLoss(t, get)
	}
}

func TestSurgeEncryptedDNSOff(t *testing.T) {
	for _, target := range []string{"clash", "singbox", "surge6"} {
		for _, primary := range []string{"", "dns-server = 192.0.2.53\n"} {
			get := sourceDNSRequest(t, target, "[General]\n"+primary+"encrypted-dns-server = OfF\n[Proxy]\nn = trojan, n.example, 443, password=test\n")
			out := get("&strict=1")
			diag := get("&strict=1&inspect=1")
			var r inspect.Report
			if out.Code != 200 || diag.Code != 200 || strings.Contains(out.Body.String(), "OfF") || primary != "" && !strings.Contains(out.Body.String(), "192.0.2.53") || json.Unmarshal(diag.Body.Bytes(), &r) != nil || (r.DNSStatus == "default") != (primary == "") {
				t.Errorf("%s: %d %d %s", target, out.Code, diag.Code, r.DNSStatus)
			}
		}
	}
}

func TestInvalidAndLegacyDNSReplaced(t *testing.T) {
	for _, server := range []string{`{"address":"dhcp://en0"}`, `{"type":"https","server":"dns.example","server_port":-1}`, `{"type":"https","server":"dns.example/path"}`} {
		for _, target := range []string{"clash", "clashr", "singbox"} {
			get := sourceDNSRequest(t, target, dnsProfilePrefix+`{"servers":[`+server+`]}}`)
			out, diag := get(""), get("&inspect=1")
			if out.Code != 200 || diag.Code != 200 || !strings.Contains(diag.Body.String(), "dns_resolver_replaced") || strings.Contains(out.Body.String(), "dhcp://") || strings.Contains(out.Body.String(), "dns.example") {
				t.Errorf("%s: %d %s", target, out.Code, diag.Body)
			}
			checkStrictDNSLoss(t, get)
		}
	}
}

func TestClashRStaticHostTruncation(t *testing.T) {
	const src = dnsProfilePrefix + `{"servers":[{"type":"udp","tag":"d","server":"192.0.2.7"},{"type":"hosts","tag":"h","predefined":{"a.example":["192.0.2.8","192.0.2.9"]}}]}}`
	get := sourceDNSRequest(t, "clashr", src)
	out := get("")
	if out.Code != 200 || !strings.Contains(out.Body.String(), "a.example: 192.0.2.8") || strings.Contains(out.Body.String(), "192.0.2.9") {
		t.Fatalf("hosts: %d, %s", out.Code, out.Body)
	}
	var report inspect.Report
	if err := json.Unmarshal(get("&inspect=1").Body.Bytes(), &report); err != nil || report.DNSStatus != "dns_hosts_dropped" || !strings.Contains(strings.Join(report.Warnings, " "), "首个地址") {
		t.Errorf("loss diagnostic: %+v, %v", report, err)
	}
	checkStrictDNSLoss(t, get)
	for _, target := range []string{"clash", "stash"} {
		out := sourceDNSRequest(t, target, src)("&strict=1")
		if out.Code != 200 || !strings.Contains(out.Body.String(), "192.0.2.8") || !strings.Contains(out.Body.String(), "192.0.2.9") {
			t.Errorf("%s lost addresses: %d", target, out.Code)
		}
	}
	same := strings.ReplaceAll(src, "192.0.2.9", "192.0.2.8")
	if r := sourceDNSRequest(t, "clashr", same)("&strict=1"); r.Code != 200 {
		t.Errorf("duplicate: %d", r.Code)
	}
}

func TestMihomoProxyPolicyNeedsResolverPool(t *testing.T) {
	const policy = "  proxy-server-nameserver-policy: {'site.example': 192.0.2.54}\n"
	const mainPool = "  nameserver: [192.0.2.53]\n"
	for _, target := range []string{"clash", "stash"} {
		for _, tc := range []struct {
			name, dns, first string
			repaired         bool
		}{
			{"missing", mainPool + policy, "192.0.2.53", true},
			{"empty", mainPool + policy + "  proxy-server-nameserver: []\n", "192.0.2.53", true},
			{"only-policy", policy, "223.5.5.5", true},
			{"respect-rules", mainPool + policy + "  respect-rules: true\n", "223.5.5.5", true},
			{"explicit", mainPool + policy + "  proxy-server-nameserver: [192.0.2.55]\n", "192.0.2.55", false},
		} {
			t.Run(target+"/"+tc.name, func(t *testing.T) {
				get := textDNSRequest(t, target, tc.dns)
				out := get("")
				var cfg struct {
					DNS struct {
						Pool   []string          `yaml:"proxy-server-nameserver"`
						Policy map[string]string `yaml:"proxy-server-nameserver-policy"`
					}
				}
				if out.Code != 200 || yaml.Unmarshal(out.Body.Bytes(), &cfg) != nil || len(cfg.DNS.Pool) == 0 || cfg.DNS.Pool[0] != tc.first || cfg.DNS.Policy["site.example"] != "192.0.2.54" {
					t.Fatalf("pool or policy: %s", out.Body)
				}
				var diag inspect.Report
				if err := json.Unmarshal(get("&inspect=1").Body.Bytes(), &diag); err != nil {
					t.Fatal(err)
				}
				if (diag.DNSStatus == "dns_pool_approximated") != tc.repaired || strings.Contains(out.Header().Get("Warning"), "dns_pool_approximated") != tc.repaired || strings.Contains(strings.Join(diag.Warnings, " "), "补充 proxy-server-nameserver") != tc.repaired {
					t.Errorf("diagnostic: %q, %v", diag.DNSStatus, diag.Warnings)
				}
				if tc.repaired {
					checkStrictDNSLoss(t, get)
				} else if r := get("&strict=1"); r.Code != 200 {
					t.Errorf("explicit: %d", r.Code)
				}
			})
		}
		get := textDNSRequest(t, target, mainPool+"  proxy-server-nameserver-policy: {site.example: []}\n")
		if out := get(""); out.Code != 200 || strings.Contains(out.Body.String(), "proxy-server-nameserver") {
			t.Errorf("unexpected pool for removed policy: %s", out.Body)
		}
	}
}
