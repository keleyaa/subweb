package engine

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"go.yaml.in/yaml/v3"
)

func TestSingBoxFiltersShadowsocksTLS(t *testing.T) {
	e := dnsFixtureEngine(`proxies:
  - {name: plain, type: ss, server: ss.example, port: 443, cipher: aes-256-gcm, password: pw}
  - {name: tls, type: ss, server: tls.example, port: 443, cipher: aes-256-gcm, password: pw, tls: true}
  - {name: ech, type: ss, server: ech.example, port: 443, cipher: aes-256-gcm, password: pw, ech-opts: {enable: true, config: AQID}}
`)
	o := dnsOptions(ir.TargetSingBox)
	o.NodeListOnly = true
	out, err := e.Convert(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct{ Outbounds []map[string]any }
	if json.Unmarshal(out.Body, &cfg) != nil || len(cfg.Outbounds) != 1 || cfg.Outbounds[0]["tag"] != "plain" || cfg.Outbounds[0]["tls"] != nil {
		t.Fatalf("unexpected SS output: %s", out.Body)
	}
	diag, err := e.Inspect(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	var report inspect.Report
	if json.Unmarshal(diag.Body, &report) != nil || len(report.FilteredNodes) != 2 || report.ECHInputNodes != 1 || report.ECHOutputNodes != 0 || report.OutputNodes != 1 {
		t.Fatalf("unexpected SS diagnostics: %s", diag.Body)
	}
	for _, filtered := range report.FilteredNodes {
		if !strings.Contains(filtered.Reason, "TLS") {
			t.Error(filtered)
		}
	}
}

func TestShareListFiltersInvalidServer(t *testing.T) {
	e := dnsFixtureEngine(`proxies:
  - {name: invalid, type: ss, server: "x.example\ny.example", port: 443, cipher: aes-256-gcm, password: pw}
  - {name: valid, type: ss, server: good.example, port: 443, cipher: aes-256-gcm, password: pw}
`)
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetQuan} {
		o := dnsOptions(target)
		out, err := e.Convert(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(string(out.Body))
		lines := string(raw)
		if target == ir.TargetShadowrocket {
			header, rest, found := strings.Cut(lines, "\n")
			if !found || !strings.HasPrefix(header, "STATUS=") {
				t.Fatalf("missing status: %s", lines)
			}
			lines = rest
		}
		if err != nil || strings.Count(lines, "\n") != 1 || !strings.Contains(lines, "@good.example:443") {
			t.Errorf("%s: %q %v", target, raw, err)
		}
		diag, err := e.Inspect(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		var report inspect.Report
		if json.Unmarshal(diag.Body, &report) != nil || len(report.FilteredNodes) != 1 || report.FilteredNodes[0].Reason == "" {
			t.Errorf("%s: %s", target, diag.Body)
		}
	}
}

func TestMihomoFamilyPinsTUICAndBandwidth(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	src := `proxies:
  - {name: t, type: trojan, server: t.example, port: 443, password: pw, server-cert-fingerprint: "` + pin + `"}
  - {name: vm, type: vmess, server: v.example, port: 443, uuid: 11111111-1111-1111-1111-111111111111, tls: true, fingerprint: "` + pin + `"}
  - {name: v4, type: tuic, server: a.example, port: 443, token: sample}
  - {name: v5, type: tuic, server: b.example, port: 443, uuid: 11111111-1111-1111-1111-111111111111, password: sample}
`
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		o := dnsOptions(target)
		o.NodeListOnly = true
		out, err := dnsFixtureEngine(src).Convert(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct{ Proxies []map[string]any }
		if err := yaml.Unmarshal(out.Body, &cfg); err != nil || len(cfg.Proxies) != 4 {
			t.Fatalf("%s: %s %v", target, out.Body, err)
		}
		p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 4 {
			t.Fatal("readback failed")
		}
		key, other := "fingerprint", "server-cert-fingerprint"
		if target == ir.TargetStash {
			key, other = other, key
		}
		for i, n := range cfg.Proxies[:2] {
			if n[key] != pin || n[other] != nil || p.Nodes[i].TLS.CertFingerprintSHA256 != pin {
				t.Errorf("%s: bad pin: %v", target, n)
			}
		}
		for i, n := range cfg.Proxies[2:] {
			if target == ir.TargetStash && n["version"] != i+4 || target == ir.TargetClash && n["version"] != nil {
				t.Errorf("%s: version: %v", target, n)
			}
		}
		o.SourceURLs = []string{"hysteria://h.example:443?auth=test#hy1"}
		hy, err := New(nil, nil).Convert(t.Context(), o)
		if err != nil || yaml.Unmarshal(hy.Body, &cfg) != nil || len(cfg.Proxies) != 1 || cfg.Proxies[0]["up"] != "10" || cfg.Proxies[0]["down"] != "50" {
			t.Errorf("%s bandwidth defaults: %v %s", target, err, hy.Body)
		}
	}
}

func TestMihomoHoppingFirstPort(t *testing.T) {
	for _, proto := range []string{"trojan", "hysteria", "hysteria2"} {
		src := "proxies:\n  - {name: node, type: " + proto + ", port: 0, ports: '443-448,5000', server: n.example, password: pw, auth-str: pw}\n"
		p, err := parser.ParseSubscription([]byte(src), ir.SourceMeta{})
		if proto == "trojan" {
			if err != nil || len(p.Nodes) != 0 || len(p.Rejected) != 1 || !strings.Contains(p.Rejected[0].Reason, "port") {
				t.Error("accepted zero port")
			}
			continue
		}
		if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Port != 443 {
			t.Fatalf("bad first port: %+v %v", p.Nodes, err)
		}
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetMixed, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetShadowrocket, ir.TargetSurge6, ir.TargetSurfboard, ir.TargetLoon} {
			if ok, _ := ir.SupportsProtocol(target, p.Nodes[0].Protocol); !ok {
				continue
			}
			o := dnsOptions(target)
			o.NodeListOnly = true
			out, err := dnsFixtureEngine(src).Convert(t.Context(), o)
			if err != nil {
				t.Fatalf("%s %s: %v", target, proto, err)
			}
			body := out.Body
			if ir.IsTextTarget(target) {
				body = append([]byte("[Proxy]\n"), body...)
			}
			round, err := parser.ParseSubscription(body, ir.SourceMeta{})
			if err != nil || len(round.Nodes) != 1 || round.Nodes[0].Port != 443 {
				t.Errorf("%s %s: %s %v", target, proto, body, err)
			}
		}
	}
}

func TestMihomoFiltersIndividualTUICAndPluginOptions(t *testing.T) {
	const tuic = `{"type":"tuic","tag":"TAG","server":"n.example","server_port":443,"uuid":"11111111-1111-1111-1111-111111111111","password":"pw","heartbeat":"RATE","tls":{"enabled":true}}`
	const ss = `{"type":"shadowsocks","tag":"TAG","server":"ss.example","server_port":443,"method":"aes-128-gcm","password":"pw","plugin":"obfs-local","plugin_opts":"obfs=tls;obfs-host=cdn.example;OPT"}`
	var nodes []string
	for _, value := range []string{"2s", "500us", "-100", "bad", "-5s", "0"} {
		nodes = append(nodes, strings.NewReplacer("TAG", "tuic-"+value, "RATE", value).Replace(tuic))
	}
	nodes = append(nodes, strings.NewReplacer("TAG", "local", "OPT", "fast-open").Replace(ss), strings.NewReplacer("TAG", "other", "OPT", "obfs-uri=/custom").Replace(ss))
	e := dnsFixtureEngine(`{"outbounds":[` + strings.Join(nodes, ",") + `]}`)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		o := dnsOptions(target)
		o.NodeListOnly = true
		out, err := e.Convert(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		body := string(out.Body)
		if !strings.Contains(body, "heartbeat-interval: 2000") || !strings.Contains(body, "cdn.example") || strings.Contains(body, "sip003:") || strings.Contains(body, "/custom") {
			t.Errorf("%s: %s", target, body)
		}
		diag, err := e.Inspect(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		var rep inspect.Report
		if json.Unmarshal(diag.Body, &rep) != nil || rep.OutputNodes != 2 || len(rep.FilteredNodes) != 6 || !strings.Contains(strings.Join(rep.Warnings, " "), "SIP003") {
			t.Errorf("%s: %s", target, diag.Body)
		}
	}
}

func TestWireGuardReservedEncoding(t *testing.T) {
	for _, src := range []string{
		"wg://" + wgPrivate + "@wg.example:51820?publickey=" + wgPublic + "&address=10.0.0.1&reserved=AQID#n",
		"wireguard://" + wgPrivate + "@wg.example:51820?publickey=" + wgPublic + "&address=10.0.0.1&reserved=1,2,3#n",
		"proxies:\n  - {name: n, type: wireguard, server: wg.example, port: 51820, private-key: " + wgPrivate + ", public-key: " + wgPublic + ", ip: 10.0.0.1, reserved: AQID}\n",
		`{"endpoints":[{"type":"wireguard","tag":"n","private_key":"` + wgPrivate + `","address":["10.0.0.1/32"],"peers":[{"address":"wg.example","port":51820,"public_key":"` + wgPublic + `","allowed_ips":["0.0.0.0/0"],"reserved":"AQID"}]}]}`,
	} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
			o := dnsOptions(target)
			o.NodeListOnly = true
			out, err := dnsFixtureEngine(src).Convert(t.Context(), o)
			if err != nil {
				t.Errorf("%s: %v", target, err)
				continue
			}
			p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 || string(p.Nodes[0].Reserved) != "\x01\x02\x03" {
				t.Errorf("%s: %v %s", target, err, out.Body)
			}
		}
	}
	for _, value := range []string{"", "bad", "12345", "1,2", "1,2,3,4", "1,2,256", "AA=="} {
		if _, err := parser.ParseShareURI("wg://private@wg.example:51820?reserved=" + value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
	for _, value := range []string{"12345", "bad", "[1, 2]", "[1, 2, 3, 4]", "true"} {
		src := "proxies:\n  - {name: wg, type: wireguard, server: wg.example, port: 51820, reserved: " + value + "}\n"
		if p, err := parser.ParseSubscription([]byte(src), ir.SourceMeta{}); err != nil || len(p.Nodes) != 0 || len(p.Rejected) != 1 || !strings.Contains(p.Rejected[0].Reason, "reserved") {
			t.Errorf("accepted YAML reserved %q", value)
		}
	}
}

func TestClashRShadowsocksPlugins(t *testing.T) {
	const src = `proxies:
  - {name: unsupported, type: ss, server: n.example, port: 443, password: pw, cipher: aes-128-gcm, plugin: shadow-tls}
  - {name: another, type: ss, server: n.example, port: 444, password: pw, cipher: aes-128-gcm, plugin: restls}
  - {name: obfs, type: ss, server: n.example, port: 445, password: pw, cipher: aes-128-gcm, plugin: obfs, plugin-opts: {mode: tls, host: cdn.example}}
  - {name: v2, type: ss, server: n.example, port: 446, password: pw, cipher: aes-128-gcm, plugin: v2ray-plugin, plugin-opts: {mode: websocket, host: cdn.example}}
`
	o := dnsOptions(ir.TargetClashR)
	o.NodeListOnly = true
	e := dnsFixtureEngine(src)
	out, err := e.Convert(t.Context(), o)
	body := string(out.Body)
	if err != nil || strings.Contains(body, "shadow-tls") || strings.Contains(body, "restls") || !strings.Contains(body, "plugin: obfs") || !strings.Contains(body, "plugin: v2ray-plugin") {
		t.Errorf("plugins: %s %v", body, err)
	}
	diag, err := e.Inspect(t.Context(), o)
	var report inspect.Report
	if err != nil || json.Unmarshal(diag.Body, &report) != nil || report.OutputNodes != 2 || len(report.FilteredNodes) != 2 {
		t.Errorf("filter: %v %s", err, diag.Body)
	}
}

func TestSingBoxHTTPTransportRoundTrip(t *testing.T) {
	for _, src := range []string{
		`proxies:
  - name: p
    type: vmess
    server: n.example
    port: 443
    uuid: 11111111-1111-1111-1111-111111111111
    network: http
    http-opts:
      method: POST
      headers:
        Host: [" a.example ", "", "b.example"]
        X-Test: ["test"]
`,
		`{"outbounds":[{"type":"vmess","tag":"p","server":"n.example","server_port":443,"uuid":"11111111-1111-1111-1111-111111111111","transport":{"type":"http","method":"POST","host":[" a.example ","","b.example"],"headers":{"X-Test":"test"}}}]}`,
	} {
		o := dnsOptions(ir.TargetSingBox)
		o.NodeListOnly = true
		out, err := dnsFixtureEngine(src).Convert(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 {
			t.Fatalf("round trip: %v %s", err, out.Body)
		}
		tr := p.Nodes[0].Transport
		if tr.HTTPMethod != "POST" || tr.Host != "a.example,b.example" || tr.Headers["X-Test"] != "test" || tr.Headers["Host"] != "" {
			t.Errorf("transport: %+v", tr)
		}
	}
}
