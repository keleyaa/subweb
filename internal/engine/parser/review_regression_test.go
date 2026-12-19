package parser

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSurgeRejectsEmptyProxyServer(t *testing.T) {
	const input = "[Proxy]\nempty = trojan, , 443, password=sample\nvalid = trojan, proxy.example, 443, password=sample"
	profile, err := ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Name != "valid" || len(profile.Meta.Warnings) != 1 {
		t.Fatalf("expected one valid node and one warning: %d, %v, %v", len(profile.Nodes), profile.Meta.Warnings, err)
	}
}

func TestMihomoPreservesMuxStreamLimits(t *testing.T) {
	const input = `proxies:
  - {type: ss, name: example, server: proxy.example, port: 443, cipher: aes-128-gcm, password: sample,
     smux: {enabled: true, protocol: smux, min-streams: 2, max-streams: 4, padding: true}}`
	profile, err := ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 {
		t.Fatalf("parse Mihomo profile: %v", err)
	}
	if mux := profile.Nodes[0].Mux; !mux.Enabled || mux.MinStreams != 2 || mux.MaxStreams != 4 || !mux.Padding {
		t.Errorf("unexpected multiplexing settings: %+v", mux)
	}
}

func TestNativeDirectDNSUsesMainPoolIdentity(t *testing.T) {
	const input = `dns:
  nameserver: [192.0.2.60]
  direct-nameserver:
    - 192.0.2.60
    - 192.0.2.60:53
    - https://DNS.example/dns-query
    - https://dns.example:443/dns-query
    - tcp://192.0.2.60
    - '192.0.2.60#ecs=192.0.2.0/24'
    - '192.0.2.60#ecs=198.51.100.0/24'
`
	profile, err := ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	pool := profile.DNS.NativeDirectServers
	if len(pool) != 5 || pool[0].Raw != "192.0.2.60" || pool[1].Raw != "https://DNS.example/dns-query" ||
		pool[2].Type != "tcp" || pool[3].ClientSubnet == pool[4].ClientSubnet {
		t.Errorf("unexpected unique direct pool: %+v", pool)
	}
	if raw, ok := asStrListLimit(profile.DNS.RawMihomoDNS["direct-nameserver"], maxDNSServers); !ok || len(raw) != 7 {
		t.Errorf("native pool changed: %v", raw)
	}
	oversize := "dns:\n  direct-nameserver: [" + strings.Repeat("192.0.2.60, ", maxDNSServers) + "192.0.2.60]\n"
	if _, err := ParseSubscription([]byte(oversize), ir.SourceMeta{}); !errors.Is(err, errTooManyDNSServers) {
		t.Errorf("duplicate entries bypassed DNS budget: %v", err)
	}
}

func TestParseSubscriptionHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ParseSubscriptionContext(ctx, []byte("trojan://sample@proxy.example:443"), ir.SourceMeta{}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled parser returned %v", err)
	}
}

func TestSurgeUniqueDNSBudget(t *testing.T) {
	servers := make([]string, 257)
	for i := range servers {
		servers[i] = "192.0.2." + strconv.Itoa(i%256) + ":" + strconv.Itoa(53+i/256)
	}
	line := func(count int) string { return "[General]\ndns-server = " + strings.Join(servers[:count], ",") + "\n" }
	for _, tc := range []struct {
		name, dns string
		want      int
	}{
		{"at limit", line(256), 256},
		{"over limit", line(257), 257},
		{"repeated sections", line(130) + line(130), 130},
		{"empty", "[General]\ndns-server = 192.0.2.1" + strings.Repeat(", ", 300), 1},
		{"equivalent", line(256) + "[General]\ndns-server = 192.0.2.1, 192.0.2.2\n", 256},
		{"both pools", line(256) + "[General]\nencrypted-dns-server = https://dns.example/dns-query\n", 257},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParseSubscription([]byte("[Proxy]\n"+tc.dns), ir.SourceMeta{})
			if tc.want > 256 {
				if !errors.Is(err, errTooManyDNSServers) {
					t.Errorf("DNS limit returned %v", err)
				}
				return
			}
			if err != nil || len(p.DNS.DirectServers)+len(p.DNS.RemoteServers) != tc.want || p.DNS.DroppedResolvers {
				t.Errorf("direct=%d remote=%d dropped=%t err=%v", len(p.DNS.DirectServers), len(p.DNS.RemoteServers), p.DNS.DroppedResolvers, err)
			}
		})
	}
}

type cancelDuringParse struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (ctx *cancelDuringParse) Err() error {
	ctx.checks++
	if ctx.checks == 64 {
		ctx.cancel()
	}
	return ctx.Context.Err()
}

