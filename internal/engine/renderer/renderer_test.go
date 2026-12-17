package renderer

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/pipeline"
)

func TestRealityClientFingerprint(t *testing.T) {
	const reality = "security=reality&pbk=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8&sid=ab"
	for _, scheme := range []string{"vmess", "vless", "trojan"} {
		t.Run(scheme, func(t *testing.T) {
			link := scheme + "://11111111-1111-1111-1111-111111111111@proxy.example:443?type=tcp&"
			for _, tc := range []struct{ query, want string }{
				{reality, "chrome"},
				{reality + "&fp=firefox", "firefox"},
				{"security=tls", ""},
				{"security=tls&fp=safari", "safari"},
			} {
				node, err := parser.ParseShareURI(link + tc.query + "#test")
				if err != nil {
					t.Fatal(err)
				}
				for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetClashR} {
					plan := ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{node}}
					data, _, err := Render(plan, ir.ConversionOptions{NodeListOnly: true})
					if target == ir.TargetClashR && node.TLS.Reality.Enabled {
						if !errors.Is(err, ErrNodeIncompatible) || len(data) != 0 {
							t.Error("ClashR must reject REALITY instead of dropping it")
						}
						continue
					}
					if err != nil {
						t.Fatal(err)
					}
					if target == ir.TargetClashR {
						if strings.Contains(string(data), "client-fingerprint:") || strings.Contains(string(data), "reality-opts:") {
							t.Error("unexpected REALITY settings in ClashR")
						}
						continue
					}
					p, err := parser.ParseSubscription(data, ir.SourceMeta{})
					if err != nil || len(p.Nodes) != 1 {
						t.Fatalf("parse %s output: count=%d err=%v", target, len(p.Nodes), err)
					}
					tls := p.Nodes[0].TLS
					if tls.Reality.Enabled != node.TLS.Reality.Enabled || tls.Reality.PublicKey != node.TLS.Reality.PublicKey || tls.Reality.ShortID != node.TLS.Reality.ShortID || tls.ClientFingerprint != tc.want {
						t.Errorf("%s %s: reality=%t fingerprint=%q, want %q", target, tc.query, tls.Reality.Enabled, tls.ClientFingerprint, tc.want)
					}
				}
			}
		})
	}
}

func TestMihomoRuleTargetCannotContainFieldSeparators(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		plan := ir.CompiledPlan{Target: target, Groups: []ir.ProxyGroup{{Name: "Group,1", Type: "select", Proxies: []string{"DIRECT"}}},
			Rules: []ir.Rule{{Type: "MATCH", Target: "Group,1"}}}
		if _, _, err := Render(plan, ir.ConversionOptions{}); err == nil {
			t.Errorf("%s accepted an ambiguous rule target", target)
		}
	}
}

func TestSingBoxPreservesStaticHostAnswers(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, DNSPreserved: true, DNS: ir.SemanticDNS{
		HasSourceDNS: true,
		Hosts:        map[string]string{"Corp.example": "192.0.2.53,192.0.2.54", "ipv6.example": "2001:db8::53"},
	}}
	data, _, err := Render(plan, ir.ConversionOptions{Preserve: true})
	if err != nil || !strings.Contains(string(data), `"action": "predefined"`) ||
		!strings.Contains(string(data), "corp.example.") || !strings.Contains(string(data), " A 192.0.2.53") ||
		!strings.Contains(string(data), " A 192.0.2.54") || !strings.Contains(string(data), " AAAA 2001:db8::53") {
		t.Fatalf("sing-box static answers are missing: %s, %v", data, err)
	}
	plan.DNS.Hosts["*.example"] = "192.0.2.53"
	if out, _, err := Render(plan, ir.ConversionOptions{Preserve: true}); err != nil || strings.Contains(string(out), "*.example") {
		t.Fatalf("expected wildcard to be omitted, got %s, %v", out, err)
	}
	if _, _, err := Render(plan, ir.ConversionOptions{Preserve: true, StrictDNS: true}); !errors.Is(err, ErrDNSIncompatible) {
		t.Fatalf("expected incompatible hosts pattern in strict mode, got %v", err)
	}
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX, ir.TargetSurfboard} {
		plan.Target = target
		if got := DroppedSourceDNSHosts(plan, ir.ConversionOptions{Preserve: true}); got != len(plan.DNS.Hosts) {
			t.Errorf("%s drop count = %d", target, got)
		}
	}
}

