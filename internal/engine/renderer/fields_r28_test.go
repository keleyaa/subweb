package renderer

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"go.yaml.in/yaml/v3"
)

func TestSingBoxOutboundTLSSchemas(t *testing.T) {
	for _, p := range []ir.Protocol{ir.ProtoHTTP, ir.ProtoVMess, ir.ProtoVLESS, ir.ProtoTrojan, ir.ProtoHysteria, ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoAnyTLS, ir.ProtoSS, ir.ProtoSOCKS5} {
		n := ir.ProxyNode{UUID: "11111111-1111-4111-8111-111111111111", Protocol: p, TLS: ir.TLSConfig{Enabled: true, ECH: ir.ECHConfig{Enabled: true, Config: "AQID"}}}
		want := p != ir.ProtoSS && p != ir.ProtoSOCKS5
		ob, ok := singboxOutbound(n)
		allowed, why := ir.SupportsNode(ir.TargetSingBox, n)
		if allowed != want || ok != want || (ob["tls"] != nil) != want || NodeRendersECH(n, ir.TargetSingBox, true) != want {
			t.Errorf("%s: allowed=%v (%s), ok=%v, outbound=%v", p, allowed, why, ok, ob)
		}
	}
}

func TestShareServerValidation(t *testing.T) {
	n := ir.ProxyNode{Name: "proxy", Protocol: ir.ProtoSS, Cipher: "aes-256-gcm", Password: "pw", Port: 443}
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetQuan, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG} {
		for _, host := range []string{"", "a\nb", "a\rb", "a@b", "a?b", "a#b", "a/b", "a b", "a\\b", "a,b", "a=b", "a\u00a0b", "a\u2028b", "a\x7fb"} {
			n.Server = host
			if ok, why := ir.SupportsNode(target, n); ok || why == "" {
				t.Errorf("%s accepted %q", target, host)
			}
			if uri, ok := EncodeShareURI(n); ok || uri != "" {
				t.Errorf("encoded %q", host)
			}
			if _, _, err := Render(ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{n}}, ir.ConversionOptions{}); !errors.Is(err, ErrNodeIncompatible) {
				t.Errorf("%s %q: %v", target, host, err)
			}
		}
		for _, host := range []string{"node.example", "192.0.2.1", "2001:db8::1", "[2001:db8::1]"} {
			n.Server = host
			raw, ok := EncodeShareURI(n)
			u, err := url.Parse(raw)
			allowed, why := ir.SupportsNode(target, n)
			if !allowed || !ok || err != nil || u.Hostname() != stripIPv6Brackets(host) || u.Port() != "443" {
				t.Errorf("%s %q: %v %s %v", target, host, ok, why, err)
			}
		}
	}
}

func TestTextCommentNamesAndFields(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX} {
		p := ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{{Name: "//HK"}, {Name: "HK"}},
			Groups: []ir.ProxyGroup{{Name: "HK // VIP", Proxies: []string{"//HK", "HK"}, URL: "https://test.example/check"}},
			Rules:  []ir.Rule{{Type: "FINAL", Target: "HK // VIP"}}, RemoteRuleSets: []ir.RemoteRuleSet{{SurgeURL: "https://rules.example/test"}},
			ProviderMode: true, ProviderURLs: []string{"https://feed.example/sub"},
			DNSPreserved: true, DNS: ir.SemanticDNS{RemoteServers: []ir.DNSServer{{Type: "https", Host: "dns.example"}}},
		}
		p = normalizeTextNames(p)
		g := p.Groups[0]
		if strings.Contains(g.Name+p.Nodes[0].Name, "//") || p.Nodes[0].Name == p.Nodes[1].Name || g.Proxies[0] != p.Nodes[0].Name || g.Proxies[1] != p.Nodes[1].Name || p.Rules[0].Target != g.Name {
			t.Fatalf("%s: bad references: %+v", target, p)
		}
		if err := validateTextFields(p, ir.ConversionOptions{Preserve: true}); err != nil {
			t.Errorf("%s rejected URL: %v", target, err)
		}
		p.Rules[0].Type = "DOMAIN//"
		if err := validateTextFields(p, ir.ConversionOptions{}); !errors.Is(err, ErrRuleIncompatible) {
			t.Errorf("%s accepted comment in rule type", target)
		}
		for _, n := range []ir.ProxyNode{
			{Protocol: ir.ProtoVMess, Transport: ir.TransportConfig{Network: "ws", Path: "/ws;foo"}},
			{Protocol: ir.ProtoVMess, Transport: ir.TransportConfig{Network: "ws", Path: "/a//b"}},
			{Protocol: ir.ProtoTrojan, TLS: ir.TLSConfig{Enabled: true, SNI: "a#b"}},
			{Protocol: ir.ProtoHTTP, Server: "a//b"},
		} {
			if reason := ir.TextNodeFieldIncompatibility(target, n); reason == "" {
				t.Errorf("%s accepted %+v", target, n)
			}
		}
	}
	n := ir.ProxyNode{Name: "test", Protocol: ir.ProtoSS, Password: "abc#123"}
	if ir.TextNodeFieldIncompatibility(ir.TargetQuanX, n) == "" {
		t.Fatal("accepted unquoted comment in password")
	}
	if s, ok := surgeProxyLine(n, ir.TargetSurge6); !ok || !strings.Contains(s, `password="abc#123"`) {
		t.Fatalf("password quoting: %s", s)
	}
}

