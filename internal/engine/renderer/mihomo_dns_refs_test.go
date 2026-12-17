package renderer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestDNSProxySelectorRespectsExistingNames(t *testing.T) {
	opts := ir.ConversionOptions{Preserve: true}
	plan := ir.CompiledPlan{
		Target: ir.TargetSingBox, DNSPreserved: true,
		DNS:    ir.SemanticDNS{ProxySelector: ir.DNSProxyTag},
		Nodes:  []ir.ProxyNode{{Name: "proxy"}, {Name: "hk"}},
		Groups: []ir.ProxyGroup{{Name: "subweb-dns-proxy-1"}},
	}
	RestoreDNSGroups(&plan, opts)
	if plan.DNS.ProxySelector != "subweb-dns-proxy-2" || len(plan.Groups) != 2 {
		t.Fatalf("name collision: %+v", plan.Groups)
	}
	plan.Groups = []ir.ProxyGroup{{Name: "PROXY", Type: "select", Proxies: []string{"hk"}}}
	plan.DNS.ProxySelector = ir.DNSProxyTag
	RestoreDNSGroups(&plan, opts)
	if plan.DNS.ProxySelector != "PROXY" || len(plan.Groups) != 1 {
		t.Fatalf("existing selector not reused: %+v", plan.Groups)
	}
	plan.DNS.SourceNodeCounts = map[string]int{"Proxy": 1}
	plan.Nodes[0].SourceName = "Proxy"
	if name, err := mihomoDNSOutbound(plan, "Proxy", false); err != nil || name != "proxy" {
		t.Fatalf("source node shadowed by keyword: %s %v", name, err)
	}
	plan.DNS.SourceGroupNames = map[string]bool{"proxy": true}
	plan.DNS.DNSGroupTargets = map[string]string{"proxy": "hk"}
	if name, err := mihomoDNSOutbound(plan, "proxy", false); err != nil || name != "hk" {
		t.Fatalf("source group shadowed by keyword: %s %v", name, err)
	}
}

func TestSourceDNSGroupDoesNotBindCompiledNames(t *testing.T) {
	for _, available := range [][]string{{"hk", "jp"}, {"hk"}, {}} {
		plan := ir.CompiledPlan{
			Target: ir.TargetSingBox, DNSPreserved: true, PrimaryGroup: "primary",
			DNS: ir.SemanticDNS{
				SourceIndex: 1, SourceGroupNames: map[string]bool{"DNSGRP": true, "subweb-dns-group-3": true},
				SourceDNSGroups: []ir.ProxyGroup{{Name: "DNSGRP", Type: "select", Proxies: []string{"hk", "jp"}}},
			},
			Nodes: []ir.ProxyNode{{Name: "other"}, {Name: "subweb-dns-group-1"}},
			Groups: []ir.ProxyGroup{
				{Name: "primary", Proxies: []string{"other"}},
				{Name: "DNSGRP", Proxies: []string{"other"}},
				{Name: "subweb-dns-group-2", Proxies: []string{"other"}},
			},
		}
		for _, name := range available {
			plan.Nodes = append(plan.Nodes, ir.ProxyNode{Name: name, SourceName: name, SourceIndex: 1})
		}
		RestoreDNSGroups(&plan, ir.ConversionOptions{Preserve: true})
		tag, err := dnsGroupTag(plan, "DNSGRP", ir.DNSProxyTag)
		want := "primary"
		switch len(available) {
		case 1:
			want = "hk"
		case 2:
			want = "subweb-dns-group-4"
			group := plan.Groups[len(plan.Groups)-1]
			if group.Name != want || !reflect.DeepEqual(group.Proxies, available) {
				t.Errorf("source members changed: %+v", group)
			}
		}
		if err != nil || tag != want {
			t.Errorf("surviving %v: tag=%q want=%q err=%v", available, tag, want, err)
		}
		if plan.DNS.GroupActions.Primary != (len(available) == 0) {
			t.Error("incorrect primary fallback action")
		}
	}
}

