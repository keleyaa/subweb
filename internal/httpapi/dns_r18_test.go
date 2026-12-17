package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"go.yaml.in/yaml/v3"
)

const dnsProfilePrefix = `{"outbounds":[{"type":"trojan","tag":"n","server":"n.example","server_port":443,"password":"test","tls":{"enabled":true}}],"dns":`

func TestTextDNSExplicitFinal(t *testing.T) {
	const a = `{"tag":"a","type":"https","server":"192.0.2.53"}`
	const b = `{"tag":"b","type":"https","server":"192.0.2.54"}`
	for _, target := range []string{"surge6", "loon", "quanx"} {
		for _, tc := range []struct{ kind, server, want, warning, absent string }{
			{"local", `{"tag":"b","type":"local"}`, "223.5.5.5", "无法保留系统 DNS", "选择生成全局 DNS"},
			{"udp", `{"tag":"b","type":"udp","server":"192.0.2.55"}`, "192.0.2.55", "选择生成全局 DNS", "已改用目标默认 DNS"},
		} {
			get := sourceDNSRequest(t, target, dnsProfilePrefix+`{"servers":[`+a+","+tc.server+`],"final":"b"}}`)
			out := get("")
			if out.Code != 200 || !strings.Contains(out.Body.String(), tc.want) || strings.Contains(out.Body.String(), "192.0.2.53") {
				t.Errorf("%s final=%s: unexpected resolver selection, status %d", target, tc.kind, out.Code)
			}
			var report inspect.Report
			diag := get("&inspect=1")
			if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil {
				t.Fatalf("%s final=%s: invalid inspection", target, tc.kind)
			}
			warnings := strings.Join(report.Warnings, " ")
			if !strings.Contains(warnings, tc.warning) || strings.Contains(warnings, tc.absent) {
				t.Errorf("%s final=%s: %s", target, tc.kind, warnings)
			}
		}
		for _, servers := range []string{a + "," + b, b + "," + a} {
			get := sourceDNSRequest(t, target, dnsProfilePrefix+`{"servers":[`+servers+`],"final":"b"}}`)
			for _, strict := range []string{"", "&strict=1"} {
				out := get(strict)
				if out.Code != 200 || !strings.Contains(out.Body.String(), "https://192.0.2.54/dns-query") || strings.Contains(out.Body.String(), "https://192.0.2.53/") {
					t.Errorf("%s %s failed to select final resolver, status %d", target, strict, out.Code)
				}
				var report inspect.Report
				diag := get(strict + "&inspect=1")
				if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil || !strings.Contains(strings.Join(report.Warnings, " "), "默认解析器") {
					t.Errorf("%s %s: missing default resolver diagnostic: %v", target, strict, report.Warnings)
				}
			}
		}
	}
}

func TestMihomoSystemDNSRoundTrip(t *testing.T) {
	source := dnsProfilePrefix + `{"servers":[{"type":"local","tag":"os"}],"final":"os"}}`
	first := sourceDNSRequest(t, "clash", source)("")
	var cfg struct {
		DNS struct {
			Nameserver []string
			Proxy      []string `yaml:"proxy-server-nameserver"`
		}
	}
	if first.Code != 200 || first.Header().Get("Warning") != "" || yaml.Unmarshal(first.Body.Bytes(), &cfg) != nil ||
		!slices.Equal(cfg.DNS.Nameserver, []string{"system"}) || !slices.Equal(cfg.DNS.Proxy, []string{"system"}) ||
		strings.Contains(first.Body.String(), "system://#") {
		t.Fatal("expected bare system in both resolver lists")
	}
	for _, target := range []string{"clash", "singbox"} {
		for _, src := range []string{first.Body.String(), "proxies:\n  - {name: n, type: trojan, server: n.example, port: 443, password: test}\ndns:\n  nameserver: ['system://']\n"} {
			get := sourceDNSRequest(t, target, src)
			for _, params := range []string{"", "&strict=1", "&inspect=1", "&strict=1&inspect=1"} {
				out := get(params)
				if out.Code != 200 || strings.Contains(out.Body.String(), "dns_incompatible") {
					t.Errorf("%s%s status %d", target, params, out.Code)
				}
				if !strings.Contains(params, "inspect") {
					want := "system://"
					if src == first.Body.String() {
						want = "system"
					}
					if target == "singbox" {
						want = `"type": "local"`
					}
					if target == "singbox" && src == first.Body.String() {
						var cfg struct {
							Route struct {
								Resolver struct{ Server string } `json:"default_domain_resolver"`
							}
						}
						if json.Unmarshal(out.Body.Bytes(), &cfg) != nil || cfg.Route.Resolver.Server != "dns-direct" {
							t.Error("proxy lookup lost system DNS")
						}
					}
					if target == "clash" {
						var round struct{ DNS struct{ Nameserver []string } }
						if yaml.Unmarshal(out.Body.Bytes(), &round) != nil || !slices.Equal(round.DNS.Nameserver, []string{want}) {
							t.Errorf("system DNS changed: %v, want %q", round.DNS.Nameserver, want)
						}
					} else if !strings.Contains(out.Body.String(), want) {
						t.Errorf("%s lost system DNS", target)
					}
				}
			}
		}
	}
}