func TestSingBoxImplicitTLS(t *testing.T) {
	for _, proto := range []ir.Protocol{ir.ProtoTrojan, ir.ProtoHysteria, ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoAnyTLS} {
		ob, ok := singboxOutbound(ir.ProxyNode{UUID: "11111111-1111-4111-8111-111111111111", Protocol: proto})
		tls, _ := ob["tls"].(jm)
		if !ok || tls["enabled"] != true {
			t.Errorf("%s: %v", proto, ob)
		}
	}
}

func TestMihomoBuiltinPolicyMapping(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		for _, provider := range []bool{false, true} {
			for _, policy := range []string{"REJECT-TINYGIF", "BLOCK", "REJECT-DROP", "PASS", "COMPATIBLE"} {
				want := policy
				if policy == "REJECT-TINYGIF" || policy == "BLOCK" || target == ir.TargetClashR && policy == "REJECT-DROP" {
					want = "REJECT"
				}
				if target == ir.TargetClashR && (policy == "PASS" || policy == "COMPATIBLE") {
					want = "DIRECT"
				}
				p := ir.CompiledPlan{Target: target, ProviderMode: provider, ProviderURLs: []string{"https://feed.example/sub"}, Groups: []ir.ProxyGroup{{Name: "ads", Proxies: []string{policy}}}, Rules: []ir.Rule{{Type: "MATCH", Target: policy}}}
				if !provider {
					p.Nodes = []ir.ProxyNode{{Name: "proxy", Protocol: ir.ProtoTrojan, Server: "n.example", Port: 443, Password: "test"}}
				}
				body, _, err := Render(p, ir.ConversionOptions{ProviderMode: provider})
				var cfg struct {
					Groups []struct{ Proxies []string } `yaml:"proxy-groups"`
					Rules  []string
				}
				if err != nil || yaml.Unmarshal(body, &cfg) != nil || len(cfg.Groups) != 1 || strings.Join(cfg.Groups[0].Proxies, ",") != want || strings.Join(cfg.Rules, ",") != "MATCH,"+want {
					t.Errorf("%s provider=%t %s: %v %s", target, provider, policy, err, body)
				}
			}
		}
	}
}

func TestShareTransportCompatibility(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetQuan} {
		for _, tc := range []struct {
			proto ir.Protocol
			net   string
		}{{ir.ProtoHysteria, "unsupported"}, {ir.ProtoHysteria, "tcp"}, {ir.ProtoVMess, "xhttp"}, {ir.ProtoSS, "ws"}, {ir.ProtoHTTP, "grpc"}} {
			n := ir.ProxyNode{Server: "n.example", Port: 443, Protocol: tc.proto, Transport: ir.TransportConfig{Network: tc.net, XHTTPMode: "auto"}}
			if ok, _ := ir.SupportsNode(target, n); ok {
				t.Errorf("%s allowed %s/%s", target, tc.proto, tc.net)
			}
			if _, ok := EncodeShareURI(n); ok {
				t.Errorf("encoded %s/%s", tc.proto, tc.net)
			}
		}
	}
}

