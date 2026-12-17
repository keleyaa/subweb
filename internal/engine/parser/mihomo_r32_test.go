package parser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const r32Prefix = "proxies:\n  - {name: n, server: node.example, "
const r32VLESS = "type: vless, uuid: 11111111-1111-4111-8111-111111111111, port: 443, "

func TestR32MihomoFieldPaths(t *testing.T) {
	for _, tc := range []struct{ fields, path string }{
		{"type: trojan, password: fixture, port: true", "port"},
		{"type: ss, port: 443, cipher: aes-128-gcm, password: null", "password"},
		{"type: ss, port: 443, cipher: aes-128-gcm, password: ''", "password"},
		{"type: hysteria2, port: 443, ports: true", "ports"},
		{r32VLESS + "network: true", "network"},
		{r32VLESS + "protocol: [ws]", "protocol"},
		{r32VLESS + "obfs: {name: x}", "obfs"},
		{r32VLESS + "ws-opts: {path: true}", "ws-opts.path"},
		{r32VLESS + "ws-opts: {headers: {Host: true}}", "ws-opts.headers"},
		{r32VLESS + "ws-opts: {max-early-data: false}", "ws-opts.max-early-data"},
		{r32VLESS + "ws-opts: {v2ray-http-upgrade: 'true'}", "ws-opts.v2ray-http-upgrade"},
		{r32VLESS + "ws-opts: false", "ws-opts"},
		{r32VLESS + "http-opts: {path: [true]}", "http-opts.path"},
		{r32VLESS + "h2-opts: {host: [bad, true]}", "h2-opts.host"},
		{r32VLESS + "xhttp-opts: {extra: true}", "xhttp-opts.extra"},
		{r32VLESS + "xhttp-opts: {mode: []}", "xhttp-opts.mode"},
		{r32VLESS + "grpc-opts: {grpc-service-name: true}", "grpc-opts.grpc-service-name"},
		{r32VLESS + "reality-opts: {public-key: true}", "reality-opts.public-key"},
		{r32VLESS + "ech-opts: {config: true}", "ech-opts.config"},
		{r32VLESS + "plugin: true", "plugin"},
		{r32VLESS + "plugin-opts: {mode: websocket, tls: 'true'}", "plugin-opts.tls"},
		{r32VLESS + "plugin-opts: {host: [bad]}", "plugin-opts.host"},
		{r32VLESS + "obfs-opts: {mode: [tls]}", "obfs-opts.mode"},
		{r32VLESS + "wireguard: null, peers: [{port: true}]", "peers[0].port"},
		{r32VLESS + "peers: [{allowed-ips: [true]}]", "peers[0].allowed-ips"},
		{r32VLESS + "smux: {min-streams: false}", "smux.min-streams"},
		{r32VLESS + "packet-encoding: true", "packet-encoding"},
		{r32VLESS + "alpn: [h2, true]", "alpn"},
		{r32VLESS + "routing-mark: [2]", "routing-mark"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			input := r32Prefix + tc.fields + "}\n"
			p, err := ParseSubscription([]byte(input), ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 0 || !strings.Contains(strings.Join(p.Meta.Warnings, " "), tc.path) {
				t.Errorf("nodes %d, warnings %v, %v", len(p.Nodes), p.Meta.Warnings, err)
			}
		})
	}
}

func TestR32MihomoOptionalNullAndBoolIntegers(t *testing.T) {
	input := r32Prefix + r32VLESS + "sni: null, flow: null, tls: null, skip-cert-verify: null, smux: {enabled: null}, ech-opts: null, mptcp: null, ws-opts: {path: null}, udp: null}\n"
	p, err := ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 1 || len(p.Meta.Warnings) != 0 || p.Nodes[0].TLS.Enabled || p.Nodes[0].TLS.SkipCertVerifySet || p.Nodes[0].UDPSet || p.Nodes[0].Mux.Enabled || len(p.Nodes[0].ExtraMihomo) != 0 {
		t.Errorf("null: %d %v %v", len(p.Nodes), p.Meta.Warnings, err)
	}
	for _, v := range []int{0, 1, 2, -1} {
		input := r32Prefix + r32VLESS + fmt.Sprintf("udp: %[1]d, tls: %[1]d, skip-cert-verify: %[1]d, tfo: %[1]d, mptcp: %[1]d, disable-sni: %[1]d, smux: {enabled: %[1]d, padding: %[1]d}}\n", v)
		p, err := ParseSubscription([]byte(input), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 {
			t.Errorf("integer %d: %v %v", v, p.Meta.Warnings, err)
			continue
		}
		n := p.Nodes[0]
		want := v != 0
		if n.UDP != want || !n.UDPSet || n.TFO != want || n.TLS.Enabled != want || n.TLS.SkipCertVerify != want || !n.TLS.SkipCertVerifySet || n.Mux.Enabled != want || n.Mux.Padding != want || n.ExtraMihomo["disable-sni"] != want || n.MPTCP != want {
			t.Errorf("integer %d decoded incorrectly", v)
		}
		for _, a := range []struct {
			node string
			test func(ir.ProxyNode) bool
		}{
			{strings.Replace(r32VLESS, "type: vless", "type: tuic", 1) + "password: fixture, reduce-rtt: ", func(n ir.ProxyNode) bool { return n.ZeroRTTHandshake }},
			{r32VLESS + "network: ws, ws-opts: {v2ray-http-upgrade: ", func(n ir.ProxyNode) bool { return n.Transport.Network == "httpupgrade" }},
			{r32VLESS + "ech-opts: {enable: ", func(n ir.ProxyNode) bool { return n.TLS.ECH.Enabled }},
			{"type: ss, port: 443, password: fixture, cipher: aes-128-gcm, udp-over-tcp: ", func(n ir.ProxyNode) bool { return n.UDPOverTCPEnabled() }},
		} {
			raw := r32Prefix + a.node + fmt.Sprint(v)
			if strings.Contains(a.node, "{") {
				raw += "}"
			}
			p, err := ParseSubscription([]byte(raw+"}\n"), ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 || a.test(p.Nodes[0]) != want {
				t.Errorf("integer %d field %q: %v %v", v, a.node, p.Meta.Warnings, err)
			}
		}
	}
}
