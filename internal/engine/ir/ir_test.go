package ir

import (
	"strings"
	"testing"
)

func TestWireGuardClientTargetsRequireCompletePeers(t *testing.T) {
	node := ProxyNode{Protocol: ProtoWireGuard, PrivateKey: "AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=", Peers: []WireGuardPeer{
		{Server: "one.example", Port: 51820, PublicKey: "AgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fICE="},
		{Port: 51820, PublicKey: "AwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8gISI="},
	}}
	for _, target := range []Target{TargetClash, TargetStash, TargetSingBox} {
		if ok, reason := SupportsNode(target, node); ok || reason == "" {
			t.Errorf("%s accepted WireGuard with an incomplete peer", target)
		}
	}
}

func TestUnsupportedNetworksAreNotConvertedToTCP(t *testing.T) {
	for _, target := range []Target{TargetClash, TargetStash, TargetClashR, TargetSingBox} {
		for _, network := range []string{"kcp", "quic", "unknown"} {
			node := ProxyNode{Protocol: ProtoVMess, Transport: TransportConfig{Network: network}}
			if ok, reason := SupportsNode(target, node); ok || !strings.Contains(reason, network) {
				t.Errorf("%s accepted VMess %s: %s", target, network, reason)
			}
		}
	}
}

func TestParseTargetAndCapabilityMatrix(t *testing.T) {
	if tg, ok := ParseTarget("surge&ver=6", ""); !ok || tg != TargetSurge6 {
		t.Fatalf("got %q %v", tg, ok)
	}
	if tg, ok := ParseTarget("surge", "4"); !ok || tg != TargetSurge4 {
		t.Fatalf("got %q %v", tg, ok)
	}
	if tg, ok := ParseTarget("sing-box", ""); !ok || tg != TargetSingBox {
		t.Fatalf("got %q %v", tg, ok)
	}
	if _, ok := ParseTarget("unknown", ""); ok {
		t.Fatal("expected unknown target to fail")
	}

	if ok, _ := SupportsNode(TargetSurge6, ProxyNode{Protocol: ProtoVLESS}); ok {
		t.Fatal("Surge 6 must reject VLESS")
	}
	if ok, _ := SupportsNode(TargetSingBox, ProxyNode{Protocol: ProtoVLESS, Transport: TransportConfig{Network: "xhttp"}}); ok {
		t.Fatal("sing-box must reject XHTTP transport")
	}
	if ok, _ := SupportsNode(TargetClash, ProxyNode{Protocol: ProtoVLESS, Transport: TransportConfig{Network: "xhttp"}}); !ok {
		t.Fatal("Mihomo must accept XHTTP transport")
	}
	if ok, _ := SupportsNode(TargetStash, ProxyNode{Protocol: ProtoVLESS, Transport: TransportConfig{Network: "xhttp"}}); ok {
		t.Fatal("Stash renderer must not silently replace XHTTP with TCP")
	}
	for _, target := range []Target{TargetSurge6, TargetSurfboard, TargetLoon} {
		if ok, _ := SupportsNode(target, ProxyNode{Protocol: ProtoWireGuard}); ok {
			t.Errorf("%s currently has no WireGuard serializer", target)
		}
	}
}

func TestSingBoxRejectsUnrepresentableTLSCertificatePinAndTUICToken(t *testing.T) {
	for _, node := range []ProxyNode{
		{Protocol: ProtoTrojan, TLS: TLSConfig{Enabled: true, SkipCertVerify: true, CertFingerprintSHA256: strings.Repeat("a", 64)}},
		{Protocol: ProtoTUIC, Token: "legacy-token"},
		{Protocol: ProtoTUIC, Token: "legacy-token", UUID: "11111111-1111-1111-1111-111111111111"},
	} {
		if ok, reason := SupportsNode(TargetSingBox, node); ok || reason == "" {
			t.Errorf("sing-box accepted unrepresentable node %+v: %q", node, reason)
		}
		if ok, reason := SupportsNode(TargetClash, node); !ok {
			t.Errorf("Mihomo rejected representable node %+v: %q", node, reason)
		}
	}
	for _, target := range []Target{TargetSurge4, TargetShadowrocket, TargetMixed} {
		node := ProxyNode{Protocol: ProtoTrojan, TLS: TLSConfig{Enabled: true, CertFingerprintSHA256: strings.Repeat("a", 64)}}
		if ok, _ := SupportsNode(target, node); ok {
			t.Errorf("%s silently discarded the certificate pin", target)
		}
	}
}