func TestSharePluginBooleanRoundTrip(t *testing.T) {
	for _, value := range []string{"0", "false", "1", "true", "invalid"} {
		raw := "ss://aes-128-gcm:pw@n.example:443/?plugin=" + url.QueryEscape(`v2ray-plugin;path=/p\;tls=false;tls=`+value+";mux=0")
		n, err := parser.ParseShareURI(raw)
		if err != nil {
			t.Fatal(err)
		}
		ok, why := ir.SupportsNode(ir.TargetClash, n)
		if value == "invalid" {
			if ok {
				t.Error("invalid tls accepted")
			}
			continue
		}
		want := value == "1" || value == "true"
		if !ok || n.PluginOpts["tls"] != want {
			t.Errorf("%s: %v %s", value, n.PluginOpts, why)
		}
		link, ok := EncodeShareURI(n)
		next, err := parser.ParseShareURI(link)
		if !ok || err != nil || (next.PluginOpts["tls"] == true) != want || next.PluginOpts["path"] != "/p;tls=false" || next.PluginOpts["mux"] != false {
			t.Errorf("%s round trip: %+v %v", value, next.PluginOpts, err)
		}
	}
	for _, flag := range []string{"false", "true"} {
		src := `proxies:
  - {name: ss, type: ss, server: n.example, port: 443, cipher: aes-128-gcm, password: pw, plugin: v2ray-plugin, plugin-opts: {mode: websocket, tls: ` + flag + `, mux: ` + flag + `}}
  - {name: obfs, type: ss, server: o.example, port: 443, cipher: aes-128-gcm, password: pw, plugin: obfs, plugin-opts: {mode: http}}
`
		p, err := parser.ParseSubscription([]byte(src), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 2 {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			body, _, err := Render(ir.CompiledPlan{Target: ir.TargetMixed, Nodes: p.Nodes}, ir.ConversionOptions{})
			if err != nil {
				t.Fatal(err)
			}
			p, err = parser.ParseSubscription(body, ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 2 {
				t.Fatal(err)
			}
			ws := p.Nodes[0]
			if ws.PluginOpts["host"] != "bing.com" || ws.PluginOpts["mux"] != (flag == "true") || (ws.PluginOpts["tls"] == true) != (flag == "true") || strings.Contains(ws.PluginRawOptions, "tls=") || p.Nodes[1].ObfsHost() != "bing.com" {
				t.Errorf("pass %d: %v", i, ws.PluginRawOptions)
			}
		}
	}
}

func TestSingBoxRejectsInvalidGEOIPID(t *testing.T) {
	p := ir.CompiledPlan{Target: ir.TargetSingBox, Rules: []ir.Rule{{Type: "GEOIP", Payload: "bad/id", Target: "DIRECT"}}}
	if _, _, err := Render(p, ir.ConversionOptions{}); !errors.Is(err, ErrRuleIncompatible) {
		t.Errorf("invalid GEOIP rule: %v", err)
	}
}

func TestMihomoBootstrapIPsAndHTTP3(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetClashR} {
		for _, hasIP := range []bool{false, true} {
			d := ir.SemanticDNS{HasSourceDNS: true, BootstrapServers: []ir.DNSServer{{Type: "https", Host: "bootstrap.example"}}}
			if hasIP {
				d.BootstrapServers = append(d.BootstrapServers, ir.DNSServer{Type: "h3", Host: "192.0.2.53"})
			}
			node, err := buildMihomoDNSNode(ir.CompiledPlan{Target: target, DNS: d}, target, ir.ConversionOptions{Preserve: true})
			var val struct {
				Bootstrap []string `yaml:"default-nameserver"`
			}
			if err != nil || node.Decode(&val) != nil {
				t.Fatal(err)
			}
			want := strings.Join(defaultBootstrapDNSIPs, ",")
			if hasIP {
				want = "https://192.0.2.53/dns-query"
				if target != ir.TargetClashR {
					want += "#h3=true"
				}
			}
			if strings.Join(val.Bootstrap, ",") != want {
				t.Errorf("%s: got %v, want %s", target, val.Bootstrap, want)
			}
		}
	}
}

func TestTextNoResolveAndTLSFields(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX} {
		n := ir.ProxyNode{Name: "plain", Protocol: ir.ProtoVMess, Server: "n.example", Port: 443, UUID: "test", TLS: ir.TLSConfig{SkipCertVerify: true, SkipCertVerifySet: true, SNI: "ignored,field"}}
		p := ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{n}, Rules: []ir.Rule{{Type: "GEOIP", Payload: "cn", Target: "DIRECT", NoResolve: true}, {Type: "GEOIP", Payload: "us", Target: "DIRECT"}}}
		b, _, err := Render(p, ir.ConversionOptions{})
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		s := string(b)
		if strings.Contains(s, "skip-cert-verify=") || strings.Contains(s, "sni=") || strings.Contains(s, "tls-verification=") || strings.Contains(s, "over-tls=") {
			t.Errorf("%s: unexpected TLS fields: %s", target, s)
		}
		if target != ir.TargetQuanX && (!strings.Contains(s, "GEOIP,CN,DIRECT,no-resolve") || !strings.Contains(s, "GEOIP,US,DIRECT\n")) {
			t.Errorf("%s: %s", target, s)
		}
	}
	n := ir.ProxyNode{Protocol: ir.ProtoVLESS, TLS: ir.TLSConfig{SkipCertVerify: true, SkipCertVerifySet: true, SNI: "unused"}}
	if s, ok := loonProxyLine(n); !ok || strings.Contains(s, "sni=") || strings.Contains(s, "skip-cert-verify=") {
		t.Errorf("plain Loon: %s", s)
	}
	n.TLS.Enabled = true
	if s, ok := loonProxyLine(n); !ok || !strings.Contains(s, "over-tls=true") || !strings.Contains(s, "skip-cert-verify=true") {
		t.Errorf("TLS Loon: %s", s)
	}
}

