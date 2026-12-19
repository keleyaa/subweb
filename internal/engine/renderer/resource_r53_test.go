package renderer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR53SingBoxInvalidUTF8(t *testing.T) {
	input := string([]byte{255, 239})
	body, err := marshalIndentContext(t.Context(), map[string]any{"password": input})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(body, &got); err != nil || got["password"] != "\uFFFD\uFFFD" {
		t.Fatalf("decoded=%q err=%v", got["password"], err)
	}
}

func TestR53FullPlanBudget(t *testing.T) {
	plan := ir.CompiledPlan{Nodes: make([]ir.ProxyNode, 10000), Rules: make([]ir.Rule, 60000)}
	members := make([]string, 5000)
	for i := range plan.Nodes {
		plan.Nodes[i] = ir.ProxyNode{Name: fmt.Sprintf("node-%d", i), Protocol: ir.ProtoTrojan, Server: "p.example", Port: 443, Password: "secret"}
		if i < len(members) {
			members[i] = plan.Nodes[i].Name
		}
	}
	for i := range 100 {
		plan.Groups = append(plan.Groups, ir.ProxyGroup{Name: fmt.Sprintf("group-%d", i), Type: "select", Proxies: members})
	}
	for i := range plan.Rules {
		plan.Rules[i] = ir.Rule{Type: "DOMAIN", Payload: "example.com", Target: "group-0"}
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox, ir.TargetSurge6} {
		plan.Target = target
		if err := checkRenderBudget(t.Context(), &plan); err != nil {
			t.Errorf("%s: %v", target, err)
		}
	}
}

func TestR53RenderWriterCapacity(t *testing.T) {
	w := renderWriter{ctx: t.Context(), limit: 129}
	for _, n := range []int{64, 64, 1} {
		if _, err := w.Write(bytes.Repeat([]byte{'x'}, n)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := w.result()
	if err != nil || len(got) != 129 || cap(got) > 129 {
		t.Fatalf("len=%d cap=%d err=%v", len(got), cap(got), err)
	}
	if err := w.WriteByte('x'); !errors.Is(err, ErrRenderLimit) {
		t.Fatal(err)
	}
}

func TestR53ProxyPolicyOrder(t *testing.T) {
	policies := []ir.DNSPolicyRule{
		{MatchType: "domain_suffix", Pattern: "EXAMPLE.", Servers: []ir.DNSServer{{Host: "192.0.2.1"}}},
		{MatchType: "domain_keyword", Pattern: "test", Servers: []ir.DNSServer{{Host: "192.0.2.2"}}},
		{MatchType: "domain", Pattern: "test.example", Servers: []ir.DNSServer{{Host: "192.0.2.3"}}},
		{MatchType: "domain", Pattern: "test.other", Servers: []ir.DNSServer{{Host: "192.0.2.4"}}},
	}
	matcher, err := newProxyPolicyMatcher(t.Context(), policies)
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{
		"TEST.EXAMPLE.":     "dns-proxy-policy-0",
		"test.example":      "dns-proxy-policy-0",
		"test.other":        "dns-proxy-policy-1",
		"badexample":        "",
		"elsewhere.invalid": "",
	} {
		got, err := matcher.resolver(t.Context(), host)
		if err != nil || got != want {
			t.Errorf("%q matches %q, want %q, err=%v", host, got, want, err)
		}
	}
}
