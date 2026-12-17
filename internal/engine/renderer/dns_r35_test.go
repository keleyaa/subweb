package renderer

import (
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestTerminalRejectAllowsDNSForEarlierProxyRuleR35(t *testing.T) {
	base := ir.CompiledPlan{
		Target:       ir.TargetSingBox,
		PrimaryGroup: "Proxy",
		Nodes:        []ir.ProxyNode{{Name: "node", Protocol: ir.ProtoTrojan, Server: "node.example", Port: 443, Password: "sample"}},
		Groups:       []ir.ProxyGroup{{Name: "Proxy", Type: "select", Proxies: []string{"node"}}},
		Rules: []ir.Rule{
			{Type: "DOMAIN-SUFFIX", Payload: "google.com", Target: "DIRECT"},
			{Type: "DOMAIN-SUFFIX", Payload: "openai.com", Target: "Proxy"},
			{Type: "MATCH", Target: "REJECT"},
		},
	}
	for _, preserve := range []bool{false, true} {
		plan := base
		plan.DNSPreserved = preserve
		plan.DNS = ir.SemanticDNS{HasSourceDNS: preserve, RemoteServers: []ir.DNSServer{{Type: "https", Host: "1.1.1.1", Path: "/dns-query"}}}
		cfg, err := buildSingBoxConfig(plan, ir.ConversionOptions{Preserve: preserve})
		if err != nil {
			t.Fatalf("preserve=%t: %v", preserve, err)
		}
		dns := cfg["dns"].(jm)
		route := cfg["route"].(jm)
		rules := route["rules"].([]jm)
		if last := rules[len(rules)-1]; len(last) != 1 || last["action"] != "reject" {
			t.Errorf("preserve=%t: terminal reject lost: %v", preserve, route)
		}
		found := false
		for _, s := range dns["servers"].([]jm) {
			if s["server"] == "1.1.1.1" && s["detour"] == "Proxy" {
				found = true
			}
		}
		if !found {
			t.Errorf("preserve=%t: expected proxy DNS detour: %#v", preserve, dns)
		}
		for _, rule := range dns["rules"].([]jm) {
			if len(rule) == 1 && rule["action"] == "reject" {
				t.Errorf("preserve=%t: unconditional DNS rejection: %#v", preserve, dns)
			}
		}
	}
}

func TestTerminalRejectSelectsActualProxyWhenPrimaryIsDirectR35(t *testing.T) {
	plan := ir.CompiledPlan{
		Target: ir.TargetSingBox, PrimaryGroup: "DirectOnly",
		Nodes: []ir.ProxyNode{{Name: "node", Protocol: ir.ProtoTrojan, Server: "node.example", Port: 443, Password: "sample"}},
		Groups: []ir.ProxyGroup{
			{Name: "DirectOnly", Type: "select", Proxies: []string{"DIRECT"}},
			{Name: "Proxy", Type: "select", Proxies: []string{"node"}},
		},
		Rules: []ir.Rule{{Type: "DOMAIN", Payload: "openai.com", Target: "Proxy"}, {Type: "MATCH", Target: "REJECT"}},
	}
	cfg, err := buildSingBoxConfig(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, server := range cfg["dns"].(jm)["servers"].([]jm) {
		if server["server"] == "1.1.1.1" && server["detour"] == "Proxy" {
			found = true
		}
	}
	if !found {
		t.Fatalf("non-proxy primary detoured remote DNS directly: %v", cfg["dns"])
	}
}

func TestTerminalRejectAllowsOnlyExplicitDirectDNSWithoutProxyR35(t *testing.T) {
	plan := ir.CompiledPlan{
		Target: ir.TargetSingBox,
		Rules:  []ir.Rule{{Type: "DOMAIN-SUFFIX", Payload: "direct.example", Target: "DIRECT"}, {Type: "MATCH", Target: "REJECT"}},
	}
	cfg, err := buildSingBoxConfig(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dns := cfg["dns"].(jm)
	rules := dns["rules"].([]jm)
	if len(rules) < 2 || rules[len(rules)-1]["action"] != "reject" {
		t.Fatalf("missing direct lookup and final reject: %v", dns)
	}
	first := rules[0]
	if len(first["domain_suffix"].([]string)) != 1 || first["domain_suffix"].([]string)[0] != "direct.example" || first["server"] == nil {
		t.Fatalf("missing direct domain mapping: %v", dns)
	}
}

func TestTerminalRejectDirectPrefixWithSpareProxyR35(t *testing.T) {
	plan := ir.CompiledPlan{
		Target: ir.TargetSingBox, PrimaryGroup: "Deny",
		Nodes: []ir.ProxyNode{{Name: "node", Protocol: ir.ProtoTrojan, Server: "node.example", Port: 443, Password: "sample"}},
		Groups: []ir.ProxyGroup{
			{Name: "Deny", Type: "select", Proxies: []string{"REJECT"}},
			{Name: "DirectOnly", Type: "select", Proxies: []string{"DIRECT"}},
			{Name: "Proxy", Type: "select", Proxies: []string{"node"}},
		},
		Rules:        []ir.Rule{{Type: "DOMAIN", Payload: "direct.example", Target: "DIRECT"}, {Type: "FINAL", Target: "Deny"}},
		DNSPreserved: true,
		DNS:          ir.SemanticDNS{HasSourceDNS: true, RemoteServers: []ir.DNSServer{{Type: "https", Host: "1.1.1.1", Path: "/dns-query"}}},
	}
	for _, want := range []string{"Proxy", "node"} {
		cfg, err := buildSingBoxConfig(plan, ir.ConversionOptions{Preserve: true})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, server := range cfg["dns"].(jm)["servers"].([]jm) {
			if server["server"] == "1.1.1.1" && server["detour"] == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no DNS fallback via %q", want)
		}
		plan.Groups = plan.Groups[:2]
	}
}

func TestPureRejectWithoutProxyR35(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, Rules: []ir.Rule{{Type: "MATCH", Target: "REJECT"}}}
	cfg, err := buildSingBoxConfig(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dns := cfg["dns"].(jm)
	rules := dns["rules"].([]jm)
	if len(rules) != 1 || len(rules[0]) != 1 || rules[0]["action"] != "reject" {
		t.Fatalf("lost fail closed DNS: %v", dns)
	}
}

func TestDirectDNSRuleCannotBypassEarlierRejectR35(t *testing.T) {
	plan := ir.CompiledPlan{
		Target: ir.TargetSingBox,
		Rules: []ir.Rule{
			{Type: "DOMAIN", Payload: "bad.example", Target: "REJECT"},
			{Type: "DOMAIN-SUFFIX", Payload: "example", Target: "DIRECT"},
			{Type: "MATCH", Target: "REJECT"},
		},
	}
	cfg, err := buildSingBoxConfig(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rules := cfg["dns"].(jm)["rules"].([]jm)
	if len(rules) != 3 || rules[0]["action"] != "reject" || rules[0]["domain"].([]string)[0] != "bad.example" ||
		rules[1]["action"] != "route" || rules[1]["domain_suffix"].([]string)[0] != "example" || rules[2]["action"] != "reject" {
		t.Fatalf("incorrect DNS rule order: %v", rules)
	}
}

func TestStashDNSKeysR35(t *testing.T) {
	native := ir.SemanticDNS{HasSourceDNS: true, RespectRules: true, RawMihomoDNS: map[string]any{
		"enable": true, "respect-rules": true, "nameserver": []any{"https://1.1.1.1/dns-query"},
	}}
	synthetic := ir.SemanticDNS{HasSourceDNS: true, RemoteServers: []ir.DNSServer{{Type: "https", Host: "1.1.1.1", Path: "/dns-query"}}}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		for _, mode := range []string{"native", "synthetic", "default"} {
			t.Run(string(target)+"/"+mode, func(t *testing.T) {
				plan := ir.CompiledPlan{Target: target}
				opts := ir.ConversionOptions{Target: target, Preserve: mode != "default"}
				if mode == "native" {
					plan.DNS = native
				}
				if mode == "synthetic" {
					plan.DNS = synthetic
				}
				node, err := buildMihomoDNSNode(plan, target, opts)
				if err != nil {
					t.Fatal(err)
				}
				got := map[string]any{}
				if err := node.Decode(&got); err != nil {
					t.Fatal(err)
				}
				if target == ir.TargetClashR {
					if _, ok := got["respect-rules"]; ok {
						t.Errorf("unexpected respect-rules: %v", got)
					}
					if _, ok := got["follow-rule"]; ok {
						t.Errorf("unexpected follow-rule: %v", got)
					}
					return
				}
				key, forbidden := "respect-rules", "follow-rule"
				if target == ir.TargetStash {
					key, forbidden = forbidden, key
				}
				if got[key] != true {
					t.Errorf("%s should be enabled: %v", key, got)
				}
				if _, ok := got[forbidden]; ok {
					t.Errorf("%s is not supported: %v", forbidden, got)
				}
				if _, ok := got["proxy-server-nameserver"]; !ok {
					t.Errorf("missing proxy resolver: %v", got)
				}
				if mode == "default" {
					if _, ok := got["nameserver-policy"]; !ok {
						t.Errorf("missing default policies: %v", got)
					}
				}
			})
		}
	}
}

func TestStashNativeFollowRuleConflictsR35(t *testing.T) {
	for _, tc := range []struct {
		respect, follow any
		want            bool
	}{{true, false, true}, {false, true, true}, {false, false, false}} {
		raw := map[string]any{"enable": true, "respect-rules": tc.respect, "follow-rule": tc.follow, "nameserver": []any{"1.1.1.1"}}
		dns := ir.SemanticDNS{HasSourceDNS: true, RawMihomoDNS: raw}
		node, err := buildMihomoDNSNode(ir.CompiledPlan{Target: ir.TargetStash, DNS: dns}, ir.TargetStash, ir.ConversionOptions{Target: ir.TargetStash, Preserve: true})
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]any{}
		if err := node.Decode(&m); err != nil {
			t.Fatal(err)
		}
		if _, present := m["respect-rules"]; m["follow-rule"] != tc.want || present {
			t.Fatalf("lost effective Stash follow-rule: %v", m)
		}
	}
}

func TestFollowRuleParsesAndTranslatesR35(t *testing.T) {
	for _, want := range []struct {
		target ir.Target
		key    string
	}{{ir.TargetClash, "respect-rules"}, {ir.TargetStash, "follow-rule"}} {
		source := "proxies:\n  - {name: N, type: trojan, server: node.example, port: 443, password: sample}\ndns:\n  enable: true\n  follow-rule: true\n  nameserver: [1.1.1.1]\n"
		profile, err := parser.ParseSubscription([]byte(source), ir.SourceMeta{})
		if err != nil || !profile.DNS.RespectRules {
			t.Fatalf("source follow-rule lost: %+v %v", profile.DNS, err)
		}
		plan := ir.CompiledPlan{Target: want.target, Nodes: profile.Nodes, DNS: profile.DNS}
		node, err := buildMihomoDNSNode(plan, want.target, ir.ConversionOptions{Target: want.target, Preserve: true})
		if err != nil {
			t.Fatal(err)
		}
		result := map[string]any{}
		if err := node.Decode(&result); err != nil {
			t.Fatal(err)
		}
		if result[want.key] != true || result["proxy-server-nameserver"] == nil {
			t.Errorf("%s: missing translated setting or resolver pool: %v", want.target, result)
		}
		other := "follow-rule"
		if want.key == other {
			other = "respect-rules"
		}
		if _, present := result[other]; present {
			t.Errorf("%s: unexpected key %s: %v", want.target, other, result)
		}
	}
}