func TestQuanXOptionalHostAndTLS(t *testing.T) {
	n := ir.ProxyNode{Name: "edge", Server: "[2001:db8::1]", Port: 443, Cipher: "aes-128-gcm", Password: "pw", SSRProtocol: "origin", SSRObfs: "plain", UUID: "id", TLS: ir.TLSConfig{Enabled: true, SkipCertVerify: true, SkipCertVerifySet: true}}
	for _, proto := range []ir.Protocol{ir.ProtoTrojan, ir.ProtoHTTP, ir.ProtoSOCKS5, ir.ProtoVMess, ir.ProtoVLESS, ir.ProtoSS, ir.ProtoSSR} {
		n.Protocol = proto
		n.TLS.Reality = ir.RealityConfig{Enabled: proto == ir.ProtoVLESS, PublicKey: "pub"}
		for _, network := range []string{"ws", "tcp"} {
			n.Transport.Network = network
			s, ok := quanxProxyLine(n)
			if !ok || strings.Contains(s, "obfs-host=") || strings.Contains(s, "reality-hex-shortid=") || strings.Contains(s, "=,") {
				t.Errorf("%s: %s", proto, s)
			}
			tls := proto != ir.ProtoSS && proto != ir.ProtoSSR
			if strings.Contains(s, "tls-verification=false") != tls {
				t.Errorf("%s: %s", proto, s)
			}
			if (proto == ir.ProtoTrojan || proto == ir.ProtoHTTP || proto == ir.ProtoSOCKS5) && (!strings.Contains(s, "tls-host=2001:db8::1,") || !strings.Contains(s, "[2001:db8::1]:443")) {
				t.Errorf("%s: %s", proto, s)
			}
		}
	}
}

func TestShareInsecureAndIPv6Encoding(t *testing.T) {
	n := ir.ProxyNode{Name: "edge", Server: "[2001:db8::1]", Port: 443, Password: "pw", UUID: "11111111-1111-1111-1111-111111111111", TLS: ir.TLSConfig{Enabled: true, SkipCertVerify: true, SkipCertVerifySet: true}}
	for proto, key := range map[ir.Protocol]string{ir.ProtoHysteria: "insecure", ir.ProtoHysteria2: "insecure", ir.ProtoTUIC: "allow_insecure", ir.ProtoTrojan: "allowInsecure"} {
		n.Protocol = proto
		s, ok := EncodeShareURI(n)
		u, err := url.Parse(s)
		if !ok || err != nil || u.Query().Get(key) != "1" || (key != "allowInsecure" && u.Query().Has("allowInsecure")) {
			t.Errorf("%s: %s", proto, s)
		}
		round, err := parser.ParseShareURI(s)
		if err != nil || !round.TLS.SkipCertVerify || !round.TLS.SkipCertVerifySet {
			t.Errorf("%s round trip: %s %v", proto, s, err)
		}
	}
	n.TLS = ir.TLSConfig{}
	n.Cipher, n.SSRProtocol, n.SSRObfs = "aes-128-cfb", "origin", "plain"
	for _, proto := range []ir.Protocol{ir.ProtoSSR, ir.ProtoVMess} {
		n.Protocol = proto
		s, ok := EncodeShareURI(n)
		round, err := parser.ParseShareURI(s)
		if !ok || err != nil || round.Server != "2001:db8::1" || round.Port != 443 {
			t.Errorf("%s: %q %v", proto, round.Server, err)
		}
	}
}