func TestDroppedSourceDNSPolicies(t *testing.T) {
	const source = dnsProfilePrefix + `{"servers":[{"tag":"a","type":"https","server":"192.0.2.53"},{"tag":"b","type":"https","server":"192.0.2.54"}],"final":"b","rules":[{"domain_regex":["^service[0-9]+[.]example$"],"action":"route","server":"a"}]}}`
	const policy = "  nameserver: [192.0.2.53]\n  nameserver-policy: {'+.service1.example': [192.0.2.54]}\n"
	for _, target := range []string{"singbox", "clash", "clashr"} {
		get := sourceDNSRequest(t, target, source)
		if target == "clashr" {
			get = textDNSRequest(t, target, policy)
		}
		var report inspect.Report
		diag := get("&inspect=1")
		if get("").Code != 200 || diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil || report.DNSStatus != "dns_policy_dropped" || len(report.Warnings) == 0 {
			t.Errorf("%s did not report missing rules: %s %v", target, report.DNSStatus, report.Warnings)
		}
		checkStrictDNSLoss(t, get)
	}
	simple := strings.Replace(source, `"domain_regex":["^service[0-9]+[.]example$"]`, `"domain":["service1.example"]`, 1)
	for _, out := range []string{sourceDNSRequest(t, "singbox", simple)("&strict=1").Body.String(), textDNSRequest(t, "clash", policy)("&strict=1").Body.String()} {
		if !strings.Contains(out, "service1.example") {
			t.Error("representable policy dropped")
		}
	}
}

func TestDroppedSingBoxRulesWithoutServers(t *testing.T) {
	const rule = `{"domain_regex":["^x$"],"action":"route","server":"a"}`
	for _, rules := range []string{rule, ""} {
		get := sourceDNSRequest(t, "singbox", dnsProfilePrefix+`{"servers":[],"rules":[`+rules+`]}}`)
		var report inspect.Report
		diag := get("&inspect=1")
		if get("").Code != 200 || diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil {
			t.Fatal("failed to convert or inspect empty server list")
		}
		if rules == "" {
			if report.DNSStatus != "default" || get("&strict=1").Code != 200 {
				t.Error("empty rules unexpectedly triggered strict DNS")
			}
			continue
		}
		if report.DNSStatus != "dns_policy_dropped" || !strings.Contains(strings.Join(report.Warnings, " "), "省略 1 条") {
			t.Errorf("missing rule loss: %s %v", report.DNSStatus, report.Warnings)
		}
		checkStrictDNSLoss(t, get)
	}
}