func TestParseSubscriptionStopsDuringLargeInput(t *testing.T) {
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &cancelDuringParse{Context: parent, cancel: cancel}
	input := []byte("[Proxy]\n" + strings.Repeat("# proxy comment\n", (MaxSubscriptionSize-8)/16))
	if _, err := ParseSubscriptionContext(ctx, input, ir.SourceMeta{}); !errors.Is(err, context.Canceled) || ctx.checks > 70 {
		t.Fatalf("parse did not stop on cancellation: %v, %d context checks", err, ctx.checks)
	}
}

func TestSOCKSShareURIPreservesPlainAndBase64Credentials(t *testing.T) {
	for _, tc := range []struct {
		uri, username, password string
	}{
		{"socks5://user@proxy.example:1080", "user", ""},
		{"socks5://dXNlcjpwYXNz@proxy.example:1080", "user", "pass"},
		{"socks5://user:pass@proxy.example:1080", "user", "pass"},
	} {
		node, err := ParseShareURI(tc.uri)
		if err != nil || node.Username != tc.username || node.Password != tc.password {
			t.Errorf("credentials for %q: username=%q password=%q error=%v", tc.uri, node.Username, node.Password, err)
		}
	}
}

func TestRejectMultipleYAMLSubscriptionDocuments(t *testing.T) {
	const body = "proxies:\n  - {name: first, type: trojan, server: a.example, port: 443, password: a}\n---\nproxies:\n  - {name: second, type: trojan, server: b.example, port: 443, password: b}\n"
	for _, input := range []string{body, base64.StdEncoding.EncodeToString([]byte(body))} {
		if profile, err := ParseSubscription([]byte(input), ir.SourceMeta{}); err == nil {
			t.Errorf("multiple YAML documents were accepted with %d nodes", len(profile.Nodes))
		} else if !strings.Contains(err.Error(), "one document") {
			t.Errorf("YAML document error was hidden: %v", err)
		}
	}
}

func TestInvalidUTF8PreservesNodesAndSyntaxChecks(t *testing.T) {
	vmess := "{\"add\":\"proxy.example\",\"port\":443,\"id\":\"fixture\",\"ps\":\"bad\xff\"}"
	mixed := "vmess://" + base64.StdEncoding.EncodeToString([]byte(vmess)) + "\ntrojan://p@proxy.example:443#valid"
	p, err := ParseSubscription([]byte(mixed), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 2 || p.Nodes[0].Name != "bad�" || p.Nodes[1].Name != "valid" || len(p.Meta.Warnings) != 0 {
		t.Errorf("mixed source: nodes=%d warnings=%v err=%v", len(p.Nodes), p.Meta.Warnings, err)
	}
	broken := "proxies:\n  - {name: bad\xff, type: trojan, server: proxy.example, port: 443, password: test\n"
	if _, err := ParseSubscription([]byte(broken), ir.SourceMeta{}); err == nil {
		t.Error("accepted malformed YAML after replacing invalid UTF-8")
	}
}

func TestVMessRejectsAmbiguousJSONFields(t *testing.T) {
	for _, data := range []string{
		"{\"add\":\"proxy.example\",\"port\":443,\"id\":\"fixture\",\"ps\":\"bad\xff\",}",
		"{\"add\":\"proxy.example\",\"port\":443,\"id\":\"fixture\",\"ps\":\"bad\xff\",\"ps\":\"duplicate\"}",
		`{"add":"proxy.example","port":443,"id":"fixture","tls":"tls","insecure":0,"insecure":1}`,
		`{"add":"proxy.example","port":443,"id":"fixture","ps":"\ud800"}`,
	} {
		raw := "vmess://" + base64.StdEncoding.EncodeToString([]byte(data))
		if _, err := ParseShareURI(raw); err == nil {
			t.Error("VMess accepted ambiguous JSON input")
		}
	}
}

func TestMihomoConfigWithQuotedRootKey(t *testing.T) {
	for _, input := range []string{
		`{"proxies":[{"name":"quoted","type":"trojan","server":"proxy.example","port":443,"password":"fixture"}]}`,
		"'proxies':\n  - {name: quoted, type: trojan, server: proxy.example, port: 443, password: fixture}\n",
	} {
		profile, err := ParseSubscription([]byte(input), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Name != "quoted" {
			t.Fatalf("quoted Mihomo root key was not parsed: %+v, %v", profile.Nodes, err)
		}
	}
}

func TestSingBoxRejectsAmbiguousJSONInput(t *testing.T) {
	for _, input := range []string{
		`{"outbounds":[{"type":"trojan","tag":"x","server":"proxy.example","server_port":443,"password":"first","password":"second"}]}`,
		`{"outbounds":[{"type":"trojan","tag":"\ud800","server":"proxy.example","server_port":443,"password":"fixture"}]}`,
	} {
		if _, err := ParseSubscription([]byte(input), ir.SourceMeta{}); err == nil {
			t.Error("accepted ambiguous sing-box JSON")
		}
	}
}

func TestShareURIRejectsMalformedQueryWithoutLosingOptions(t *testing.T) {
	ssrBody := base64.RawURLEncoding.EncodeToString([]byte("example.com:443:origin:aes-256-gcm:plain:cHc/?remarks=%zz"))
	for _, raw := range []string{
		"hysteria2://password@example.com:443?insecure=1&pinSHA256=%zz",
		"ss://aes-256-gcm:password@example.com:443?plugin=%zz",
		"ssr://" + ssrBody,
		"wireguard://private@example.com:443?publickey=%zz",
	} {
		if node, err := ParseShareURI(raw); err == nil {
			t.Errorf("accepted malformed query in %q, node=%+v", raw[:strings.Index(raw, "://")], node)
		}
	}
}

func TestSSRRejectsInvalidEncodedCredentialsAndOptions(t *testing.T) {
	for _, body := range []string{
		"example.com:443:origin:aes-256-gcm:plain:!invalid",
		"example.com:443:origin:aes-256-gcm:plain:cHc/?obfsparam=!invalid",
		"example.com:443:origin:aes-256-gcm:plain:cHc/?protoparam=!invalid",
	} {
		raw := "ssr://" + base64.RawURLEncoding.EncodeToString([]byte(body))
		if _, err := ParseShareURI(raw); err == nil {
			t.Errorf("accepted invalid SSR data")
		}
	}
	body := "example.com:443:origin:aes-256-gcm:plain:cHc/?obfsparam=c2VydmVy"
	raw := "ssr://" + base64.RawURLEncoding.EncodeToString([]byte(body))
	node, err := ParseShareURI(raw)
	if err != nil || node.Password != "pw" || node.SSRObfsParam != "server" {
		t.Fatalf("valid SSR data did not round-trip: %+v, %v", node, err)
	}
}

func TestHysteriaURIKeepsColonInAuthorityAuthentication(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
	}{
		{"hysteria://user:password@example.com:443", "user:password"},
		{"hy://user:password@example.com:443?auth=override", "override"},
		{"hy://user%3Apassword@example.com:443", "user:password"},
	} {
		node, err := ParseShareURI(tc.raw)
		if err != nil || node.AuthString != tc.want {
			t.Errorf("Hysteria authentication = %q, %v, want %q", node.AuthString, err, tc.want)
		}
	}
}

func TestWireGuardErrorsDoNotExposeCredentials(t *testing.T) {
	const secret = "private-key-fixture"
	_, err := ParseShareURI("wireguard://" + secret + "@host:invalid")
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("invalid URI error exposed credentials or was absent: %v", err)
	}
}

