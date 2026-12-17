package renderer

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestTextRenderersRejectUnrepresentableCertificatePins(t *testing.T) {
	for _, target := range []ir.Target{
		ir.TargetSurge4,
		ir.TargetQuanX, ir.TargetQuan, ir.TargetShadowrocket, ir.TargetV2RayN,
		ir.TargetV2RayNG, ir.TargetMixed,
	} {
		for _, tls := range []ir.TLSConfig{
			{Enabled: true, SkipCertVerify: true, CertFingerprintSHA256: strings.Repeat("a", 64)},
			{Enabled: true, CertPublicKeySHA256: []string{strings.Repeat("A", 43) + "="}},
		} {
			node := ir.ProxyNode{Name: "pinned", Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443, Password: "fixture", TLS: tls}
			for _, listOnly := range []bool{false, true} {
				plan := ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{node}}
				if _, _, err := Render(plan, ir.ConversionOptions{NodeListOnly: listOnly}); err == nil {
					t.Errorf("%s silently discarded a certificate pin with list=%v", target, listOnly)
				}
			}
			if uri, ok := EncodeShareURI(node); ok {
				t.Errorf("portable URI silently discarded a certificate pin: %q", uri)
			}
		}
	}
}

func TestINIRenderersValidatePinValues(t *testing.T) {
	pin := strings.Repeat("a", 64)
	key := strings.Repeat("A", 43) + "="
	for _, target := range []ir.Target{ir.TargetLoon, ir.TargetSurge6, ir.TargetSurfboard} {
		node := ir.ProxyNode{Name: "pinned", Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443, Password: "fixture"}
		for _, tls := range []ir.TLSConfig{
			{Enabled: true, CertPublicKeySHA256: []string{key, key}},
			{Enabled: true, CertPublicKeySHA256: []string{"aW52YWxpZA=="}},
			{Enabled: true, CertFingerprintSHA256: pin + ",extra"},
			{Enabled: true, CertFingerprintSHA256: pin, CertPublicKeySHA256: []string{key}},
			{Enabled: true, CertFingerprintSHA256: pin, Reality: ir.RealityConfig{Enabled: true}},
		} {
			node.TLS = tls
			plan := ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{node}}
			if _, _, err := Render(plan, ir.ConversionOptions{}); err == nil {
				t.Errorf("%s accepted unrepresentable pins %+v", target, tls)
			}
		}
		node.TLS = ir.TLSConfig{Enabled: true, CertFingerprintSHA256: pin}
		plan := ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{node}}
		body, _, err := Render(plan, ir.ConversionOptions{})
		if err != nil || !strings.Contains(string(body), "sha256="+pin) {
			t.Errorf("%s did not render Trojan pin: %v", target, err)
		}
	}
}

// Surfboard mobile-2.31.1 documents certificate pinning across TLS proxies:
// https://getsurfboard.com/docs/changelog
// https://getsurfboard.com/docs/profile-format/proxy/external-proxy/hysteria2
func TestSurfboardCertificatePins(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		protocol ir.Protocol
		kind     string
	}{
		{ir.ProtoHysteria2, "hysteria2"},
		{ir.ProtoTrojan, "trojan"},
		{ir.ProtoVMess, "vmess"},
		{ir.ProtoHTTP, "https"},
		{ir.ProtoSOCKS5, "socks5-tls"},
	} {
		node := ir.ProxyNode{
			Name: "pinned", Protocol: tc.protocol, Server: "proxy.example", Port: 443,
			UUID: "11111111-1111-1111-1111-111111111111", Password: "fixture",
			TLS: ir.TLSConfig{Enabled: true, CertFingerprintSHA256: pin},
		}
		plan := ir.CompiledPlan{Target: ir.TargetSurfboard, Nodes: []ir.ProxyNode{node}}
		body, _, err := Render(plan, ir.ConversionOptions{NodeListOnly: true})
		line := string(body)
		if err != nil || !strings.Contains(line, "pinned = "+tc.kind+",") ||
			strings.Count(line, "server-cert-fingerprint-sha256="+pin) != 1 {
			t.Errorf("%s: expected a pinned TLS proxy, got %q, %v", tc.kind, line, err)
		}
	}
}

func TestMixedHysteria2URIPreservesCertificateFingerprint(t *testing.T) {
	pin := strings.Repeat("a", 64)
	node := ir.ProxyNode{
		Name: "pinned", Protocol: ir.ProtoHysteria2, Server: "proxy.example", Port: 443,
		Password: "fixture", TLS: ir.TLSConfig{Enabled: true, SkipCertVerify: true, CertFingerprintSHA256: pin},
	}
	encoded, _, err := Render(ir.CompiledPlan{Target: ir.TargetMixed, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(string(encoded))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parser.ParseShareURI(strings.TrimSpace(string(decoded)))
	if err != nil || parsed.TLS.CertFingerprintSHA256 != pin || !parsed.TLS.SkipCertVerify {
		t.Fatalf("Hysteria2 URI lost its certificate pin or TLS verification setting: %+v, %v", parsed.TLS, err)
	}
}
