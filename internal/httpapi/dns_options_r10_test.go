package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func textDNSRequest(t *testing.T, target, dns string) func(string) *httptest.ResponseRecorder {
	t.Helper()
	return sourceDNSRequest(t, target, "proxies:\n  - {name: n, udp: true, type: trojan, server: n.example, port: 443, password: test}\ndns:\n"+dns)
}

func sourceDNSRequest(t *testing.T, target, source string) func(string) *httptest.ResponseRecorder {
	t.Helper()
	s := newTestServer(t)
	f := dnsFixture(source)
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	path := "/sub?url=https%3A%2F%2Fsource.example%2Fs&target=" + target
	return func(params string) *httptest.ResponseRecorder {
		return do(s, http.MethodGet, "api.example.com", path+params, "", nil)
	}
}

func TestTextDNSClientSubnet(t *testing.T) {
	const doh = "https://dns.example/dns-query"
	const primary = "  nameserver: [" + doh + "]\n"
	for _, target := range []string{"surge6", "loon", "quanx"} {
		for _, tc := range []struct{ name, dns, resolver string }{
			{"DoH", "  nameserver: ['" + doh + "#ecs=192.0.2.0/24']\n", doh},
			{"UDP", "  nameserver: ['192.0.2.53#ecs=2001:db8::/64&ecs-override=true']\n", "192.0.2.53"},
			{"invalid after duplicate", "  nameserver: [" + doh + ", '" + doh + "#ecs=invalid-value']\n", doh},
			{"bootstrap", primary + "  default-nameserver: ['192.0.2.53#ecs=192.0.2.0/24']\n", doh},
			{"native direct", primary + "  direct-nameserver: ['192.0.2.53#ecs=192.0.2.0/24']\n", doh},
			{"only native direct", "  direct-nameserver: ['192.0.2.53#ecs=192.0.2.0/24']\n", "223.5.5.5"},
		} {
			t.Run(target+"/"+tc.name, func(t *testing.T) {
				get := textDNSRequest(t, target, tc.dns)
				out := get("&preserve=1")
				if out.Code != http.StatusOK || out.Header().Get("Warning") != `299 subweb "dns_group_approximated"` ||
					!strings.Contains(out.Body.String(), tc.resolver) || strings.Contains(out.Body.String(), "ecs=") {
					t.Errorf("conversion=%d warning=%q, want preserved resolver with ECS warning", out.Code, out.Header().Get("Warning"))
				}
				diag := get("&preserve=1&inspect=1")
				var report inspect.Report
				wantWarnings := 1
				if strings.Contains(tc.dns, "direct-nameserver:") {
					wantWarnings++
				}
				if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil ||
					report.DNSStatus != "dns_group_approximated" || len(report.Warnings) != wantWarnings ||
					!strings.Contains(diag.Body.String(), "ECS") || strings.Contains(diag.Body.String(), "sing-box") ||
					(wantWarnings == 2 && !strings.Contains(diag.Body.String(), "已省略 1 个直连专用解析器")) ||
					strings.Contains(diag.Body.String(), "invalid-value") {
					t.Errorf("diagnosis=%d status=%q warnings=%v", diag.Code, report.DNSStatus, report.Warnings)
				}
				checkStrictDNSLoss(t, get)
			})
		}
		t.Run(target+"/without ECS", func(t *testing.T) {
			get := textDNSRequest(t, target, primary)
			rr := get("&strict=1&inspect=1")
			var report inspect.Report
			if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &report) != nil || report.DNSStatus != "translated" || len(report.Warnings) != 0 {
				t.Errorf("status=%d diagnosis=%q warnings=%v", rr.Code, report.DNSStatus, report.Warnings)
			}
		})
	}
}

func checkStrictDNSLoss(t *testing.T, get func(string) *httptest.ResponseRecorder) {
	t.Helper()
	for _, params := range []string{"&strict=1", "&strict=1&inspect=1"} {
		rr := get(params)
		if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "dns_incompatible") {
			t.Errorf("%s: strict status=%d", params, rr.Code)
		}
	}
	for _, params := range []string{"&strict=1&preserve=0", "&strict=1&list=1"} {
		rr := get(params)
		if rr.Code != http.StatusOK || rr.Header().Get("Warning") != "" {
			t.Errorf("%s: status=%d warning=%q", params, rr.Code, rr.Header().Get("Warning"))
		}
	}
}