func TestMergeProfilesCopiesCertificatePublicKeyPins(t *testing.T) {
	profiles := []ir.Profile{{Nodes: []ir.ProxyNode{{Name: "node", TLS: ir.TLSConfig{CertPublicKeySHA256: []string{"original"}}}}}}
	merged := MergeProfiles(profiles)
	profiles[0].Nodes[0].TLS.CertPublicKeySHA256[0] = "changed"
	if got := merged.Nodes[0].TLS.CertPublicKeySHA256[0]; got != "original" {
		t.Fatalf("merged profile pin changed with source: %q", got)
	}
}

func TestMergeProfilesCopiesNestedTransportSettings(t *testing.T) {
	settings := map[string]any{"headers": []any{map[string]any{"values": []any{"original"}}}}
	profiles := []ir.Profile{{Nodes: []ir.ProxyNode{{Name: "node", Transport: ir.TransportConfig{XHTTPExtra: settings}}}}}
	merged := MergeProfiles(profiles)
	settings["headers"].([]any)[0].(map[string]any)["values"].([]any)[0] = "changed"
	got := merged.Nodes[0].Transport.XHTTPExtra["headers"].([]any)[0].(map[string]any)["values"].([]any)[0]
	if got != "original" {
		t.Fatalf("merged transport setting changed with source: %v", got)
	}
}

