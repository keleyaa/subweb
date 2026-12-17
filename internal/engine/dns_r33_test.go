package engine

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestDNSZoneR33(t *testing.T) {
	for _, tc := range []struct {
		address, kind string
		port          int
	}{
		{"fe80::1%en0", "udp", 0}, {"fe80::1%25en0", "udp", 0}, {"[fe80::1%25en0]:5353", "udp", 5353},
		{"[fe80::1%en0]:5353", "udp", 5353}, {"udp://[fe80::1%en0]:5353", "udp", 5353},
		{"tcp://[fe80::1%25en0]:5353", "tcp", 5353}, {"tls://[fe80::1%en0]:8853", "tls", 8853},
		{"quic://[fe80::1%25en0]:853", "quic", 853}, {"https://[fe80::1%en0]:8443/dns-query", "https", 8443},
		{"https://[fe80::1%en0]:8443/dns-query?token=%25a", "https", 8443},
		{"h3://[fe80::1%25en0]:8443/dns-query", "h3", 8443},
	} {
		t.Run(tc.address, func(t *testing.T) {
			srv, ok := parser.ParseDNSServerString(tc.address)
			if !ok || srv.Host != "fe80::1%en0" || !srv.IsIP || srv.Port != tc.port || srv.Type != tc.kind {
				t.Fatalf("parse: %+v", srv)
			}
			src := r32Clash + "dns:\n  enable: true\n  nameserver: ['" + tc.address + "']\n"
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
				dns := r32RenderedDNS(t, src, target)
				item := dns["nameserver"].([]any)[0].(string)
				if strings.Contains(item, "%2525en0") || !strings.Contains(item, "%25en0") || strings.HasPrefix(item, "h3://") {
					t.Errorf("%s: %s", target, item)
				}
				got, ok := parser.ParseDNSServerString(item)
				samePort := got.Port == srv.Port || got.Port == 0 && tc.port == 853
				sameType := got.Type == tc.kind || target == ir.TargetClashR && tc.kind == "h3" && got.Type == "https"
				if !ok || got.Host != srv.Host || got.RawQuery != srv.RawQuery || !samePort || !sameType {
					t.Errorf("%s readback: %+v", target, got)
				}
			}
			if srv.RawQuery != "" {
				// A typed server path has no place for a DoH query.
				o := dnsOptions(ir.TargetSingBox)
				out, err := fidelityEngine(src).Convert(t.Context(), o)
				if err != nil || !out.DNSPoolApproximated || strings.Contains(string(out.Body), "token=") || !strings.Contains(string(out.Body), "fe80::1%en0") {
					t.Errorf("query approximation: %v %v", err, out.Meta.Warnings)
				}
				o.StrictDNS = true
				_, err = fidelityEngine(src).Convert(t.Context(), o)
				if ce, ok := err.(Error); !ok || ce.Code != "dns_incompatible" || ce.Status != 422 {
					t.Errorf("lost DNS query: %v", err)
				}
				return
			}
			raw := convertFixture(t, src, ir.TargetSingBox, false)
			if !strings.Contains(string(raw), `"server": "fe80::1%en0"`) {
				t.Errorf("typed host must be unescaped: %s", raw)
			}
		})
	}
	for _, bad := range []string{"fe80::1%", "[fe80::1%25]:53", "[fe80::1%en0]:0", "fe80::1%en0:53", "[fe80::1%en0]:65536", "tls://[fe80::1%foo%bar]", "[fe80::1%en0", "[fe80::1%en0]]", "tcp://[fe80::1%en0]:bad"} {
		if _, ok := parser.ParseDNSServerString(bad); ok {
			t.Errorf("accepted malformed endpoint %q", bad)
		}
	}
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		src := r32Clash + "dns:\n  enable: true\n  nameserver: ['https://[fe80::1%25en0]:8443/dns-query']\n"
		got := string(convertFixture(t, src, target, false))
		if !strings.Contains(got, "https://[fe80::1%25en0]:8443/dns-query") {
			t.Errorf("lost zone for %s: %s", target, got)
		}
	}
	for _, port := range []int{853, 8853} {
		addr := fmt.Sprintf("quic://[fe80::1%%25en0]:%d", port)
		got := string(convertFixture(t, r32Clash+"dns:\n  enable: true\n  nameserver: ['"+addr+"']\n", ir.TargetLoon, false))
		if !strings.Contains(got, addr) {
			t.Errorf("Loon lost DoQ: %s", got)
		}
		if u, err := url.Parse(addr); err != nil || u.Hostname() != "fe80::1%en0" {
			t.Errorf("bad DoQ URI %q", addr)
		}
	}
}

