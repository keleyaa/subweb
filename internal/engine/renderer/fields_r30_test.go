package renderer

import (
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestTextRuleTokenValidation(t *testing.T) {
	for _, tc := range []struct {
		kind, payload string
		invalid       bool
	}{
		{"RULE-SET", "a,b", true}, {"RULE-SET", `a"b`, true}, {"RULE-SET", "a//b", true},
		{"DOMAIN-KEYWORD", "foo#bar", true}, {"PROCESS-NAME", "foo;bar", true},
		{"URL-REGEX", "https://example.org", false}, {"URL-REGEX", "bad\u2028line", true},
	} {
		err := validateTextFields(ir.CompiledPlan{Rules: []ir.Rule{{Type: tc.kind, Payload: tc.payload}}}, ir.ConversionOptions{})
		if errors.Is(err, ErrRuleIncompatible) != tc.invalid {
			t.Errorf("%s %q: %v", tc.kind, tc.payload, err)
		}
	}
	for _, name := range []string{"Pass", "Compatible", "Global", "Block"} {
		got := normalizeTextNames(ir.CompiledPlan{Nodes: []ir.ProxyNode{{Name: name}}, Groups: []ir.ProxyGroup{{Name: "group", Proxies: []string{name}}}})
		if strings.EqualFold(got.Nodes[0].Name, name) || got.Groups[0].Proxies[0] != got.Nodes[0].Name {
			t.Errorf("reserved name lost: %s", name)
		}
	}
}

func TestSingBoxRawFinalServerDetour(t *testing.T) {
	for _, tc := range []struct {
		host   string
		detour any
	}{{"resolver.example", "Main"}, {"dns.alidns.com", nil}} {
		dns := ir.SemanticDNS{HasSourceDNS: true, FinalServer: &ir.DNSServer{Raw: "https://" + tc.host + "/dns-query"}}
		got, err := singboxDNS(ir.CompiledPlan{DNS: dns, DNSPreserved: true}, ir.ConversionOptions{Preserve: true}, "Main", map[string]bool{"Main": true}, jm{})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, s := range got["servers"].([]jm) {
			if s["tag"] == got["final"] {
				found = true
				if s["detour"] != tc.detour || s["type"] != "https" || s["server"] != tc.host {
					t.Errorf("unexpected final %v", s)
				}
			}
		}
		if !found {
			t.Error("missing final resolver")
		}
	}
}

func TestSingBoxRuleSetDeclarationConflict(t *testing.T) {
	one := ir.RemoteRuleSet{Tag: "r", SingBoxURL: "https://a.example/r.srs"}
	two := ir.RemoteRuleSet{Tag: "r", SingBoxURL: "https://b.example/r.srs"}
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, RemoteRuleSets: []ir.RemoteRuleSet{one, two}}
	if _, _, err := Render(plan, ir.ConversionOptions{}); !errors.Is(err, ErrRuleIncompatible) {
		t.Errorf("conflict: %v", err)
	}
	plan.RemoteRuleSets[1] = one
	if _, _, err := Render(plan, ir.ConversionOptions{}); err != nil {
		t.Errorf("identical declaration: %v", err)
	}
}

func TestMihomoProxyPolicyPoolAfterCleanup(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		for _, value := range []any{"  ", "", []any{}, []any{" \t"}, []string{""}, "192.0.2.53"} {
			raw := map[string]any{"enable": true, "nameserver": []any{"192.0.2.54"}, "proxy-server-nameserver-policy": map[string]any{"example.org": value}}
			p := ir.CompiledPlan{Target: target, DNSPreserved: true, DNS: ir.SemanticDNS{HasSourceDNS: true, RawMihomoDNS: raw}}
			o := ir.ConversionOptions{Preserve: true, Target: target}
			node, err := buildMihomoDNSNode(p, target, o)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err = node.Decode(&got); err != nil {
				t.Fatal(err)
			}
			want := value == "192.0.2.53"
			_, pool := got["proxy-server-nameserver"]
			_, policy := got["proxy-server-nameserver-policy"]
			warning := strings.Contains(strings.Join(NativeDNSOverrides(p, o), " "), "proxy-server-nameserver")
			if policy != want || pool != want || warning != want || SourceDNSPoolApproximated(p, o) != want {
				t.Errorf("%s value=%#v: policy=%t pool=%t warning=%t", target, value, policy, pool, warning)
			}
			if len(raw["proxy-server-nameserver-policy"].(map[string]any)) != 1 || raw["proxy-server-nameserver"] != nil {
				t.Fatal("render mutated the source")
			}
		}
	}
}

func TestMihomoHTTPHostCaseInsensitive(t *testing.T) {
	for _, key := range []string{"host", "hOsT", "Host"} {
		n := ir.ProxyNode{Name: "n", Protocol: ir.ProtoVMess, Server: "n.example", Port: 443, UUID: "11111111-1111-4111-8111-111111111111",
			Transport: ir.TransportConfig{Network: "http", Host: "fallback.example", HTTPHeaders: map[string][]string{key: {"edge.example"}}}}
		body, _, err := Render(ir.CompiledPlan{Target: ir.TargetClash, Nodes: []ir.ProxyNode{n}}, ir.ConversionOptions{NodeListOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Proxies []struct {
				HTTP struct{ Headers map[string][]string } `yaml:"http-opts"`
			}
		}
		if err := yaml.Unmarshal(body, &got); err != nil || len(got.Proxies) != 1 {
			t.Fatalf("invalid proxies: %v", err)
		}
		h := got.Proxies[0].HTTP.Headers
		if len(h) != 1 || strings.Join(h["Host"], ",") != "edge.example" {
			t.Errorf("duplicate or lost host: %v", h)
		}
	}
}

func TestMihomoOmitsEmptyHosts(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		d := ir.SemanticDNS{HasSourceDNS: true, Hosts: map[string]string{"test.example": "  ,  "}}
		body, _, err := Render(ir.CompiledPlan{Target: target, DNS: d, DNSPreserved: true}, ir.ConversionOptions{Preserve: true})
		if err != nil {
			t.Fatal(err)
		}
		var root map[string]any
		if err := yaml.Unmarshal(body, &root); err != nil {
			t.Fatal(err)
		}
		if _, ok := root["hosts"]; ok {
			t.Errorf("%s wrote an empty hosts mapping", target)
		}
	}
}
