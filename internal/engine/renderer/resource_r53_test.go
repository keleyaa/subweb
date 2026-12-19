package renderer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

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

func TestR53MieruRenderValidation(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetLoon, Nodes: []ir.ProxyNode{{
		Name: "n", Protocol: ir.ProtoMieru, Server: "p.example", Port: 443, Password: "p",
		MieruHandshakeMode: "HANDSHAKE_STANDARD\ninjected",
	}}}
	if _, _, err := RenderContext(t.Context(), &plan, ir.ConversionOptions{}); err == nil || !strings.Contains(err.Error(), "握手模式") {
		t.Fatalf("invalid Mieru handshake reached rendering: %v", err)
	}
}

func TestR53FakeIPLiteralMode(t *testing.T) {
	dns := ir.SemanticDNS{EnhancedMode: "fake-ip", FakeIPFilterMode: "blacklist", FakeIPFilter: make([]string, 3000)}
	for i := range dns.FakeIPFilter {
		dns.FakeIPFilter[i] = "DOMAIN-REGEX,^example[.]com$,fake-ip"
	}
	var meta ir.SourceMeta
	if err := filterDNSRuleSets(&dns, nil, true, &meta); err != nil || len(dns.FakeIPFilter) != 3000 || meta.DNSRuleSetDropped {
		t.Fatalf("literal-mode entries were treated as regex rules: %v", err)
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

func TestR53ProxyPolicyResources(t *testing.T) {
	const key = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, DNSPreserved: true, DNS: ir.SemanticDNS{HasSourceDNS: true}}
	for i := range 4000 {
		plan.DNS.ProxyPolicies = append(plan.DNS.ProxyPolicies, ir.DNSPolicyRule{
			MatchType: "domain_suffix", Pattern: fmt.Sprintf("RULE%d.EXAMPLE.", i),
			Servers: []ir.DNSServer{{Type: "udp", Host: "192.0.2.1"}},
		})
	}
	for i := range 30 {
		n := ir.ProxyNode{Name: fmt.Sprintf("wg%d", i), Protocol: ir.ProtoWireGuard, PrivateKey: key, LocalAddresses: []string{"192.0.2.2/32"}}
		for j := range 200 {
			n.Peers = append(n.Peers, ir.WireGuardPeer{Server: fmt.Sprintf("P%d.RULE%d.EXAMPLE.", j, i), Port: 443, PublicKey: key})
		}
		plan.Nodes = append(plan.Nodes, n)
	}
	opts := ir.ConversionOptions{Preserve: true}
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	start := time.Now()
	config, err := buildSingBoxConfigContext(t.Context(), plan, opts)
	elapsed := time.Since(start)
	runtime.ReadMemStats(&b)
	if err != nil {
		t.Fatal(err)
	}
	for i, endpoint := range config["endpoints"].([]jm) {
		if endpoint["domain_resolver"] != fmt.Sprintf("dns-proxy-policy-%d", i) {
			t.Fatalf("endpoint %d lost its original policy priority", i)
		}
	}
	t.Logf("hosts=6000 policies=4000 elapsed=%s allocated=%d", elapsed, b.TotalAlloc-a.TotalAlloc)
	t.Logf("r53_timing_ns=%d limit_ns=500000000", elapsed.Nanoseconds())
	if b.TotalAlloc-a.TotalAlloc > 64<<20 {
		t.Fatal("policy matching exceeded allocation budget")
	}
	matcher, err := newProxyPolicyMatcher(t.Context(), plan.DNS.ProxyPolicies)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range plan.Nodes {
		for _, peer := range node.Peers {
			if _, err := matcher.resolver(t.Context(), peer.Server); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(matcher.suffix) != 4000 || len(matcher.cache) != 6000 {
		t.Fatalf("policy index=%d cached hosts=%d", len(matcher.suffix), len(matcher.cache))
	}
	cacheContext := t.Context()
	if allocs := testing.AllocsPerRun(100, func() { _, _ = matcher.resolver(cacheContext, "p0.rule0.example") }); allocs != 0 {
		t.Fatalf("cached resolver used %.0f allocations", allocs)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := singboxDNSContext(ctx, plan, opts, "direct", nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestR53VMessStreamCompatibility(t *testing.T) {
	base := ir.ProxyNode{
		Name: "one<&>\u2028", Protocol: ir.ProtoVMess, Server: "p.example", Port: 443,
		UUID:      "00000000-0000-4000-8000-000000000001",
		Transport: ir.TransportConfig{Network: "ws", Path: "/ws?q=1", MaxEarlyData: 42},
	}
	nodes := []ir.ProxyNode{base, base}
	nodes[1].Name = "two☃"
	nodes[1].TLS = ir.TLSConfig{Enabled: true, ALPN: []string{"h2", "http/1.1"}, SkipCertVerifySet: true}
	var expected strings.Builder
	for _, node := range nodes {
		line, ok := EncodeShareURI(node)
		if !ok {
			t.Fatalf("fixture could not encode %q", node.Name)
		}
		expected.WriteString(line)
		expected.WriteByte('\n')
	}
	body, err := renderURIListContext(t.Context(), ir.CompiledPlan{Nodes: nodes, Target: ir.TargetV2RayN}, ir.ConversionOptions{})
	if err != nil || string(body) != base64.StdEncoding.EncodeToString([]byte(expected.String())) {
		t.Fatalf("streamed VMess list differs from individual URI encoding: %v", err)
	}
}