func TestMihomoHostsOnlySourceIsPreserved(t *testing.T) {
	for _, config := range []string{"hosts:\n  corp.example: 192.0.2.8\n", "dns:\n  hosts:\n    corp.example: 192.0.2.8\n"} {
		profile, err := parser.ParseSubscription([]byte(config), ir.SourceMeta{})
		if err != nil || !profile.DNS.HasSourceDNS || profile.DNS.Hosts["corp.example"] != "192.0.2.8" {
			t.Errorf("hosts-only profile was lost: %+v, %v", profile.DNS, err)
			continue
		}
		plan := ir.CompiledPlan{Target: ir.TargetClash, DNSPreserved: true, DNS: profile.DNS}
		out, _, err := Render(plan, ir.ConversionOptions{Preserve: true})
		if err != nil || !strings.Contains(string(out), "\nhosts:\n  corp.example: 192.0.2.8\n") {
			t.Fatalf("hosts mapping was lost in output: %s, %v", out, err)
		}
	}
}

func TestMihomoHTTPUpgradeRoundTrip(t *testing.T) {
	for _, flag := range []string{"true", "1", `"true"`} {
		input := `proxies:
  - {name: upgrade, type: vless, server: proxy.example, port: 443, uuid: sample, network: ws,
     ws-opts: {path: /upgrade, headers: {Host: cdn.example}, v2ray-http-upgrade: ` + flag + `}}`
		profile, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
		if flag == `"true"` {
			if err != nil || len(profile.Nodes) != 0 || !strings.Contains(strings.Join(profile.Meta.Warnings, " "), "ws-opts.v2ray-http-upgrade") {
				t.Fatalf("string flag not rejected: %v, %v", err, profile.Meta.Warnings)
			}
			continue
		}
		if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Transport.Network != "httpupgrade" {
			t.Fatalf("Mihomo did not parse HTTPUpgrade: %+v, %v", profile.Nodes, err)
		}
		warned := strings.Contains(strings.Join(profile.Meta.Warnings, " "), "v2ray-http-upgrade")
		if warned {
			t.Errorf("unexpected HTTPUpgrade normalization warning %v", profile.Meta.Warnings)
		}
		body, _, err := Render(ir.CompiledPlan{Target: ir.TargetClash, Nodes: profile.Nodes}, ir.ConversionOptions{NodeListOnly: true})
		if err != nil || !strings.Contains(string(body), "v2ray-http-upgrade: true") || !strings.Contains(string(body), "path: /upgrade") || !strings.Contains(string(body), "Host: cdn.example") {
			t.Fatalf("HTTPUpgrade settings lost during rendering: %s, %v", body, err)
		}
	}
}

func TestMihomoHTTPTransportOptionsRoundTrip(t *testing.T) {
	const input = `proxies:
  - {name: vmess, type: vmess, server: proxy.example, port: 443, uuid: sample, network: http,
     http-opts: {method: POST, path: [/one, /two], headers: {Host: [a.example, b.example], X-Test: [one, two]}}}`
	profile, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 {
		t.Fatalf("parse HTTP transport: %v", err)
	}
	if tr := profile.Nodes[0].Transport; tr.Path != "/one" || tr.Host != "a.example" {
		t.Errorf("HTTP path or host missing: %+v", tr)
	}
	body, _, err := Render(ir.CompiledPlan{Target: ir.TargetClash, Nodes: profile.Nodes}, ir.ConversionOptions{NodeListOnly: true})
	if err != nil || !strings.Contains(string(body), "method: POST") || !strings.Contains(string(body), "- /two") || !strings.Contains(string(body), "- b.example") || !strings.Contains(string(body), "X-Test:") {
		t.Fatalf("HTTP options lost: %s, %v", body, err)
	}
}

func TestHysteriaV1RendersObfuscationPassword(t *testing.T) {
	for _, tc := range []struct{ obfs, password, want string }{
		{"xplus", "sample-secret", "sample-secret"}, {"legacy-secret", "", "legacy-secret"}, {"", "sample-secret", "sample-secret"},
	} {
		n := ir.ProxyNode{Protocol: ir.ProtoHysteria, Name: "hy", Server: "proxy.example", Port: 443, Obfs: tc.obfs, ObfsPassword: tc.password, TLS: ir.TLSConfig{Enabled: true}}
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
			body, _, err := Render(ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{n}}, ir.ConversionOptions{NodeListOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			profile, err := parser.ParseSubscription(body, ir.SourceMeta{})
			if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Obfs != tc.want {
				t.Errorf("%s did not render the v1 obfuscation password: %s, %v", target, body, err)
			}
		}
	}
}

func TestSingBoxRejectsUnmappedDNSPolicy(t *testing.T) {
	for _, match := range []string{"geosite", "rule_set", "unmapped"} {
		plan := ir.CompiledPlan{Target: ir.TargetSingBox, DNSPreserved: true, DNS: ir.SemanticDNS{
			HasSourceDNS: true,
			Policies: []ir.DNSPolicyRule{{MatchType: match, Pattern: "cn", Servers: []ir.DNSServer{
				{Type: "udp", Host: "192.0.2.53"},
			}}},
		}}
		if _, _, err := Render(plan, ir.ConversionOptions{Preserve: true}); err != nil {
			t.Error(err)
		}
		if _, _, err := Render(plan, ir.ConversionOptions{Preserve: true, StrictDNS: true}); !errors.Is(err, ErrDNSIncompatible) {
			t.Errorf("unmapped %s DNS policy: %v", match, err)
		}
		if _, _, err := Render(plan, ir.ConversionOptions{}); err != nil {
			t.Errorf("default DNS conversion failed: %v", err)
		}
	}
}

