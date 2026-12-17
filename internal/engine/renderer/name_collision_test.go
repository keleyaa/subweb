package renderer

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestPolicyNamedDirectKeepsItsOwnRulesAndMembers(t *testing.T) {
	plan := ir.CompiledPlan{
		Target: ir.TargetSingBox, PrimaryGroup: "Proxy",
		Nodes: []ir.ProxyNode{{Name: "A", Protocol: ir.ProtoTrojan, Server: "node.example", Port: 443, Password: "test"}},
		Groups: []ir.ProxyGroup{
			{Name: "Proxy", Type: "select", Proxies: []string{"Direct", "DIRECT"}},
			{Name: "Direct", Type: "select", Proxies: []string{"A"}},
		},
		Rules: []ir.Rule{{Type: "DOMAIN", Payload: "one.example", Target: "Direct"}},
	}
	body, _, err := Render(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Outbounds []struct {
			Tag       string
			Outbounds []string
		}
		Route struct {
			Rules []struct {
				Domain   []string
				Outbound string
			}
		}
	}
	if err := json.Unmarshal(body, &config); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(config.Outbounds[1].Outbounds, ","); got != "Direct,direct" {
		t.Fatalf("custom group membership was lost: %s", got)
	}
	for _, r := range config.Route.Rules {
		if len(r.Domain) > 0 && r.Outbound != "Direct" {
			t.Fatalf("custom group rule targets %q", r.Outbound)
		}
	}
	textPlan := normalizeTextNames(plan)
	name := textPlan.Groups[1].Name
	if isDirectTarget(name) || textPlan.Groups[0].Proxies[0] != name || textPlan.Rules[0].Target != name {
		t.Fatalf("text group name or references were lost: %+v", textPlan)
	}
}

func TestSingBoxGroupRejectMemberDoesNotBecomeDirect(t *testing.T) {
	plan := ir.CompiledPlan{
		Target: ir.TargetSingBox, PrimaryGroup: "Proxy",
		Nodes:  []ir.ProxyNode{{Name: "subweb-reject", Protocol: ir.ProtoTrojan, Server: "node.example", Port: 443, Password: "test"}},
		Groups: []ir.ProxyGroup{{Name: "Proxy", Type: "select", Proxies: []string{"REJECT", "DIRECT", "subweb-reject"}}},
	}
	body, _, err := Render(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Outbounds []struct {
			Tag       string
			Type      string
			Outbounds []string
		}
	}
	if err := json.Unmarshal(body, &config); err != nil {
		t.Fatal(err)
	}
	var members []string
	var blockTag string
	for _, outbound := range config.Outbounds {
		if outbound.Tag == "Proxy" {
			members = outbound.Outbounds
		}
		if outbound.Type == "block" {
			blockTag = outbound.Tag
		}
	}
	if blockTag != "" || strings.Join(members, ",") != "direct,subweb-reject" {
		t.Fatalf("unexpected block or collision with a real node: block=%q, members=%v", blockTag, members)
	}
}

func TestTextNamesRemainDistinctAndReferencesFollow(t *testing.T) {
	plan := ir.CompiledPlan{
		Nodes: []ir.ProxyNode{
			{Name: "A,B", Protocol: ir.ProtoTrojan, Server: "one.example", Port: 443, Password: "x"},
			{Name: "A B", Protocol: ir.ProtoTrojan, Server: "two.example", Port: 443, Password: "y"},
		},
		Groups: []ir.ProxyGroup{
			{Name: "G=1", Type: "select", Proxies: []string{"A,B", "A B"}},
			{Name: "G-1", Type: "select", Proxies: []string{"G=1"}},
		},
		Rules: []ir.Rule{{Type: "DOMAIN", Payload: "example.com", Target: "G-1"}},
	}
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		plan.Target = target
		normalized := normalizeTextNames(plan)
		if normalized.Nodes[0].Name == normalized.Nodes[1].Name || normalized.Groups[0].Name == normalized.Groups[1].Name {
			t.Fatalf("%s names collided: %+v %+v", target, normalized.Nodes, normalized.Groups)
		}
		if normalized.Groups[0].Proxies[0] != normalized.Nodes[0].Name || normalized.Groups[0].Proxies[1] != normalized.Nodes[1].Name || normalized.Groups[1].Proxies[0] != normalized.Groups[0].Name || normalized.Rules[0].Target != normalized.Groups[1].Name {
			t.Fatalf("%s references changed: %+v %+v", target, normalized.Groups, normalized.Rules)
		}
		body, _, err := Render(plan, ir.ConversionOptions{})
		if err != nil || !strings.Contains(string(body), normalized.Rules[0].Target) {
			t.Fatalf("%s: %s, %v", target, body, err)
		}
		if plan.Nodes[0].Name != "A,B" || plan.Groups[0].Proxies[0] != "A,B" {
			t.Fatal("input plan was mutated")
		}
	}
}

