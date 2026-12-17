package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestSurgePortHoppingAndIntervalRoundTrip(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	e := dnsFixtureEngine(`proxies:
  - {name: hy, type: hysteria2, server: hy.example, port: 443, ports: "443,5000-6000", hop-interval: 22, password: test, sni: s.example, fingerprint: "` + pin + `"}
`)
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurfboard} {
		out, err := e.Convert(t.Context(), dnsOptions(target))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out.Body), `port-hopping="443;5000-6000", port-hopping-interval=22`) {
			t.Errorf("%s: missing hopping: %s", target, out.Body)
		}
		p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 {
			t.Fatalf("%s: %v", target, err)
		}
		n := p.Nodes[0]
		if n.Ports != "443,5000-6000" || n.HopIntervalSeconds != 22 || n.TLS.SNI != "s.example" || n.TLS.CertFingerprintSHA256 != pin {
			t.Errorf("%s lost fields: %+v", target, n)
		}
		for _, bad := range []string{"1=2", "1;2", "0", "1,65536", "1-0", "1,,2", "1,+2", "1\n"} {
			n.Ports = bad
			if ir.TextNodeFieldIncompatibility(target, n) == "" {
				t.Errorf("%s accepted %q", target, bad)
			}
		}
	}
}

func TestSurgeWebSocketHeaders(t *testing.T) {
	for _, tc := range []struct{ value, host, ua string }{
		{"Host:cdn.example", "cdn.example", ""},
		{"hOsT:cdn.example|User-Agent:Test:1|:ignored", "cdn.example", "Test:1"},
		{"User-Agent:Test", "", "Test"},
	} {
		src := "[Proxy]\nn = vmess, node.example, 443, username=11111111-1111-1111-1111-111111111111, ws=true, ws-headers=" + tc.value + "\n"
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
			o := dnsOptions(target)
			o.NodeListOnly = true
			out, err := dnsFixtureEngine(src).Convert(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 {
				t.Fatalf("%s: %v", target, err)
			}
			tr := p.Nodes[0].Transport
			if tr.Host != tc.host || tr.Headers["User-Agent"] != tc.ua || tr.Headers[""] != "" {
				t.Errorf("%s %s: %+v", target, tc.value, tr)
			}
		}
	}
}

func TestTargetPortRuleSpelling(t *testing.T) {
	f := stubFetcher{"[custom]\ncustom_proxy_group=Proxy`select`.*\nruleset=Proxy,[]DST-PORT,23456\nruleset=Proxy,[]DEST-PORT,34567\nruleset=Proxy,[]FINAL\n"}
	e := New(f, ruleset.New(f, 8, 1<<20, 0))
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX, ir.TargetClash, ir.TargetSingBox} {
		o := ir.ConversionOptions{Target: target, ConfigURL: "https://config.example/rules.ini", SourceURLs: []string{"trojan://pw@proxy.example:443#Example"}}
		out, err := e.Convert(t.Context(), o)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		body := string(out.Body)
		for _, port := range []string{"23456", "34567"} {
			want := "DEST-PORT," + port + ",Proxy"
			switch target {
			case ir.TargetClash:
				want = "DST-PORT," + port + ",Proxy"
			case ir.TargetSingBox:
				want = port
			case ir.TargetQuanX:
				diag, err := e.Inspect(t.Context(), o)
				if err != nil || !strings.Contains(string(diag.Body), "DST-PORT") || strings.Contains(body, port) {
					t.Errorf("QuanX port rule or warning: %s %v", diag.Body, err)
				}
				continue
			}
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %q", target, want)
			}
		}
	}
}

func TestVMessTextMethodsAndAEAD(t *testing.T) {
	for _, tc := range []struct{ cipher, quan string }{{"auto", "chacha20-poly1305"}, {"aes-128-gcm", "aes-128-gcm"}, {"chacha20-ietf-poly1305", "chacha20-poly1305"}, {"none", "none"}} {
		for _, aid := range []string{"0", "16"} {
			e := dnsFixtureEngine("proxies:\n  - {name: vm, type: vmess, server: vm.example, port: 443, uuid: 11111111-1111-1111-1111-111111111111, alterId: " + aid + ", cipher: " + tc.cipher + "}\n")
			for _, target := range []ir.Target{ir.TargetSurge4, ir.TargetSurge6, ir.TargetSurfboard, ir.TargetQuanX} {
				out, err := e.Convert(t.Context(), dnsOptions(target))
				if err != nil {
					t.Fatalf("%s: %v", target, err)
				}
				body := string(out.Body)
				if target == ir.TargetQuanX {
					if !strings.Contains(body, "method="+tc.quan+",") || strings.Contains(body, "aead=false") != (aid != "0") {
						t.Errorf("QuanX %s/%s: %s", tc.cipher, aid, body)
					}
					continue
				}
				if !strings.Contains(body, "encrypt-method="+tc.cipher) || !strings.Contains(body, "vmess-aead=") || strings.Contains(body, "vmess-aead=true") != (aid == "0") {
					t.Errorf("%s %s/%s: %s", target, tc.cipher, aid, body)
				}
				p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
				if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Cipher != tc.cipher || (p.Nodes[0].AlterID == 0) != (aid == "0") {
					t.Errorf("%s: %v %v", target, err, p.Nodes)
				}
			}
		}
	}
}