func TestMihomoDNSReferencesFollowTheirSourceNode(t *testing.T) {
	plan := ir.CompiledPlan{
		Target: ir.TargetClash,
		DNS: ir.SemanticDNS{
			HasSourceDNS:     true,
			SourceIndex:      1,
			SourceNodeCounts: map[string]int{"node": 1},
			RawMihomoDNS: map[string]any{
				"nameserver": []any{"https://dns.example/dns-query#node&h3=true", "1.1.1.1#en0"},
				"nameserver-policy": map[string]any{
					"+.example.com": []any{"tls://dns.example#node"},
				},
			},
		},
		Nodes: []ir.ProxyNode{
			{SourceIndex: 1, SourceName: "node", Name: "[SS] 🇭🇰 node", Protocol: ir.ProtoSS},
			{SourceIndex: 2, SourceName: "node", Name: "node 2", Protocol: ir.ProtoSS},
		},
	}
	cloned := deepCloneMap(plan.DNS.RawMihomoDNS)
	if err := rewriteMihomoDNSReferences(plan, cloned); err != nil {
		t.Fatal(err)
	}
	want := []any{"https://dns.example/dns-query#%5BSS%5D%20%F0%9F%87%AD%F0%9F%87%B0%20node&h3=true", "1.1.1.1#en0"}
	if got := cloned["nameserver"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected rewritten nameservers: %#v", got)
	}
	if original := plan.DNS.RawMihomoDNS["nameserver"].([]any)[0]; original != "https://dns.example/dns-query#node&h3=true" {
		t.Fatalf("source map was mutated: %v", original)
	}
	if got := cloned["nameserver-policy"].(map[string]any)["+.example.com"].([]any)[0]; !strings.Contains(got.(string), "%5BSS%5D") {
		t.Fatalf("DNS policy node was not rewritten: %v", got)
	}
	plan.Nodes = plan.Nodes[1:]
	if err := rewriteMihomoDNSReferences(plan, deepCloneMap(plan.DNS.RawMihomoDNS)); err == nil {
		t.Fatal("filtered source node must not be rebound to another subscription")
	}
}

func TestMihomoDNSSemanticDetoursAndUnsupportedKeyword(t *testing.T) {
	plan := ir.CompiledPlan{
		Target: ir.TargetClash,
		DNS:    ir.SemanticDNS{SourceIndex: 2, HasSourceDNS: true},
		Nodes: []ir.ProxyNode{
			{Name: "same 2", SourceIndex: 1, SourceName: "same"},
			{Name: "renamed", SourceIndex: 2, SourceName: "same"},
		},
	}
	server := ir.DNSServer{Type: "h3", Host: "dns.example", Detour: "proxy", DetourNode: true, DetourTag: "same"}
	got, err := collectMihomoDNSListWithDetours(plan, ir.TargetClash, []ir.DNSServer{server})
	if err != nil || !reflect.DeepEqual(got, []string{"https://dns.example/dns-query#h3=true&renamed"}) {
		t.Fatalf("DNS transport or source detour was lost: %v, %v", got, err)
	}
	plan.Nodes = plan.Nodes[:1]
	if _, err := collectMihomoDNSListWithDetours(plan, ir.TargetClash, []ir.DNSServer{server}); err == nil {
		t.Fatal("must reject unavailable named DNS detour")
	}
	plan.DNS.Policies = []ir.DNSPolicyRule{{MatchType: "domain_keyword", Pattern: "example", Servers: []ir.DNSServer{server}}}
	if pairs, err := buildMihomoPolicyPairs(plan, ir.TargetClash, nil); err != nil || len(pairs) != 0 {
		t.Fatal("keyword DNS policy must be skipped, never converted to a wildcard")
	}
}

func TestMihomoDNSFragmentIPv6(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		for _, tc := range []struct {
			typ, host string
			port      int
			want      string
		}{
			{"udp", "2400:3200::1", 53, "[2400:3200::1]#DIRECT"},
			{"udp", "2400:3200::1", 5353, "[2400:3200::1]:5353#DIRECT"},
			{"udp", "223.5.5.5", 5353, "223.5.5.5:5353#DIRECT"},
			{"udp", "dns.example.test", 5353, "dns.example.test:5353#DIRECT"},
			{"https", "2400:3200::1", 443, "https://[2400:3200::1]/dns-query#DIRECT"},
			{"tls", "dns.example.test", 853, "tls://dns.example.test#DIRECT"},
		} {
			server := ir.DNSServer{Type: tc.typ, Host: tc.host, Port: tc.port, Detour: "direct"}
			got, err := collectMihomoDNSListWithDetours(ir.CompiledPlan{}, target, []ir.DNSServer{server})
			if err != nil || !reflect.DeepEqual(got, []string{tc.want}) {
				t.Errorf("%s: got %v, %v, want %s", target, got, err, tc.want)
			}
		}
	}
	plain := ir.DNSServer{Type: "udp", Host: "2400:3200::1"}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		got, err := collectMihomoDNSListWithDetours(ir.CompiledPlan{}, target, []ir.DNSServer{plain})
		if err != nil || !reflect.DeepEqual(got, []string{plain.Host}) {
			t.Errorf("%s modified plain IPv6: %v, %v", target, got, err)
		}
	}
}