// https://sing-box.sagernet.org/configuration/dns/rule_action/ distinguishes
// route and evaluate from actions that need no target resolver.
func TestClashDefaultsWithoutSingBoxServers(t *testing.T) {
	for _, tc := range []struct {
		action, rule string
		dropped      bool
	}{
		{"route", `{"domain_regex":["^x$"],"action":"route","server":"a"}`, true},
		{"evaluate", `{"domain":["x.example"],"action":"evaluate","server":"a"}`, true},
		{"reject", `{"domain":["x.example"],"action":"reject"}`, false},
		{"predefined", `{"domain":["x.example"],"action":"predefined","rcode":"NXDOMAIN"}`, false},
	} {
		t.Run(tc.action, func(t *testing.T) {
			get := sourceDNSRequest(t, "clash", dnsProfilePrefix+`{"servers":[],"rules":[`+tc.rule+`]}}`)
			var cfg struct {
				DNS struct {
					Respect bool                `yaml:"respect-rules"`
					Proxy   []string            `yaml:"proxy-server-nameserver"`
					Policy  map[string][]string `yaml:"nameserver-policy"`
				}
			}
			out := get("")
			if out.Code != 200 || yaml.Unmarshal(out.Body.Bytes(), &cfg) != nil {
				t.Fatalf("invalid Clash output, status %d", out.Code)
			}
			if !cfg.DNS.Respect || !slices.Equal(cfg.DNS.Proxy, []string{"223.5.5.5", "119.29.29.29"}) ||
				!slices.Equal(cfg.DNS.Policy["+.cn"], []string{"https://doh.pub/dns-query", "https://dns.alidns.com/dns-query"}) ||
				!slices.Contains(cfg.DNS.Policy["+.local"], "223.5.5.5") {
				t.Errorf("missing Clash DNS defaults: %+v", cfg.DNS)
			}
			var report inspect.Report
			diag := get("&inspect=1")
			if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil {
				t.Fatalf("invalid inspection, status %d", diag.Code)
			}
			warnings := strings.Join(report.Warnings, " ")
			if tc.dropped {
				if report.DNSStatus != "dns_policy_dropped" || !strings.Contains(warnings, "省略 1 条") {
					t.Errorf("expected rule loss, got %s %q", report.DNSStatus, warnings)
				}
				checkStrictDNSLoss(t, get)
			} else if report.DNSStatus != "default" || !strings.Contains(warnings, tc.action) || get("&strict=1").Code != 200 {
				t.Errorf("unexpected action diagnostic: %s %q", report.DNSStatus, warnings)
			}
		})
	}
}

func TestNativeDNSOverrides(t *testing.T) {
	// https://wiki.metacubex.one/config/dns/ uses boolean settings.
	// https://yaml.org/type/bool.html lists the YAML 1.1 spellings.
	for _, tc := range []struct {
		value   string
		enabled bool
	}{
		{"yes", true}, {"on", true}, {"Y", true}, {"On", true}, {"YES", true},
		{"no", false}, {"off", false}, {"n", false}, {"false", false}, {"'false'", false}, {"0", false}, {"'0'", false},
	} {
		for _, setting := range []struct {
			key  string
			warn bool
		}{
			{"prefer-h3", tc.enabled}, {"enable", !tc.enabled},
		} {
			dns := "  nameserver: [192.0.2.53]\n  " + setting.key + ": " + tc.value + "\n"
			if setting.key == "prefer-h3" {
				dns += "  enable: true\n"
			}
			get := textDNSRequest(t, "stash", dns)
			if setting.key == "prefer-h3" {
				out := get("")
				if out.Code != 200 || strings.Contains(out.Body.String(), "prefer-h3:") {
					t.Errorf("Stash failed to omit prefer-h3=%s", tc.value)
				}
			}
			var report inspect.Report
			diag := get("&strict=1&inspect=1")
			if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil {
				t.Fatalf("invalid inspection: %d", diag.Code)
			}
			if setting.warn {
				if report.DNSStatus != "translated" || !strings.Contains(strings.Join(report.Warnings, " "), setting.key) {
					t.Errorf("%s=%s: missing override warning: %+v", setting.key, tc.value, report.Warnings)
				}
			} else if report.DNSStatus != "preserved" || len(report.Warnings) > 0 {
				t.Errorf("%s=%s: status=%s warnings=%v", setting.key, tc.value, report.DNSStatus, report.Warnings)
			}
		}
	}
	for _, tc := range []struct{ target, setting, key string }{
		{"clash", "enable: false", "enable"},
		{"stash", "prefer-h3: true", "prefer-h3"},
		{"stash", "prefer-h3: 1", "prefer-h3"},
		{"stash", "prefer-h3: maybe", "prefer-h3"},
		{"stash", "prefer-h3: null", "prefer-h3"},
		{"stash", "enable: false", "enable"},
	} {
		get := textDNSRequest(t, tc.target, "  nameserver: [192.0.2.53]\n  "+tc.setting+"\n")
		out := get("&strict=1")
		if out.Code != 200 || !strings.Contains(out.Body.String(), "enable: true") || strings.Contains(out.Body.String(), "prefer-h3:") {
			t.Errorf("unexpected %s output for %s", tc.target, tc.setting)
		}
		var report inspect.Report
		if json.Unmarshal(get("&inspect=1").Body.Bytes(), &report) != nil || report.DNSStatus != "translated" || !strings.Contains(strings.Join(report.Warnings, " "), tc.key) {
			t.Errorf("%s %s: status=%s warnings=%v", tc.target, tc.setting, report.DNSStatus, report.Warnings)
		}
	}
}