func TestECHReportingMatchesSerializedNodes(t *testing.T) {
	ech := ir.ECHConfig{Enabled: true, Config: "AQID"}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox, ir.TargetSurge6, ir.TargetSurge4, ir.TargetLoon, ir.TargetQuanX, ir.TargetMixed} {
		for _, proto := range []ir.Protocol{ir.ProtoVMess, ir.ProtoVLESS, ir.ProtoTrojan, ir.ProtoSS} {
			n := ir.ProxyNode{Name: "proxy", Protocol: proto, Server: "example.com", Port: 443, Password: "password", Cipher: "aes-128-gcm", UUID: "00000000-0000-0000-0000-000000000000", TLS: ir.TLSConfig{Enabled: true, ECH: ech}}
			body, _, err := Render(ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{n}}, ir.ConversionOptions{NodeListOnly: true, Preserve: true})
			if target == ir.TargetClashR || target == ir.TargetSurge4 || target == ir.TargetLoon || target == ir.TargetQuanX ||
				target == ir.TargetSurge6 && (proto == ir.ProtoSS || proto == ir.ProtoVLESS) ||
				target == ir.TargetMixed && (proto == ir.ProtoVMess || proto == ir.ProtoSS) {
				if !errors.Is(err, ErrNodeIncompatible) || NodeRendersECH(n, target, true) {
					t.Errorf("%s/%s must reject ECH loss: %v", target, proto, err)
				}
				continue
			}
			if target == ir.TargetSingBox && proto == ir.ProtoSS {
				if !errors.Is(err, ErrNodeIncompatible) || NodeRendersECH(n, target, true) {
					t.Errorf("unexpected SS TLS result: %v", err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s/%s: %v", target, proto, err)
			}
			if target == ir.TargetMixed {
				body, err = base64.StdEncoding.DecodeString(string(body))
				if err != nil {
					t.Fatal(err)
				}
			}
			out := string(body)
			emitted := strings.Contains(out, "ech-opts:") || strings.Contains(out, `"ech":`) || strings.Contains(out, "ech-config=") || strings.Contains(out, "ech=AQID")
			if got := NodeRendersECH(n, target, true); got != emitted {
				t.Errorf("%s/%s: reported %v, emitted %v: %s", target, proto, got, emitted, body)
			}
		}
	}
}

func TestTextNamesKeepBuiltinsAndPolicyGroupReferences(t *testing.T) {
	plan := ir.CompiledPlan{
		Nodes: []ir.ProxyNode{{Name: "DIRECT"}, {Name: "REJECT"}, {Name: "Proxy"}, {Name: "A"}},
		Groups: []ir.ProxyGroup{
			{Name: "Proxy", Proxies: []string{"A", "DIRECT", "REJECT"}},
			{Name: "Routes", Proxies: []string{"Proxy"}},
		},
		Rules: []ir.Rule{{Target: "DIRECT"}, {Target: "REJECT"}, {Target: "Proxy"}},
	}
	normalized := normalizeTextNames(plan)
	group := normalized.Groups[0]
	if strings.Join(group.Proxies, ",") != "A,DIRECT,REJECT" ||
		normalized.Rules[0].Target != "DIRECT" || normalized.Rules[1].Target != "REJECT" ||
		normalized.Rules[2].Target != group.Name || normalized.Groups[1].Proxies[0] != group.Name {
		t.Fatalf("routing references changed: %+v, %+v", normalized.Groups, normalized.Rules)
	}
}

func TestTextNamesPreserveExactMixedCaseNodeReferences(t *testing.T) {
	plan := ir.CompiledPlan{
		Nodes:  []ir.ProxyNode{{Name: "Direct"}, {Name: "Reject"}},
		Groups: []ir.ProxyGroup{{Name: "Proxy", Proxies: []string{"Direct", "DIRECT", "Reject", "REJECT"}}},
		Rules:  []ir.Rule{{Type: "MATCH", Target: "Direct"}},
	}
	normalized := normalizeTextNames(plan)
	if got := strings.Join(normalized.Groups[0].Proxies, ","); got != "Direct 2,DIRECT,Reject 2,REJECT" {
		t.Errorf("references resolve to %q", got)
	}
	if normalized.Rules[0].Target != "Direct 2" {
		t.Errorf("final rule resolves to %q", normalized.Rules[0].Target)
	}
}

func TestSingBoxPrimaryRejectNeverFallsBackToDirect(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, PrimaryGroup: "Deny", Groups: []ir.ProxyGroup{{Name: "Deny", Proxies: []string{"REJECT"}}}, Nodes: []ir.ProxyNode{{Name: "ok", Protocol: ir.ProtoTrojan, Server: "n.example", Port: 443, Password: "fixture"}}}
	cfg, err := buildSingBoxConfig(plan, ir.ConversionOptions{Target: ir.TargetSingBox})
	if err != nil {
		t.Fatal(err)
	}
	route := cfg["route"].(jm)
	rules := route["rules"].([]jm)
	if rules[len(rules)-1]["action"] != "reject" {
		t.Fatalf("expected terminal reject: %v", route)
	}
	for _, server := range cfg["dns"].(jm)["servers"].([]jm) {
		if server["detour"] == "Deny" {
			t.Errorf("missing DNS detour: %+v", server)
		}
	}
}

func TestSingBoxRendererRejectsConflictingMux(t *testing.T) {
	n := ir.ProxyNode{Name: "n", Protocol: ir.ProtoSS, Server: "proxy.example", Port: 443, Cipher: "aes-128-gcm", Password: "sample", UDPOverTCPVersion: 1, Mux: ir.MuxConfig{Enabled: true}}
	if _, ok := singboxOutbound(n); ok {
		t.Error("conflicting node rendered")
	}
	if _, _, err := Render(ir.CompiledPlan{Target: ir.TargetSingBox, Nodes: []ir.ProxyNode{n}}, ir.ConversionOptions{}); !errors.Is(err, ErrNodeIncompatible) {
		t.Errorf("got %v", err)
	}
}
