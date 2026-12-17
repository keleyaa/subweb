package renderer

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestTextRenderRejectsUnsupportedTransport(t *testing.T) {
	for _, tc := range []struct {
		target ir.Target
		proto  ir.Protocol
	}{
		{ir.TargetSurge6, ir.ProtoVMess}, {ir.TargetLoon, ir.ProtoVLESS}, {ir.TargetQuanX, ir.ProtoVMess},
		{ir.TargetQuanX, ir.ProtoTrojan},
	} {
		for _, network := range []string{"grpc", "h2", "httpupgrade"} {
			n := ir.ProxyNode{Name: "node", Protocol: tc.proto, Server: "proxy.example", Port: 443, Transport: ir.TransportConfig{Network: network}}
			if ok, _ := ir.SupportsNode(tc.target, n); ok {
				t.Errorf("%s accepted %s %s", tc.target, tc.proto, network)
			}
			if _, _, err := Render(ir.CompiledPlan{Target: tc.target, Nodes: []ir.ProxyNode{n}}, ir.ConversionOptions{NodeListOnly: true}); err == nil {
				t.Errorf("%s rendered %s %s as a different transport", tc.target, tc.proto, network)
			}
		}
	}
}

func TestTextRenderValidatesFieldBoundaries(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		t.Run(string(target), func(t *testing.T) {
			plan := ir.CompiledPlan{
				Target: target,
				Nodes:  []ir.ProxyNode{{Name: "# Node", Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443, Password: "sample"}},
				Groups: []ir.ProxyGroup{{Name: "[Test]\u2028Group", Type: "select", Proxies: []string{"# Node"}}},
			}
			for _, host := range []string{"example\n.test", "example\r.test", "example\x00.test", "example\u2028.test", "example,.test", "example=.test"} {
				plan.Nodes[0].Server = host
				if _, _, err := Render(plan, ir.ConversionOptions{NodeListOnly: true}); err == nil {
					t.Errorf("accepted invalid server %q", host)
				}
			}
			plan.Nodes[0].Server = "proxy.example"
			plan.Nodes[0].Password = "sample\u2029value"
			if _, _, err := Render(plan, ir.ConversionOptions{}); err == nil {
				t.Error("accepted a paragraph separator in a password")
			}
			plan.Nodes[0].Password = "sample,one=two"
			if target == ir.TargetQuanX {
				if _, _, err := Render(plan, ir.ConversionOptions{}); err == nil {
					t.Error("accepted an unquoted comma in a password")
				}
				plan.Nodes[0].Password = "sample=two"
			}
			body, _, err := Render(plan, ir.ConversionOptions{})
			if err != nil || !strings.Contains(string(body), "Test  Group") || strings.Contains(string(body), "# Node") || strings.ContainsRune(string(body), '\u2028') {
				t.Fatalf("valid credential or sanitized name lost: %q, %v", body, err)
			}
		})
	}
}

func TestShadowrocketKeepsTheProfileTitleOnOneLine(t *testing.T) {
	plan := ir.CompiledPlan{
		Target: ir.TargetShadowrocket,
		Meta: ir.SourceMeta{
			HasTrafficInfo: true,
			ProfileTitle:   "Tokyo\nOsaka\u2028Seoul",
		},
		Nodes: []ir.ProxyNode{{Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443, Name: "Tokyo", Password: "fixture"}},
	}
	encoded, _, err := Render(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	body, err := base64.StdEncoding.DecodeString(string(encoded))
	lines := strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
	if err != nil || len(lines) != 3 || lines[1] != "REMARKS=Tokyo Osaka Seoul" || !strings.HasPrefix(lines[2], "trojan://") {
		t.Fatalf("unexpected Shadowrocket record layout: %q, %v", body, err)
	}
}

func TestVMessTCPHTTPHeaderRoundTrip(t *testing.T) {
	const payload = `{"v":"2","ps":"vmess","add":"proxy.example","port":"443","id":"sample","net":"tcp","type":"http","path":"/p","host":"front.example"}`
	link := "vmess://" + base64.StdEncoding.EncodeToString([]byte(payload))
	node, err := parser.ParseShareURI(link)
	if err != nil || node.Transport.Network != "http" || node.Transport.Path != "/p" || node.Transport.Host != "front.example" {
		t.Errorf("VMess HTTP header was lost: %+v, %v", node.Transport, err)
	}
	encoded, ok := EncodeShareURI(node)
	body, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, "vmess://"))
	if !ok || err != nil || !strings.Contains(string(body), `"net":"tcp"`) || !strings.Contains(string(body), `"type":"http"`) {
		t.Fatalf("VMess HTTP header was not encoded: %s, %v", body, err)
	}
}