func TestSingBoxRendersResolverPools(t *testing.T) {
	servers := []ir.DNSServer{{Type: "udp", Host: "192.0.2.53"}, {Type: "udp", Host: "192.0.2.54"}}
	for _, tc := range []struct {
		name  string
		dns   ir.SemanticDNS
		final string
	}{
		{"direct", ir.SemanticDNS{HasSourceDNS: true, DirectServers: servers}, "dns-direct-2"},
		{"remote", ir.SemanticDNS{HasSourceDNS: true, RemoteServers: servers}, "dns-remote-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := ir.CompiledPlan{Target: ir.TargetSingBox, DNSPreserved: true, DNS: tc.dns}
			cfg, err := buildSingBoxConfig(plan, ir.ConversionOptions{Preserve: true})
			if err != nil {
				t.Fatal(err)
			}
			dns := cfg["dns"].(jm)
			addresses := map[string]any{}
			for _, server := range dns["servers"].([]jm) {
				addresses[server["tag"].(string)] = server["server"]
			}
			first := "dns-" + tc.name + "-1"
			if addresses[first] != "192.0.2.53" || addresses[tc.final] != "192.0.2.54" || dns["final"] != tc.final {
				t.Fatalf("resolver pool missing or not active: %#v", dns)
			}
			rules := dns["rules"].([]jm)
			last := rules[len(rules)-3:]
			if last[0]["action"] != "evaluate" || last[0]["server"] != first ||
				last[1]["action"] != "respond" || last[1]["response_rcode"] != "NOERROR" ||
				last[2]["action"] != "respond" || last[2]["response_rcode"] != "NXDOMAIN" {
				t.Fatalf("resolver fallbacks missing: %+v", rules)
			}
		})
	}
}

func TestSingBoxPreservesSingleSidedDNSPools(t *testing.T) {
	for _, direct := range []bool{true, false} {
		dns := ir.SemanticDNS{HasSourceDNS: true}
		pool := []ir.DNSServer{{Type: "https", Host: "resolver.example", Path: "/dns-query"}}
		want := "dns-remote"
		if direct {
			dns.DirectServers = pool
			want = "dns-direct"
		} else {
			dns.RemoteServers = pool
		}
		plan := ir.CompiledPlan{Target: ir.TargetSingBox, DNSPreserved: true, DNS: dns}
		route := jm{}
		out, err := singboxDNS(plan, ir.ConversionOptions{Preserve: true}, "proxy", nil, route)
		if err != nil {
			t.Fatal(err)
		}
		servers := out["servers"].([]jm)
		resolver := route["default_domain_resolver"].(jm)["server"]
		if !direct {
			if len(servers) != 3 || resolver != "dns-source-main" || servers[1]["tag"] != resolver || servers[1]["server"] != "resolver.example" || servers[1]["detour"] != nil {
				t.Fatalf("missing direct copy of remote resolver: %+v", out)
			}
			servers = []jm{servers[0], servers[2]}
		} else if resolver != want {
			t.Errorf("wrong default %v", resolver)
		}
		if len(servers) != 2 || out["final"] != want || servers[1]["tag"] != want || servers[1]["server"] != "resolver.example" {
			t.Fatalf("direct=%t: unexpected DNS servers and final: %+v", direct, out)
		}
	}
}

func TestSingBoxUsesOrderedFallbackForDNSPolicy(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, DNSPreserved: true, DNS: ir.SemanticDNS{
		HasSourceDNS: true,
		Policies: []ir.DNSPolicyRule{{MatchType: "domain_suffix", Pattern: "corp.example", Servers: []ir.DNSServer{
			{Type: "udp", Host: "192.0.2.53"}, {Type: "udp", Host: "192.0.2.54"},
		}}},
	}}
	opts := ir.ConversionOptions{Preserve: true}
	cfg, err := buildSingBoxConfig(plan, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !SingBoxApproximatesDNSPool(plan, opts) {
		t.Fatal("missing resolver pool diagnostic")
	}
	dns := cfg["dns"].(jm)
	rules := dns["rules"].([]jm)
	if rules[0]["server"] != "dns-policy-0-1" || rules[0]["action"] != "evaluate" ||
		rules[1]["match_response"] != "dns-policy-0-1" || rules[2]["response_rcode"] != "NXDOMAIN" ||
		rules[3]["server"] != "dns-policy-0-2" || rules[3]["action"] != "route" {
		t.Fatalf("unexpected policy fallback rules: %#v", rules)
	}
	for _, i := range []int{0, 3} {
		if suffix := rules[i]["domain_suffix"].([]string); len(suffix) != 1 || suffix[0] != "corp.example" {
			t.Fatalf("policy rule is not limited to the expected suffix: %#v", rules[i])
		}
	}
	opts.StrictDNS = true
	if _, _, err := Render(plan, opts); !errors.Is(err, ErrDNSIncompatible) {
		t.Fatalf("strict mode did not reject approximation: %v", err)
	}
}

func TestSurgeSkipCertVerifyRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		value, want string
	}{
		{"1", "true"}, {"true", "true"}, {"0", "false"}, {"false", "false"}, {"unknown", ""}, {"", ""},
	} {
		t.Run(tc.value, func(t *testing.T) {
			input := "[Proxy]\nA = trojan, proxy.example, 443, password=test, skip-cert-verify=" + tc.value
			profile, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
			if err != nil || len(profile.Nodes) != 1 {
				t.Fatalf("parse Surge profile: %v", err)
			}
			tls := profile.Nodes[0].TLS
			if tls.SkipCertVerifySet != (tc.want != "") || tls.SkipCertVerify != (tc.want == "true") {
				t.Errorf("unexpected TLS verification flags: %+v", tls)
			}
			data, _, err := Render(ir.CompiledPlan{Nodes: profile.Nodes}, ir.ConversionOptions{Target: ir.TargetClash})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && strings.Contains(string(data), "skip-cert-verify:") || tc.want != "" && !strings.Contains(string(data), "skip-cert-verify: "+tc.want) {
				t.Fatal("incorrect skip-cert-verify in rendered proxy")
			}
		})
	}
}

func TestHysteriaTransportRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, subscription, network string
	}{
		{"mihomo default", "proxies:\n  - {name: hy, type: hysteria, server: proxy.example, port: 443, up: 10, down: 50}", ""},
		{"mihomo explicit", "proxies:\n  - {name: hy, type: hysteria, server: proxy.example, port: 443, up: 10, down: 50, protocol: wechat-video}", "wechat-video"},
		{"sing-box default", `{"outbounds":[{"tag":"hy","type":"hysteria","server":"proxy.example","server_port":443,"up_mbps":10,"down_mbps":50,"tls":{"server_name":"proxy.example"}}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile, err := parser.ParseSubscription([]byte(tc.subscription), ir.SourceMeta{})
			if err != nil || len(profile.Nodes) != 1 {
				t.Fatalf("parse Hysteria profile: %v", err)
			}
			if got := profile.Nodes[0].Transport.Network; got != tc.network {
				t.Errorf("transport = %q, want %q", got, tc.network)
			}
			data, _, err := Render(ir.CompiledPlan{Nodes: profile.Nodes}, ir.ConversionOptions{Target: ir.TargetClash})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "protocol: tcp") || tc.network != "" && !strings.Contains(string(data), tc.network) {
				t.Fatalf("wrong Hysteria protocol in output: %s", data)
			}
		})
	}
}

func TestSingBoxWireGuardIPv6Endpoint(t *testing.T) {
	node := ir.ProxyNode{Server: "[2001:db8::1]", Port: 51820, PrivateKey: wgPrivate, PublicKey: wgPublic, LocalAddresses: []string{"fd00::2"}}
	ep, ok := singboxWireGuardEndpoint(node)
	if !ok {
		t.Fatal("WireGuard endpoint was dropped")
	}
	peers, _ := ep["peers"].([]jm)
	if len(peers) != 1 || peers[0]["address"] != "2001:db8::1" || peers[0]["port"] != 51820 {
		t.Errorf("expected a bare IPv6 address and separate port, got %+v", peers)
	}
}

func TestSingBoxWireGuardAndDNSRoundTrip(t *testing.T) {
	input := `{"endpoints":[{"type":"wireguard","tag":"wg","private_key":"` + wgPrivate + `",
		"address":["10.0.0.2/32"],"peers":[
		{"address":"one.example","port":51820,"public_key":"` + wgPublic + `","allowed_ips":["10.1.0.0/16"],"reserved":[1,2,3]},
		{"address":"[2001:db8::2]","port":51821,"public_key":"BAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyAhIiM=","pre_shared_key":"` + wgShared + `","allowed_ips":["10.2.0.0/16"]}]}],
		"dns":{"servers":[
		{"type":"local","tag":"system"},
		{"type":"https","tag":"dns","server":"dns.example","detour":"direct"}],
		"rules":[{"domain_suffix":["corp.example"],"server":"dns"}]}}`
	profile, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	plan := ir.CompiledPlan{
		Nodes: profile.Nodes, DNS: profile.DNS, DNSPreserved: true,
		Groups: []ir.ProxyGroup{{Name: "Proxy", Type: "select", Proxies: []string{"wg"}}}, PrimaryGroup: "Proxy",
	}
	data, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetSingBox, Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Endpoints []struct {
			Peers []struct {
				Address      string   `json:"address"`
				AllowedIPs   []string `json:"allowed_ips"`
				Reserved     []int    `json:"reserved"`
				PreSharedKey string   `json:"pre_shared_key"`
			} `json:"peers"`
		} `json:"endpoints"`
		DNS struct {
			Servers []map[string]any `json:"servers"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Endpoints) != 1 || len(cfg.Endpoints[0].Peers) != 2 {
		t.Fatalf("missing WireGuard peers: %s", data)
	}
	first, second := cfg.Endpoints[0].Peers[0], cfg.Endpoints[0].Peers[1]
	if first.Address != "one.example" || len(first.AllowedIPs) != 1 || first.AllowedIPs[0] != "10.1.0.0/16" || len(first.Reserved) != 3 || first.Reserved[2] != 3 {
		t.Fatalf("first peer changed: %+v", first)
	}
	if second.Address != "2001:db8::2" || len(second.AllowedIPs) != 1 || second.AllowedIPs[0] != "10.2.0.0/16" || second.PreSharedKey != wgShared {
		t.Fatalf("second peer changed: %+v", second)
	}
	var local, policy map[string]any
	for _, server := range cfg.DNS.Servers {
		if server["tag"] == "dns-direct" {
			local = server
		}
		if server["tag"] == "dns-policy-0" {
			policy = server
		}
	}
	if local["type"] != "local" || policy["detour"] != nil {
		t.Fatalf("local DNS or direct policy changed: %s", data)
	}
}

