package renderer

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSingBoxBootstrapRetainsSourceTransportAndPort(t *testing.T) {
	plan := ir.CompiledPlan{
		DNSPreserved: true,
		DNS: ir.SemanticDNS{
			HasSourceDNS: true,
			BootstrapServers: []ir.DNSServer{
				{Type: "tcp", Host: "192.0.2.53", Port: 5353},
			},
		},
	}
	dns, err := singboxDNS(plan, ir.ConversionOptions{Preserve: true}, "direct", map[string]bool{"direct": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := dns["servers"].([]jm)[0]
	if server["type"] != "tcp" || server["server"] != "192.0.2.53" || server["server_port"] != 5353 {
		t.Fatalf("bootstrap server changed: %#v", server)
	}
}

func TestSingBoxRejectsCertificateFingerprint(t *testing.T) {
	for _, listOnly := range []bool{false, true} {
		for _, skipVerify := range []bool{false, true} {
			node := ir.ProxyNode{
				Name: "pinned", Protocol: ir.ProtoTrojan, Server: "example.com", Port: 443, Password: "test",
				TLS: ir.TLSConfig{Enabled: true, SkipCertVerify: skipVerify, CertFingerprintSHA256: strings.Repeat("a", 64)},
			}
			plan := ir.CompiledPlan{Target: ir.TargetSingBox, Nodes: []ir.ProxyNode{node}}
			if _, _, err := Render(plan, ir.ConversionOptions{NodeListOnly: listOnly}); err == nil {
				t.Fatalf("certificate pin was discarded for list=%v insecure=%v", listOnly, skipVerify)
			}
		}
	}
}

func TestSingBoxPreservesMultiplexSettings(t *testing.T) {
	node := ir.ProxyNode{
		Name: "node", Protocol: ir.ProtoSS, Cipher: "aes-128-gcm", Password: "fixture",
		Mux: ir.MuxConfig{Enabled: true, Protocol: "smux", MaxConnections: 4, MinStreams: 3, Padding: true},
	}
	out, ok := singboxOutbound(node)
	if !ok {
		t.Fatal("expected outbound")
	}
	mux := out["multiplex"].(jm)
	if mux["protocol"] != "smux" || mux["max_connections"] != 4 || mux["min_streams"] != 3 || mux["padding"] != true {
		t.Fatalf("multiplex options changed: %#v", mux)
	}
	node.Mux = ir.MuxConfig{Enabled: true, MaxStreams: 12}
	out, _ = singboxOutbound(node)
	mux = out["multiplex"].(jm)
	if mux["max_streams"] != 12 {
		t.Fatalf("maximum streams changed: %#v", mux)
	}
}

func TestSingBoxHonorsExplicitUDPDisable(t *testing.T) {
	for _, protocol := range []ir.Protocol{ir.ProtoSS, ir.ProtoVMess, ir.ProtoVLESS, ir.ProtoTrojan,
		ir.ProtoHysteria, ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoSOCKS5} {
		node := ir.ProxyNode{UUID: "11111111-1111-4111-8111-111111111111", Protocol: protocol, UDPSet: true}
		if protocol == ir.ProtoSS {
			node.Cipher, node.Password = "aes-128-gcm", "fixture"
		}
		out, ok := singboxOutbound(node)
		if !ok || out["network"] != "tcp" {
			t.Errorf("%s did not disable UDP: %#v", protocol, out)
		}
		node.UDP = true
		out, _ = singboxOutbound(node)
		if _, ok := out["network"]; ok {
			t.Errorf("%s unexpectedly restricts enabled UDP: %#v", protocol, out)
		}
	}
}

func TestSingBoxGeoIPRuleDoesNotReuseUnrelatedRuleSet(t *testing.T) {
	plan := ir.CompiledPlan{
		RemoteRuleSets: []ir.RemoteRuleSet{{Tag: "geoip-cn", SingBoxURL: "https://rules.example/custom.srs"}},
		Rules: []ir.Rule{
			{Type: "RULE-SET", Payload: "geoip-cn", Target: "DIRECT"},
			{Type: "GEOIP", Payload: "CN", Target: "DIRECT"},
		},
	}
	route, _, err := singboxRoute(plan, "direct", map[string]bool{"direct": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rules := route["rules"].([]jm)
	if rules[2]["rule_set"].([]string)[0] != "geoip-cn" || rules[3]["rule_set"].([]string)[0] != "geoip-cn-2" {
		t.Fatalf("rules do not reference distinct sets: %#v", rules)
	}
	sets := route["rule_set"].([]jm)
	if len(sets) != 2 || sets[0]["url"] != "https://rules.example/custom.srs" ||
		sets[1]["url"] != "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs" {
		t.Fatalf("incorrect rule sets: %#v", sets)
	}
}

func TestSingBoxDNSIgnoresUnusedFilteredDetour(t *testing.T) {
	final := ir.DNSServer{Type: "udp", Host: "192.0.2.53", Detour: "direct"}
	removed := ir.DNSServer{Type: "https", Host: "dns.example", Detour: "proxy", DetourTag: "filtered", DetourNode: true}
	plan := ir.CompiledPlan{
		DNSPreserved: true,
		DNS: ir.SemanticDNS{
			HasSourceDNS:  true,
			SourceIndex:   1,
			FinalServer:   &final,
			RemoteServers: []ir.DNSServer{removed},
		},
	}
	opts := ir.ConversionOptions{Preserve: true}
	valid := map[string]bool{"direct": true}
	dns, err := singboxDNS(plan, opts, "direct", valid, nil)
	if err != nil {
		t.Fatalf("unused DNS detour prevented conversion: %v", err)
	}
	if dns["final"] != "dns-source-final" {
		t.Fatalf("wrong DNS final: %#v", dns)
	}
	plan.DNS.Policies = []ir.DNSPolicyRule{{MatchType: "domain", Pattern: "example.org", Servers: []ir.DNSServer{removed}}}
	if _, err := singboxDNS(plan, opts, "direct", valid, nil); err == nil {
		t.Fatal("policy referencing the filtered DNS detour must fail")
	}
}

func TestSingBoxDoesNotDropRulesWithMissingOutbounds(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, Rules: []ir.Rule{
		{Type: "DOMAIN", Payload: "internal.example", Target: "missing"},
		{Type: "MATCH", Target: "DIRECT"},
	}}
	if _, _, err := Render(plan, ir.ConversionOptions{}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("unavailable rule outbound was not reported: %v", err)
	}
}

func TestSingBoxRejectsAmbiguousRemoteRuleSets(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetSingBox,
		RemoteRuleSets: []ir.RemoteRuleSet{{Tag: "shared", SingBoxURL: "https://rules.example/one.srs"}, {Tag: "shared", SingBoxURL: "https://rules.example/two.srs"}},
		Rules:          []ir.Rule{{Type: "RULE-SET", Payload: "shared", Target: "DIRECT"}},
	}
	if _, _, err := Render(plan, ir.ConversionOptions{}); err == nil {
		t.Fatal("ambiguous remote rule set was rendered")
	}
	plan.RemoteRuleSets[1].SingBoxURL = plan.RemoteRuleSets[0].SingBoxURL
	if _, _, err := Render(plan, ir.ConversionOptions{}); err != nil {
		t.Fatalf("identical rule-set declarations did not deduplicate: %v", err)
	}
}

func TestSingBoxDNSUsesOnlyActuallyEmittedRuleSets(t *testing.T) {
	plan := ir.CompiledPlan{
		Target:         ir.TargetSingBox,
		RemoteRuleSets: []ir.RemoteRuleSet{{Tag: "geosite-cn", SingBoxURL: "https://example.org/cn.srs"}},
		Rules: []ir.Rule{
			{Type: "GEOIP", Payload: "cn", Target: "DIRECT"},
			{Type: "MATCH", Target: "DIRECT"},
		},
	}
	body, _, err := Render(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"rule_set": [`) || !strings.Contains(string(body), `"geosite-cn"`) {
		t.Fatalf("DNS did not reference the emitted remote rule set: %s", body)
	}
	plan.RemoteRuleSets = nil
	body, _, err = Render(plan, ir.ConversionOptions{})
	if err != nil || strings.Contains(string(body), `"geosite-cn"`) || !strings.Contains(string(body), `"baidu.com"`) {
		t.Fatalf("DNS did not use the built-in split after the rule set was removed: %s, %v", body, err)
	}
}

func TestSingBoxTUICPreservesConnectionOptions(t *testing.T) {
	node := ir.ProxyNode{UUID: "11111111-1111-4111-8111-111111111111", Protocol: ir.ProtoTUIC, ZeroRTTHandshake: true, Heartbeat: "10s"}
	out, ok := singboxOutbound(node)
	if !ok || out["zero_rtt_handshake"] != true || out["heartbeat"] != "10s" {
		t.Fatalf("TUIC connection options changed: %#v", out)
	}
	node.Heartbeat = "10000"
	out, _ = singboxOutbound(node)
	if out["heartbeat"] != "10000ms" {
		t.Fatalf("Mihomo heartbeat was not converted from milliseconds: %#v", out)
	}
}