func TestVMessURIEncodesTLSVerificationSetting(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tls     ir.TLSConfig
		want    string
		present bool
	}{
		{"insecure", ir.TLSConfig{Enabled: true, SkipCertVerify: true, SkipCertVerifySet: true}, "1", true},
		{"verify", ir.TLSConfig{Enabled: true, SkipCertVerifySet: true}, "0", true},
		{"unset", ir.TLSConfig{Enabled: true}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri, ok := EncodeShareURI(ir.ProxyNode{Name: "VMess", Protocol: ir.ProtoVMess, Server: "proxy.example", Port: 443, UUID: "11111111-1111-1111-1111-111111111111", TLS: tc.tls})
			if !ok {
				t.Fatal("VMess URI was not generated")
			}
			payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, "vmess://"))
			if err != nil {
				t.Fatal(err)
			}
			var content map[string]any
			if err := json.Unmarshal(payload, &content); err != nil {
				t.Fatal(err)
			}
			got, present := content["insecure"]
			if present != tc.present || (present && got != tc.want) {
				t.Fatalf("insecure = %v, present = %v; want %q, %v", got, present, tc.want, tc.present)
			}
		})
	}
}

func TestSurgeProtocolUDPOptions(t *testing.T) {
	for _, proto := range []ir.Protocol{ir.ProtoSOCKS5, ir.ProtoVMess, ir.ProtoTrojan, ir.ProtoHTTP, ir.ProtoHysteria2} {
		n := ir.ProxyNode{Name: "n", Protocol: proto, Server: "n.example", Port: 443, UDP: true, TLS: ir.TLSConfig{Enabled: true}}
		for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurfboard} {
			line, ok := surgeProxyLine(n, target)
			if !ok || strings.Contains(line, "udp-relay=") {
				t.Errorf("%s/%s changed implicit UDP defaults", target, proto)
			}
		}
	}
	for _, proto := range []ir.Protocol{ir.ProtoSnell, ir.ProtoTUIC, ir.ProtoHysteria2, ir.ProtoAnyTLS} {
		n := ir.ProxyNode{Protocol: proto, UDPSet: true}
		if write, warning := SurgeUDPOption(n, ir.TargetSurge6); write || warning == "" {
			t.Errorf("expected warning for disabling %s UDP", proto)
		}
	}
	n := ir.ProxyNode{Protocol: ir.ProtoHysteria2, UDPSet: true}
	if write, warning := SurgeUDPOption(n, ir.TargetSurfboard); !write || warning != "" {
		t.Error("Surfboard should be able to disable Hysteria2 UDP")
	}
}

func TestTextRenderersKeepTLSForHTTPAndSOCKS(t *testing.T) {
	for _, tc := range []struct {
		proto ir.Protocol
		surge string
	}{
		{ir.ProtoHTTP, "https"}, {ir.ProtoSOCKS5, "socks5-tls"},
	} {
		n := ir.ProxyNode{Name: "secure", Protocol: tc.proto, Server: "proxy.example", Port: 443,
			TLS: ir.TLSConfig{Enabled: true, SNI: "tls.example", SkipCertVerifySet: true}}
		line, ok := surgeProxyLine(n, ir.TargetSurge6)
		if !ok || !strings.Contains(line, "= "+tc.surge+",") || !strings.Contains(line, "sni=tls.example") {
			t.Errorf("Surge did not preserve TLS: %q", line)
		}
		line, ok = quanxProxyLine(n)
		if !ok || !strings.Contains(line, "over-tls=true") || !strings.Contains(line, "tls-host=tls.example") ||
			!strings.Contains(line, "tls-verification=true") {
			t.Errorf("Quantumult X did not preserve TLS: %q", line)
		}
		line, ok = loonProxyLine(n)
		if !ok || !strings.Contains(line, "sni=tls.example") || !strings.Contains(line, "skip-cert-verify=false") ||
			(tc.proto == ir.ProtoHTTP && !strings.Contains(line, "= https,")) ||
			(tc.proto == ir.ProtoSOCKS5 && !strings.Contains(line, "over-tls=true")) {
			t.Errorf("Loon did not preserve TLS: %q", line)
		}
	}
}

