package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
)

func TestTextDNSResolverCompatibility(t *testing.T) {
	for _, target := range []string{"clash", "clashr", "singbox", "surge6", "loon", "quanx"} {
		limited := target == "loon" || target == "quanx"
		for _, tc := range []struct {
			kind, address, host string
			omitted             bool
		}{
			{"DoT", "tls://dot.example", "dot.example", limited},
			{"TCP", "tcp://192.0.2.53", "192.0.2.53", limited},
			{"UDP", "udp.example", "udp.example", limited || target == "surge6"},
			{"远程 UDP", "1.1.1.1", "1.1.1.1", limited || target == "surge6"},
			{"DoH", "https://doh.example/dns-query", "doh.example", false},
		} {
			t.Run(target+"/"+tc.kind, func(t *testing.T) {
				get := textDNSRequest(t, target, "  nameserver: ["+tc.address+"]\n")
				out := get("")
				if out.Code != 200 || strings.Contains(out.Body.String(), tc.host) == tc.omitted {
					t.Fatalf("status=%d, expected omitted=%t", out.Code, tc.omitted)
				}
				if !tc.omitted {
					if out.Header().Get("Warning") != "" || get("&strict=1").Code != 200 {
						t.Error("representable resolver triggered degradation")
					}
					return
				}
				if out.Header().Get("Warning") != poolWarning || out.Body.String() != textDNSRequest(t, target, "")("").Body.String() {
					t.Error("expected default DNS and pool warning")
				}
				var report inspect.Report
				diag := get("&inspect=1")
				if json.Unmarshal(diag.Body.Bytes(), &report) != nil || report.DNSStatus != "dns_resolver_replaced" ||
					!strings.Contains(strings.Join(report.Warnings, " "), tc.kind) || strings.Contains(diag.Body.String(), tc.host) {
					t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
				}
				checkStrictDNSLoss(t, get)
			})
		}
	}
}

func TestTextDNSMixedResolverLoss(t *testing.T) {
	for _, tc := range []struct{ target, servers, keep, count string }{
		{"loon", "tls://dot.example, https://doh.example, quic://doq.example", "doq-server = quic://doq.example:853", "1"},
		{"loon", "tcp://192.0.2.53, udp.example, 192.0.2.55", "dns-server = 192.0.2.55", "2"},
		{"surge6", "udp.example, https://doh.example", "https://doh.example", "1"},
		{"quanx", "tcp://192.0.2.53, https://doh.example", "doh-server=https://doh.example", "1"},
		{"quanx", "udp.example, h3://doh.example", "prefer-doh3\ndoh-server=https://doh.example", "1"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			get := textDNSRequest(t, tc.target, "  nameserver: ["+tc.servers+"]\n")
			out := get("")
			if out.Code != 200 || out.Header().Get("Warning") != poolWarning || !strings.Contains(out.Body.String(), tc.keep) {
				t.Errorf("status=%d, expected %q and warning", out.Code, tc.keep)
			}
			var report inspect.Report
			if json.Unmarshal(get("&inspect=1").Body.Bytes(), &report) != nil || report.DNSStatus != "dns_pool_approximated" ||
				!strings.Contains(strings.Join(report.Warnings, " "), "省略 "+tc.count+" 个") {
				t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
			}
			checkStrictDNSLoss(t, get)
		})
	}
}

func TestSurgeRemotePlainDNS(t *testing.T) {
	get := textDNSRequest(t, "surge6", "  nameserver: [192.0.2.54]\n  fallback: [tcp://192.0.2.53]\n")
	out := get("")
	if out.Code != 200 || out.Header().Get("Warning") != poolWarning ||
		!strings.Contains(out.Body.String(), "dns-server = 192.0.2.54") || strings.Contains(out.Body.String(), "192.0.2.53") {
		t.Errorf("expected only the direct resolver with a warning, status=%d warning=%q", out.Code, out.Header().Get("Warning"))
	}
	var report inspect.Report
	if json.Unmarshal(get("&inspect=1").Body.Bytes(), &report) != nil || report.DNSStatus != "dns_pool_approximated" ||
		!strings.Contains(strings.Join(report.Warnings, " "), "远程 TCP") {
		t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
	}
	checkStrictDNSLoss(t, get)
}