func TestINIPinCapabilities(t *testing.T) {
	pin := strings.Repeat("a", 64)
	node := ProxyNode{Protocol: ProtoHysteria2, TLS: TLSConfig{Enabled: true, CertFingerprintSHA256: pin}}
	if ok, reason := SupportsNode(TargetSurge4, node); ok || !strings.Contains(reason, "hysteria2") {
		t.Errorf("unexpected Surge 4 compatibility: %q", reason)
	}
	node.TLS.CertFingerprintSHA256 = ""
	node.TLS.CertPublicKeySHA256 = []string{strings.Repeat("A", 43) + "="}
	for _, target := range []Target{TargetSurge6, TargetSurfboard} {
		if ok, reason := SupportsNode(target, node); ok || !strings.Contains(reason, "公钥") {
			t.Errorf("%s lost public key pin: %q", target, reason)
		}
	}
	for _, proto := range []Protocol{ProtoVMess, ProtoVLESS, ProtoTrojan, ProtoHysteria2, ProtoAnyTLS, ProtoSOCKS5, ProtoHTTP} {
		node.Protocol = proto
		if ok, reason := SupportsNode(TargetLoon, node); !ok {
			t.Errorf("Loon rejected %s pin: %s", proto, reason)
		}
	}
}

func TestHysteriaBandwidthCapabilities(t *testing.T) {
	node := ProxyNode{Protocol: ProtoHysteria2, UpBandwidth: "500 Kbps"}
	for _, target := range []Target{TargetClash, TargetStash} {
		if ok, reason := SupportsNode(target, node); !ok {
			t.Errorf("%s rejected its native bandwidth: %s", target, reason)
		}
	}
	if ok, _ := SupportsNode(TargetSingBox, node); ok {
		t.Fatal("sing-box Hysteria2 cannot express a fractional Mbps value")
	}
	node.Protocol = ProtoHysteria
	if ok, reason := SupportsNode(TargetSingBox, node); !ok {
		t.Errorf("sing-box Hysteria supports string bandwidths: %s", reason)
	}
}

func TestPublicKeyPinsAreKeptOnlyWhenSupported(t *testing.T) {
	node := ProxyNode{Protocol: ProtoTrojan, TLS: TLSConfig{Enabled: true, CertPublicKeySHA256: []string{"pin"}}}
	if ok, why := SupportsNode(TargetSingBox, node); !ok {
		t.Fatalf("sing-box rejected its own TLS pin: %s", why)
	}
	for _, target := range []Target{TargetClash, TargetStash, TargetSurge6, TargetMixed} {
		if ok, _ := SupportsNode(target, node); ok {
			t.Errorf("%s silently discarded the public-key pin", target)
		}
	}
}

func TestShadowTLSRequiresTargetSupport(t *testing.T) {
	node := ProxyNode{Protocol: ProtoAnyTLS, TLS: TLSConfig{Camouflage: CamouflageConfig{Kind: "shadow-tls", Host: "cdn.example", Password: "fixture"}}}
	for _, target := range []Target{TargetSingBox, TargetSurge6, TargetLoon, TargetMixed} {
		if ok, reason := SupportsNode(target, node); ok || reason == "" {
			t.Errorf("%s accepted a node without preserving Shadow TLS: %q", target, reason)
		}
	}
	for _, target := range []Target{TargetClash, TargetStash} {
		if ok, reason := SupportsNode(target, node); !ok {
			t.Errorf("%s rejected supported Shadow TLS: %q", target, reason)
		}
	}
}

func TestMixedHysteria2RetainsNativeCertificatePin(t *testing.T) {
	node := ProxyNode{Protocol: ProtoHysteria2, Server: "hy.example", TLS: TLSConfig{Enabled: true, CertFingerprintSHA256: strings.Repeat("a", 64)}}
	if ok, reason := SupportsNode(TargetMixed, node); !ok {
		t.Fatalf("native Hysteria2 share link pin was rejected: %s", reason)
	}
}

func TestECHConfigConversions(t *testing.T) {
	e := ECHConfig{Enabled: true, Config: "AEj+DQBEAQ=="}
	lines := e.ToPEMLines()
	if len(lines) < 3 || lines[0] != "-----BEGIN ECH CONFIGS-----" {
		t.Fatalf("unexpected PEM lines: %v", lines)
	}
	fromPEM := ECHConfig{Enabled: true, Config: strings.Join(lines, "\n")}
	if fromPEM.ToBase64() != "AEj+DQBEAQ==" {
		t.Fatalf("PEM -> Base64 mismatch: %q", fromPEM.ToBase64())
	}
}