func TestSnellObfsRoundTrip(t *testing.T) {
	for _, mode := range []string{"http", "tls"} {
		src := "[Proxy]\ns = snell, n.example, 443, psk=test, version=4, obfs=" + mode + ", obfs-host=cdn.example\n"
		for _, yamlTarget := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			cfg, err := dnsFixtureEngine(src).Convert(t.Context(), dnsOptions(yamlTarget))
			if err != nil {
				t.Fatal(err)
			}
			for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard} {
				out, err := dnsFixtureEngine(string(cfg.Body)).Convert(t.Context(), dnsOptions(target))
				if err != nil {
					t.Fatal(err)
				}
				p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
				if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Plugin != mode || p.Nodes[0].ObfsHost() != "cdn.example" {
					t.Errorf("%s -> %s: %v %+v", yamlTarget, target, err, p.Nodes)
				}
				n := ir.ProxyNode{Protocol: ir.ProtoSnell, Password: "test", Plugin: "bogus", SnellVersion: 4}
				if ok, _ := ir.SupportsNode(target, n); ok {
					t.Error("accepted invalid Snell mode")
				}
				n.Plugin = mode
				n.PluginOpts = map[string]any{"host": "a#b"}
				if ir.TextNodeFieldIncompatibility(target, n) == "" {
					t.Error("accepted bad obfuscation host")
				}
			}
		}
	}
	for _, v := range []int{5, 6, 7} {
		if ok, _ := ir.SupportsNode(ir.TargetSurfboard, ir.ProxyNode{Protocol: ir.ProtoSnell, Plugin: "tls", SnellVersion: v, Password: "abcdefghijkl"}); ok {
			t.Errorf("accepted Snell v%d with tls obfs", v)
		}
	}
}

func TestINIUnderlyingProxy(t *testing.T) {
	src := "[Proxy]\na = trojan, a.example, 443, password=p\nb = trojan, b.example, 443, password=p, underlying-proxy=a\nc = trojan, c.example, 443, password=p, underlying-proxy=missing\n"
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox, ir.TargetSurge6, ir.TargetLoon, ir.TargetStash, ir.TargetMixed} {
		o := dnsOptions(target)
		o.NodeListOnly = true
		out, err := dnsFixtureEngine(src).Convert(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		body := out.Body
		if ir.IsTextTarget(target) {
			body = append([]byte("[Proxy]\n"), body...)
		}
		p, err := parser.ParseSubscription(body, ir.SourceMeta{})
		want := 1
		if target == ir.TargetClash || target == ir.TargetSingBox {
			want = 2
		}
		if err != nil || len(p.Nodes) != want || p.Nodes[0].Name != "a" || want == 2 && (p.Nodes[1].Name != "b" || p.Nodes[1].DialerProxy != "a") {
			t.Errorf("%s: %v %s", target, err, out.Body)
		}
	}
}

func TestSurgeECHInspectionMatchesHTTPAndSOCKS(t *testing.T) {
	e := dnsFixtureEngine(`proxies:
  - {name: h, type: http, server: h.example, port: 443, tls: true, ech-opts: {enable: true, config: AQID}}
  - {name: s, type: socks5, server: s.example, port: 443, tls: true, ech-opts: {enable: true, config: AQID}}
  - {name: p, type: vmess, server: p.example, port: 80, uuid: 11111111-1111-1111-1111-111111111111}
`)
	o := dnsOptions(ir.TargetSurge6)
	o.NodeListOnly = true
	skip := true
	o.SkipCertVerify = &skip
	for _, preserve := range []bool{true, false} {
		o.Preserve = preserve
		want := 0
		if preserve {
			want = 2
		}
		out, err := e.Convert(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		body := string(out.Body)
		if !strings.Contains(body, "h = https,") || !strings.Contains(body, "s = socks5-tls,") || !strings.Contains(body, "p = vmess,") || strings.Count(body, "ech-config=") != want || strings.Count(body, "skip-cert-verify=true") != 2 {
			t.Errorf("preserve=%t: %s", preserve, body)
		}
		diag, err := e.Inspect(t.Context(), o)
		var rep inspect.Report
		if err != nil || json.Unmarshal(diag.Body, &rep) != nil || rep.ECHOutputNodes != want || rep.OutputNodes != 3 {
			t.Errorf("preserve=%t: %v %s", preserve, err, diag.Body)
		}
	}
}

func TestClashRWarnsOnlyForOmittedProcessRule(t *testing.T) {
	f := stubFetcher{"[custom]\ncustom_proxy_group=Proxy`select`.*\nruleset=Proxy,[]PROCESS-NAME,application\nruleset=Proxy,[]DST-PORT,23456\nruleset=Proxy,[]FINAL\n"}
	e := New(f, ruleset.New(f, 8, 1<<20, 0))
	o := ir.ConversionOptions{Target: ir.TargetClashR, ConfigURL: "https://example.com/rules.ini", SourceURLs: []string{"trojan://pw@n.example:443#n"}}
	out, err := e.Convert(t.Context(), o)
	if err != nil || strings.Contains(string(out.Body), "PROCESS-NAME") || !strings.Contains(string(out.Body), "DST-PORT,23456") {
		t.Fatalf("conversion: %s, %v", out.Body, err)
	}
	diag, err := e.Inspect(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Output{out, diag} {
		w := strings.Join(r.Meta.Warnings, " ")
		if !strings.Contains(w, "ClashR") || !strings.Contains(w, "PROCESS-NAME") || strings.Contains(w, "DST-PORT") {
			t.Errorf("warnings: %s", w)
		}
	}
}
