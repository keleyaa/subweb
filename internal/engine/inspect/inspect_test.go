package inspect

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestFilterDetailIncludesEllipsisInBudget(t *testing.T) {
	for _, s := range []string{"", "node", strings.Repeat("x", 384), strings.Repeat("名", 128), strings.Repeat("&", 64), strings.Repeat("<", 63) + "abcdef"} {
		if filterDetail(s) != s {
			t.Errorf("changed in-budget string of %d bytes", len(s))
		}
	}
	for _, s := range []string{
		strings.Repeat("a", 385), strings.Repeat("a", 100000), strings.Repeat("名", 10000),
		strings.Repeat("🌐", 10000), strings.Repeat("&", 65), strings.Repeat("<\u2028>\n\"\\", 100),
		strings.Repeat("a", 380) + "🌐x",
	} {
		got := filterDetail(s)
		encoded, err := json.Marshal(got)
		if err != nil || !utf8.ValidString(got) || !strings.HasSuffix(got, "…") || !strings.HasPrefix(s, strings.TrimSuffix(got, "…")) || len(got) > 384 || len(encoded) > 386 {
			t.Errorf("truncation: raw=%d encoded=%d err=%v", len(got), len(encoded), err)
		}
	}
	if got := filterDetail(strings.Repeat("a", 100000)); got != strings.Repeat("a", 381)+"…" {
		t.Error("ASCII truncation wasted space")
	}
}

func TestFilteredReportDetailBudget(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetClash}
	longName, longReason := strings.Repeat("a", 100000), strings.Repeat("长", 200)
	for range MaxFilteredNodes {
		plan.FilteredOut = append(plan.FilteredOut, ir.FilteredNode{Name: longName, Protocol: ir.ProtoTrojan, Reason: longReason})
	}
	r := BuildReport(plan, MaxFilteredNodes, 0, ir.ConversionOptions{})
	body, err := json.MarshalIndent(r, "", "  ")
	if err != nil || len(body) >= 100000 || len(r.FilteredNodes) != 100 || r.OutputNodes != 0 {
		t.Fatalf("size=%d count=%d err=%v", len(body), len(r.FilteredNodes), err)
	}
	for _, n := range r.FilteredNodes {
		if len(n.Name) != 384 || len(n.Reason) != 384 {
			t.Fatal("name and reason should each fit 384 bytes")
		}
	}
	t.Logf("100 filtered nodes, %d bytes", len(body))
}

func TestBuildReportDNSStatusClassification(t *testing.T) {
	plan := ir.CompiledPlan{
		Target:       ir.TargetSingBox,
		Meta:         ir.SourceMeta{Format: "mihomo", HasTrafficInfo: true, UsedBytes: 100, TotalBytes: 1000},
		Nodes:        []ir.ProxyNode{{Name: "A", Protocol: ir.ProtoTrojan}},
		DNS:          ir.SemanticDNS{HasSourceDNS: true},
		DNSPreserved: true,
		ECHNodeCount: 1,
	}
	opts := ir.ConversionOptions{Preserve: true}
	rep := BuildReport(plan, 2, 1, opts)
	if rep.DNSStatus != "translated" || rep.InputNodes != 2 || rep.OutputNodes != 1 || rep.Traffic == nil {
		t.Fatalf("unexpected report: %+v", rep)
	}

	plan.Target = ir.TargetClash
	if BuildReport(plan, 1, 0, opts).DNSStatus != "translated" {
		t.Fatal("expected translated when there is no native DNS section")
	}
	plan.DNS.RawMihomoDNS = map[string]any{"enable": true}
	if BuildReport(plan, 1, 0, opts).DNSStatus != "preserved" {
		t.Fatal("expected preserved for Mihomo target")
	}
	plan.Target = ir.TargetSingBox
	plan.DNSPreserved = false
	if BuildReport(plan, 1, 0, opts).DNSStatus != "default" {
		t.Fatal("expected default when the compiled plan does not preserve sing-box DNS")
	}
	plan.DNSPreserved = true

	opts.NodeListOnly = true
	if BuildReport(plan, 0, 0, opts).DNSStatus != "not_applicable" {
		t.Fatal("expected not_applicable for node-only output")
	}

	opts.NodeListOnly = false
	plan.DNS.RemoteServers = []ir.DNSServer{{Type: "https", Host: "dns.example"}}
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX} {
		plan.Target = target
		want := "translated"
		if target == ir.TargetSurge4 || target == ir.TargetSurfboard {
			want = "dns_resolver_replaced"
		}
		if status := BuildReport(plan, 1, 0, opts).DNSStatus; status != want {
			t.Errorf("%s DNS status = %q, want %q", target, status, want)
		}
	}
	for _, target := range []ir.Target{ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetMixed, ir.TargetQuan} {
		plan.Target = target
		if status := BuildReport(plan, 1, 0, opts).DNSStatus; status != "not_applicable" {
			t.Errorf("%s contains no DNS configuration, got status %q", target, status)
		}
	}
}

func TestBuildReportECHCountsEmittedNodes(t *testing.T) {
	ech := ir.ECHConfig{Enabled: true, Config: "AQID"}
	plan := ir.CompiledPlan{Nodes: []ir.ProxyNode{
		{Protocol: ir.ProtoVMess, TLS: ir.TLSConfig{Enabled: true, ECH: ech}},
		{Protocol: ir.ProtoVLESS, TLS: ir.TLSConfig{Enabled: true, ECH: ech}},
		{Protocol: ir.ProtoTrojan, TLS: ir.TLSConfig{ECH: ech}},
	}}
	for _, tc := range []struct {
		target ir.Target
		want   int
	}{
		{ir.TargetClash, 3}, {ir.TargetClashR, 0}, {ir.TargetSingBox, 3},
		{ir.TargetSurge6, 2}, {ir.TargetLoon, 0}, {ir.TargetMixed, 2},
	} {
		plan.Target = tc.target
		got := BuildReport(plan, 3, 3, ir.ConversionOptions{Preserve: true}).ECHOutputNodes
		if got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.target, got, tc.want)
		}
		if got = BuildReport(plan, 3, 3, ir.ConversionOptions{}).ECHOutputNodes; got != 0 {
			t.Errorf("%s without preserve: got %d", tc.target, got)
		}
	}
}
