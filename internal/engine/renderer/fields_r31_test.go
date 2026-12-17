package renderer

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestRendererGuardsEmptyGroups(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		plan := ir.CompiledPlan{Target: target, PrimaryGroup: "Main",
			Nodes:  []ir.ProxyNode{{Name: "n", Protocol: ir.ProtoTrojan, Server: "n.example", Port: 443, Password: "fixture"}},
			Groups: []ir.ProxyGroup{{Name: "Main", Proxies: []string{"n"}}, {Name: "Lost", Proxies: []string{"gone"}}},
			Rules:  []ir.Rule{{Type: "MATCH", Target: "Lost"}},
		}
		body, _, err := RenderWithDiagnostics(&plan, ir.ConversionOptions{})
		plan.Meta.FinalizeWarnings()
		if err != nil || !strings.Contains(strings.Join(plan.Meta.Warnings, " "), "Lost") || !strings.Contains(strings.ToLower(string(body)), "reject") {
			t.Errorf("%s: missing rejection or warning: %v %v", target, err, plan.Meta.Warnings)
		}
		if plan.Groups[1].Proxies[0] != "gone" || plan.Rules[0].Target != "Lost" {
			t.Error("mutated reusable policy")
		}
		_, _, err = Render(plan, ir.ConversionOptions{StrictDNS: true})
		var empty EmptyGroupError
		if !errors.As(err, &empty) || !strings.Contains(err.Error(), "Lost") {
			t.Errorf("%s: missing strict failure: %v", target, err)
		}
	}
}

func TestSingBoxLocalDNSUsesSameDetour(t *testing.T) {
	for _, host := range []string{"10.0.0.1", "192.168.1.1", "127.0.0.2", "169.254.1.2", "::1", "fc00::1", "fe80::1", "::ffff:192.168.1.1", "2400:3200::1", "dns.alidns.com"} {
		t.Run(host, func(t *testing.T) {
			for _, typ := range []string{"https", "tls"} {
				srv := ir.DNSServer{Type: typ, Host: host}
				dns := ir.SemanticDNS{HasSourceDNS: true, DirectServers: []ir.DNSServer{srv}, FinalServer: &srv, Policies: []ir.DNSPolicyRule{{MatchType: "domain_suffix", Pattern: "home.arpa", Servers: []ir.DNSServer{srv}}}}
				cfg, err := singboxDNS(ir.CompiledPlan{DNS: dns, DNSPreserved: true}, ir.ConversionOptions{Preserve: true}, "Main", map[string]bool{"Main": true}, jm{})
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for _, raw := range cfg["servers"].([]jm) {
					if raw["server"] != host {
						continue
					}
					n++
					if raw["detour"] != nil {
						t.Errorf("%s %v unexpectedly uses %v", typ, raw["tag"], raw["detour"])
					}
				}
				if n != 3 {
					t.Errorf("saw %d, want direct pool, policy and final", n)
				}
			}
		})
	}
}

func TestVisionDirectRendererRejectsPlaintext(t *testing.T) {
	n := ir.ProxyNode{Name: "plain", Protocol: ir.ProtoVLESS, Server: "node.example", Port: 443, UUID: "11111111-1111-4111-8111-111111111111", Flow: "xtls-rprx-vision"}
	if _, ok := EncodeShareURI(n); ok {
		t.Fatal("emitted Vision URI without TLS")
	}
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetLoon, ir.TargetQuanX, ir.TargetMixed} {
		_, _, err := Render(ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{n}}, ir.ConversionOptions{Target: target, NodeListOnly: true})
		if !errors.Is(err, ErrNodeIncompatible) {
			t.Errorf("%s: %v", target, err)
		}
	}
}

func TestShadowrocketExpiryUsesShanghai(t *testing.T) {
	for _, tc := range []struct {
		stamp int64
		date  string
	}{
		{1798732799, "2026-12-31"},
		{1798732800, "2027-01-01"},
		{1798732800 + 3*3600, "2027-01-01"},
		{1798732800 + 24*3600, "2027-01-02"},
		{time.Date(2026, 12, 31, 11, 0, 0, 0, time.FixedZone("UTC-8", -8*3600)).Unix(), "2027-01-01"},
		{time.Date(2027, 1, 1, 3, 0, 0, 0, time.FixedZone("UTC+8", 8*3600)).Unix(), "2027-01-01"},
	} {
		plan := ir.CompiledPlan{Target: ir.TargetShadowrocket, Meta: ir.SourceMeta{HasTrafficInfo: true, ExpireUnix: tc.stamp},
			Nodes: []ir.ProxyNode{{Name: "n", Protocol: ir.ProtoTrojan, Server: "n.example", Port: 443, Password: "fixture"}}}
		body, _, err := Render(plan, ir.ConversionOptions{})
		decoded, decodeErr := base64.StdEncoding.DecodeString(string(body))
		if err != nil || decodeErr != nil || !strings.Contains(string(decoded), "Expires:"+tc.date+"\n") {
			t.Errorf("timestamp %d: expected %s, got %s: %v %v", tc.stamp, tc.date, decoded, err, decodeErr)
		}
	}
}
