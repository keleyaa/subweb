package engine

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/renderer"
)

func TestShareEarlyDataKeepsFiveNodes(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	vmess := "vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"v":"2","ps":"vm","net":"ws","add":"vm.example","port":"443","id":"`+id+`","path":"/ws?ed=2048"}`))
	input := strings.Join([]string{vmess, "vless://" + id + "@v.example:443?type=ws&path=%2Fws%3Fed%3D2048#vl", "trojan://fixture@tr.example:443?type=ws&path=%2Ftr%3Fed%3D1024#tr", "vless://" + id + "@plain.example:443?type=ws&path=%2Fws%3Fed%3D0#zero", "ss://YWVzLTEyOC1nY206cHc@proxy.example:443#ss"}, "\n")
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG} {
		t.Run(string(target), func(t *testing.T) {
			raw := convertFixture(t, input, target, true)
			decoded, err := base64.StdEncoding.DecodeString(string(raw))
			if err != nil {
				t.Fatal(err)
			}
			var nodes []ir.ProxyNode
			for line := range strings.SplitSeq(strings.TrimSpace(string(decoded)), "\n") {
				if strings.HasPrefix(line, "STATUS=") || strings.HasPrefix(line, "REMARKS=") {
					continue
				}
				n, err := parser.ParseShareURI(line)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(line, "ed%3D0") {
					t.Error("unexpected ed=0")
				}
				nodes = append(nodes, n)
			}
			if len(nodes) != 5 {
				t.Fatalf("got %d nodes, want 5", len(nodes))
			}
			for i, want := range []uint32{2048, 2048, 1024, 0} {
				tr := nodes[i].Transport
				if tr.MaxEarlyData != want || tr.Path != []string{"/ws", "/ws", "/tr", "/ws"}[i] || (want > 0 && tr.EarlyDataHeaderName != "Sec-WebSocket-Protocol") {
					t.Errorf("node %d lost WS options: %+v", i, tr)
				}
			}
		})
	}
}

func TestShareEarlyDataQueryAndHeader(t *testing.T) {
	n := ir.ProxyNode{Protocol: ir.ProtoTrojan, Name: "tr", Server: "tr.example", Port: 443, Password: "fixture", Transport: ir.TransportConfig{Network: "ws", Path: "/tr?z=1&token=a%20b", MaxEarlyData: 1024, EarlyDataHeaderName: "Sec-WebSocket-Protocol"}}
	got, ok := renderer.EncodeShareURI(n)
	if !ok || !strings.Contains(got, "path=%2Ftr%3Fz%3D1%26token%3Da%2520b%26ed%3D1024") {
		t.Errorf("lost original query: %s", got)
	}
	for _, tc := range []struct{ network, header string }{{"ws", "X-Custom"}, {"httpupgrade", "Sec-WebSocket-Protocol"}, {"grpc", ""}} {
		n.Transport.Network, n.Transport.EarlyDataHeaderName = tc.network, tc.header
		if _, ok := renderer.EncodeShareURI(n); ok {
			t.Errorf("accepted nonportable early data %+v", tc)
		}
	}
}

func TestExplicitShareEarlyDataReplacesNumericPathValues(t *testing.T) {
	const source = `{"outbounds":[{"type":"vless","tag":"v","server":"v.example","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111","transport":{"type":"ws","path":"/ws?key=a%20b&ed=256&z=x&ed=512#end","max_early_data":2048,"early_data_header_name":"Sec-WebSocket-Protocol"}}]}`
	body := convertFixture(t, source, ir.TargetMixed, true)
	raw, err := base64.StdEncoding.DecodeString(string(body))
	if err != nil || strings.Count(string(raw), "ed%3D") != 1 || !strings.Contains(string(raw), "%2Fws%253Fkey%3Da%2520b%26z%3Dx%2523end%3Fed%3D2048") {
		t.Fatalf("ambiguous early data after export: %s, %v", raw, err)
	}
	n, err := parser.ParseShareURI(strings.TrimSpace(string(raw)))
	if err != nil || n.Transport.MaxEarlyData != 2048 || n.Transport.Path != "/ws%3Fkey=a%20b&z=x%23end" {
		t.Errorf("round trip: %+v, %v", n.Transport, err)
	}
}
