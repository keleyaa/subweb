package ir

import (
	"reflect"
	"strings"
	"testing"
)

func TestR53ScalarCollections(t *testing.T) {
	ports := strings.TrimSuffix(strings.Repeat("443,", 64), ",")
	if !ValidPortList(ports) || ValidPortList(ports+",443") {
		t.Fatal("wrong port range boundary")
	}
	n := ProxyNode{Ports: ports, Transport: TransportConfig{Network: "h2", Host: "a.example,b.example"}}
	if got := NodeCollectionItems(n); got != 66 {
		t.Fatalf("charged %d items for 64 ranges and 2 hosts", got)
	}
	for _, bad := range []ProxyNode{{Ports: ports + ",443"}, {TLS: TLSConfig{ECH: ECHConfig{Config: strings.Repeat("A", 16385)}}}} {
		if bad.CheckFieldLimits() == nil {
			t.Error("accepted oversized scalar collection")
		}
	}
}

func TestR53MieruOptions(t *testing.T) {
	for _, n := range []ProxyNode{
		{MieruHandshakeMode: "HANDSHAKE_STANDARD\ninjected"},
		{MieruTrafficPattern: strings.Repeat("A", 4097)},
	} {
		if n.MieruOptionsError() == "" {
			t.Fatal("accepted invalid Mieru options")
		}
	}
}

func TestR53CanonicalECH(t *testing.T) {
	const prefix = "-----BEGIN ECH CONFIGS-----"
	const suffix = "-----END ECH CONFIGS-----"
	e := ECHConfig{Config: prefix + "\nAE\nj+\nDQBEAQ==\n" + suffix}
	if lines := e.ToPEMLines(); !reflect.DeepEqual(lines, []string{prefix, "AEj+DQBEAQ==", suffix}) {
		t.Errorf("noncanonical PEM lines: %q", lines)
	}
	e.Config = "unexpected text\n" + e.Config
	if e.validSingBoxConfig() || len(e.ToPEMLines()) != 0 {
		t.Error("accepted leading text before a PEM block")
	}
}

func TestR53DNSFragmentLimit(t *testing.T) {
	var dns SemanticDNS
	if literal, parts := dns.SplitMihomoDNSFragment(strings.Repeat("&", 65)); literal != "" || parts != nil {
		t.Errorf("accepted an oversized DNS fragment with %d parts", len(parts))
	}
	literal, parts := dns.SplitMihomoDNSFragment("h3=true&ecs=192.0.2.0/24&ecs-override=true")
	if literal != "" || len(parts) != 3 {
		t.Fatalf("legal fragment changed: %q, %v", literal, parts)
	}
}
