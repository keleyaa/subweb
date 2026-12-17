package parser

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestMihomoResolverContainers(t *testing.T) {
	for _, key := range []string{"nameserver", "default-nameserver", "fallback", "proxy-server-nameserver", "direct-nameserver"} {
		d, err := parseMihomoDNS(t.Context(), map[string]any{key: "192.0.2.53"}, nil, nil)
		if _, exists := d.RawMihomoDNS[key]; err != nil || exists || !d.DroppedResolvers || d.LostNameservers != (key == "nameserver") {
			t.Errorf("%s: %+v %v", key, d, err)
		}
	}
	for _, key := range []string{"nameserver-policy", "proxy-server-nameserver-policy"} {
		d, err := parseMihomoDNS(t.Context(), map[string]any{key: []any{"192.0.2.53"}}, nil, nil)
		if err != nil || !d.DroppedResolvers || d.RawMihomoDNS[key] != nil {
			t.Errorf("%s: %+v %v", key, d, err)
		}
		const scalar = "https://dns.example/dns-query?x=a,b#n"
		policy := map[any]any{123: []any{"bad!!", "192.0.2.54"}, "single": scalar, "multi": "192.0.2.1#n,192.0.2.2#n", "bad": "192.0.2.1,192.0.2.2", "empty": nil}
		d, err = parseMihomoDNS(t.Context(), map[string]any{key: policy}, []ir.ProxyNode{{Name: "n"}}, nil)
		p, ok := d.RawMihomoDNS[key].(map[string]any)
		if err != nil || !d.DroppedResolvers || !ok || len(p) != 4 || p["single"] != scalar {
			t.Fatalf("%s: %v %v", key, d.RawMihomoDNS, err)
		}
		for k, want := range map[string]int{"123": 1, "multi": 0, "bad": 0} {
			if a, ok := p[k].([]string); !ok || len(a) != want || want == 1 && a[0] != "192.0.2.54" {
				t.Errorf("%s %s: %v", key, k, p[k])
			}
		}
		policies := d.Policies
		if key == "proxy-server-nameserver-policy" {
			policies = d.ProxyPolicies
		}
		if len(policies) != 4 {
			t.Fatalf("policies: %v", policies)
		}
		for _, rule := range policies {
			if rule.Pattern == "single" && (len(rule.Servers) != 1 || rule.Servers[0].RawQuery != "x=a,b" || rule.Servers[0].DetourTag != "n") {
				t.Errorf("bad scalar: %v", rule)
			}
		}
	}
}

func TestUnnamedDNSAndOutboundTags(t *testing.T) {
	src := `{"outbounds":[{"type":"selector","outbounds":["n"]}],"dns":{"servers":[{"type":"udp","server":"192.0.2.53"},{"tag":"named","type":"udp","server":"192.0.2.54"}],"rules":[{"domain":"d.example"},{"server":"","domain":"e.example"},{"server":"named","domain":"f.example"}]}}`
	p, err := ParseSubscription([]byte(src), ir.SourceMeta{})
	d := p.DNS
	if err != nil || d.FinalServer == nil || d.FinalServer.Host != "192.0.2.53" || d.DroppedPolicies != 2 || len(d.Policies) != 1 || d.Policies[0].Pattern != "f.example" || d.SourceGroupNames[""] {
		t.Fatalf("dns=%+v err=%v", d, err)
	}
}

func TestBareDNSHostnames(t *testing.T) {
	for _, raw := range []string{"a..b", "-bad.example", "a.-bad.example", "bad-.example", "off", "12345", "dns.", "word:53", strings.Repeat("a", 64) + ".example"} {
		if _, ok := ParseDNSServerString(raw); ok {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, raw := range []string{"a.b", "dns-a.example:53", "192.0.2.1", "2001:db8::53", "tls://dns", strings.Repeat("a", 63) + ".example"} {
		if _, ok := ParseDNSServerString(raw); !ok {
			t.Errorf("rejected %q", raw)
		}
	}
}

func TestMergeHostOnlyDNSLoss(t *testing.T) {
	hosts := ir.Profile{DNS: ir.SemanticDNS{HasSourceDNS: true, Hosts: map[string]string{"a.example": "192.0.2.1"}, DroppedResolvers: true}}
	full := ir.Profile{DNS: ir.SemanticDNS{HasSourceDNS: true, DirectServers: []ir.DNSServer{{Type: "udp", Host: "192.0.2.53"}}}}
	for _, profiles := range [][]ir.Profile{{hosts}, {hosts, full}, {full, hosts}} {
		dns := MergeProfiles(profiles).DNS
		if !dns.DroppedResolvers || !dns.HasSourceDNS || len(dns.Hosts) != 1 || len(dns.DirectServers) != len(profiles)-1 {
			t.Errorf("lost diagnostics: %+v", dns)
		}
	}
}

func TestTypedDNSAddressValidation(t *testing.T) {
	for _, port := range []any{-1, "bad", "443", 443.9, 65536, true} {
		if raw := typedDNSAddress("https", map[string]any{"server": "dns.example", "server_port": port}); raw != "" {
			t.Errorf("accepted port %v: %s", port, raw)
		}
	}
	for _, port := range []any{nil, 0, 443.0, 8443} {
		if raw := typedDNSAddress("https", map[string]any{"server": "dns.example", "server_port": port}); raw == "" {
			t.Errorf("rejected port %v", port)
		}
	}
	for _, host := range []string{"192.0.2.1#h3=true", "192.0.2.1/x", "user@192.0.2.1", "a,b.example", "a?.example", "a b", "a.-b.example"} {
		if raw := typedDNSAddress("https", map[string]any{"server": host}); raw != "" {
			t.Errorf("accepted %q", host)
		}
	}
	for _, address := range []string{"https://user@dns.example/dns-query", "https://a,b.example/", "tls://a..b", "dhcp", "dhcp://en0"} {
		if _, ok := ParseDNSServerString(address); ok {
			t.Errorf("accepted %q", address)
		}
	}
}