func TestTextAutomaticGroupsPreserveConfiguredInterval(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon} {
		plan := ir.CompiledPlan{
			Target:       target,
			Nodes:        []ir.ProxyNode{{Name: "node", Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443, Password: "sample"}},
			Groups:       []ir.ProxyGroup{{Name: "Auto", Type: "url-test", Proxies: []string{"node"}, Interval: 60, Tolerance: 100}},
			PrimaryGroup: "Auto",
		}
		body, _, err := Render(plan, ir.ConversionOptions{})
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if !strings.Contains(string(body), "interval=60") {
			t.Errorf("%s changed configured interval: %s", target, body)
		}
		if target == ir.TargetSurge6 && !strings.Contains(string(body), "tolerance=100") {
			t.Errorf("Surge lost configured tolerance: %s", body)
		}
	}
}

func TestVMessSharePacketEncoding(t *testing.T) {
	const source = "vmess://11111111-1111-1111-1111-111111111111@proxy.example:443?type=ws"
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetShadowrocket} {
		for _, encoding := range []string{"", "xudp"} {
			t.Run(string(target)+"/"+encoding, func(t *testing.T) {
				link := source
				if encoding != "" {
					link += "&packetEncoding=" + encoding
				}
				node, err := parser.ParseShareURI(link + "#test")
				if err != nil || node.PacketEncoding != encoding {
					t.Errorf("plain URI packetEncoding=%q err=%v", node.PacketEncoding, err)
				}
				node.PacketEncoding = encoding
				data, _, err := Render(ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{})
				if err != nil {
					t.Fatal(err)
				}
				decoded, err := base64.StdEncoding.DecodeString(string(data))
				if err != nil {
					t.Fatal(err)
				}
				uri := strings.TrimSpace(string(decoded))
				payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, "vmess://"))
				var fields map[string]any
				if err != nil || json.Unmarshal(payload, &fields) != nil {
					t.Fatal("invalid VMess JSON")
				}
				if got, ok := fields["packetEncoding"]; ok != (encoding != "") || ok && got != encoding {
					t.Errorf("packetEncoding=%v present=%t want %q", got, ok, encoding)
				}
				back, err := parser.ParseShareURI(uri)
				if err != nil || back.PacketEncoding != encoding {
					t.Errorf("round trip packetEncoding=%q err=%v", back.PacketEncoding, err)
				}
			})
		}
	}
}

func TestVLESSSharePacketEncoding(t *testing.T) {
	const base = "vless://11111111-1111-1111-1111-111111111111@proxy.example:443?encryption=none"
	const suffix = "&type=ws#test"
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetShadowrocket} {
		for _, encoding := range []string{"", "xudp"} {
			t.Run(string(target)+"/"+encoding, func(t *testing.T) {
				link := base + suffix
				if encoding != "" {
					link = base + "&packetEncoding=" + encoding + suffix
				}
				node, err := parser.ParseShareURI(link)
				if err != nil || node.PacketEncoding != encoding {
					t.Fatalf("parse packetEncoding=%q, err=%v", node.PacketEncoding, err)
				}
				out, _, err := Render(ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{})
				if err != nil {
					t.Fatal(err)
				}
				raw, err := base64.StdEncoding.DecodeString(string(out))
				if err != nil || string(raw) != link+"\n" {
					t.Fatalf("unexpected share link %q, err=%v", raw, err)
				}
				back, err := parser.ParseShareURI(strings.TrimSpace(string(raw)))
				if err != nil || back.PacketEncoding != encoding {
					t.Errorf("round trip packetEncoding=%q, err=%v", back.PacketEncoding, err)
				}
			})
		}
	}
}

func TestHysteriaShareURIPreservesConnectionOptions(t *testing.T) {
	node := ir.ProxyNode{
		Name: "example", Protocol: ir.ProtoHysteria, Server: "proxy.example", Port: 443,
		Ports: "443,5000-6000", AuthString: "auth&value", Obfs: "obfs type",
		ObfsPassword: "obfs&secret", UpMbps: 10, DownMbps: 20,
		TLS: ir.TLSConfig{Enabled: true, SNI: "tls.example"},
	}
	uri, ok := EncodeShareURI(node)
	if !ok {
		t.Fatal("Hysteria URI was not generated")
	}
	got, err := parser.ParseShareURI(uri)
	if err != nil {
		t.Fatalf("generated Hysteria URI is invalid: %v", err)
	}
	if got.Ports != node.Ports || got.AuthString != node.AuthString || got.Obfs != node.Obfs ||
		got.ObfsPassword != node.ObfsPassword || got.UpMbps != node.UpMbps || got.DownMbps != node.DownMbps ||
		got.TLS.SNI != node.TLS.SNI {
		t.Fatalf("generated Hysteria URI lost connection options: %+v", got)
	}
	node.AuthString = ""
	node.Password = "fallback"
	uri, _ = EncodeShareURI(node)
	got, err = parser.ParseShareURI(uri)
	if err != nil || got.AuthString != node.Password {
		t.Fatalf("Hysteria URI lost fallback authentication: %+v, %v", got, err)
	}
}