func TestRenderGEOIPLANTranslationAcrossSingBoxSurgeAndQuanX(t *testing.T) {
	plan := ir.CompiledPlan{
		Nodes: []ir.ProxyNode{
			{Name: "HK-1", Protocol: ir.ProtoSS, Server: "hk.example.com", Port: 8388, Cipher: "aes-256-gcm", Password: "pw", UDP: true},
		},
		Groups: []ir.ProxyGroup{
			{Name: "Proxy", Type: "select", Proxies: []string{"HK-1", "DIRECT"}},
		},
		Rules: []ir.Rule{
			{Type: "GEOIP", Payload: "LAN", Target: "DIRECT", NoResolve: true},
			{Type: "DST-PORT", Payload: "8000-8080", Target: "Proxy"},
			{Type: "MATCH", Target: "Proxy"},
		},
		PrimaryGroup: "Proxy",
	}

	sbOut, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetSingBox})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sbOut), "geoip-lan.srs") || !strings.Contains(string(sbOut), `"8000:8080"`) {
		t.Fatalf("sing-box GEOIP,LAN or port_range broken:\n%s", sbOut)
	}

	surgeOut, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetSurge6})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(surgeOut), "GEOIP,LAN") || !strings.Contains(string(surgeOut), "IP-CIDR,192.168.0.0/16,DIRECT,no-resolve") {
		t.Fatalf("Surge GEOIP,LAN translation broken:\n%s", surgeOut)
	}

	qxOut, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetQuanX})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(qxOut), "geoip, LAN") || !strings.Contains(string(qxOut), "ip-cidr, 192.168.0.0/16, direct") {
		t.Fatalf("QuanX GEOIP,LAN translation broken:\n%s", qxOut)
	}
}

func TestSingBoxCatchAllPreservesRejectAndRuleOrder(t *testing.T) {
	plan := ir.CompiledPlan{
		Nodes:  []ir.ProxyNode{{Name: "node", Protocol: ir.ProtoSS, Server: "example.com", Port: 443, Cipher: "aes-128-gcm", Password: "secret"}},
		Groups: []ir.ProxyGroup{{Name: "Proxy", Type: "select", Proxies: []string{"node"}}},
		Rules: []ir.Rule{
			{Type: "DOMAIN", Payload: "allowed.example", Target: "Proxy"},
			{Type: "MATCH", Target: "REJECT"},
			{Type: "DOMAIN", Payload: "unreachable.example", Target: "Proxy"},
		},
		PrimaryGroup: "Proxy",
	}
	body, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetSingBox})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Route struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(body, &config); err != nil {
		t.Fatal(err)
	}
	rules := config.Route.Rules
	if len(rules) != 4 || rules[3]["action"] != "reject" || len(rules[3]) != 1 {
		t.Fatalf("expected unconditional reject after explicit domain rule, got %s", body)
	}
	if strings.Contains(string(body), "unreachable.example") {
		t.Fatalf("rule after catch-all was rendered: %s", body)
	}
}