func checkRejectedMihomoNode(t *testing.T, src, field string) {
	t.Helper()
	p, err := ParseSubscription([]byte(src), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 0 || len(p.Rejected) != 1 || !strings.Contains(p.Rejected[0].Reason, field) || len(p.Meta.Warnings) == 0 {
		t.Errorf("expected skipped %s node with diagnostic: %q, %v, %v", field, src, p.Meta.Warnings, err)
	}
}

func TestRejectInvalidPortsAcrossSubscriptionFormats(t *testing.T) {
	inputs := []string{
		`{"outbounds":[{"type":"trojan","tag":"bad","server":"proxy.example","server_port":70000}]}`,
		`{"outbounds":[{"type":"trojan","tag":"bad","server":"proxy.example","server_port":443.5}]}`,
		`{"outbounds":[{"type":"trojan","tag":"bad","server":"proxy.example"}]}`,
		`{"outbounds":[{"type":"hysteria2","tag":"bad","server":"proxy.example","server_ports":["100:bad"]}]}`,
		"proxies:\n  - {name: bad, type: trojan, server: proxy.example, port: 443.5}",
		"proxies:\n  - {name: bad, type: hysteria2, server: proxy.example, port: 443, ports: '443,6000-5000'}",
		"[Proxy]\nbad = hysteria2, proxy.example, 443, password=p, port-hopping=443;70000",
		"hysteria2://p@proxy.example:443,5000-70000#mynode",
		"hysteria2://p@proxy.example:443,5000-4000?mport=443#mynode",
		"hysteria2://p@proxy.example:443?mport=443,,444#mynode",
	}
	for _, input := range inputs {
		if strings.HasPrefix(input, "proxies:") {
			checkRejectedMihomoNode(t, input, "port")
			continue
		}
		if strings.HasPrefix(input, "{") {
			p, err := ParseSubscription([]byte(input), ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 0 || p.RejectedCount != 1 || len(p.Rejected) != 1 || !strings.Contains(p.Rejected[0].Reason, "port") {
				t.Errorf("invalid port must reject node with reason in %q: %+v %v", input, p.Rejected, err)
			}
			continue
		}
		p, err := ParseSubscription([]byte(input), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 0 || p.RejectedCount != 1 || len(p.Rejected) != 1 || p.Rejected[0].Name == "" || !strings.Contains(p.Rejected[0].Reason, "端口") {
			t.Errorf("invalid port must reject exactly one named node: %+v %v", p.Rejected, err)
		}
	}
}

func TestHysteriaPortRangesRemainSupported(t *testing.T) {
	inputs := []string{
		`{"outbounds":[{"type":"hysteria2","tag":"ok","server":"proxy.example","server_port":0,"server_ports":["443:443","5000:6000"],"tls":{"enabled":true}}]}`,
		"proxies:\n  - {name: ok, type: hysteria2, server: proxy.example, port: 0, ports: '443,5000-6000'}",
		"[Proxy]\nok = hysteria2, proxy.example, 443, password=p, port-hopping=443;5000-6000",
		"hysteria2://p@proxy.example:443,5000-6000#ok",
	}
	for _, input := range inputs {
		profile, err := ParseSubscription([]byte(input), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Ports != "443,5000-6000" {
			t.Errorf("valid port ranges were not retained in %q: %+v, %v", input, profile.Nodes, err)
		}
	}
}

func TestSingBoxWarnsWhenInvalidOutboundIsSkipped(t *testing.T) {
	body := `{"outbounds":[{"type":"trojan","tag":"bad","server":"proxy.example","server_port":65536},{"type":"trojan","tag":"good","server":"proxy.example","server_port":443}]}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Name != "good" || len(profile.Meta.Warnings) != 1 {
		t.Fatalf("invalid outbound was not reported: %+v, %v", profile, err)
	}
}

func TestSingBoxPreservesNetworkAndMultiplexOptions(t *testing.T) {
	body := `{"outbounds":[
		{"type":"shadowsocks","tag":"tcp-only","server":"proxy.example","server_port":443,
		 "network":"tcp","tcp_fast_open":true,
		 "multiplex":{"enabled":true,"protocol":"smux","max_connections":4,"min_streams":2,"max_streams":8,"padding":true}},
		{"type":"shadowsocks","tag":"both","server":"proxy.example","server_port":443,"network":["tcp","udp"]},
		{"type":"shadowsocks","tag":"udp-only","server":"proxy.example","server_port":443,"network":"udp"}
	]}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 2 || len(profile.Meta.Warnings) != 1 {
		t.Fatalf("unsupported network was not reported: %+v, %v", profile, err)
	}
	first, second := profile.Nodes[0], profile.Nodes[1]
	if !first.UDPSet || first.UDP || !first.TFO || !first.Mux.Enabled || first.Mux.Protocol != "smux" ||
		first.Mux.MaxConnections != 4 || first.Mux.MinStreams != 2 || first.Mux.MaxStreams != 8 || !first.Mux.Padding {
		t.Fatalf("TCP or multiplex settings were lost: %+v", first)
	}
	if !second.UDPSet || !second.UDP {
		t.Fatalf("dual network settings were lost: %+v", second)
	}
}

func TestSingBoxTUICPreservesHandshakeAndHeartbeat(t *testing.T) {
	body := `{"outbounds":[{"type":"tuic","tag":"test","server":"proxy.example","server_port":443,"uuid":"00000000-0000-0000-0000-000000000000","password":"test","zero_rtt_handshake":true,"heartbeat":"7s","tls":{"enabled":true}}]}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 {
		t.Fatalf("cannot parse TUIC outbound: %v", err)
	}
	node := profile.Nodes[0]
	if !node.ZeroRTTHandshake || node.Heartbeat != "7s" {
		t.Fatalf("TUIC handshake or heartbeat lost: %+v", node)
	}
}

func TestMihomoHysteriaBandwidthPreservesUnits(t *testing.T) {
	for _, tc := range []struct {
		input string
		mbps  int
		raw   string
	}{
		{"2 Gbps", 2000, ""},
		{"125 MBps", 1000, ""},
		{"1000 Kbps", 1, ""},
		{"640 KBps", 0, "640 KBps"},
		{"500 Kbps", 0, "500 Kbps"},
	} {
		body := "proxies:\n  - {name: node, type: hysteria2, server: proxy.example, port: 443, password: test, up: \"" + tc.input + "\"}\n"
		profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 {
			t.Fatalf("parse %q: %v", tc.input, err)
		}
		got := profile.Nodes[0]
		if got.UpMbps != tc.mbps || got.UpBandwidth != tc.raw {
			t.Errorf("bandwidth %q parsed as %d Mbps / %q", tc.input, got.UpMbps, got.UpBandwidth)
		}
	}
}

func TestSingBoxPreservesTLSForProtocolsThatRequireIt(t *testing.T) {
	for _, proto := range []string{"hysteria", "hysteria2", "tuic", "anytls"} {
		t.Run(proto, func(t *testing.T) {
			outbound := map[string]any{
				"type": proto, "tag": "node", "server": "proxy.example", "server_port": 443,
			}
			for _, tls := range []map[string]any{
				nil, {"enabled": false}, {"enabled": "invalid"},
			} {
				outbound["tls"] = tls
				if _, ok := singboxOutboundToNode(outbound); ok {
					t.Errorf("accepted incomplete or disabled TLS: %#v", tls)
				}
			}
			outbound["tls"] = map[string]any{"server_name": "tls.example", "certificate_public_key_sha256": []any{"test-pin"}}
			node, ok := singboxOutboundToNode(outbound)
			if !ok || !node.TLS.Enabled || node.TLS.SNI != "tls.example" || len(node.TLS.CertPublicKeySHA256) != 1 {
				t.Fatalf("TLS settings not preserved: %+v, valid %v", node.TLS, ok)
			}
		})
	}
}

func TestSingBoxDisabledUTLSDoesNotEnableClientFingerprint(t *testing.T) {
	for _, tc := range []struct {
		name        string
		utls        string
		fingerprint string
	}{
		{"disabled", `{"enabled":false,"fingerprint":"chrome"}`, ""},
		{"default", `{"fingerprint":"chrome"}`, ""},
		{"enabled", `{"enabled":true,"fingerprint":"chrome"}`, "chrome"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"outbounds":[{"type":"trojan","tag":"test","server":"proxy.example","server_port":443,"password":"test","tls":{"enabled":true,"utls":` + tc.utls + `}}]}`
			profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
			if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].TLS.ClientFingerprint != tc.fingerprint {
				t.Fatalf("unexpected uTLS fingerprint: %+v, %v", profile.Nodes, err)
			}
		})
	}
}

