package renderer

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestVMessShareRoundTripPreservesCertificateVerification(t *testing.T) {
	for _, tc := range []struct {
		name string
		tls  ir.TLSConfig
	}{
		{"enabled", ir.TLSConfig{Enabled: true, SkipCertVerifySet: true}},
		{"disabled", ir.TLSConfig{Enabled: true, SkipCertVerify: true, SkipCertVerifySet: true}},
		{"default", ir.TLSConfig{Enabled: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := ir.ProxyNode{Protocol: ir.ProtoVMess, Name: "fixture", Server: "proxy.example", Port: 443, UUID: "11111111-1111-1111-1111-111111111111", TLS: tc.tls}
			uri, ok := EncodeShareURI(node)
			if !ok {
				t.Fatal("VMess URI was not generated")
			}
			parsed, err := parser.ParseShareURI(uri)
			if err != nil || parsed.TLS.SkipCertVerify != tc.tls.SkipCertVerify || parsed.TLS.SkipCertVerifySet != tc.tls.SkipCertVerifySet {
				t.Fatalf("verification changed on round trip: %+v, %v", parsed.TLS, err)
			}
		})
	}
	for _, tc := range []struct {
		field string
		want  bool
	}{{`1`, true}, {`0`, false}, {`true`, true}, {`false`, false}, {`"1"`, true}, {`"0"`, false}} {
		payload := fmt.Sprintf(`{"add":"proxy.example","port":"443","id":"fixture","tls":"tls","insecure":%s}`, tc.field)
		uri := "vmess://" + base64.StdEncoding.EncodeToString([]byte(payload))
		if parsed, err := parser.ParseShareURI(uri); err != nil || !parsed.TLS.SkipCertVerifySet || parsed.TLS.SkipCertVerify != tc.want {
			t.Errorf("insecure=%s was not parsed: %+v, %v", tc.field, parsed.TLS, err)
		}
	}
	for _, payload := range []string{
		`{"add":"proxy.example","port":"443","tls":"tls","insecure":"invalid"}`,
		`{"add":"proxy.example","port":"443","tls":"tls"} {}`,
	} {
		uri := "vmess://" + base64.StdEncoding.EncodeToString([]byte(payload))
		if _, err := parser.ParseShareURI(uri); err == nil {
			t.Errorf("invalid VMess payload was accepted: %s", payload)
		}
	}
}

func TestTLSOverSOCKSIsNotDowngradedInShareLinks(t *testing.T) {
	node := ir.ProxyNode{Protocol: ir.ProtoSOCKS5, Name: "fixture", Server: "proxy.example", Port: 443, TLS: ir.TLSConfig{Enabled: true}}
	for _, target := range []ir.Target{ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetMixed} {
		if ok, reason := ir.SupportsNode(target, node); ok || reason == "" {
			t.Errorf("%s accepted a TLS SOCKS node as a plaintext share link", target)
		}
	}
	if uri, ok := EncodeShareURI(node); ok {
		t.Fatalf("encoded TLS SOCKS as %q", uri)
	}
	if _, _, err := Render(ir.CompiledPlan{Target: ir.TargetMixed, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{}); err == nil {
		t.Fatal("renderer silently omitted TLS from SOCKS node")
	}
}

func TestHTTPSProxyShareLinksWithCustomTLS(t *testing.T) {
	const source = "https://fixture@proxy.example:443"
	plain, err := parser.ParseShareURI(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := EncodeShareURI(plain); !ok {
		t.Fatal("HTTPS proxy with default TLS could not be encoded")
	}
	custom, err := parser.ParseShareURI(source + "?sni=cert.example&alpn=h2&allowInsecure=1")
	if err != nil || custom.TLS.SNI != "cert.example" || !custom.TLS.SkipCertVerify || len(custom.TLS.ALPN) != 1 {
		t.Fatalf("custom HTTPS proxy TLS was lost: %+v, %v", custom.TLS, err)
	}
	if ok, reason := ir.SupportsNode(ir.TargetMixed, custom); ok || !strings.Contains(reason, "HTTPS") {
		t.Fatalf("custom HTTPS proxy TLS was accepted by the URI pipeline: %q", reason)
	}
	if _, ok := EncodeShareURI(custom); ok {
		t.Fatal("HTTPS proxy was encoded without preserving its TLS settings")
	}
}