func TestSingBoxPreservesPrivateIPRuleTarget(t *testing.T) {
	plan := ir.CompiledPlan{
		Rules: []ir.Rule{{Type: "IP-CIDR", Payload: "192.168.0.0/16", Target: "REJECT"}},
	}
	route, _, err := singboxRoute(plan, "direct", map[string]bool{"direct": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rules := route["rules"].([]jm)
	if len(rules) != 3 || rules[2]["action"] != "reject" {
		t.Fatalf("private network rule was preempted: %#v", rules)
	}
}

func TestSingBoxLocalDNSUsesLocalServer(t *testing.T) {
	server := singboxDNSServer("source", ir.DNSServer{Type: "local", Host: "system"}, "direct")
	if server["type"] != "local" || server["tag"] != "source" || server["detour"] != nil {
		t.Fatalf("unexpected local DNS server: %#v", server)
	}
	if _, ok := server["server"]; ok {
		t.Fatalf("local DNS server has a network address: %#v", server)
	}
}

func TestSingBoxDNSPreservesFinalAndNamedDetour(t *testing.T) {
	input := `{"outbounds":[{"type":"vless","tag":"node","server":"proxy.example","server_port":443,"uuid":"a"}],
	"dns":{"servers":[{"type":"udp","tag":"local","server":"192.0.2.1","detour":"direct"},
	{"type":"https","tag":"remote","server":"dns.example","detour":"node"}],
	"rules":[{"domain_suffix":"corp.example","server":"remote"}],"final":"local"}}`
	profile, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	plan := ir.CompiledPlan{Nodes: profile.Nodes, DNS: profile.DNS, DNSPreserved: true, PrimaryGroup: "Proxy", Groups: []ir.ProxyGroup{{Name: "Proxy", Type: "select", Proxies: []string{"node"}}}}
	body, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetSingBox, Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS struct {
			Final   string           `json:"final"`
			Servers []map[string]any `json:"servers"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	servers := map[string]map[string]any{}
	for _, s := range cfg.DNS.Servers {
		servers[s["tag"].(string)] = s
	}
	if cfg.DNS.Final != "dns-source-final" || servers[cfg.DNS.Final]["server"] != "192.0.2.1" || servers[cfg.DNS.Final]["detour"] != nil || servers["dns-policy-0"]["detour"] != "node" {
		t.Fatalf("DNS final or detour was not preserved: %s", body)
	}
	plan.Nodes = nil
	if _, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetSingBox, Preserve: true}); err == nil || !strings.Contains(err.Error(), "detour") {
		t.Fatalf("missing detour should fail explicitly: %v", err)
	}
}

func TestSingBoxDNSDefaultFinalUsesFirstServer(t *testing.T) {
	input := `{"outbounds":[{"type":"vless","tag":"node","server":"proxy.example","server_port":443}],"dns":{"servers":[{"type":"udp","tag":"first","server":"192.0.2.1"},{"type":"https","tag":"second","server":"1.1.1.1"}]}}`
	profile, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if profile.DNS.FinalServer == nil || profile.DNS.FinalServer.Host != "192.0.2.1" {
		t.Fatalf("default server lost: %+v", profile.DNS.FinalServer)
	}
}

func TestSingBoxDNSDefaultRouteAndDirectOutbound(t *testing.T) {
	input := `{"outbounds":[
	{"type":"direct","tag":"plain"},
	{"type":"vless","tag":"node","server":"proxy.example","server_port":443}],
	"dns":{"servers":[
	{"type":"https","tag":"implicit-direct","server":"dns.example"},
	{"type":"udp","tag":"named-direct","server":"192.0.2.53","detour":"plain"}],
	"rules":[{"domain_suffix":"example.org","server":"named-direct"}],"final":"implicit-direct","strategy":"ipv6_only"}}`
	profile, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	plan := ir.CompiledPlan{
		Nodes: profile.Nodes, DNS: profile.DNS, DNSPreserved: true,
		PrimaryGroup: "Proxy", Groups: []ir.ProxyGroup{{Name: "Proxy", Proxies: []string{"node"}}},
	}
	body, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetSingBox, Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS struct {
			Final    string           `json:"final"`
			Strategy string           `json:"strategy"`
			Servers  []map[string]any `json:"servers"`
			Rules    []map[string]any `json:"rules"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	servers := map[string]map[string]any{}
	for _, server := range cfg.DNS.Servers {
		servers[server["tag"].(string)] = server
	}
	if servers[cfg.DNS.Final]["server"] != "dns.example" || servers[cfg.DNS.Final]["detour"] != nil {
		t.Fatalf("typed server default route changed: %s", body)
	}
	if servers["dns-policy-0"]["detour"] != nil {
		t.Fatalf("direct outbound alias was not resolved: %s", body)
	}
	if cfg.DNS.Strategy != "ipv6_only" || len(cfg.DNS.Rules) != 1 || cfg.DNS.Rules[0]["server"] != "dns-policy-0" {
		t.Fatalf("generated rules preempted source DNS final: %s", body)
	}
}

func TestSingBoxDNSDetourTracksItsSourceThroughRename(t *testing.T) {
	source := func(host string) ir.Profile {
		input := `{"outbounds":[{"type":"vless","tag":"node","server":"` + host + `","server_port":443,"uuid":"00000000-0000-0000-0000-000000000000"}],` +
			`"dns":{"servers":[{"type":"https","tag":"remote","server":"1.1.1.1","detour":"node"}]}}`
		profile, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
		if err != nil {
			t.Fatal(err)
		}
		return profile
	}
	profile := parser.MergeProfiles([]ir.Profile{source("first.example"), source("second.example")})
	opts := ir.ConversionOptions{Target: ir.TargetSingBox, Preserve: true, AppendType: true}
	nodes, _, err := pipeline.ProcessNodes(t.Context(), profile.Nodes, opts)
	if err != nil {
		t.Fatal(err)
	}
	plan := ir.CompiledPlan{Nodes: nodes, DNS: profile.DNS, DNSPreserved: true}
	body, _, err := Render(plan, opts)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS struct {
			Final   string           `json:"final"`
			Servers []map[string]any `json:"servers"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, server := range cfg.DNS.Servers {
		if server["tag"] == cfg.DNS.Final && server["detour"] != nodes[0].Name {
			t.Fatalf("detour resolved to the wrong source: %s", body)
		}
	}
	plan.Nodes = nodes[1:]
	if _, _, err := Render(plan, opts); err == nil {
		t.Fatal("detour incorrectly switched to a node from another source")
	}
}

func TestSingBoxHysteriaPreservesLowBandwidth(t *testing.T) {
	outbound, ok := singboxOutbound(ir.ProxyNode{Protocol: ir.ProtoHysteria, UpMbps: 2, DownMbps: 6})
	if !ok || outbound["up_mbps"] != 2 || outbound["down_mbps"] != 6 {
		t.Fatalf("bandwidth values were changed: %#v", outbound)
	}
}

func TestSingBoxPreservesTransportHeaders(t *testing.T) {
	for _, network := range []string{"ws", "http", "httpupgrade"} {
		transport := singboxTransport(ir.TransportConfig{
			Network: network,
			Host:    "front.example",
			Headers: map[string]string{"Authorization": "secret", "host": "front.example"},
		})
		headers, ok := transport["headers"].(map[string]string)
		if !ok || headers["Authorization"] != "secret" {
			t.Errorf("%s lost transport headers: %#v", network, transport)
		}
		if network == "ws" && (headers["Host"] != "front.example" || len(headers) != 2) {
			t.Errorf("websocket host header was not normalized: %#v", headers)
		}
	}
}

func TestMihomoNormalizesHostHeaders(t *testing.T) {
	for _, network := range []string{"ws", "httpupgrade", "http"} {
		node := ir.ProxyNode{Name: "test", Protocol: ir.ProtoVMess, Server: "proxy.example", Port: 443,
			UUID: "11111111-1111-1111-1111-111111111111", Cipher: "auto",
			Transport: ir.TransportConfig{Network: network, Host: "front.example", Headers: map[string]string{"host": "front.example", "X-Test": "fixture"}}}
		body, _, err := Render(ir.CompiledPlan{Target: ir.TargetClash, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{NodeListOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "host: front.example") || strings.Count(string(body), "Host:") != 1 ||
			!strings.Contains(string(body), "X-Test:") {
			t.Errorf("%s did not render one canonical Host header: %s", network, body)
		}
	}
}

func TestSurgeSnellVersionPreserved(t *testing.T) {
	for _, tc := range []struct {
		version int
		want    string
	}{
		{0, "version=4"},
		{2, "version=2"},
		{3, "version=3"},
		{4, "version=4"},
	} {
		line, ok := surgeProxyLine(ir.ProxyNode{
			Name: "node", Protocol: ir.ProtoSnell, Server: "example.com", Port: 443,
			Password: "secret", SnellVersion: tc.version,
		}, ir.TargetSurge6)
		if !ok || !strings.Contains(line, tc.want) {
			t.Errorf("version %d: got %q, want %q", tc.version, line, tc.want)
		}
	}
}

func TestTextRulesReferToSanitizedPolicyNames(t *testing.T) {
	plan := ir.CompiledPlan{
		Nodes:  []ir.ProxyNode{{Name: "node", Protocol: ir.ProtoSS, Server: "example.com", Port: 443, Cipher: "aes-128-gcm", Password: "secret"}},
		Groups: []ir.ProxyGroup{{Name: "Group, A=B", Type: "select", Proxies: []string{"node"}}},
		Rules: []ir.Rule{
			{Type: "DOMAIN", Payload: "example.com", Target: "Group, A=B"},
			{Type: "RULE-SET", Payload: "remote", Target: "Group, A=B"},
			{Type: "MATCH", Target: "Group, A=B"},
		},
		RemoteRuleSets: []ir.RemoteRuleSet{{Tag: "remote", SurgeURL: "https://example.com/rules.list"}},
	}
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon} {
		body, _, err := Render(plan, ir.ConversionOptions{Target: target})
		if err != nil {
			t.Fatal(err)
		}
		output := string(body)
		for _, want := range []string{"Group  A-B = select", "DOMAIN,example.com,Group  A-B", "FINAL,Group  A-B"} {
			if !strings.Contains(output, want) {
				t.Errorf("%s output missing %q:\n%s", target, want, output)
			}
		}
		if strings.Contains(output, "Group, A=B") {
			t.Errorf("%s contains unsanitized rule target:\n%s", target, output)
		}
	}
}

func TestNullObfsHostIsOmittedAcrossTargets(t *testing.T) {
	for _, hostOption := range []string{"", "    host: null\n", "    host: ''\n", "    host: front.example\n"} {
		source := "proxies:\n- name: node\n  type: ss\n  server: node.example\n  port: 443\n  cipher: aes-128-gcm\n  password: fixture\n  plugin: obfs\n  plugin-opts:\n    mode: http\n" + hostOption
		profile, err := parser.ParseSubscription([]byte(source), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 {
			t.Fatalf("invalid fixture: %v", err)
		}
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
			data, _, err := Render(ir.CompiledPlan{Nodes: profile.Nodes}, ir.ConversionOptions{Target: target, NodeListOnly: true})
			body := string(data)
			if err != nil || strings.Contains(body, "front.example") != strings.Contains(hostOption, "front.example") ||
				strings.Contains(body, "<nil>") || strings.Contains(body, "host: null") ||
				(strings.Contains(body, "obfs-host=") && !strings.Contains(body, "obfs-host=front.example")) {
				t.Errorf("%s with %q: %s, %v", target, hostOption, body, err)
			}
		}
	}
}

func TestURIListRenderClassifiesUnsupportedNodeSettings(t *testing.T) {
	for _, node := range []ir.ProxyNode{
		{Protocol: ir.ProtoSOCKS5, TLS: ir.TLSConfig{Enabled: true}},
		{Protocol: ir.ProtoWireGuard, Reserved: []uint8{1, 2, 3}},
	} {
		_, _, err := Render(ir.CompiledPlan{Target: ir.TargetMixed, Nodes: []ir.ProxyNode{node}}, ir.ConversionOptions{})
		if !errors.Is(err, ErrNodeIncompatible) {
			t.Errorf("%s: expected node compatibility error, got %v", node.Protocol, err)
		}
	}
}

func TestDNSGroupOutsideFinalResolver(t *testing.T) {
	plain := ir.DNSServer{Type: "udp", Host: "192.0.2.53"}
	group := ir.DNSServer{Type: "https", Host: "dns.example", Detour: "proxy", DetourTag: "source", DetourGroup: true}
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, DNSPreserved: true, DNS: ir.SemanticDNS{HasSourceDNS: true, FinalServer: &plain, DirectServers: []ir.DNSServer{plain}, RemoteServers: []ir.DNSServer{group}}}
	opts := ir.ConversionOptions{Preserve: true, StrictDNS: true}
	if !SingBoxSourceDNSGroupApproximated(plan, opts) {
		t.Error("final resolver hid a group detour")
	}
	if _, _, err := Render(plan, opts); !errors.Is(err, ErrDNSIncompatible) {
		t.Errorf("strict: %v", err)
	}
}

func TestDNSGroupInProxyPolicyIsDiagnosed(t *testing.T) {
	group := ir.DNSServer{Type: "https", Host: "dns.example", Detour: "proxy", DetourTag: "source", DetourGroup: true}
	plan := ir.CompiledPlan{Target: ir.TargetClash, DNSPreserved: true, DNS: ir.SemanticDNS{
		HasSourceDNS:  true,
		ProxyPolicies: []ir.DNSPolicyRule{{MatchType: "domain_suffix", Pattern: "example", Servers: []ir.DNSServer{group}}},
	}}
	opts := ir.ConversionOptions{Preserve: true, StrictDNS: true}
	if !SingBoxSourceDNSGroupApproximated(plan, opts) {
		t.Error("proxy policy hid a group detour")
	}
	if _, _, err := Render(plan, opts); !errors.Is(err, ErrDNSIncompatible) {
		t.Errorf("strict proxy policy: %v", err)
	}
}

func TestSingBoxPolicyOnlyUsesDirectFallback(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, DNSPreserved: true, DNS: ir.SemanticDNS{HasSourceDNS: true, Policies: []ir.DNSPolicyRule{{MatchType: "domain_suffix", Pattern: "example", Servers: []ir.DNSServer{{Host: "192.0.2.53", Type: "udp"}}}}}}
	body, _, err := Render(plan, ir.ConversionOptions{Preserve: true})
	if err != nil || strings.Contains(string(body), `"1.1.1.1"`) || !strings.Contains(string(body), `"final": "dns-direct"`) || !strings.Contains(string(body), `"dns-policy-0"`) {
		t.Errorf("unexpected default for policy-only DNS: %v", err)
	}
}