func TestSingBoxPreservesTLSCertificatePublicKeyPins(t *testing.T) {
	body := `{"outbounds":[{"type":"trojan","tag":"tls","server":"proxy.example","server_port":443,"password":"test","tls":{"enabled":true,"insecure":true,"certificate_public_key_sha256":["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa="]}}]}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 || len(profile.Nodes[0].TLS.CertPublicKeySHA256) != 1 || profile.Nodes[0].TLS.CertPublicKeySHA256[0] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa=" {
		t.Fatalf("sing-box public-key pin was lost: %+v, %v", profile.Nodes, err)
	}
}

func TestSingBoxHysteriaPreservesStringBandwidth(t *testing.T) {
	body := `{"outbounds":[{"type":"hysteria","tag":"legacy","server":"proxy.example","server_port":443,"up":"640 KBps","up_mbps":10,"down":"2 Gbps","down_mbps":50,"tls":{"enabled":true}}]}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 {
		t.Fatalf("cannot parse Hysteria outbound: %v", err)
	}
	node := profile.Nodes[0]
	if node.UpBandwidth != "640 KBps" || node.UpMbps != 0 || node.DownMbps != 2000 || node.DownBandwidth != "" {
		t.Fatalf("Hysteria bandwidth was changed: %+v", node)
	}
}

func TestMihomoWebsocketHostHeaderIsCaseInsensitive(t *testing.T) {
	for _, key := range []string{"Host", "host", "hOsT"} {
		body := "proxies:\n  - name: ws\n    type: vless\n    server: proxy.example\n    port: 443\n    uuid: 00000000-0000-0000-0000-000000000000\n    network: ws\n    ws-opts:\n      headers:\n        " + key + ": front.example\n"
		profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Transport.Host != "front.example" {
			t.Fatalf("header %q lost: %+v, %v", key, profile.Nodes, err)
		}
	}
}