func TestMihomoRuleProviderFormatsAndReferences(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		p := ir.CompiledPlan{Target: target, RemoteRuleSets: []ir.RemoteRuleSet{
			{Tag: "list", SurgeURL: "https://rules.example/a.list?version=1", Target: "DIRECT"},
			{Tag: "text", MihomoURL: "https://rules.example/rule.TXT", Target: "DIRECT"},
			{Tag: "binary", MihomoURL: "https://rules.example/domains.mrs?version=1", Behavior: "domain", Target: "DIRECT"},
			{Tag: "orphan", SingBoxURL: "https://rules.example/orphan.srs", Target: "DIRECT"},
			{Tag: "missing", SingBoxURL: "https://rules.example/missing.srs", Target: "DIRECT"},
		}, Rules: []ir.Rule{{Type: "RULE-SET", Payload: "text", Target: "DIRECT"}, {Type: "RULE-SET", Payload: "orphan", Target: "DIRECT"}, {Type: "MATCH", Target: "DIRECT"}}}
		b, _, err := Render(p, ir.ConversionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Providers map[string]struct{ Format, Path, URL string } `yaml:"rule-providers"`
			Rules     []string                                      `yaml:"rules"`
		}
		if err := yaml.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if target == ir.TargetClashR {
			if len(got.Providers) != 0 || strings.Contains(string(b), "RULE-SET,") {
				t.Errorf("ClashR: %s", b)
			}
			continue
		}
		if len(got.Providers) != 3 || strings.Join(got.Rules, "|") != "RULE-SET,list,DIRECT|RULE-SET,binary,DIRECT|RULE-SET,text,DIRECT|MATCH,DIRECT" {
			t.Errorf("%s: %+v", target, got)
		}
		for tag, ext := range map[string]string{"text": ".txt", "list": ".list"} {
			if entry := got.Providers[tag]; entry.Format != "text" || entry.Path != "./ruleset/"+tag+ext {
				t.Errorf("%s %s: %+v", target, tag, entry)
			}
		}
		format := "mrs"
		if target == ir.TargetStash {
			format = "yaml"
		}
		if entry := got.Providers["binary"]; entry.Format != format || entry.URL != "https://rules.example/domains."+format+"?version=1" {
			t.Errorf("%s: %+v", target, entry)
		}
	}
}

func TestSingBoxHoppingFallbackAndTransportDetails(t *testing.T) {
	n := ir.ProxyNode{Name: "hy", Protocol: ir.ProtoHysteria2, Server: "n.example", Port: 443, Ports: " , , "}
	ob, ok := singboxOutbound(n)
	if !ok || ob["server_port"] != 443 || ob["server_ports"] != nil {
		t.Errorf("missing port: %+v", ob)
	}
	n.Ports = "80,443-445"
	ob, ok = singboxOutbound(n)
	if !ok || ob["server_port"] != nil || ob["server_ports"] == nil {
		t.Errorf("missing ranges: %+v", ob)
	}
	for _, network := range []string{"http", "h2"} {
		tr := singboxTransport(ir.TransportConfig{Network: network, HTTPMethod: "POST", Host: " , a.example , ,b.example, "})
		hosts, ok := tr["host"].([]string)
		if tr["method"] != "POST" || !ok || strings.Join(hosts, ",") != "a.example,b.example" {
			t.Errorf("%s: %+v", network, tr)
		}
		if tr = singboxTransport(ir.TransportConfig{Network: network, Host: " , "}); tr["host"] != nil {
			t.Errorf("empty hosts: %+v", tr)
		}
	}
	for service, want := range map[string]string{"custom": "custom", "": "fallback"} {
		tr := singboxTransport(ir.TransportConfig{Network: "grpc", ServiceName: service, Path: "/fallback"})
		if tr["service_name"] != want {
			t.Errorf("grpc: %+v", tr)
		}
	}
}