func TestLoonTrojanRoundTripKeepsQuotedPasswordAndTransport(t *testing.T) {
	n := ir.ProxyNode{
		Name: "example", Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443,
		Password: "pass,with=\"quotes\" and \\folder", TLS: ir.TLSConfig{Enabled: true, SNI: "tls.example"},
		Transport: ir.TransportConfig{Network: "ws", Path: "/profile", Host: "web.example"},
		TFO:       true,
	}
	line, ok := loonProxyLine(n)
	if !ok || !strings.Contains(line, "transport=ws,path=/profile,host=web.example") {
		t.Fatalf("invalid Loon node: %s", line)
	}
	in := []byte("[Proxy]\n" + line)
	profile, err := parser.ParseSubscription(in, ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 {
		t.Fatalf("did not parse generated Loon node: %v (%v)", err, profile.Meta.Warnings)
	}
	got := profile.Nodes[0]
	if got.Password != n.Password || got.TLS.SNI != n.TLS.SNI ||
		got.Transport.Network != n.Transport.Network || got.Transport.Path != n.Transport.Path ||
		got.Transport.Host != n.Transport.Host || !got.TFO || !got.UDPSet || got.UDP {
		t.Fatal("Loon round trip lost a quoted password, WebSocket, TLS, or connection options")
	}
}

func TestSurgePasswordRoundTripKeepsSeparators(t *testing.T) {
	for _, protocol := range []ir.Protocol{ir.ProtoSS, ir.ProtoTrojan, ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoAnyTLS, ir.ProtoSnell, ir.ProtoSOCKS5, ir.ProtoHTTP} {
		node := ir.ProxyNode{Name: "example", Protocol: protocol, Server: "proxy.example", Port: 443,
			Cipher: "aes-128-gcm", UUID: "00000000-0000-0000-0000-000000000000", Username: "user,=name",
			Password: `pass,with="quotes" and \folder`}
		line, ok := surgeProxyLine(node, ir.TargetSurge6)
		if !ok {
			t.Fatalf("%s was not rendered", protocol)
		}
		profile, err := parser.ParseSubscription([]byte("[Proxy]\n"+line), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Password != node.Password {
			t.Errorf("%s password did not round-trip: %q, %v", protocol, line, err)
			continue
		}
		if (protocol == ir.ProtoSOCKS5 || protocol == ir.ProtoHTTP) && profile.Nodes[0].Username != node.Username {
			t.Errorf("%s username did not round-trip: %q", protocol, line)
		}
	}
	for _, protocol := range []ir.Protocol{ir.ProtoSOCKS5, ir.ProtoHTTP} {
		node := ir.ProxyNode{Name: "equals", Protocol: protocol, Server: "proxy.example", Port: 443, Username: "user=name", Password: "pass=word"}
		line, _ := surgeProxyLine(node, ir.TargetSurge6)
		profile, err := parser.ParseSubscription([]byte("[Proxy]\n"+line), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Username != node.Username || profile.Nodes[0].Password != node.Password {
			t.Errorf("%s positional credentials containing equals did not round-trip: %q, %v", protocol, line, err)
		}
	}
}

func TestLoonSeparatesEncryptedDNSTypes(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetLoon, DNSPreserved: true, DNS: ir.SemanticDNS{
		HasSourceDNS: true,
		RemoteServers: []ir.DNSServer{
			{Type: "https", Host: "doh.example"}, {Type: "quic", Host: "doq.example"}, {Type: "h3", Host: "h3.example"},
		},
	}}
	out, _, err := Render(plan, ir.ConversionOptions{Preserve: true})
	if err != nil || !strings.Contains(string(out), "doh-server = https://doh.example/dns-query\n") ||
		!strings.Contains(string(out), "doq-server = quic://doq.example:853\n") || !strings.Contains(string(out), "doh3-server = h3://h3.example/dns-query\n") {
		t.Fatalf("wrong Loon DNS settings: %s, %v", out, err)
	}
	plan.DNS.RemoteServers = append(plan.DNS.RemoteServers, ir.DNSServer{Type: "tls", Host: "dot.example"})
	mixed, _, err := Render(plan, ir.ConversionOptions{Preserve: true})
	if err != nil || string(mixed) != string(out) {
		t.Fatal("Loon lost usable encrypted resolvers in a mixed pool")
	}
	if _, _, err := Render(plan, ir.ConversionOptions{Preserve: true, StrictDNS: true}); err == nil {
		t.Fatal("strict Loon accepted an unrepresentable DNS over TLS server")
	}
}

func TestTextProfilesPreservePlainDNS(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		t.Run(string(target), func(t *testing.T) {
			plan := ir.CompiledPlan{Target: target, DNSPreserved: true, DNS: ir.SemanticDNS{
				HasSourceDNS: true,
				DirectServers: []ir.DNSServer{
					{Type: "udp", Host: "192.0.2.53"},
					{Type: "udp", Host: "2001:db8::53", Port: 5353},
				},
			}}
			body, _, err := Render(plan, ir.ConversionOptions{Preserve: true})
			if err != nil || !strings.Contains(string(body), "192.0.2.53") || !strings.Contains(string(body), "[2001:db8::53]:5353") || strings.Contains(string(body), "223.5.5.5") {
				t.Fatalf("source DNS was not preserved: %s, %v", body, err)
			}
			body, _, err = Render(plan, ir.ConversionOptions{})
			if err != nil || strings.Contains(string(body), "192.0.2.53") || !strings.Contains(string(body), "223.5.5.5") {
				t.Fatalf("default DNS was not used: %s, %v", body, err)
			}
		})
	}
}

func TestQuanXUsesDirectDNSWhenNoRemoteHTTPSExists(t *testing.T) {
	plan := ir.CompiledPlan{
		Target:       ir.TargetQuanX,
		DNSPreserved: true,
		DNS: ir.SemanticDNS{
			HasSourceDNS:  true,
			RemoteServers: []ir.DNSServer{{Type: "tls", Host: "remote.example"}},
			DirectServers: []ir.DNSServer{{Type: "https", Host: "dns.example", Path: "/dns-query"}},
		},
	}
	body, _, err := Render(plan, ir.ConversionOptions{Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "doh-server=https://dns.example/dns-query\n") {
		t.Fatalf("direct HTTPS resolver was not emitted:\n%s", body)
	}
}

func TestSurgeManagedIntervalDoesNotOverflow(t *testing.T) {
	plan := ir.CompiledPlan{Meta: ir.SourceMeta{ProfileUpdateInterval: strconv.Itoa(math.MaxInt)}}
	if got := header(plan, "Surge"); got != "" {
		t.Fatalf("out-of-range interval produced a managed header: %q", got)
	}
	plan.Meta.ProfileUpdateInterval = "2"
	if got := header(plan, "Surge"); got != "#!MANAGED-CONFIG interval=7200\n\n" {
		t.Fatalf("valid interval produced header: %q", got)
	}
}

func TestSharePluginSkipsNullOptions(t *testing.T) {
	node := ir.ProxyNode{Name: "test", Protocol: ir.ProtoSS, Server: "proxy.example", Port: 443, Cipher: "aes-128-gcm", Password: "fixture", Plugin: "v2ray-plugin", PluginOpts: map[string]any{"host": nil, "path": nil, "mode": "websocket"}}
	raw, ok := EncodeShareURI(node)
	u, err := url.Parse(raw)
	if !ok || err != nil || u.Query().Get("plugin") != "v2ray-plugin;mode=websocket" {
		t.Fatal("invalid plugin options")
	}
}

func TestShadowsocksPluginURIHasStableOptionOrder(t *testing.T) {
	node := ir.ProxyNode{
		Name: "example", Protocol: ir.ProtoSS, Server: "proxy.example", Port: 443,
		Cipher: "aes-128-gcm", Password: "password", Plugin: "obfs",
		PluginOpts: map[string]any{"mode": "http", "host": "cdn.example"},
	}
	for i := 0; i < 20; i++ {
		encoded, ok := EncodeShareURI(node)
		if !ok {
			t.Fatal("Shadowsocks URI not encoded")
		}
		parsed, err := url.Parse(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if got := parsed.Query().Get("plugin"); got != "obfs-local;obfs-host=cdn.example;obfs=http" {
			t.Fatalf("unexpected plugin option order: %q", got)
		}
	}
}

func TestWireGuardShareURIPreservesPreSharedKey(t *testing.T) {
	node := ir.ProxyNode{
		Name: "example", Protocol: ir.ProtoWireGuard, Server: "2001:db8::1", Port: 51820,
		PrivateKey: "+//++//++//++//++//++//++//++//++//++//+AAc=", PublicKey: "+//++//++//++//++//++//++//++//++//++//+AQc=", PreSharedKey: "+//++//++//++//++//++//++//++//++//++//+Agc=",
		LocalAddresses: []string{"10.0.0.2/32", "fd00::2/128"}, MTU: 1280,
	}
	uri, ok := EncodeShareURI(node)
	if !ok {
		t.Fatal("WireGuard URI not encoded")
	}
	got, err := parser.ParseShareURI(uri)
	if err != nil {
		t.Fatal(err)
	}
	if got.PreSharedKey != node.PreSharedKey || got.PrivateKey != node.PrivateKey || got.PublicKey != node.PublicKey || got.Server != node.Server || got.Port != node.Port || strings.Join(got.LocalAddresses, ",") != strings.Join(node.LocalAddresses, ",") || got.MTU != node.MTU {
		t.Fatalf("WireGuard share URI lost endpoint settings: %+v", got)
	}
}

func TestSIP003ShareLinkKeepsNativeOptionsAndClashSupport(t *testing.T) {
	for _, tc := range []struct {
		plugin, options string
	}{
		{"v2ray-plugin", `mode=websocket;host=cdn.example;path=/x\;y;tls;mux=0`},
		{"obfs-local", "obfs=tls;obfs-host=cdn.example"},
	} {
		t.Run(tc.plugin, func(t *testing.T) {
			input := "ss://aes-128-gcm:fixture@proxy.example:443/?plugin=" + url.QueryEscape(tc.plugin+";"+tc.options)
			node, err := parser.ParseShareURI(input)
			if err != nil {
				t.Fatal(err)
			}
			if ok, reason := ir.SupportsNode(ir.TargetClash, node); !ok || node.PluginFromSingBox {
				t.Errorf("SIP003 link rejected for Clash or misidentified: %s", reason)
			}
			out, ok := EncodeShareURI(node)
			u, err := url.Parse(out)
			if !ok || err != nil || u.Query().Get("plugin") != tc.plugin+";"+tc.options {
				t.Fatal("share link plugin options changed")
			}
			encoded, ok := singboxOutbound(node)
			if !ok || encoded["plugin"] != tc.plugin || encoded["plugin_opts"] != tc.options {
				t.Fatal("sing-box plugin options changed")
			}
		})
	}
}

func TestSIP003V2rayPluginDefaultsAreAppliedOnlyForTargetCompatibility(t *testing.T) {
	node, err := parser.ParseShareURI("ss://aes-128-gcm:fixture@proxy.example:443/?plugin=v2ray-plugin")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"host", "mux"} {
		if _, present := node.PluginOpts[key]; present {
			t.Errorf("absent SIP003 option %q materialized during parsing", key)
		}
	}
	if ok, reason := ir.SupportsNode(ir.TargetClash, node); !ok {
		t.Fatal(reason)
	}
	body, _, err := Render(ir.CompiledPlan{Target: ir.TargetClash, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{NodeListOnly: true})
	if err != nil || !strings.Contains(string(body), "host: cloudfront.com") || strings.Contains(string(body), "mux:") {
		t.Fatalf("Clash must preserve the source host default and use its matching mux default: %s, %v", body, err)
	}
	uri, ok := EncodeShareURI(node)
	u, err := url.Parse(uri)
	if !ok || err != nil || u.Query().Get("plugin") != "v2ray-plugin" {
		t.Fatal("native share URI must keep the omitted options")
	}
}

func TestShadowsocksShareLinkEscapesPluginOptions(t *testing.T) {
	node := ir.ProxyNode{
		Name: "example", Protocol: ir.ProtoSS, Server: "proxy.example", Port: 443,
		Cipher: "aes-128-gcm", Password: "fixture", Plugin: "v2ray-plugin",
		PluginOpts: map[string]any{"path": `/proxy;a=b\suffix`, "host": "cdn.example"},
	}
	uri, ok := EncodeShareURI(node)
	if !ok {
		t.Fatal("Shadowsocks share link was not encoded")
	}
	parsed, err := parser.ParseShareURI(uri)
	if err != nil || parsed.PluginOpts["path"] != node.PluginOpts["path"] || parsed.PluginOpts["host"] != node.PluginOpts["host"] {
		t.Fatalf("Shadowsocks plugin options changed during the round trip: %+v, %v", parsed.PluginOpts, err)
	}
}

func TestWireGuardShareRejectsUnrepresentablePeerOptions(t *testing.T) {
	base := ir.ProxyNode{
		Name: "example", Protocol: ir.ProtoWireGuard, Server: "proxy.example", Port: 51820,
		PrivateKey: wgPrivate, PublicKey: wgPublic, PreSharedKey: wgShared,
	}
	peer := ir.WireGuardPeer{Server: base.Server, Port: base.Port, PublicKey: base.PublicKey, PreSharedKey: base.PreSharedKey}
	for _, tc := range []struct {
		name string
		node ir.ProxyNode
	}{
		{"top-level reserved", func() ir.ProxyNode { n := base; n.Reserved = []uint8{1, 2, 3}; return n }()},
		{"peer reserved", func() ir.ProxyNode {
			n := base
			p := peer
			p.Reserved = []uint8{1, 2, 3}
			n.Peers = []ir.WireGuardPeer{p}
			return n
		}()},
		{"peer allowed-ips", func() ir.ProxyNode {
			n := base
			p := peer
			p.AllowedIPs = []string{"10.0.0.0/8"}
			n.Peers = []ir.WireGuardPeer{p}
			return n
		}()},
		{"different peer", func() ir.ProxyNode {
			n := base
			p := peer
			p.PreSharedKey = wgPrivate
			n.Peers = []ir.WireGuardPeer{p}
			return n
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ok, reason := ir.SupportsNode(ir.TargetMixed, tc.node); ok || reason == "" {
				t.Fatalf("URI conversion accepted a lossy peer: %q", reason)
			}
			if _, ok := EncodeShareURI(tc.node); ok {
				t.Fatal("URI encoder discarded peer settings")
			}
			if _, _, err := Render(ir.CompiledPlan{Target: ir.TargetMixed, Nodes: []ir.ProxyNode{tc.node}}, ir.ConversionOptions{}); err == nil {
				t.Fatal("direct renderer silently discarded peer settings")
			}
		})
	}
	base.Peers = []ir.WireGuardPeer{peer}
	if ok, reason := ir.SupportsNode(ir.TargetMixed, base); !ok {
		t.Fatalf("equivalent single peer was rejected: %s", reason)
	}
}

func TestProxyPasswordWithEmptyUsernameIsPreserved(t *testing.T) {
	for _, proto := range []ir.Protocol{ir.ProtoHTTP, ir.ProtoSOCKS5} {
		node := ir.ProxyNode{Name: "proxy", Protocol: proto, Server: "proxy.example", Port: 1080, Password: "fixture"}
		out, ok := singboxOutbound(node)
		if !ok || out["username"] != "" || out["password"] != "fixture" {
			t.Errorf("sing-box lost %s authentication: %+v", proto, out)
		}
		for name, line := range map[string]string{
			"Surge": func() string { s, _ := surgeProxyLine(node, ir.TargetSurge6); return s }(),
			"Loon":  func() string { s, _ := loonProxyLine(node); return s }(),
			"QuanX": func() string { s, _ := quanxProxyLine(node); return s }(),
		} {
			if !strings.Contains(line, "fixture") {
				t.Errorf("%s lost %s password: %q", name, proto, line)
			}
		}
	}
}

func TestSurgeEncryptedDNSPreservesDoH3AndDoQ(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetSurge6, DNSPreserved: true, DNS: ir.SemanticDNS{
		HasSourceDNS: true, RemoteServers: []ir.DNSServer{
			{Type: "h3", Host: "h3.example", Path: "/dns-query"},
			{Type: "quic", Host: "doq.example"},
		},
	}}
	body, _, err := Render(plan, ir.ConversionOptions{Preserve: true})
	if err != nil || !strings.Contains(string(body), "encrypted-dns-server = h3://h3.example/dns-query, quic://doq.example") {
		t.Fatalf("Surge encrypted DNS transports missing: %s, %v", body, err)
	}
}

func TestSurgeALPNFields(t *testing.T) {
	for _, tc := range []struct {
		target ir.Target
		proto  ir.Protocol
		alpn   []string
		want   string
	}{
		{ir.TargetSurge6, ir.ProtoTUIC, nil, ""},
		{ir.TargetSurge6, ir.ProtoTUIC, []string{"h3-29"}, "alpn=h3-29"},
		{ir.TargetSurge6, ir.ProtoTUIC, []string{"h3-29", "h3"}, `alpn="h3-29,h3"`},
		{ir.TargetSurge6, ir.ProtoHysteria2, []string{"h3", "h3-29"}, `alpn="h3,h3-29"`},
		{ir.TargetSurfboard, ir.ProtoHysteria2, []string{"h3", "h3-29"}, "alpn=h3"},
	} {
		node := ir.ProxyNode{Name: "QA", Protocol: tc.proto, Server: "node.example", Port: 443,
			Password: "sample", UUID: "11111111-1111-1111-1111-111111111111", TLS: ir.TLSConfig{Enabled: true, ALPN: tc.alpn}}
		body, _, err := Render(ir.CompiledPlan{Target: tc.target, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{NodeListOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		_, value, found := strings.Cut(strings.TrimSpace(string(body)), ", alpn=")
		if found != (tc.want != "") || (found && "alpn="+value != tc.want) {
			t.Errorf("%s %s with %v: got %q, want %q", tc.target, tc.proto, tc.alpn, body, tc.want)
		}
	}
}

func TestSurgeValidatesAllALPNFields(t *testing.T) {
	for _, proto := range []ir.Protocol{ir.ProtoTUIC, ir.ProtoHysteria2} {
		node := ir.ProxyNode{Name: "QA", Protocol: proto, Server: "node.example", Port: 443,
			Password: "sample", UUID: "11111111-1111-1111-1111-111111111111", TLS: ir.TLSConfig{Enabled: true, ALPN: []string{"h3", "bad\nfield"}}}
		if _, _, err := Render(ir.CompiledPlan{Target: ir.TargetSurge6, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{NodeListOnly: true}); err == nil {
			t.Errorf("Surge 6 accepted invalid second ALPN for %s", proto)
		}
	}
}

func TestLoonTUICAndHysteria2Fields(t *testing.T) {
	const tuic = "tuic://11111111-1111-1111-1111-111111111111:sample@node.example.test:443"
	for _, tc := range []struct {
		uri    string
		fields []string
	}{
		{tuic + "?sni=tls.example.test&alpn=h3-29&allowInsecure=0#QA", []string{"sni=tls.example.test", "alpn=h3-29", "skip-cert-verify=false"}},
		{tuic + "?allowInsecure=1#QA", []string{"alpn=h3", "skip-cert-verify=true"}},
		{tuic + "?alpn=h3,h3-29#QA", []string{`alpn="h3,h3-29"`}},
		{"hysteria2://sample@node.example.test:443?mport=20000-20100#QA", []string{`server-ports="20000:20100"`}},
		{"hysteria2://sample@node.example.test:443?mport=443,8443-8450#QA", []string{`server-ports="443,8443-8450"`}},
		{"hysteria2://sample@node.example.test:443?mport=443,5050-5060&sni=host.example.test#QA", []string{`server-ports="443,5050-5060"`, "sni=host.example.test"}},
	} {
		n, err := parser.ParseShareURI(tc.uri)
		if err != nil {
			t.Fatal(err)
		}
		out, _, err := Render(ir.CompiledPlan{Target: ir.TargetLoon, Nodes: []ir.ProxyNode{n}}, ir.ConversionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range tc.fields {
			if !strings.Contains(string(out), ","+field+",") {
				t.Errorf("missing %q", field)
			}
		}
		profile, err := parser.ParseSubscription(out, ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Ports != n.Ports {
			t.Errorf("Loon ports did not round trip: %v", err)
		}
	}
}

func TestLoonRejectsDelimiterInUnquotedTUICUUID(t *testing.T) {
	node := ir.ProxyNode{Name: "TUIC", Protocol: ir.ProtoTUIC, Server: "example.test", Port: 443,
		Password: "fixture", UUID: "aa,bb"}
	if _, _, err := Render(ir.CompiledPlan{Target: ir.TargetLoon, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{}); err == nil {
		t.Fatal("Loon accepted a comma in its unquoted TUIC UUID")
	}
	node.UUID = "fixture"
	node.TLS.SNI = "a,b"
	if ir.TextNodeFieldIncompatibility(ir.TargetLoon, node) == "" {
		t.Error("invalid Loon TUIC SNI accepted")
	}
	node.TLS.SNI = ""
	node.TLS.ALPN = []string{"h3", "bad\nfield"}
	if ir.TextNodeFieldIncompatibility(ir.TargetLoon, node) == "" {
		t.Error("invalid Loon TUIC ALPN accepted")
	}
}
