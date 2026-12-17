package parser

import (
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestMihomoTransportOptionsAndRealitySwitch(t *testing.T) {
	const start = "proxies:\n  - {name: n, type: vless, server: n.example, port: 443, uuid: 11111111-1111-1111-1111-111111111111, "
	parse := func(extra string) ir.ProxyNode {
		t.Helper()
		p, err := ParseSubscription([]byte(start+extra+"}\n"), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 {
			t.Fatalf("%s: %v", extra, err)
		}
		return p.Nodes[0]
	}
	ws := parse("network: ws, ws-opts: {path: /ws, headers: {Host: ws.example}}, h2-opts: {}, xhttp-opts: {}, grpc-opts: {grpc-service-name: ignored}, reality-opts: null")
	if ws.Transport.Network != "ws" || ws.Transport.Path != "/ws" || ws.Transport.Host != "ws.example" || ws.Transport.ServiceName != "" || ws.TLS.Enabled || ws.TLS.Reality.Enabled {
		t.Fatalf("ws changed: %+v", ws)
	}
	for _, net := range []string{"", "network: xhttp, "} {
		n := parse(net + "xhttp-opts: {headers: {X-Test: value}, path: /test, mode: auto}, reality-opts: {public-key: key, spider-x: /spider}")
		if n.Transport.Network != "xhttp" || n.Transport.Headers["X-Test"] != "value" || n.TLS.Reality.SpiderX != "/spider" || !n.TLS.Enabled {
			t.Errorf("lost xhttp/REALITY: %+v", n)
		}
	}
	n := parse("network: grpc, grpc-opts: {grpc-service-name: service}, ws-opts: {path: /ignored}, xhttp-opts: {mode: auto}")
	if n.Transport.Network != "grpc" || n.Transport.ServiceName != "service" || n.Transport.Path != "" {
		t.Errorf("grpc changed: %+v", n)
	}
}

func TestMihomoBOMCommentsAndTypedValues(t *testing.T) {
	src := "proxies:\n  - type: vmess\n    name: example\n      \uFEFF# comment\n    server: n.example\n    port:\n      \uFEFF443\n    tls:\n      \uFEFFtrue\n"
	p, err := ParseSubscription([]byte(src), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Name != "example" || p.Nodes[0].Port != 443 || !p.Nodes[0].TLS.Enabled {
		t.Fatalf("BOM changed scalar: %v %v", err, p.Nodes)
	}
}