func TestSurgeDNSAfterProxyLimit(t *testing.T) {
	const node = "n = trojan, n.example, 443, password=test\n"
	const general = "[General]\ndns-server = 192.0.2.53\n"
	for _, tc := range []struct {
		name, tail string
		warnings   []string
	}{
		{"at limit", general, nil},
		{"over limit", node + general, []string{"node limit reached"}},
		{"repeated trailing DNS", node + strings.Repeat("[General]\ndns-server = "+strings.Repeat("192.0.2.53,", 130)+"\n", 2), []string{"node limit reached"}},
		{"later proxy section", node + general + "[Proxy]\n" + node, []string{"node limit reached"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			get := sourceDNSRequest(t, "clash", "[Proxy]\n"+strings.Repeat(node, 5000)+tc.tail)
			diag := get("&inspect=1")
			var report inspect.Report
			if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil ||
				report.InputNodes != 5000 || report.DNSStatus != "translated" || !slices.Equal(report.Warnings, tc.warnings) {
				t.Errorf("status=%d nodes=%d DNS=%q warnings=%v", diag.Code, report.InputNodes, report.DNSStatus, report.Warnings)
			}
			if out := get(""); out.Code != 200 || !strings.Contains(out.Body.String(), "192.0.2.53") {
				t.Errorf("trailing DNS missing from conversion, status=%d", out.Code)
			}
		})
	}
}

func TestNativeDirectOnlyDNS(t *testing.T) {
	const direct = "  enable: true\n  direct-nameserver: [192.0.2.60]\n"
	for _, target := range []string{"clash", "stash"} {
		get := textDNSRequest(t, target, direct)
		out := get("&strict=1")
		var report inspect.Report
		if out.Code != 200 || out.Header().Get("Warning") != "" || !strings.Contains(out.Body.String(), "direct-nameserver:") ||
			!strings.Contains(out.Body.String(), "192.0.2.60") || json.Unmarshal(get("&strict=1&inspect=1").Body.Bytes(), &report) != nil ||
			report.DNSStatus != "preserved" || len(report.Warnings) != 0 {
			t.Errorf("%s: standalone direct resolver missing or misreported: %d %q", target, out.Code, report.DNSStatus)
		}
	}
	for _, target := range []string{"clashr", "singbox", "surge6", "surge4", "surfboard", "loon", "quanx"} {
		t.Run(target, func(t *testing.T) {
			get := textDNSRequest(t, target, direct)
			out, diag := get(""), get("&inspect=1")
			if out.Code != 200 || !slices.Equal(out.Header().Values("Warning"), []string{poolWarning}) ||
				strings.Contains(out.Body.String(), "192.0.2.60") {
				t.Errorf("status=%d warnings=%q, want omitted direct pool with warning", out.Code, out.Header().Values("Warning"))
			}
			var report inspect.Report
			if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil ||
				report.DNSStatus != "dns_pool_approximated" || len(report.Warnings) != 1 ||
				!strings.Contains(report.Warnings[0], "已省略 1 个直连专用解析器") {
				t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
			}
			checkStrictDNSLoss(t, get)
		})
	}
}