func TestSingBoxWireGuardPeerCanOmitAddressAndPort(t *testing.T) {
	body := `{"endpoints":[{"type":"wireguard","tag":"wg","private_key":"key","peers":[{"public_key":"key","allowed_ips":["10.0.0.0/8"]}]}]}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 || len(profile.Nodes[0].Peers) != 1 {
		t.Fatalf("WireGuard endpoint was not parsed: %+v, %v", profile, err)
	}
}

func TestWireGuardRejectsInvalidReservedBytes(t *testing.T) {
	inputs := []string{
		"proxies:\n  - {name: wg, type: wireguard, server: proxy.example, port: 1234, reserved: [256, 2, 3]}",
		"proxies:\n  - {name: wg, type: wireguard, peers: [{server: proxy.example, port: 1234, reserved: [-1, 2, 3]}]}",
		`{"endpoints":[{"type":"wireguard","tag":"wg","peers":[{"address":"proxy.example","port":1234,"reserved":[1.5,2,3]}]}]}`,
	}
	for _, input := range inputs {
		if strings.HasPrefix(input, "proxies:") {
			checkRejectedMihomoNode(t, input, "reserved")
			continue
		}
		profile, err := ParseSubscription([]byte(input), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 0 || profile.RejectedCount != 1 || len(profile.Rejected) != 1 || !strings.Contains(profile.Rejected[0].Reason, "reserved") {
			t.Errorf("invalid reserved bytes should reject the node with a field-level reason in %q: %+v %v", input, profile, err)
		}
	}
}

func TestURINameContainingYAMLKey(t *testing.T) {
	profile, err := ParseSubscription([]byte("vless://id@proxy.example:443#dns:Example"), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Name != "dns:Example" {
		t.Fatalf("URI was not parsed: %+v, %v", profile, err)
	}
}

func TestMihomoFlowStyleDetection(t *testing.T) {
	body := `{proxies: [{name: node, type: http, server: example.com, port: 443}]}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 || profile.Meta.Format != "mihomo" {
		t.Fatalf("flow-style YAML was not parsed: %+v, %v", profile, err)
	}
}