func TestMihomoDNSDefaultModeR33(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		for _, mode := range []string{"", "redir-host", "fake-ip"} {
			src := r32DNS
			if mode != "" {
				src += "  enhanced-mode: " + mode + "\n"
			}
			if mode == "fake-ip" {
				src += "  fake-ip-range: 198.19.0.1/16\n  fake-ip-filter: ['*.home']\n"
			}
			opts := dnsOptions(target)
			opts.StrictDNS = true
			if _, err := fidelityEngine(src).Convert(t.Context(), opts); err != nil {
				t.Errorf("%s %s: %v", target, mode, err)
			}
			dns := r32RenderedDNS(t, src, target)
			if mode == "fake-ip" {
				if dns["enhanced-mode"] != "fake-ip" || dns["fake-ip-range"] != "198.19.0.1/16" || fmt.Sprint(dns["fake-ip-filter"]) != "[*.home]" {
					t.Errorf("bad explicit fake-ip: %v", dns)
				}
			} else if dns["enhanced-mode"] == "fake-ip" || dns["fake-ip-range"] != nil || dns["fake-ip-filter"] != nil || mode == "redir-host" && dns["enhanced-mode"] != "redir-host" {
				t.Errorf("changed DNS mode for %s: %v", target, dns)
			}
		}
	}
}

func verifyDNSR33(t *testing.T, src string, target ir.Target, status string, mentions ...string) {
	t.Helper()
	opt := dnsOptions(target)
	opt.StrictDNS = true
	e := fidelityEngine(src)
	out, err := e.Convert(t.Context(), opt)
	if err != nil {
		t.Errorf("%s: %v", target, err)
		return
	}
	diag, err := e.Inspect(t.Context(), opt)
	if err != nil || !strings.Contains(string(diag.Body), `"dnsStatus": "`+status+`"`) {
		t.Errorf("%s: expected %s, warnings %v, error %v", target, status, out.Meta.Warnings, err)
	}
	for _, key := range mentions {
		if !strings.Contains(string(diag.Body), key) || !strings.Contains(strings.Join(out.Meta.Warnings, " "), key) {
			t.Errorf("%s: missing %s: %v", target, key, out.Meta.Warnings)
		}
	}
}

func TestMihomoDNSNativeR33(t *testing.T) {
	const policy = r32DNS + "  nameserver-policy: {'keyword:example': [1.1.1.1]}\n"
	const settings = r32Clash + "dns:\n  enable: true\n  ipv6: true\n"
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		status := "preserved"
		if target == ir.TargetClashR {
			checkR32DNSLoss(t, policy, target, "分流策略", "dns_policy_dropped")
			status = "translated"
		} else {
			verifyDNSR33(t, policy, target, "preserved")
			dns := r32RenderedDNS(t, policy, target)
			if !strings.Contains(fmt.Sprint(dns["nameserver-policy"]), "keyword:example:[1.1.1.1]") {
				t.Errorf("%s: %v", target, dns)
			}
		}
		verifyDNSR33(t, settings, target, status)
		for _, extra := range []string{"", "  nameserver: []\n"} {
			src := settings + extra
			if extra != "" {
				verifyDNSR33(t, src, target, "translated", "空的 nameserver")
			}
			dns := r32RenderedDNS(t, src, target)
			if len(dns) != 2 || dns["enable"] != true || dns["ipv6"] != true {
				t.Errorf("%s synthetic defaults: %v", target, dns)
			}
		}
	}
}