func TestTextSystemAndExtraDoHLoss(t *testing.T) {
	for _, target := range []string{"loon", "surge6", "quanx", "surge4", "surfboard"} {
		for _, system := range []string{"system", "system://#DIRECT"} {
			get := textDNSRequest(t, target, "  nameserver: ['"+system+"']\n")
			var report inspect.Report
			const want = "已省略 1 个源 DNS 解析器（无法保留系统 DNS），已改用目标默认 DNS"
			if get("").Header().Get("Warning") != poolWarning || json.Unmarshal(get("&inspect=1").Body.Bytes(), &report) != nil || report.DNSStatus != "dns_resolver_replaced" || strings.Join(report.Warnings, " ") != want {
				t.Errorf("%s %s missing replacement diagnostic", target, system)
			}
			checkStrictDNSLoss(t, get)
		}
	}
	for _, target := range []string{"loon", "surge6", "quanx"} {
		get := textDNSRequest(t, target, "  nameserver: [https://192.0.2.53/dns-query, https://192.0.2.54/dns-query]\n")
		out := get("")
		if target != "quanx" {
			if !strings.Contains(out.Body.String(), "192.0.2.54") || out.Header().Get("Warning") != "" || get("&strict=1").Code != 200 {
				t.Errorf("%s changed the full DoH pool", target)
			}
			continue
		}
		var report inspect.Report
		if out.Header().Get("Warning") != poolWarning || !strings.Contains(out.Body.String(), "192.0.2.53") || strings.Contains(out.Body.String(), "192.0.2.54") ||
			json.Unmarshal(get("&inspect=1").Body.Bytes(), &report) != nil || report.DNSStatus != "dns_pool_approximated" || !strings.Contains(strings.Join(report.Warnings, " "), "DoH") {
			t.Error("expected only first DoH and pool diagnostic")
		}
		checkStrictDNSLoss(t, get)
	}
}

func TestInvalidDNSPortAcrossInputs(t *testing.T) {
	const ini = "[General]\ndns-server = 192.0.2.53, 192.0.2.54:70000\n[Proxy]\nn = trojan,n.example,443,password=test\n"
	for _, get := range []func(string) *httptest.ResponseRecorder{
		sourceDNSRequest(t, "clash", ini),
		textDNSRequest(t, "clash", "  nameserver: [192.0.2.53, '192.0.2.54:70000']\n"),
		textDNSRequest(t, "clash", "  direct-nameserver: [192.0.2.53, '192.0.2.54:70000']\n"),
	} {
		out := get("")
		var report inspect.Report
		if out.Code != 200 || out.Header().Get("Warning") != poolWarning || !strings.Contains(out.Body.String(), "192.0.2.53") || strings.Contains(out.Body.String(), "70000") ||
			json.Unmarshal(get("&inspect=1").Body.Bytes(), &report) != nil || report.DNSStatus != "dns_pool_approximated" || len(report.Warnings) == 0 {
			t.Errorf("expected warning and valid address, status=%d", out.Code)
		}
		checkStrictDNSLoss(t, get)
	}
	get := sourceDNSRequest(t, "clash", strings.Replace(ini, "192.0.2.53, ", "", 1))
	if get("").Code != 422 {
		t.Error("expected failure when the only resolver is invalid")
	}
}

func TestSingBoxStrictResolverPools(t *testing.T) {
	const pair = "[https://192.0.2.53/dns-query, https://192.0.2.54/dns-query]"
	for _, dns := range []string{"  nameserver: " + pair + "\n", "  nameserver: [192.0.2.53]\n  nameserver-policy: {'+.service.example': " + pair + "}\n"} {
		get := textDNSRequest(t, "singbox", dns)
		var report inspect.Report
		out := get("")
		if out.Code != 200 || out.Header().Get("Warning") != poolWarning || json.Unmarshal(get("&inspect=1").Body.Bytes(), &report) != nil || report.DNSStatus != "dns_pool_approximated" {
			t.Errorf("missing pool warning for %s", dns)
		}
		checkStrictDNSLoss(t, get)
	}
}