func TestQuanXDoH3(t *testing.T) {
	const h3 = "'https://dns.example/dns-query#h3=true'"
	const other = "'h3://[2001:db8::53]:8443/custom?foo=bar'"
	const plain = "'https://plain.example/dns-query'"
	for _, tc := range []struct {
		name, servers, wantDoH, warning string
		prefer                          bool
	}{
		{"single", h3, "https://dns.example/dns-query", "1 个", true},
		{"multiple", h3 + ", " + other, "https://dns.example/dns-query, https://[2001:db8::53]:8443/custom?foo=bar", "2 个", true},
		{"mixed", h3 + ", " + plain, "https://plain.example/dns-query", "1 个", false},
		{"mixed reverse", plain + ", " + h3 + ", " + other, "https://plain.example/dns-query", "2 个", false},
		{"mixed UDP", "192.0.2.53, " + h3, "", "1 个", false},
		{"remote UDP omitted by text target", "1.1.1.1, " + h3, "https://dns.example/dns-query", "1 个", true},
		{"direct", "'https://dns.example/dns-query#DIRECT&h3=true'", "https://dns.example/dns-query", "1 个", true},
		{"plain", plain, "https://plain.example/dns-query", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			get := textDNSRequest(t, "quanx", "  nameserver: ["+tc.servers+"]\n")
			out := get("&strict=0")
			body := out.Body.String()
			if out.Code != http.StatusOK || strings.Contains(body, "h3://") || strings.Contains(body, "#h3=") ||
				strings.Contains(body, "\nprefer-doh3\n") != tc.prefer {
				t.Errorf("conversion=%d, want prefer-doh3=%t", out.Code, tc.prefer)
			}
			if tc.wantDoH == "" {
				if strings.Contains(body, "doh-server=") || !strings.Contains(body, "\nserver=192.0.2.53\n") {
					t.Error("mixed pool lost its plain DNS resolver")
				}
			} else if !strings.Contains(body, "\ndoh-server="+tc.wantDoH+"\n") || strings.Count(body, "doh-server=") != 1 {
				t.Errorf("expected one doh-server line with %q", tc.wantDoH)
			}
			diag := get("&inspect=1")
			var report inspect.Report
			if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil {
				t.Fatalf("inspection failed: status=%d", diag.Code)
			}
			if tc.warning == "" {
				if report.DNSStatus != "translated" || len(report.Warnings) > 0 || get("&strict=1").Code != http.StatusOK {
					t.Errorf("plain DoH diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
				}
				return
			}
			if report.DNSStatus != "dns_pool_approximated" || len(report.Warnings) != 1 ||
				!strings.Contains(report.Warnings[0], tc.warning) || !strings.Contains(report.Warnings[0], "HTTP/3") ||
				strings.Contains(report.Warnings[0], "HTTP/2") != tc.prefer || strings.Contains(report.Warnings[0], "默认 DNS") {
				t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
			}
			if out.Header().Get("Warning") != `299 subweb "dns_pool_approximated"` {
				t.Errorf("missing HTTP warning: %q", out.Header().Get("Warning"))
			}
			checkStrictDNSLoss(t, get)
		})
	}
}

func TestQuanXDoH3MixedOmissions(t *testing.T) {
	for _, tc := range []struct{ name, dns, want, warning string }{
		{"other protocols", "  nameserver: [h3://dns.example, tls://dot.example, quic://quic.example, system, 1.1.1.1]\n",
			"prefer-doh3\ndoh-server=https://dns.example/dns-query", "省略 4 个其他"},
		{"ordinary DoH", "  nameserver: [h3://dns.example, https://plain.example, tls://dot.example]\n",
			"doh-server=https://plain.example/dns-query", "省略 1 个其他"},
		{"DoH overrides UDP", "  nameserver: [h3://dns.example, https://plain.example, 192.0.2.54]\n",
			"doh-server=https://plain.example/dns-query", "DoH 会覆盖普通 UDP"},
		{"primary and scoped", "  nameserver: [h3://dns.example]\n  direct-nameserver: [h3://direct.example]\n",
			"prefer-doh3\ndoh-server=https://dns.example/dns-query", "省略 1 个 DoH3"},
		{"scoped", "  nameserver: [https://plain.example]\n  default-nameserver: [h3://192.0.2.53]\n  direct-nameserver: [h3://direct.example]\n",
			"doh-server=https://plain.example/dns-query", "省略 2 个 DoH3"},
		{"only native direct", "  direct-nameserver: [h3://direct.example]\n",
			"server=223.5.5.5", "省略 1 个 DoH3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			get := textDNSRequest(t, "quanx", tc.dns)
			out := get("")
			if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), tc.want+"\n") ||
				strings.Contains(out.Body.String(), "direct.example") || strings.Contains(out.Body.String(), "192.0.2.53") {
				t.Errorf("status=%d, expected %q with no scoped resolver promoted", out.Code, tc.want)
			}
			diag := get("&inspect=1")
			var report inspect.Report
			if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil ||
				report.DNSStatus != "dns_pool_approximated" || !strings.Contains(strings.Join(report.Warnings, " "), tc.warning) {
				t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
			}
			checkStrictDNSLoss(t, get)
		})
	}
}