func TestClashRDNSLossR33(t *testing.T) {
	const filters = "  fallback: [8.8.8.8]\n  fallback-filter: {domain: ['+.example.net'], geoip: true, geoip-code: CN, ipcidr: ['240.0.0.0/4']}\n"
	const source = r32DNS + filters
	verifyDNSR33(t, source, ir.TargetClashR, "translated")
	dns := r32RenderedDNS(t, source, ir.TargetClashR)
	if fmt.Sprint(dns["fallback-filter"]) != "map[domain:[+.example.net] geoip:true geoip-code:CN ipcidr:[240.0.0.0/4]]" {
		t.Errorf("missing filter %v", dns)
	}
	for _, src := range []string{r32Clash + "dns:\n  enable: false\n", strings.Replace(source, "enable: true", "enable: false", 1), strings.Replace(source, "  enable: true\n", "", 1)} {
		verifyDNSR33(t, src, ir.TargetClashR, "translated", "dns.enable")
	}
	const empty = r32Clash + "dns:\n  enable: true\n  nameserver: []\n" + filters
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		verifyDNSR33(t, empty, target, "translated", "空的 nameserver")
		dns := r32RenderedDNS(t, empty, target)
		if dns["nameserver"] != nil || fmt.Sprint(dns["fallback"]) != "[8.8.8.8]" || dns["fallback-filter"] == nil {
			t.Errorf("%s wrong pools: %v", target, dns)
		}
	}
	checkR32DNSLoss(t, source+"  prefer-h3: true\n", ir.TargetClashR, "prefer-h3", "dns_pool_approximated")
	checkR32DNSLoss(t, strings.Replace(source, "{domain:", "{geosite: [cn], domain:", 1), ir.TargetClashR, "fallback-filter", "dns_pool_approximated")
	checkR32DNSLoss(t, "[General]\ndns-server = 223.5.5.5\nencrypted-dns-server = https://1.1.1.1/dns-query\n"+r32Surge, ir.TargetClashR, "直连", "dns_pool_approximated")
}

func TestDNSTrailingRootR33(t *testing.T) {
	for _, tc := range []struct {
		addr, host string
		domestic   bool
	}{
		{"https://223.5.5.5./dns-query", "223.5.5.5", true},
		{"https://1.1.1.1./dns-query", "1.1.1.1", false},
		{"udp://8.8.8.8.", "8.8.8.8", false},
		{"223.5.5.5.:5353", "223.5.5.5", true},
		{"https://[2606:4700:4700::1111.]:8443/dns-query", "2606:4700:4700::1111", false},
		{"[2001:4860:4860::8888.]", "2001:4860:4860::8888", false},
		{"2001:4860:4860::8888.", "2001:4860:4860::8888", false},
	} {
		t.Run(tc.addr, func(t *testing.T) {
			srv, ok := parser.ParseDNSServerString(tc.addr)
			if !ok || srv.Host != tc.host || !srv.IsIP || strings.Contains(srv.Raw, tc.host+".") || ir.IsDomesticDNS(srv) != tc.domestic {
				t.Errorf("root dot: %+v", srv)
			}
			src := r32Clash + "dns:\n  enable: true\n  nameserver: ['" + tc.addr + "']\n"
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
				item := r32RenderedDNS(t, src, target)["nameserver"].([]any)[0].(string)
				if !strings.Contains(item, tc.host) || strings.Contains(item, tc.host+".") {
					t.Errorf("%s: got %s", target, item)
				}
			}
			b := convertFixture(t, src, ir.TargetSingBox, false)
			var c struct {
				DNS struct{ Servers []map[string]any }
			}
			if err := json.Unmarshal(b, &c); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, s := range c.DNS.Servers {
				if s["server"] == tc.host && s["domain_resolver"] == nil {
					found = true
				}
			}
			if !found {
				t.Errorf("should be a literal: %+v", c.DNS.Servers)
			}
		})
	}
	for _, addr := range []string{"https://resolver.example./dns-query", "udp://test.example.:57", "resolver.example."} {
		if s, ok := parser.ParseDNSServerString(addr); !ok || s.IsIP || !strings.HasSuffix(s.Host, ".") {
			t.Errorf("domain lost root: %s", addr)
		}
	}
	const raw = "https://1.1.1.1.:8443/path/1.1.1.1.?p=1.1.1.1.#h3=true"
	if s, ok := parser.ParseDNSServerString(raw); !ok || s.Raw != strings.Replace(raw, "1.1.1.1.", "1.1.1.1", 1) {
		t.Errorf("modified path: %+v", s)
	}
	for _, addr := range []string{"1.1.1.1..", "https://1.1.1.1../dns-query", "https://[::1..]/dns-query"} {
		if _, ok := parser.ParseDNSServerString(addr); ok {
			t.Errorf("accepted malformed root: %s", addr)
		}
	}
}
