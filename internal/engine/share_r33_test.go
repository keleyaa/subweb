package engine

import (
	"net/url"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/renderer"
)

var r33ShareTargets = []ir.Target{ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetQuan}

func TestShareHostAndQUICR33(t *testing.T) {
	for _, host := range []string{"例子.example", "a|b.example", "bad..host.example", "a^b.example", "a[bad].example", "[192.0.2.1]", "[x.example]", "[fe80::1%a b]", "-x.example", strings.Repeat("a", 64) + ".org"} {
		if ir.ValidShareServer(host) {
			t.Errorf("bad host accepted: %q", host)
		}
		src := "proxies:\n  - {name: ok, type: ss, server: ok.example, port: 443, password: test, cipher: aes-128-gcm}\n  - {name: bad, type: ss, cipher: aes-128-gcm, server: '" + host + "', port: 443, password: sample}\n"
		for _, target := range r33ShareTargets {
			checkStrictFilter(t, fidelityEngine(src), target, "服务器地址")
		}
	}
	for _, host := range []string{"192.0.2.1", "xn--fsqu00a.example", "host.example.", "2001:db8::1", "[2001:db8::1]", "fe80::1%en0", "[fe80::1%en0]"} {
		n := ir.ProxyNode{Name: "v", Protocol: ir.ProtoVLESS, UUID: r32ID, Server: host, Port: 443, TLS: ir.TLSConfig{Enabled: true}, Transport: ir.TransportConfig{Network: "quic"}}
		link, ok := renderer.EncodeShareURI(n)
		back, err := parser.ParseShareURI(link)
		if !ok || err != nil || back.Server != strings.Trim(host, "[]") || back.Transport.Network != "quic" || !back.TLS.Enabled {
			t.Errorf("host %s: %v %v", host, ok, err)
		}
	}
	for _, typ := range []string{"vless", "vmess"} {
		src := `{"outbounds":[{"type":"shadowsocks","tag":"ok","server":"ok.example","server_port":443,"method":"aes-128-gcm","password":"sample"},` + `{"type":"` + typ + `","tag":"v","server":"n.example","server_port":443,"uuid":"` + r32ID + `","transport":{"type":"quic"}}]}`
		for _, target := range append([]ir.Target{ir.TargetSingBox}, r33ShareTargets...) {
			checkStrictFilter(t, fidelityEngine(src), target, "quic 传输需要 TLS")
		}
	}
}

func TestTextWSHostR33(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard} {
		const prefix = "  - {name: ws, type: trojan, server: n.example, port: 443, password: x, network: ws, ws-opts: {headers: {Host: '"
		for _, host := range []string{"real.example|X-Other: test", "a|b", "a:b", "a b", "a,b", "a;b", `a"b`, "host:99999", "a\tb"} {
			checkStrictFilter(t, fidelityEngine(r32Clash+prefix+host+"'}}}\n"), target, "ws-headers")
		}
		for _, host := range []string{"real.example", "real.example:8443", "[2001:db8::1]:443"} {
			data := convertFixture(t, "proxies:\n"+prefix+host+"'}}}\n", target, false)
			p, err := parser.ParseSubscription(data, ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Transport.Host != host || len(p.Nodes[0].Transport.Headers) != 1 {
				t.Errorf("%s host %q not round-trippable: %v", target, host, err)
			}
		}
	}
}

func TestLiteralWSEarlyDataR33(t *testing.T) {
	for _, path := range []string{"/ws?x=1#frag", "/ws?x=1&ed=16#frag", "/ws%3Fx=1%23frag"} {
		src := `{"outbounds":[{"type":"vmess","security":"auto","tag":"v","server":"v.example","server_port":443,"uuid":"` + r32ID + `","transport":{"type":"ws","path":"` + path + `","max_early_data":512,"early_data_header_name":"Sec-WebSocket-Protocol"}}]}`
		for _, target := range append([]ir.Target{ir.TargetClash}, r33ShareTargets...) {
			data := convertFixture(t, src, target, true)
			p, err := parser.ParseSubscription(data, ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 {
				t.Fatalf("%s: %v", target, err)
			}
			tr := p.Nodes[0].Transport
			u, err := url.Parse(tr.Path)
			if err != nil || u.RequestURI() != "/ws%3Fx=1%23frag" || u.Fragment != "" || u.RawQuery != "" || tr.MaxEarlyData != 512 {
				t.Errorf("%s: %q ed=%d err=%v", target, tr.Path, tr.MaxEarlyData, err)
			}
		}
	}
}