func TestQuanXDoH3SingBoxFinal(t *testing.T) {
	const source = `{
		"outbounds":[{"type":"trojan","tag":"n","server":"n.example","server_port":443,"password":"test"}],
		"dns":{"servers":[
			{"type":"h3","tag":"first","server":"first.example"},
			{"type":"h3","tag":"second","server":"second.example"},
			{"type":"https","tag":"plain","server":"plain.example"},
			{"type":"udp","tag":"udp","server":"192.0.2.53"}
		],"final":"FINAL"}
	}`
	for _, tag := range []string{"first", "second", "plain", "udp"} {
		t.Run(tag, func(t *testing.T) {
			get := sourceDNSRequest(t, "quanx", strings.Replace(source, "FINAL", tag, 1))
			out := get("")
			body := out.Body.String()
			h3 := tag == "first" || tag == "second"
			if out.Code != http.StatusOK || strings.Contains(body, "\nprefer-doh3\n") != h3 {
				t.Errorf("status=%d want prefer-doh3=%t", out.Code, h3)
			}
			if tag == "udp" {
				if strings.Contains(body, "doh-server=") || !strings.Contains(body, "\nserver=192.0.2.53\n") {
					t.Error("DoH overrode the selected UDP server")
				}
			} else if !strings.Contains(body, "\ndoh-server=https://"+tag+".example/dns-query\n") {
				t.Errorf("expected only %s as final DoH endpoint", tag)
			}
			if h3 {
				checkStrictDNSLoss(t, get)
			} else if rr := get("&strict=1"); rr.Code != http.StatusOK || rr.Header().Get("Warning") != "" {
				t.Errorf("inactive DoH3 should not affect the final resolver, status=%d", rr.Code)
			}
		})
	}
}

func TestQuanXDoH3WithECS(t *testing.T) {
	get := textDNSRequest(t, "quanx", "  nameserver: ['https://dns.example/dns-query#ecs=192.0.2.0/24&h3=true']\n")
	out := get("")
	if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), "prefer-doh3\n") ||
		!strings.Contains(out.Body.String(), "doh-server=https://dns.example/dns-query\n") || strings.Contains(out.Body.String(), "192.0.2.0") {
		t.Errorf("unexpected combined conversion, status=%d", out.Code)
	}
	if warnings := strings.Join(out.Header().Values("Warning"), " "); !strings.Contains(warnings, "dns_group_approximated") || !strings.Contains(warnings, "dns_pool_approximated") {
		t.Errorf("missing combined warnings: %q", warnings)
	}
	diag := get("&inspect=1")
	var report inspect.Report
	if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil || report.DNSStatus != "dns_group_approximated" ||
		!strings.Contains(diag.Body.String(), "ECS") || !strings.Contains(diag.Body.String(), "HTTP/3") {
		t.Errorf("combined diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
	}
	checkStrictDNSLoss(t, get)
}

func TestQuanXDoH3ValidatesEveryAddress(t *testing.T) {
	get := textDNSRequest(t, "quanx", "  nameserver: ['h3://dns.example/dns-query', 'h3://other.example/bad,path']\n")
	if out := get(""); out.Code != http.StatusUnprocessableEntity || !strings.Contains(out.Body.String(), "text_field_invalid") {
		t.Errorf("status=%d, expected invalid DNS address", out.Code)
	}
}