func TestSurgeSectionWhitespace(t *testing.T) {
	profile, err := ParseSubscription([]byte("[ Proxy ]\nnode = http, example.com, 443"), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Name != "node" {
		t.Fatalf("Surge section was not parsed: %+v, %v", profile, err)
	}
}

func TestMihomoRejectsInvalidPorts(t *testing.T) {
	for _, body := range []string{
		"proxies:\n  - {name: bad, type: ss, server: example.com, port: 65536}",
		"proxies:\n  - {name: bad, type: ss, server: example.com, port: -1}",
		"proxies:\n  - {name: bad, type: wireguard, peers: [{server: example.com, port: 65536}]}",
		"proxies:\n  - {name: bad, type: wireguard, server: example.com}",
	} {
		checkRejectedMihomoNode(t, body, "port")
	}
}

func TestTrafficCountersDoNotOverflow(t *testing.T) {
	used, _, _, ok := ParseUserinfo("upload=9223372036854775807; download=1")
	if !ok || used != math.MaxInt64 {
		t.Fatalf("unexpected traffic counter: %d, %v", used, ok)
	}
	for _, value := range []string{"NaN", "+Inf", "9223372036854775808"} {
		if _, _, _, ok := ParseUserinfo("total=" + value); ok {
			t.Errorf("accepted invalid traffic value %q", value)
		}
	}
	merged := MergeProfiles([]ir.Profile{
		{Meta: ir.SourceMeta{HasTrafficInfo: true, UsedBytes: math.MaxInt64, TotalBytes: math.MaxInt64}},
		{Meta: ir.SourceMeta{HasTrafficInfo: true, UsedBytes: 1, TotalBytes: 1}},
	})
	if merged.Meta.UsedBytes != math.MaxInt64 || merged.Meta.TotalBytes != math.MaxInt64 {
		t.Fatalf("merged counters overflowed: %+v", merged.Meta)
	}
}

func TestSurgeProxyALPNLists(t *testing.T) {
	for _, fields := range []string{
		`"sample",alpn="h3, h3-29",sni=tls.example`,
		`password=sample,ALPN=h3, h3-29,sni=tls.example`,
		`alpn=h3,h3-29,"sample",sni=tls.example`,
		`alpn=h3,h3-29,sample,sni=tls.example`,
	} {
		n, _, err := parseSurgeProxyLine("QA = TUIC, node.example, 443," + fields)
		if err != nil || strings.Join(n.TLS.ALPN, ",") != "h3,h3-29" || n.TLS.SNI != "tls.example" || n.Password != "sample" {
			t.Errorf("ALPN list or adjacent fields lost: %q, %v", fields, err)
		}
	}
}

func TestSurgeALPNBeforePositionalFields(t *testing.T) {
	const uuid = "11111111-1111-1111-1111-111111111111"
	for _, tc := range []struct{ typ, fields, alpn, password, uuid, username string }{
		{"TUIC", "alpn=h3,sample,uuid=" + uuid, "h3", "sample", uuid, ""},
		{"Hysteria2", "alpn=h3,h2", "h3", "h2", "", ""},
		{"trojan", "alpn=h2,http/1.1,sample", "h2,http/1.1", "sample", "", ""},
		{"VLESS", "alpn=h2," + uuid, "h2", "", uuid, ""},
		{"https", "alpn=h2,http/1.1,user,sample", "h2,http/1.1", "sample", "", "user"},
		{"trojan", "alpn=custom1,custom2,password=sample", "custom1,custom2", "sample", "", ""},
		{"trojan", `alpn="custom1,custom2",sample`, "custom1,custom2", "sample", "", ""},
	} {
		n, _, err := parseSurgeProxyLine("QA = " + tc.typ + ",node.example,443," + tc.fields)
		if err != nil || strings.Join(n.TLS.ALPN, ",") != tc.alpn || n.Password != tc.password || n.UUID != tc.uuid || n.Username != tc.username {
			t.Errorf("%s: ALPN or positional fields lost for %q: %v", tc.typ, tc.fields, err)
		}
	}
}

func TestSurgeTLSNativeProtocolsHaveNoImplicitTransport(t *testing.T) {
	for _, proto := range []string{"hysteria2", "tuic", "anytls", "trojan"} {
		n, _, err := parseSurgeProxyLine("Node = " + proto + ", proxy.example, 443, password=fixture")
		expected := ""
		if proto == "trojan" {
			expected = "tcp"
		}
		if err != nil || n.Transport.Network != expected {
			t.Errorf("%s transport = %q, %v, want %q", proto, n.Transport.Network, err, expected)
		}
	}
}

func TestAnyTLSHasNoImplicitTransportAcrossSourceFormats(t *testing.T) {
	for _, source := range []string{
		"proxies:\n- {name: fixture, type: anytls, server: example.test, port: 443, password: fixture}",
		`{"outbounds":[{"type":"anytls","tag":"fixture","server":"example.test","server_port":443,"password":"fixture","tls":{"enabled":true}}]}`,
		"[Proxy]\nfixture = anytls, example.test, 443, password=fixture",
	} {
		p, err := ParseSubscription([]byte(source), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Transport.Network != "" {
			t.Errorf("AnyTLS transport did not stay unset for %s: %+v, %v", p.Meta.Format, p.Nodes, err)
		}
	}
}

func TestTUICV4TokenSources(t *testing.T) {
	for _, input := range []string{`{"outbounds":[{"type":"tuic","tag":"test","server":"proxy.example","server_port":443,"token":"fixture","tls":{"enabled":true}}]}`, `tuic://proxy.example:443?token=fixture#test`} {
		profile, err := ParseSubscription([]byte(input), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Token != "fixture" {
			t.Errorf("TUIC v4 token not preserved: %v", err)
		}
	}
}

func TestMihomoNamedDNSFragment(t *testing.T) {
	for _, fragment := range []string{"My Node", "My%20Node", "  My Node ", "My Node&h3=true"} {
		srv, ok := ParseDNSServerString("https://dns.example/dns-query#" + fragment)
		if !ok || srv.DetourTag != "My Node" {
			t.Errorf("fragment %q: detour=%q ok=%t", fragment, srv.DetourTag, ok)
		}
	}
	for _, invalid := range []string{"dns invalid#name", "https://dns.example/a b#tag", "1.1.1.1#A%0aB", "1.1.1.1#A\tB", "1.1.1.1#%xx"} {
		if _, ok := ParseDNSServerString(invalid); ok {
			t.Errorf("invalid resolver accepted: %q", invalid)
		}
	}
	for _, raw := range []string{"https://doh.pub/dns-query#DNSGRP", "192.0.2.1#DNSGRP", "dns.example:53#DNSGRP"} {
		srv, ok := ParseDNSServerString(raw)
		if !ok || srv.DetourTag != "DNSGRP" {
			t.Errorf("lost group for %s", raw)
		}
	}
}

func TestLegacyVMessTransportAliases(t *testing.T) {
	for _, tc := range []struct{ net, header, want string }{{"raw", "none", "tcp"}, {"none", "none", "tcp"}, {"none", "http", "http"}} {
		raw := `{"add":"node.example","port":"443","id":"11111111-1111-1111-1111-111111111111","net":"` + tc.net + `","type":"` + tc.header + `"}`
		n, err := ParseShareURI("vmess://" + base64.StdEncoding.EncodeToString([]byte(raw)))
		if err != nil || n.Transport.Network != tc.want {
			t.Errorf("%s/%s: %s %v", tc.net, tc.header, n.Transport.Network, err)
		}
		if ok, why := ir.SupportsNode(ir.TargetClash, n); !ok {
			t.Error(why)
		}
	}
}

func TestLoonHysteria2Parameters(t *testing.T) {
	const prefix = `hy = Hysteria2,hy.example,443,"sample",server-ports="443,8443-8450",hop-interval=45,download-bandwidth=100,up-mbps=12,`
	const digest = "0000000000000000000000000000000000000000000000000000000000000000"
	for _, key := range []string{"salamander-password", "obfs-password"} {
		n, _, err := parseSurgeProxyLine(prefix + key + "=test,tls-cert-sha256=" + digest)
		if err != nil || n.Obfs != "salamander" || n.ObfsPassword != "test" || n.HopIntervalSeconds != 45 || n.DownMbps != 100 || n.UpMbps != 12 || n.TLS.CertFingerprintSHA256 != digest {
			t.Errorf("lost parameters with %s: %v", key, err)
		}
	}
	n, _, err := parseSurgeProxyLine(prefix + "tls-cert-sha256=" + digest + ",tls-pubkey-sha256=" + digest)
	if err != nil || n.TLS.CertFingerprintSHA256 != "" || len(n.TLS.CertPublicKeySHA256) != 1 || n.TLS.CertPublicKeySHA256[0] != "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" {
		t.Errorf("public key pin must take precedence and use base64: %v", err)
	}
	for _, bad := range []string{"tls-pubkey-sha256=invalid", "tls-cert-sha256=short", "hop-interval=-1", "download-bandwidth=-3"} {
		if _, _, err := parseSurgeProxyLine(prefix + bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestSurgeALPNAfterPassword(t *testing.T) {
	const uuid = "11111111-1111-1111-1111-111111111111"
	for _, fields := range []string{
		`Hysteria2,hy.example,443,"sample",sni=hy.example,alpn=h3,h3-29`,
		`Hysteria2,hy.example,443,"sample",sni=hy.example,alpn="h3,h3-29"`,
		`Hysteria2,hy.example,443,password=sample,sni=hy.example,alpn=h3,h3-29`,
		`TUIC,hy.example,443,"sample",uuid=` + uuid + `,alpn=h3,h3-29,sni=hy.example`,
		`TUIC,hy.example,443,"sample",alpn=h3,h3-29,uuid=` + uuid + `,sni=hy.example`,
	} {
		n, _, err := parseSurgeProxyLine("QA = " + fields)
		if err != nil || n.Password != "sample" || strings.Join(n.TLS.ALPN, ",") != "h3,h3-29" || n.TLS.SNI != "hy.example" || (n.Protocol == ir.ProtoTUIC && n.UUID != uuid) {
			t.Errorf("lost ALPN or credentials in %q: %v, %v", fields, n.TLS.ALPN, err)
		}
	}
}

func TestSnellPositionalPSK(t *testing.T) {
	for _, field := range []string{`"test,key"`, `psk="test,key"`} {
		n, _, err := parseSurgeProxyLine("S = Snell,server.example,443," + field + ",version=4")
		if err != nil || n.Password != "test,key" || n.SnellVersion != 4 {
			t.Errorf("lost Snell PSK: %v", err)
		}
	}
}

func TestSingBoxDNSUniqueBudget(t *testing.T) {
	for _, tc := range []struct{ count, unique int }{
		{256, 256}, {257, 257}, {256, 1}, {257, 1}, {300, 1}, {300, 256},
	} {
		var servers []string
		for i := 0; i < tc.count; i++ {
			port := 53 + i%tc.unique
			servers = append(servers, `{"tag":"r`+strconv.Itoa(i)+`","type":"udp","server":"192.0.2.1","server_port":`+strconv.Itoa(port)+`}`)
		}
		last := "r" + strconv.Itoa(tc.count-1)
		body := `{"outbounds":[],"dns":{"servers":[` + strings.Join(servers, ",") + `],"final":"` + last + `","rules":[{"domain":"a.example","server":"` + last + `"}]}}`
		p, err := ParseSubscription([]byte(body), ir.SourceMeta{})
		if tc.unique > maxDNSServers {
			if !errors.Is(err, errTooManyDNSServers) {
				t.Errorf("missing error for %d distinct servers: %v", tc.unique, err)
			}
			continue
		}
		d := p.DNS
		if err != nil || len(d.DirectServers)+len(d.RemoteServers) != tc.unique || d.FinalServer == nil || len(d.Policies) != 1 ||
			len(d.Policies[0].Servers) != 1 || d.Policies[0].Servers[0] != *d.FinalServer || len(p.Meta.Warnings) > 0 {
			t.Errorf("%d/%d servers: final or rule lost, warnings=%v err=%v", tc.unique, tc.count, p.Meta.Warnings, err)
		}
	}
	const malformed = `{"outbounds":[],"dns":{"servers":[{"type":"udp","server":"192.0.2.1","server":"192.0.2.2"}]}}`
	if _, err := ParseSubscription([]byte(malformed), ir.SourceMeta{}); err == nil {
		t.Error("duplicate JSON key accepted")
	}
}
