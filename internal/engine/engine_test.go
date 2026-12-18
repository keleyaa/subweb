package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/renderer"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
	"go.yaml.in/yaml/v3"
)

func TestInvalidYAMLTextIsUnprocessable(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetClash, Nodes: []ir.ProxyNode{{
		Name: "bad\xff", Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443, Password: "fixture",
	}}}
	_, _, err := renderer.Render(plan, ir.ConversionOptions{NodeListOnly: true})
	if got := renderError(err); got.Status != http.StatusUnprocessableEntity || got.Code != "text_field_invalid" {
		t.Fatalf("render error %v mapped to %v", err, got)
	}
}

func TestInspectionExplainsWhyAllNodesWereFiltered(t *testing.T) {
	const subscription = `proxies:
  - {name: Example, type: trojan, server: proxy.example.com, port: 443, password: fixture}
`
	upstream := stubFetcher{subscription}
	engine := New(upstream, ruleset.New(upstream, 8, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{"https://feed.example.com"}, Include: "^Another$"}
	if _, err := engine.Convert(t.Context(), opts); err == nil {
		t.Fatal("conversion created an output without nodes")
	}
	out, err := engine.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var report inspect.Report
	if err := json.Unmarshal(out.Body, &report); err != nil {
		t.Fatal(err)
	}
	if report.InputNodes != 1 || report.OutputNodes != 0 || report.DNSStatus != "not_applicable" || len(report.Warnings) == 0 || len(report.FilteredNodes) != 1 || report.FilteredNodes[0].Name != "Example" {
		t.Fatalf("diagnosis did not explain missing output: %+v", report)
	}
}

func TestTextConversionFiltersUnrepresentableNodeFields(t *testing.T) {
	e := New(nil, nil)
	opts := ir.ConversionOptions{Target: ir.TargetQuanX, NodeListOnly: true, SourceURLs: []string{"trojan://pass,word@bad.example:443#Bad"}}
	var failure Error
	if _, err := e.Convert(t.Context(), opts); !errors.As(err, &failure) || failure.Status != http.StatusUnprocessableEntity || failure.Code != "text_field_invalid" {
		t.Errorf("unrepresentable field: %v", err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil || !strings.Contains(string(diag.Body), "密码包含 Quantumult X 无法引用的逗号") ||
		!strings.Contains(string(diag.Body), `"code": "text_field_invalid"`) || strings.Contains(string(diag.Body), "pass,word") {
		t.Errorf("expected safe, localized field diagnostics with stable code: %v", err)
	}
	opts.SourceURLs = append(opts.SourceURLs, "trojan://password@good.example:443#Good")
	out, err := e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(string(out.Body), "good.example") || strings.Contains(string(out.Body), "bad.example") || len(out.Meta.Warnings) == 0 {
		t.Fatalf("usable nodes and diagnostics were not preserved: %s, %v, %v", out.Body, out.Meta.Warnings, err)
	}
}

func TestSIP003ObfsPreservesDefaultsAndReportsLocalOptions(t *testing.T) {
	e := New(nil, nil)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSurge6} {
		opts := ir.ConversionOptions{Target: target, NodeListOnly: true, SourceURLs: []string{
			"ss://aes-128-gcm:fixture@proxy.example:443/?plugin=obfs-local%3Bobfs%3Dhttp%3Bv",
		}}
		out, err := e.Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), "cloudfront.net") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "SIP003") {
			t.Errorf("%s: default host or diagnostic missing: %s, %v, %v", target, out.Body, out.Meta.Warnings, err)
		}
		opts.SourceURLs[0] = "ss://aes-128-gcm:fixture@proxy.example:443/?plugin=obfs-local%3Bobfs%3Dhttp%3Bobfs-uri%3D%2Fcustom"
		if _, err := e.Convert(t.Context(), opts); err == nil {
			t.Errorf("%s accepted an unrepresentable custom obfuscation path", target)
		}
	}
}

func TestHTTPProxySharesUseTheInlineConversionPath(t *testing.T) {
	e := New(nil, nil)
	for _, source := range []string{"https://user:pass@proxy.example:443", "http://user:pass@proxy.example:8080#Fixture"} {
		out, err := e.Convert(t.Context(), ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{source}, NodeListOnly: true})
		if err != nil || !strings.Contains(string(out.Body), "proxy.example") || !strings.Contains(string(out.Body), "type: http") {
			t.Fatalf("HTTP proxy conversion failed: %s, %v", out.Body, err)
		}
	}
}

type fragmentSourceFetcher struct {
	got string
}

func (f *fragmentSourceFetcher) Fetch(ctx context.Context, address, ua string) (netguard.FetchResult, error) {
	f.got = address
	return (stubFetcher{"trojan://fixture@proxy.example:443#Example"}).Fetch(ctx, address, ua)
}

func TestSubscriptionFragmentDoesNotSelectInlineProxy(t *testing.T) {
	for _, address := range []string{"https://feed.example.com", "https://feed.example.com:8443", "https://feed.example.com/sub"} {
		f := &fragmentSourceFetcher{}
		e := New(f, nil)
		out, err := e.Convert(t.Context(), ir.ConversionOptions{Target: ir.TargetClash, NodeListOnly: true, SourceURLs: []string{address + "#Fixture"}})
		if err != nil || f.got != address || !strings.Contains(string(out.Body), "type: trojan") {
			t.Errorf("source %s did not fetch the subscription: got %q, %v", address, f.got, err)
		}
	}
}

func TestShareListTargetsValidateRoutingConfiguration(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetShadowrocket, ir.TargetQuan} {
		t.Run(string(target), func(t *testing.T) {
			f := stubFetcher{"[custom]\ncustom_proxy_group=Nope`select`^Missing$\nruleset=Nope,[]FINAL\n"}
			e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
			opts := ir.ConversionOptions{
				Target: target, ConfigURL: "https://rules.example/settings.ini", RuleSetMode: true,
				SourceURLs: []string{"ss://YWVzLTEyOC1nY206cHc@proxy.example:443#Example"},
			}
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := base64.StdEncoding.DecodeString(string(out.Body))
			if err != nil || !strings.HasPrefix(string(decoded), "ss://") {
				t.Fatalf("expected a share link: %q, %v", decoded, err)
			}
			if !strings.Contains(strings.Join(out.Meta.Warnings, " "), "Nope") {
				t.Errorf("custom policy not inspected: %v", out.Meta.Warnings)
			}
			opts.NodeListOnly = true
			out, err = e.Inspect(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			var report inspect.Report
			if err := json.Unmarshal(out.Body, &report); err != nil || report.OutputNodes != 1 || report.DNSStatus != "not_applicable" ||
				len(report.Warnings) != 2 || !strings.Contains(report.Warnings[0], "分流规则") || !strings.Contains(report.Warnings[1], "Nope") {
				t.Fatalf("expected one output and named routing diagnostics: %s, %v", out.Body, err)
			}
			opts.StrictDNS = true
			var problem Error
			if _, err = e.Convert(t.Context(), opts); !errors.As(err, &problem) || problem.Status != 422 || problem.Code != "config_invalid" || !strings.Contains(problem.Detail, "Nope") {
				t.Errorf("strict URI: %v", err)
			}
			if _, err := New(nil, nil).Convert(t.Context(), opts); !errors.As(err, &problem) || problem.Code != "upstream_error" {
				t.Errorf("failed config fetch ignored: %v", err)
			}
			broken := stubFetcher{"[custom]\ncustom_proxy_group=Broken`select`(\n"}
			if _, err := New(broken, ruleset.New(broken, 8, 1<<20, 0)).Convert(t.Context(), opts); !errors.As(err, &problem) || problem.Code != "config_invalid" {
				t.Errorf("invalid INI ignored: %v", err)
			}
		})
	}
}

func TestInspectionExplainsPolicyGroupSubstitution(t *testing.T) {
	const configURL = "https://config.example/rules.ini"
	f := stubFetcher{"[custom]\ncustom_proxy_group=Fallback`fallback`.*`https://example.com/check`30\ncustom_proxy_group=Balance`load-balance`.*`https://example.com/check`30\n"}
	e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetLoon, ir.TargetQuanX} {
		out, err := e.Inspect(t.Context(), ir.ConversionOptions{Target: target, ConfigURL: configURL, SourceURLs: []string{"trojan://fixture@proxy.example:443#Example"}})
		if err != nil || !strings.Contains(string(out.Body), "load-balance") {
			t.Errorf("missing policy conversion warning for %s: %s, %v", target, out.Body, err)
		}
	}
}

func TestInspectionReportsVMessCertificatePolicyItCannotPreserve(t *testing.T) {
	for _, key := range []string{"pcs", "vcn"} {
		payload := `{"add":"proxy.example","port":"443","tls":"tls","` + key + `":"fixture-certificate-policy"}`
		link := "vmess://" + base64.StdEncoding.EncodeToString([]byte(payload))
		e := New(nil, nil)
		opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{link}}
		_, err := e.Convert(t.Context(), opts)
		var conversionErr Error
		if !errors.As(err, &conversionErr) || conversionErr.Code != "no_nodes" {
			t.Fatalf("expected no viable nodes for %s, got %v", key, err)
		}
		out, err := e.Inspect(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		var report inspect.Report
		if err := json.Unmarshal(out.Body, &report); err != nil {
			t.Fatal(err)
		}
		if report.OutputNodes != 0 || len(report.Warnings) == 0 || !strings.Contains(report.Warnings[0], key) ||
			strings.Contains(string(out.Body), "fixture-certificate-policy") {
			t.Fatalf("incorrect or unredacted report for %s: %s", key, out.Body)
		}
	}
}

const airportYAML = `
proxies:
  - {name: "HK-01", type: ss, server: hk.example.com, port: 8388, cipher: aes-256-gcm, password: pw}
  - {name: "JP-ECH", type: vless, server: jp.example.com, port: 443, uuid: 11111111-1111-1111-1111-111111111111, tls: true, servername: jp.example.com, network: ws, ws-opts: {path: /ws, headers: {Host: jp.example.com}}, ech-opts: {enable: true, query-server-name: cloudflare-ech.com}}
  - {name: "US-Reality", type: vless, server: 1.2.3.4, port: 443, uuid: 11111111-1111-1111-1111-111111111111, tls: true, servername: www.microsoft.com, flow: xtls-rprx-vision, client-fingerprint: chrome, reality-opts: {public-key: abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG, short-id: abcd1234}}
  - {name: "SG-XHTTP", type: vless, server: sg.example.com, port: 443, uuid: 11111111-1111-1111-1111-111111111111, tls: true, network: xhttp, xhttp-opts: {path: /x, mode: auto}}
  - {name: "HY2-Hop", type: hysteria2, server: hy.example.com, port: 443, ports: "20000-30000", password: pw, sni: hy.example.com, obfs: salamander, obfs-password: op}
  - {name: "Any", type: anytls, server: any.example.com, port: 443, password: pw, sni: any.example.com}
  - {name: "Tuic", type: tuic, server: tu.example.com, port: 443, uuid: 11111111-1111-1111-1111-111111111111, password: pw, alpn: [h3]}
  - {name: "Trojan", type: trojan, server: tr.example.com, port: 443, password: pw, sni: tr.example.com}
dns:
  enable: true
  respect-rules: true
  nameserver: ["https://doh.pub/dns-query"]
  fallback: ["https://dns.google/dns-query", "tls://1.1.1.1"]
  default-nameserver: [223.5.5.5]
  nameserver-policy:
    "geosite:cn": ["https://dns.alidns.com/dns-query"]
    "+.corp.example.com": ["tls://10.0.0.1"]
hosts:
  router.lan: 192.168.1.1
`

type stubFetcher struct{ body string }

func (s stubFetcher) Fetch(context.Context, string, string) (netguard.FetchResult, error) {
	return netguard.FetchResult{Body: []byte(s.body), SubscriptionUserinfo: "upload=1; download=2; total=100; expire=1893456000"}, nil
}

func TestBracketedIPv6AcrossTargets(t *testing.T) {
	for _, src := range []struct{ name, body string }{
		{"mihomo", `proxies:
  - {name: n, type: ss, server: "[2001:db8::1]", port: 8388, cipher: aes-256-gcm, password: test}`},
		{"singbox", `{"outbounds":[{"type":"shadowsocks","tag":"n","server":"[2001:db8::1]","server_port":8388,"method":"aes-256-gcm","password":"test"}]}`},
		{"surge", "[Proxy]\nn = ss, [2001:db8::1], 8388, encrypt-method=aes-256-gcm, password=test\n"},
	} {
		e := New(stubFetcher{src.body}, nil)
		for _, target := range []ir.Target{
			ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox,
			ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX,
			ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetMixed, ir.TargetQuan,
		} {
			t.Run(src.name+"/"+string(target), func(t *testing.T) {
				out, err := e.Convert(t.Context(), ir.ConversionOptions{Target: target, SourceURLs: []string{"https://source.example/sub"}})
				if err != nil {
					t.Fatal(err)
				}
				body := string(out.Body)
				var want string
				switch target {
				case ir.TargetClash, ir.TargetStash, ir.TargetClashR:
					want = "server: 2001:db8::1\n"
				case ir.TargetSingBox:
					want = `"server": "2001:db8::1"`
				case ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard:
					want = "ss, 2001:db8::1, 8388,"
				case ir.TargetLoon:
					want = "Shadowsocks,2001:db8::1,8388,"
				case ir.TargetQuanX:
					want = "shadowsocks=[2001:db8::1]:8388,"
				default:
					decoded, err := base64.StdEncoding.DecodeString(body)
					if err != nil {
						t.Fatal(err)
					}
					body, want = string(decoded), "@[2001:db8::1]:8388#"
				}
				if !strings.Contains(body, want) {
					t.Errorf("expected IPv6 address in the form %q", want)
				}
			})
		}
	}
}

func TestConvertAllTargets(t *testing.T) {
	fixture := strings.Replace(airportYAMLWithDomainPolicies(), `, "tls://1.1.1.1"`, "", 1)
	outDir := os.Getenv("SUBWEB_DUMP_DIR")
	for _, tg := range []string{"clash", "stash", "surge", "quanx", "loon", "singbox", "surfboard", "shadowrocket", "v2rayn", "v2rayng", "mixed", "clashr", "quan", "surge4"} {
		target, ok := ir.ParseTarget(tg, "")
		if tg == "surge4" {
			target, ok = ir.ParseTarget("surge", "4")
		}
		if !ok {
			t.Fatalf("target %s not parsed", tg)
		}
		f := stubFetcher{fixture}
		switch target {
		case ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX:
			f.body, _, _ = strings.Cut(fixture, "  nameserver-policy:")
		}
		e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
		for _, mode := range []bool{false, true} {
			opts := ir.ConversionOptions{Target: target, SourceURLs: []string{"https://airport.example.com/sub"}, Preserve: true, Emoji: true, RuleSetMode: mode}
			out, err := e.Convert(context.Background(), opts)
			if err != nil {
				t.Fatalf("%s rule_set=%v: %v", tg, mode, err)
			}
			if len(out.Body) < 50 {
				t.Fatalf("%s: tiny output", tg)
			}
			if out.Meta.SubscriptionUserinfo == "" {
				t.Fatalf("%s: userinfo not forwarded", tg)
			}
			if outDir != "" {
				_ = os.WriteFile(filepath.Join(outDir, tg+map[bool]string{true: "-sets", false: ""}[mode]+".out"), out.Body, 0o600)
			}
		}
	}
}

func TestSurge6DropsVLESSAndKeepsHysteria(t *testing.T) {
	fixture, _, _ := strings.Cut(airportYAML, "  nameserver-policy:")
	// Exercise port hopping with a node Surge can represent losslessly.
	fixture = strings.ReplaceAll(fixture, ", obfs: salamander, obfs-password: op", "")
	f := stubFetcher{fixture}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	out, err := e.Convert(context.Background(), ir.ConversionOptions{Target: ir.TargetSurge6, SourceURLs: []string{"https://a.example.com/s"}, Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Body)
	if strings.Contains(s, "vless") || strings.Contains(s, "reality") {
		t.Fatal("surge6 must not contain vless/reality")
	}
	for _, want := range []string{"hysteria2", "port-hopping=20000-30000", "anytls", "encrypted-dns-server"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in:\n%s", want, s)
		}
	}
}

func TestTextTargetsReportUnrepresentableSourceDNSRules(t *testing.T) {
	const source = `proxies:
  - {name: node, udp: true, type: trojan, server: proxy.example, port: 443, password: test}
dns:
  enable: true
  nameserver: [https://resolver.example/dns-query]
  nameserver-policy:
    "+.corp.example": [10.0.0.53]
`
	f := stubFetcher{source}
	e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX, ir.TargetSurfboard, ir.TargetSurge4} {
		opts := ir.ConversionOptions{Target: target, SourceURLs: []string{"https://source.example/sub"}, Preserve: true}
		out, err := e.Convert(t.Context(), opts)
		if err != nil || len(out.Body) == 0 || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "DNS") {
			t.Errorf("%s conversion did not explain loss of DNS routing: %s, %+v, %v", target, out.Body, out.Meta, err)
		}
		out, err = e.Inspect(t.Context(), opts)
		var report inspect.Report
		if err != nil || json.Unmarshal(out.Body, &report) != nil ||
			report.DNSStatus != "dns_policy_dropped" || report.OutputNodes != 1 || len(report.Warnings) == 0 {
			t.Errorf("%s inspection did not explain loss of DNS routing: %+v, %v", target, report, err)
		}
		opts.NodeListOnly = true
		if out, err := e.Convert(t.Context(), opts); err != nil || len(out.Meta.Warnings) != 0 {
			t.Errorf("%s node-only conversion: warnings %v, error %v", target, out.Meta.Warnings, err)
		}
	}
}

func TestTextDNSClientSubnetSourcePriority(t *testing.T) {
	const first = "https://one.example/sub"
	const second = "https://two.example/sub"
	f := dialerFetcher{
		first:  "proxies:\n  - {name: n, udp: true, type: trojan, server: n.example, port: 443, password: test}\ndns:\n  direct-nameserver: ['192.0.2.53#ecs=192.0.2.0/24']\n",
		second: "dns:\n  nameserver: [https://second.example/dns-query]\n",
	}
	e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX, ir.TargetClashR, ir.TargetSingBox} {
		opts := ir.ConversionOptions{Target: target, SourceURLs: []string{first, second}, Preserve: true, StrictDNS: true}
		out, err := e.Convert(t.Context(), opts)
		warnings := strings.Join(out.Meta.Warnings, " ")
		if err != nil || !strings.Contains(string(out.Body), "second.example") ||
			strings.Count(warnings, "direct-nameserver") != 1 || strings.Contains(warnings, "ECS") {
			t.Errorf("%s: expected primary resolver from second source, warnings=%v err=%v", target, out.Meta.Warnings, err)
		}
	}
}

func TestNativeDirectDNSWithStaticHosts(t *testing.T) {
	const direct = "https://direct.example/sub"
	const hosts = "https://hosts.example/sub"
	const full = "https://full.example/sub"
	for _, mapping := range []string{"dns:\n  hosts: {h.example: 192.0.2.8}\n", "hosts: {h.example: 192.0.2.8}\n"} {
		e := New(dialerFetcher{
			direct: "proxies:\n  - {name: n, type: trojan, server: n.example, port: 443, password: test}\ndns:\n  direct-nameserver: [192.0.2.53]\n",
			hosts:  mapping,
			full:   "dns:\n  nameserver: [192.0.2.54]\n",
		}, nil)
		for _, urls := range [][]string{{direct, hosts}, {hosts, direct}} {
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				opts := ir.ConversionOptions{SourceURLs: urls, Target: target, Preserve: true, StrictDNS: true}
				out, err := e.Convert(t.Context(), opts)
				var cfg struct {
					Hosts map[string]string
					DNS   struct {
						Direct []string `yaml:"direct-nameserver"`
					}
				}
				if err != nil || yaml.Unmarshal(out.Body, &cfg) != nil || cfg.Hosts["h.example"] != "192.0.2.8" || !slices.Equal(cfg.DNS.Direct, []string{"192.0.2.53"}) {
					t.Errorf("%s %v: direct=%v hosts=%v err=%v", target, urls, cfg.DNS.Direct, cfg.Hosts, err)
				}
				opts.SourceURLs = append(urls, full)
				out, err = e.Convert(t.Context(), opts)
				body := string(out.Body)
				if err != nil || !strings.Contains(body, "192.0.2.54") || strings.Contains(body, "192.0.2.53") ||
					!strings.Contains(body, "h.example: 192.0.2.8") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "direct-nameserver") {
					t.Errorf("%s %v: expected complete DNS with hosts and direct pool warning: %v %v", target, opts.SourceURLs, out.Meta.Warnings, err)
				}
			}
		}
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSurge6, ir.TargetSingBox, ir.TargetSurge4, ir.TargetSurfboard} {
			opts := ir.ConversionOptions{SourceURLs: []string{direct, hosts, full}, Target: target, Preserve: true}
			diag, err := e.Inspect(t.Context(), opts)
			var report inspect.Report
			if err != nil || json.Unmarshal(diag.Body, &report) != nil {
				t.Fatalf("%s inspection failed: %v", target, err)
			}
			if strings.Count(strings.Join(report.Warnings, " "), "direct-nameserver") != 1 {
				t.Errorf("%s: expected one direct pool replacement warning: %v", target, report.Warnings)
			}
			if (target == ir.TargetClash || target == ir.TargetStash) && report.DNSStatus != "translated" {
				t.Errorf("%s reported %s after pool replacement", target, report.DNSStatus)
			}
			opts.NodeListOnly = true
			if out, err := e.Convert(t.Context(), opts); err != nil || strings.Contains(strings.Join(out.Meta.Warnings, " "), "direct-nameserver") {
				t.Errorf("%s: unexpected node-only diagnostics: %v %v", target, out.Meta.Warnings, err)
			}
		}
	}
}

func TestMergedDNSHostsAndResolverPriority(t *testing.T) {
	const nodes = "proxies:\n  - {name: n, type: trojan, server: n.example, port: 443, password: test}\n"
	const direct = "https://direct.example/sub"
	const full = "https://full.example/sub"
	const first = "https://first.example/sub"
	const second = "https://second.example/sub"
	e := New(dialerFetcher{
		first:  nodes + "hosts: {one.example: 192.0.2.1, same.example: 192.0.2.11}\n",
		second: "dns:\n  hosts: {two.example: 192.0.2.2, same.example: 192.0.2.12}\n",
		direct: nodes + "hosts: {one.example: 192.0.2.1}\ndns:\n  direct-nameserver: [192.0.2.53]\n  hosts: {two.example: 192.0.2.2}\n",
		full:   "dns:\n  nameserver: [192.0.2.54]\n  hosts: {three.example: 192.0.2.3}\n",
	}, nil)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		for _, tc := range []struct {
			urls []string
			same string
		}{
			{[]string{first, second}, "192.0.2.11"},
			{[]string{second, first}, "192.0.2.12"},
			{[]string{direct, full}, ""},
			{[]string{full, direct}, ""},
		} {
			opts := ir.ConversionOptions{SourceURLs: tc.urls, Target: target, Preserve: true, StrictDNS: true}
			out, err := e.Convert(t.Context(), opts)
			var cfg struct {
				Hosts map[string]string
				DNS   struct {
					Nameserver []string
					Direct     []string `yaml:"direct-nameserver"`
				}
			}
			if err != nil || yaml.Unmarshal(out.Body, &cfg) != nil {
				t.Fatalf("%s %v: invalid output: %v", target, tc.urls, err)
			}
			if cfg.Hosts["one.example"] != "192.0.2.1" || cfg.Hosts["two.example"] != "192.0.2.2" {
				t.Errorf("%s %v: missing mappings: %v", target, tc.urls, cfg.Hosts)
			}
			diag, err := e.Inspect(t.Context(), opts)
			var report inspect.Report
			if err != nil || json.Unmarshal(diag.Body, &report) != nil {
				t.Fatalf("inspection failed: %v", err)
			}
			warnings := strings.Join(report.Warnings, " ")
			if tc.same != "" {
				if cfg.Hosts["same.example"] != tc.same || !strings.Contains(warnings, "hosts") || !strings.Contains(warnings, "冲突") {
					t.Errorf("%s %v: expected first mapping and conflict warning: %v %s", target, tc.urls, cfg.Hosts, warnings)
				}
			} else if cfg.Hosts["three.example"] != "192.0.2.3" || !slices.Equal(cfg.DNS.Nameserver, []string{"192.0.2.54"}) ||
				len(cfg.DNS.Direct) != 0 || strings.Contains(warnings, "direct-nameserver") != (tc.urls[0] == direct) {
				t.Errorf("%s %v: unexpected merged DNS: %+v %s", target, tc.urls, cfg, warnings)
			}
		}
	}
}

func TestDirectOnlyPoolKeepsStaticHostsAcrossTargets(t *testing.T) {
	const source = `proxies:
  - {name: n, type: trojan, server: n.example, port: 443, password: test}
dns:
  direct-nameserver: [192.0.2.53]
hosts: {a.example: 192.0.2.1}
`
	e := New(stubFetcher{source}, nil)
	opts := ir.ConversionOptions{SourceURLs: []string{"https://one.example/sub"}, Target: ir.TargetSingBox, Preserve: true}
	out, err := e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(string(out.Body), "a.example.") || strings.Contains(string(out.Body), "192.0.2.53") ||
		!strings.Contains(strings.Join(out.Meta.Warnings, " "), "直连专用解析器") {
		t.Errorf("expected static answer and omitted direct pool: %v %v", out.Meta.Warnings, err)
	}
	opts.Target = ir.TargetSurge6
	diag, err := e.Inspect(t.Context(), opts)
	var report inspect.Report
	if err != nil || json.Unmarshal(diag.Body, &report) != nil || report.DNSStatus != "dns_hosts_dropped" {
		t.Errorf("missing static answer diagnostic: %+v %v", report, err)
	}
}

func TestDroppedRulesDoNotDisplaceResolvers(t *testing.T) {
	const broken = "https://broken.example/sub"
	const full = "https://full.example/sub"
	e := New(dialerFetcher{
		broken: `{"outbounds":[{"type":"trojan","tag":"n","server":"n.example","server_port":443,"password":"test"}],"dns":{"servers":[],"rules":[{"domain":["x.example"],"server":"missing"}]}}`,
		full:   "dns:\n  nameserver: [192.0.2.54]\n",
	}, nil)
	for _, urls := range [][]string{{broken, full}, {full, broken}} {
		opts := ir.ConversionOptions{SourceURLs: urls, Target: ir.TargetClash, Preserve: true}
		out, err := e.Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), "192.0.2.54") {
			t.Errorf("%v: lost valid DNS source: %v", urls, err)
		}
		opts.StrictDNS = true
		var failure Error
		if _, err := e.Convert(t.Context(), opts); !errors.As(err, &failure) || failure.Code != "dns_incompatible" {
			t.Errorf("%v: missing strict-mode rejection: %v", urls, err)
		}
	}
}

func TestNativeDirectDNSMultipleSources(t *testing.T) {
	const first = "https://one.example/sub"
	const second = "https://two.example/sub"
	const nodes = "proxies:\n  - {name: n, type: trojan, server: n.example, port: 443, password: test}\ndns:\n"
	f := dialerFetcher{
		first:  nodes + "  direct-nameserver: [192.0.2.53, 192.0.2.53]\n",
		second: nodes + "  direct-nameserver: ['https://private.example/dns-query#ecs=192.0.2.0/24&h3=true']\n",
	}
	e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	for _, urls := range [][]string{{first, second}, {second, first}} {
		opts := ir.ConversionOptions{Target: ir.TargetQuanX, SourceURLs: urls, Preserve: true}
		out, err := e.Convert(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		warnings := strings.Join(out.Meta.Warnings, " ")
		if !strings.Contains(warnings, "已省略 2 个直连专用解析器") || !strings.Contains(warnings, "ECS") ||
			!strings.Contains(warnings, "省略 1 个 DoH3") || strings.Contains(string(out.Body), "private.example") {
			t.Errorf("missing direct-only source diagnostics: %v", out.Meta.Warnings)
		}
	}
}

func TestLegacyTextTargetsReportResolverReplacement(t *testing.T) {
	f := stubFetcher{`proxies:
  - {name: node, type: trojan, server: proxy.example, port: 443, password: fixture}
dns:
  enable: true
  fallback: [https://resolver.example/dns-query]
`}
	e := New(f, nil)
	for _, target := range []ir.Target{ir.TargetSurge4, ir.TargetSurfboard} {
		opts := ir.ConversionOptions{Target: target, SourceURLs: []string{"https://source.example/sub"}, Preserve: true}
		out, err := e.Inspect(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), `"dnsStatus": "dns_resolver_replaced"`) || !strings.Contains(string(out.Body), "默认 DNS") {
			t.Errorf("%s: missing resolver replacement diagnostic: %s (%v)", target, out.Body, err)
		}
	}
}

func TestSingBoxPreservesDNSAndECH(t *testing.T) {
	f := stubFetcher{strings.Replace(airportYAMLWithDomainPolicies(), `, "tls://1.1.1.1"`, "", 1)}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	out, err := e.Convert(context.Background(), ir.ConversionOptions{Target: ir.TargetSingBox, SourceURLs: []string{"https://a.example.com/s"}, Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Body)
	for _, want := range []string{`"domain_resolver"`, `"ech"`, `"query_server_name": "cloudflare-ech.com"`, `"server_ports"`, `"hijack-dns"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if strings.Contains(s, "SG-XHTTP") {
		t.Fatal("sing-box must filter xhttp node")
	}
	if strings.Contains(s, `"geoip"`) || strings.Contains(s, "independent_cache") {
		t.Fatal("legacy fields present")
	}
}

func airportYAMLWithDomainPolicies() string {
	return strings.Replace(airportYAML, `"geosite:cn"`, `"+.cn"`, 1)
}

func TestSingBoxGeositeDNSUsesCompiledSets(t *testing.T) {
	f := stubFetcher{airportYAML}
	converter := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetSingBox, SourceURLs: []string{"https://a.example.com/s"}, Preserve: true, RuleSetMode: true}
	out, err := converter.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS struct {
			Rules []struct {
				Sets   []string `json:"rule_set"`
				Server string
			}
		}
	}
	if err := json.Unmarshal(out.Body, &cfg); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rule := range cfg.DNS.Rules {
		if len(rule.Sets) == 1 && rule.Sets[0] == "geosite-cn" && strings.HasPrefix(rule.Server, "dns-policy-") {
			found = true
		}
	}
	if !found {
		t.Fatal("missing geosite policy reference")
	}
	opts.RuleSetMode = false
	report, err := converter.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var result inspect.Report
	if err := json.Unmarshal(report.Body, &result); err != nil || result.DNSStatus != "dns_policy_dropped" || len(result.Warnings) == 0 {
		t.Fatalf("missing policy warning: %+v %v", result, err)
	}
}

func TestMihomoPreservesDNSAndECH(t *testing.T) {
	f := stubFetcher{airportYAML}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	out, err := e.Convert(context.Background(), ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{"https://a.example.com/s"}, Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Body)
	for _, want := range []string{"respect-rules: true", "proxy-server-nameserver", "ech-opts", "doh.pub", "router.lan", "reality-opts", "port"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in:\n%s", want, s)
		}
	}
}

func TestInlineURIAndInspect(t *testing.T) {
	f := stubFetcher{}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	out, err := e.Inspect(context.Background(), ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{"trojan://pw@t.example.com:443?sni=t.example.com#T1"}, Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out.Body), `"outputNodes": 1`) {
		t.Fatalf("unexpected report: %s", out.Body)
	}
}

func TestHysteria2PortHoppingAndNoPanic(t *testing.T) {
	f := stubFetcher{}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	out, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"hysteria2://pw@hy.example.com:443,5000-6000?sni=hy.example.com#Hop"}, Preserve: true,
	})
	if err != nil {
		t.Fatalf("valid port-hopping URI failed: %v", err)
	}
	if !strings.Contains(string(out.Body), "443,5000-6000") {
		t.Fatalf("ports missing in output:\n%s", out.Body)
	}
	if _, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"hysteria2://pw@hy.example.com:---#Bad"}, Preserve: true,
	}); err == nil {
		t.Fatal("expected error for malformed port-hopping URI")
	}
}

func TestMihomoRawDNSPreservation(t *testing.T) {
	yamlWithCustomDNS := strings.Replace(airportYAML, "  respect-rules: true\n", "  respect-rules: true\n  prefer-h3: true\n", 1)
	f := stubFetcher{yamlWithCustomDNS}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	out, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"https://a.example.com/s"}, Preserve: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Body)
	if !strings.Contains(s, "prefer-h3: true") || !strings.Contains(s, "proxy-server-nameserver") {
		t.Fatalf("raw Mihomo DNS or deadlock guard missing:\n%s", s)
	}
}

func TestProviderModeValidationAndTargets(t *testing.T) {
	f := stubFetcher{}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	if _, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"https://a.example.com/sub"}, ProviderMode: true, NodeListOnly: true,
	}); err == nil {
		t.Fatal("expected provider mode with a node list to be rejected")
	}
	if _, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetSingBox, SourceURLs: []string{"https://a.example.com/sub"}, ProviderMode: true,
	}); err == nil {
		t.Fatal("expected sing-box provider mode to be rejected")
	}
	if _, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"http://127.0.0.1/sub"}, ProviderMode: true,
	}); err == nil {
		t.Fatal("expected non-https/loopback provider URL to be rejected")
	}
	if _, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"https://airport.example.com/sub", "trojan://pw@t.example.com:443#node"}, ProviderMode: true,
	}); err == nil {
		t.Fatal("expected mixed provider and inline sources to be rejected")
	}
	if _, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetSurge6, SourceURLs: []string{"https://one.example.com/sub", "https://two.example.com/sub"}, ProviderMode: true,
	}); err == nil {
		t.Fatal("expected multiple Surge provider URLs to be rejected")
	}
	out, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetSurge6, SourceURLs: []string{"https://airport.example.com/sub"}, ProviderMode: true,
	})
	if err != nil {
		t.Fatalf("surge6 provider mode failed: %v", err)
	}
	if !strings.Contains(string(out.Body), "policy-path=https://airport.example.com/sub") {
		t.Fatalf("missing Surge policy-path:\n%s", out.Body)
	}
}

func TestProviderModeValidatesPortAndExplainsUnappliedNodeOptions(t *testing.T) {
	f := stubFetcher{}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	opts := ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"https://airport.example.com:8443/sub"},
		ProviderMode: true, Include: "^JP", Sort: true,
	}
	out, err := e.Inspect(t.Context(), opts)
	if err != nil || !strings.Contains(string(out.Body), "无法在服务端统计节点数量") ||
		!strings.Contains(string(out.Body), "节点筛选、排序、名称和连接参数覆盖") {
		t.Fatalf("unexpected provider preview: %s (%v)", out.Body, err)
	}
	for _, source := range []string{"https://airport.example.com:0/sub", "https://airport.example.com:65536/sub", "https://airport.example.com:/sub"} {
		opts.SourceURLs = []string{source}
		_, err := e.Convert(t.Context(), opts)
		var conversionErr Error
		if !errors.As(err, &conversionErr) || conversionErr.Code != "invalid_url" {
			t.Errorf("%s: expected invalid_url, got %v", source, err)
		}
	}
}

func TestCustomProviderGroupsKeepStaticAndDynamicMembership(t *testing.T) {
	const config = "[custom]\ncustom_proxy_group=Dynamic`select`^JP\ncustom_proxy_group=Static`select`[]DIRECT\ncustom_proxy_group=Parent`select`[]Dynamic\nruleset=Parent,[]FINAL\n"
	f := stubFetcher{config}
	e := New(nil, ruleset.New(f, 16, 1<<20, time.Minute))
	opts := ir.ConversionOptions{
		Target: ir.TargetClash, ProviderMode: true, ConfigURL: "https://config.example/rules.ini",
		SourceURLs: []string{"https://source.example/sub"},
	}
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var configYAML struct {
		Groups []struct {
			Name    string   `yaml:"name"`
			Use     []string `yaml:"use"`
			Proxies []string `yaml:"proxies"`
		} `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(out.Body, &configYAML); err != nil {
		t.Fatal(err)
	}
	if g := configYAML.Groups; len(g) != 3 || g[0].Name != "Dynamic" || len(g[0].Use) != 1 || len(g[0].Proxies) != 0 ||
		len(g[1].Use) != 0 || strings.Join(g[1].Proxies, "|") != "DIRECT" || len(g[2].Use) != 0 || strings.Join(g[2].Proxies, "|") != "Dynamic" {
		t.Fatalf("Mihomo groups lost their members: %+v", g)
	}
	opts.Target = ir.TargetSurge6
	out, err = e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(string(out.Body), "Dynamic = select, policy-path=https://source.example/sub\n") ||
		!strings.Contains(string(out.Body), "Static = select, DIRECT\nParent = select, Dynamic\n") {
		t.Fatalf("Surge groups lost their members: %s, %v", out.Body, err)
	}
}

func TestConversionHonorsExpiredRequest(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	// A request whose deadline has already passed must never start an upstream fetch.
	e := New(nil, nil)
	opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{"https://airport.example.com/sub"}}
	_, err := e.Convert(ctx, opts)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected request deadline, got %v", err)
	}
}

func TestInspectionUsesTheRenderersDNSRequirements(t *testing.T) {
	const source = `proxies:
  - {name: Node, type: ss, server: node.example, port: 443, cipher: aes-256-gcm, password: example}
dns:
  enable: true
  nameserver: ["https://resolver.example/dns%2Fquery?profile=one"]
`
	f := stubFetcher{source}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetSingBox, SourceURLs: []string{"https://airport.example.com/sub"}, Preserve: true}
	for _, action := range []func(context.Context, ir.ConversionOptions) (Output, error){e.Convert, e.Inspect} {
		normal, err := action(t.Context(), opts)
		if err != nil || strings.Contains(string(normal.Body), "profile=one") || !strings.Contains(strings.Join(normal.Meta.Warnings, " "), "查询串") {
			t.Errorf("ordinary DNS query handling: %v, %v", err, normal.Meta.Warnings)
		}
		strict := opts
		strict.StrictDNS = true
		_, err = action(t.Context(), strict)
		var failure Error
		if !errors.As(err, &failure) || failure.Status != 422 || failure.Code != "dns_incompatible" || strings.Contains(err.Error(), "profile=one") {
			t.Fatalf("expected a client-safe DNS compatibility error, got %v", err)
		}
	}
	opts.Preserve = false
	if _, err := e.Convert(t.Context(), opts); err != nil {
		t.Fatalf("default DNS conversion failed: %v", err)
	}
}

func TestInspectionReportsFilteredTUICHeartbeat(t *testing.T) {
	const source = `{"outbounds":[{"type":"tuic","tag":"node","server":"proxy.example.com","server_port":443,"uuid":"11111111-1111-1111-1111-111111111111","password":"test","heartbeat":"500us","tls":{"enabled":true}}]}`
	f := stubFetcher{source}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{"https://airport.example.com/sub"}}
	_, err := e.Convert(t.Context(), opts)
	var failure Error
	if !errors.As(err, &failure) || failure.Code != "no_nodes" {
		t.Fatalf("expected the invalid heartbeat to be filtered before rendering, got %v", err)
	}
	out, err := e.Inspect(t.Context(), opts)
	var report inspect.Report
	if err != nil || json.Unmarshal(out.Body, &report) != nil || report.OutputNodes != 0 || len(report.FilteredNodes) != 1 {
		t.Fatalf("expected diagnostic for filtered node: %v, %s", err, out.Body)
	}
}

func TestPreserveFalseRemovesECHFromConversionAndInspection(t *testing.T) {
	f := stubFetcher{airportYAML}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
		opts := ir.ConversionOptions{Target: target, SourceURLs: []string{"https://a.example.com/sub"}}
		out, err := e.Convert(t.Context(), opts)
		if err != nil || strings.Contains(string(out.Body), "cloudflare-ech.com") {
			t.Fatalf("%s: preserve=false did not remove source ECH: %v", target, err)
		}
		report, err := e.Inspect(t.Context(), opts)
		if err != nil || !strings.Contains(string(report.Body), `"echInputNodes": 1`) || !strings.Contains(string(report.Body), `"echOutputNodes": 0`) {
			t.Fatalf("%s: unexpected ECH diagnosis: %s (%v)", target, report.Body, err)
		}
	}
}

func TestWireGuardLocalAddressDiagnostics(t *testing.T) {
	const wg = `{"type":"wireguard","tag":"wg","private_key":"` + wgPrivate + `","peers":[{"address":"proxy.example","port":51820,"public_key":"` + wgPublic + `"}]`
	for _, tc := range []struct {
		target             ir.Target
		addresses, warning string
	}{
		{ir.TargetClash, `, "address":["fd00::2/64","fd00::3"]`, "首个"},
		{ir.TargetMixed, `, "address":["10.0.0.1/33","10.0.0.2"]`, "无效"},
		{ir.TargetSingBox, `, "address":["fe80::1%en0"]`, "zone"},
		{ir.TargetSingBox, `, "address":["[]"]`, "没有可用"},
		{ir.TargetSingBox, "", "没有可用"},
	} {
		src := `{"endpoints":[` + wg + tc.addresses + `}],"outbounds":[{"type":"trojan","tag":"ok","server":"n.example","server_port":443,"password":"test"}]}`
		if tc.target == ir.TargetClash {
			src = strings.Replace(src, `"public_key":"`+wgPublic+`"`, `"public_key":"`+wgPublic+`","allowed_ips":["192.0.2.0/24"]`, 1)
		}
		e := New(stubFetcher{src}, nil)
		opts := ir.ConversionOptions{Target: tc.target, SourceURLs: []string{"https://source.example/s"}}
		diag, err := e.Inspect(t.Context(), opts)
		var report inspect.Report
		if err != nil || json.Unmarshal(diag.Body, &report) != nil || !strings.Contains(strings.Join(report.Warnings, " "), tc.warning) {
			t.Errorf("%s: expected %q, warnings=%v err=%v", tc.target, tc.warning, report.Warnings, err)
		}
		out, err := e.Convert(t.Context(), opts)
		if tc.warning == "没有可用" && (report.OutputNodes != 1 || len(report.FilteredNodes) != 1 || strings.Contains(string(out.Body), `"endpoints"`)) {
			t.Error("expected the incomplete endpoint alone to be filtered")
		}
		if err != nil || strings.Contains(string(out.Body), "172.16.0.2/32") || !slices.Equal(report.Warnings, out.Meta.Warnings) {
			t.Errorf("%s: unexpected fallback or conversion warnings, err=%v", tc.target, err)
		}
	}
}

func TestSingBoxWireGuardEndpointAndSplitDNSAndHy2Ports(t *testing.T) {
	yamlSrc := `
proxies:
  - {name: "WG,1", type: wireguard, server: wg.example.com, port: 51820, ip: 172.16.0.2, private-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=, public-key: BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=}
  - {name: "HY,2", type: hysteria2, server: hy.example.com, port: 443, ports: "443,5000-6000", password: pw, sni: hy.example.com}
`
	f := stubFetcher{yamlSrc}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	out, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetSingBox, SourceURLs: []string{"https://a.example.com/s"}, Preserve: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Body)
	for _, want := range []string{`"endpoints"`, `"172.16.0.2/32"`, `"443:443"`, `"5000:6000"`, `"dns-direct"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s in:\n%s", want, s)
		}
	}
	// Surge group member must match cleaned proxy name ("HY 2", not "HY,2")
	surgeOut, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetSurge6, SourceURLs: []string{"https://a.example.com/s"}, Preserve: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(surgeOut.Body), "HY,2") || !strings.Contains(string(surgeOut.Body), "HY 2") {
		t.Fatalf("Surge name mismatch:\n%s", surgeOut.Body)
	}
}

func TestSingBoxToMihomoECHBase64AndWireGuardIP(t *testing.T) {
	sbJSON := `{
  "endpoints": [
    {"type": "wireguard", "tag": "WG-SB", "address": ["172.16.0.2/32", "fd00::2/128"], "private_key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "peers": [{"address": "wg.example.com", "port": 51820, "public_key": "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=", "allowed_ips": ["192.0.2.0/24"]}]}
  ],
  "outbounds": [
    {"type": "vless", "tag": "ECH-SB", "server": "ech.example.com", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111", "tls": {"enabled": true, "server_name": "ech.example.com", "ech": {"enabled": true, "config": ["-----BEGIN ECH CONFIGS-----", "AEj+DQBEAQ==", "-----END ECH CONFIGS-----"]}}}
  ]
}`
	f := stubFetcher{sbJSON}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	out, err := e.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"https://a.example.com/sb.json"}, Preserve: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Body)
	if strings.Contains(s, "BEGIN ECH CONFIGS") || !strings.Contains(s, "config: AEj+DQBEAQ==") {
		t.Fatalf("ECH PEM was not converted to single-line Base64:\n%s", s)
	}
	if strings.Contains(s, "172.16.0.2/32") || !strings.Contains(s, "ip: 172.16.0.2") || !strings.Contains(s, "ipv6: fd00::2") {
		t.Fatalf("WireGuard CIDR was not stripped for Mihomo:\n%s", s)
	}
}

func TestLoonHysteria2PortExamplesToMihomo(t *testing.T) {
	for _, tc := range []struct{ name, line, ports string }{
		// Use only the certificate pin here. The public key pin takes priority and requires sing-box.
		// https://nsloon.app/docs/Node/#hysteria-2
		{"single range", `Hysteria2 = Hysteria2,hy2.example.com,443,"password",sni=hy2.example.com,skip-cert-verify=false,` +
			`tls-cert-sha256=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef,` +
			`alpn="h3",salamander-password=obfs-password,server-ports="20000:20100",hop-interval=30,download-bandwidth=100,` +
			`fast-open=true,udp=true,block-quic=false,ip-mode=prefer-v4,server-dns="223.5.5.5,quic://dns.example.com"`, "20000-20100"},
		// https://nsloon.app/docs/Loon/config-example/
		{"mixed list", `Hysteria2 = Hysteria2,example.com,443,"password",sni=example.com,skip-cert-verify=false,fast-open=true,` +
			`salamander-password=obfs-password,server-ports="443,8443-8450",hop-interval=30,alpn="h3",udp=true,` +
			`block-quic=false,download-bandwidth=100,ip-mode=dual`, "443,8443-8450"},
		{"legacy single range", `HY2 = Hysteria2,example.com,443,"sample",server-ports="20000-20100"`, "20000-20100"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := stubFetcher{"[Proxy]\n" + tc.line + "\n"}
			e := New(f, nil)
			out, err := e.Convert(t.Context(), ir.ConversionOptions{
				Target: ir.TargetClash, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"},
			})
			if err != nil {
				t.Fatal(err)
			}
			var profile struct {
				Proxies []struct {
					Port  int
					Ports string
				}
			}
			if err := yaml.Unmarshal(out.Body, &profile); err != nil {
				t.Fatal(err)
			}
			if len(profile.Proxies) != 1 || profile.Proxies[0].Port != 443 || profile.Proxies[0].Ports != tc.ports {
				t.Errorf("Mihomo ports = %+v, want port 443 and ports %q", profile.Proxies, tc.ports)
			}
		})
	}
}

func TestTUICALPNRoundTripViaTextProfiles(t *testing.T) {
	const source = "tuic://11111111-1111-1111-1111-111111111111:sample@node.example.test:443?sni=tls.example.test&alpn="
	for _, tc := range []struct {
		target ir.Target
		alpn   string
		field  string
	}{
		{ir.TargetSurge6, "h3-29", "alpn=h3-29"},
		{ir.TargetSurge6, "h3-29,h3", `alpn="h3-29,h3"`},
		{ir.TargetLoon, "h3-29", "alpn=h3-29"},
		{ir.TargetLoon, "h3-29,h3", `alpn="h3-29,h3"`},
	} {
		t.Run(string(tc.target)+"/"+tc.alpn, func(t *testing.T) {
			e := New(nil, ruleset.New(nil, 8, 1<<20, time.Minute))
			text, err := e.Convert(t.Context(), ir.ConversionOptions{Target: tc.target, SourceURLs: []string{source + tc.alpn + "#QA"}})
			if err != nil || !strings.Contains(string(text.Body), tc.field) {
				t.Fatalf("text profile missing %s: %v", tc.field, err)
			}
			f := stubFetcher{string(text.Body)}
			e = New(f, ruleset.New(f, 8, 1<<20, time.Minute))
			out, err := e.Convert(t.Context(), ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{"https://source.example/sub"}})
			if err != nil {
				t.Fatal(err)
			}
			var profile struct {
				Proxies []struct{ ALPN []string }
			}
			if err := yaml.Unmarshal(out.Body, &profile); err != nil || len(profile.Proxies) != 1 ||
				!slices.Equal(profile.Proxies[0].ALPN, strings.Split(tc.alpn, ",")) {
				t.Errorf("ALPN lost on reimport: %v", err)
			}
		})
	}
}

func TestRoundTripSpecialPasswordsSingBoxServerPortsAndSurgeBuiltins(t *testing.T) {
	// 1. Password containing '@' and ':' round-tripping via URI list -> Mihomo
	specialYAML := "proxies:\n  - {name: \"T-Special\", type: trojan, server: t.example.com, port: 443, password: \"p@ss:w0rd%20/1\", sni: t.example.com}\n"
	f1 := stubFetcher{specialYAML}
	e1 := New(f1, ruleset.New(f1, 16, 1<<20, time.Minute))
	uriOut, err := e1.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetMixed, SourceURLs: []string{"https://a.example.com/s"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f2 := stubFetcher{string(uriOut.Body)}
	e2 := New(f2, ruleset.New(f2, 16, 1<<20, time.Minute))
	clashOut, err := e2.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"https://a.example.com/u"}, NodeListOnly: true,
	})
	if err != nil {
		t.Fatalf("failed to re-parse URI with special password: %v", err)
	}
	if !strings.Contains(string(clashOut.Body), "p@ss:w0rd%20/1") {
		t.Fatalf("special password corrupted:\n%s", clashOut.Body)
	}

	// 2. sing-box server_ports (no server_port) + IPv6 h3 custom-port DNS -> Surge 6 & Mihomo
	sbSrc := `{
  "dns": {"servers": [{"type": "h3", "tag": "cf6", "server": "2606:4700:4700::1111", "server_port": 8443}]},
  "outbounds": [{"type": "hysteria2", "tag": "HY-SB", "server": "hy.example.com", "server_ports": ["443:443", "5000:6000"], "password": "pw", "tls": {"enabled": true, "server_name": "hy.example.com"}}]
}`
	f3 := stubFetcher{sbSrc}
	e3 := New(f3, ruleset.New(f3, 16, 1<<20, time.Minute))
	surgeOut, err := e3.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetSurge6, SourceURLs: []string{"https://a.example.com/sb"}, Preserve: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(surgeOut.Body), "hysteria2, hy.example.com, 443") || !strings.Contains(string(surgeOut.Body), `port-hopping="443;5000-6000"`) {
		t.Fatalf("sing-box server_ports -> Surge 6 broken:\n%s", surgeOut.Body)
	}
	mihomoOut, err := e3.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"https://a.example.com/sb"}, Preserve: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mihomoOut.Body), "https://[2606:4700:4700::1111]:8443/dns-query#h3=true&DIRECT") {
		t.Fatalf("IPv6 h3 custom-port DNS lost:\n%s", mihomoOut.Body)
	}

	// 3. Surge DIRECT = direct + semicolon port-hopping -> sing-box with 0 warnings
	f4 := stubFetcher{string(surgeOut.Body)}
	e4 := New(f4, ruleset.New(f4, 16, 1<<20, time.Minute))
	inspOut, err := e4.Inspect(context.Background(), ir.ConversionOptions{
		Target: ir.TargetSingBox, SourceURLs: []string{"https://a.example.com/surge"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(inspOut.Body), "warnings") {
		t.Fatalf("unexpected warnings parsing Surge DIRECT builtin:\n%s", inspOut.Body)
	}
}

func TestTextConversionValidatesOnlyEmittedTransportFields(t *testing.T) {
	e := New(nil, nil)
	for _, target := range []ir.Target{ir.TargetLoon, ir.TargetQuanX} {
		opts := ir.ConversionOptions{Target: target, NodeListOnly: true, SourceURLs: []string{
			"vless://01234567-89ab-cdef-0123-456789abcdef@proxy.example:443?type=tcp&path=/a,b#fixture",
		}}
		out, err := e.Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), "proxy.example") || strings.Contains(string(out.Body), "/a,b") {
			t.Errorf("%s: unused transport data rejected or leaked into output: %s, %v", target, out.Body, err)
		}
		opts.SourceURLs[0] = strings.Replace(opts.SourceURLs[0], "type=tcp", "type=ws", 1)
		var failure Error
		if _, err := e.Convert(t.Context(), opts); !errors.As(err, &failure) || failure.Code != "text_field_invalid" {
			t.Errorf("%s: invalid emitted path accepted: %v", target, err)
		}
	}
}

func TestHTTPSRootWithCredentialsWarnsOfProxyClassification(t *testing.T) {
	e := New(nil, nil)
	opts := ir.ConversionOptions{Target: ir.TargetClash, NodeListOnly: true, SourceURLs: []string{
		"https://fixture-user:fixture-secret@proxy.example:443/",
	}}
	for _, suffix := range []string{"443/", "443/#Fixture", "0443/", "8443/#Named"} {
		opts.SourceURLs[0] = "https://fixture-user:fixture-secret@proxy.example:" + suffix
		out, err := e.Inspect(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), "作为 HTTPS 代理节点") ||
			strings.Contains(string(out.Body), "fixture-secret") || strings.Contains(string(out.Body), "fixture-user") {
			t.Errorf("%s: missing credential-free classification warning: %s, %v", suffix, out.Body, err)
		}
	}
	opts.SourceURLs[0] = "http://fixture-user:fixture-secret@proxy.example:8080#Fixture"
	out, err := e.Inspect(t.Context(), opts)
	if err != nil || strings.Contains(string(out.Body), "作为 HTTPS 代理节点") {
		t.Fatalf("plain HTTP proxy received an unrelated warning: %s, %v", out.Body, err)
	}
}

func TestMihomoHostListTrimsAndDeduplicates(t *testing.T) {
	f := stubFetcher{strings.Replace(airportYAML, "router.lan: 192.168.1.1", "router.lan: '192.168.1.1, 192.168.1.2, ,192.168.1.1'", 1)}
	converter := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	out, err := converter.Convert(t.Context(), ir.ConversionOptions{Target: ir.TargetClash, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Hosts map[string][]string `yaml:"hosts"`
	}
	if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Hosts["router.lan"]; len(got) != 2 || got[0] != "192.168.1.1" || got[1] != "192.168.1.2" {
		t.Errorf("invalid addresses: %q", got)
	}
}

func TestSingBoxDNSPolicyDuplicateAndEmpty(t *testing.T) {
	f := stubFetcher{`proxies:
  - {name: fixture, type: trojan, server: node.example, port: 443, password: fixture}
dns:
  nameserver-policy:
    '+.a.example': [192.0.2.53, 192.0.2.53, '192.0.2.53:53']
    '+.b.example': []
`}
	converter := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetSingBox, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}}
	out, err := converter.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(out.Body), `"192.0.2.53"`) != 1 {
		t.Error("duplicate policy resolver")
	}
	report, err := converter.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var result inspect.Report
	if err := json.Unmarshal(report.Body, &result); err != nil || result.DNSStatus != "dns_policy_dropped" || len(result.Warnings) == 0 {
		t.Errorf("missing empty policy warning: %s", report.Body)
	}
}

func TestProxyResolversStayScoped(t *testing.T) {
	f := stubFetcher{`proxies:
  - {name: fixture, type: trojan, server: node.example, port: 443, password: fixture}
dns:
  nameserver: [192.0.2.53]
  proxy-server-nameserver: [192.0.2.55]
  proxy-server-nameserver-policy: {"+.example": [192.0.2.56]}
`}
	converter := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox, ir.TargetSurge6} {
		opts := ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}}
		out, err := converter.Convert(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		if target == ir.TargetClash {
			if !strings.Contains(string(out.Body), "proxy-server-nameserver-policy") || !strings.Contains(string(out.Body), "192.0.2.55") {
				t.Error("missing native proxy DNS")
			}
			continue
		}
		if target == ir.TargetSingBox {
			var doc struct {
				DNS struct {
					Servers []struct{ Tag, Server string }
					Rules   []struct {
						Server string
						Domain []string
						Suffix []string `json:"domain_suffix"`
					}
					Final string
				}
			}
			if json.Unmarshal(out.Body, &doc) != nil || strings.HasPrefix(doc.DNS.Final, "dns-proxy") {
				t.Fatal("proxy resolver used as global DNS")
			}
			hosts := map[string]string{}
			for _, server := range doc.DNS.Servers {
				hosts[server.Tag] = server.Server
			}
			if hosts["dns-proxy"] != "192.0.2.55" || hosts["dns-proxy-policy-0"] != "192.0.2.56" {
				t.Fatalf("proxy DNS missing: %v", hosts)
			}
			for _, rule := range doc.DNS.Rules {
				if strings.HasPrefix(rule.Server, "dns-proxy") && (len(rule.Domain) != 1 || rule.Domain[0] != "node.example" || len(rule.Suffix) != 0) {
					t.Fatal("proxy resolver applied to unrelated domains")
				}
			}
			opts.StrictDNS = true
			if _, err := converter.Convert(t.Context(), opts); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if strings.Contains(string(out.Body), "192.0.2.55") || strings.Contains(string(out.Body), "192.0.2.56") {
			t.Errorf("%s promoted proxy-only DNS", target)
		}
		report, err := converter.Inspect(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		var result inspect.Report
		if err := json.Unmarshal(report.Body, &result); err != nil || result.DNSStatus != "dns_policy_dropped" || len(result.Warnings) == 0 {
			t.Errorf("%s missing proxy resolver warning", target)
		}
		opts.StrictDNS = true
		if _, err := converter.Convert(t.Context(), opts); err == nil {
			t.Errorf("%s strict dropped proxy DNS", target)
		}
	}
}

func TestLoonHysteria2Conversion(t *testing.T) {
	const source = "[Proxy]\nhy = Hysteria2,hy.example,443,\"sample\",server-ports=\"443,8443-8450\",hop-interval=45,download-bandwidth=100,up-mbps=12"
	const obfs = ",salamander-password=example"
	digest := strings.Repeat("0", 64)
	for _, tc := range []struct {
		target ir.Target
		fields string
		want   []string
	}{
		{ir.TargetClash, obfs + ",tls-cert-sha256=" + digest, []string{"obfs: salamander", "obfs-password: example", "12 Mbps", "100 Mbps", "hop-interval: 45", digest}},
		{ir.TargetSingBox, obfs + ",tls-pubkey-sha256=" + digest, []string{`"salamander"`, `"example"`, `"up_mbps":12`, `"down_mbps":100`, `"hop_interval":"45s"`, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}},
		{ir.TargetSurge6, "", []string{"download-bandwidth=100"}},
		{ir.TargetLoon, "", []string{"hop-interval=45", "download-bandwidth=100"}},
	} {
		e := New(stubFetcher{source + tc.fields}, nil)
		out, err := e.Convert(t.Context(), ir.ConversionOptions{Target: tc.target, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}})
		if err != nil {
			t.Fatal(err)
		}
		body := strings.ReplaceAll(string(out.Body), ": ", ":")
		for _, want := range tc.want {
			if !strings.Contains(body, strings.ReplaceAll(want, ": ", ":")) {
				t.Errorf("%s lost %q", tc.target, want)
			}
		}
	}
	for _, target := range []ir.Target{ir.TargetLoon, ir.TargetSurge6} {
		e := New(stubFetcher{source + obfs}, nil)
		out, err := e.Inspect(t.Context(), ir.ConversionOptions{Target: target, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}})
		var report inspect.Report
		if err != nil || json.Unmarshal(out.Body, &report) != nil || len(report.FilteredNodes) != 1 || report.OutputNodes != 0 || !strings.Contains(string(out.Body), "Hysteria2 混淆") {
			t.Errorf("missing %s filtering reason: %v, %s", target, err, out.Body)
		}
	}
}

// https://getsurfboard.com/docs/profile-format/proxy/external-proxy/hysteria2
// does not document a multi-value ALPN field for Hysteria2.
func TestHysteria2ALPNDiagnostics(t *testing.T) {
	const source = "[Proxy]\nhy = Hysteria2,hy.example,443,password=sample,up-mbps=12,alpn=h3"
	for _, tc := range []struct {
		target    ir.Target
		extra     string
		truncated bool
	}{
		{ir.TargetSurfboard, ",h3-29", true},
		{ir.TargetSurfboard, "", false},
		{ir.TargetSurge4, ",h3-29", false},
		{ir.TargetSurge6, ",h3-29", false},
		{ir.TargetLoon, ",h3-29", false},
	} {
		e := New(stubFetcher{source + tc.extra}, nil)
		opts := ir.ConversionOptions{Target: tc.target, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}}
		diag, err := e.Inspect(t.Context(), opts)
		var report inspect.Report
		if err != nil || json.Unmarshal(diag.Body, &report) != nil {
			t.Fatalf("%s inspection failed: %v", tc.target, err)
		}
		warnings := strings.Join(report.Warnings, " ")
		if strings.Contains(warnings, "ALPN") != tc.truncated {
			t.Errorf("%s extra=%q: unexpected ALPN diagnostic: %s", tc.target, tc.extra, warnings)
		}
		if tc.target == ir.TargetSurge4 {
			if report.OutputNodes != 0 || len(report.FilteredNodes) != 1 || !strings.Contains(report.FilteredNodes[0].Reason, "hysteria2") {
				t.Errorf("expected Surge 4 protocol filtering before ALPN selection: %+v", report)
			}
			continue
		}
		out, err := e.Convert(t.Context(), opts)
		if err != nil || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "上行带宽") {
			t.Errorf("%s: expected bandwidth diagnostic: %v %v", tc.target, out.Meta.Warnings, err)
		}
		if tc.truncated && (!strings.Contains(string(out.Body), "alpn=h3") || strings.Contains(string(out.Body), "h3-29") ||
			!strings.Contains(strings.Join(out.Meta.Warnings, " "), "ALPN")) {
			t.Errorf("%s: missing truncation or diagnostic: %s %v", tc.target, out.Body, out.Meta.Warnings)
		}
	}
}

func TestHysteria2TextBandwidthAndALPN(t *testing.T) {
	const source = "[Proxy]\nhy = Hysteria2,hy.example,443,\"sample\",download-bandwidth=100,alpn=h3,h3-29"
	for _, target := range []ir.Target{ir.TargetLoon, ir.TargetSurge6, ir.TargetClash} {
		for _, up := range []string{"", ",up-mbps=12"} {
			e := New(stubFetcher{source + up}, nil)
			opts := ir.ConversionOptions{Target: target, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}}
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			body := string(out.Body)
			if target != ir.TargetClash && (!strings.Contains(body, `alpn="h3,h3-29"`) || !strings.Contains(body, "download-bandwidth=100")) {
				t.Errorf("%s lost ALPN or download bandwidth", target)
			}
			diag, err := e.Inspect(t.Context(), opts)
			var report inspect.Report
			if err != nil || json.Unmarshal(diag.Body, &report) != nil {
				t.Fatalf("%s inspection failed: %v", target, err)
			}
			wantWarning := target != ir.TargetClash && up != ""
			if strings.Contains(strings.Join(report.Warnings, " "), "Hysteria2 上行带宽") != wantWarning {
				t.Errorf("%s %s: unexpected warnings %v", target, up, report.Warnings)
			}
		}
	}
}

func TestLoonVLESSTransportConversion(t *testing.T) {
	const source = "[Proxy]\nn = VLESS,node.example,443,\"52396e06-041a-4cc2-be5c-8525eb457809\",over-tls=true,transport="
	const grpc = `grpc,grpc-service-name="sample-game"`
	const xhttp = `xhttp,path="/x",host="n.example",xhttp-mode=stream-up,xhttp-header="Accept-Language: zh-CN,en-US",xhttp-header="X-Example: abc"`
	for _, tc := range []struct {
		target    ir.Target
		transport string
		want      []string
	}{
		{ir.TargetClash, grpc, []string{"grpc-service-name: sample-game"}},
		{ir.TargetSingBox, grpc, []string{`"service_name": "sample-game"`}},
		{ir.TargetClash, xhttp, []string{"mode: stream-up", "Accept-Language: zh-CN,en-US", "X-Example: abc"}},
	} {
		e := New(stubFetcher{source + tc.transport}, nil)
		out, err := e.Convert(t.Context(), ir.ConversionOptions{Target: tc.target, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range tc.want {
			if !strings.Contains(string(out.Body), want) {
				t.Errorf("%s lost %q: %s", tc.target, want, out.Body)
			}
		}
	}
	e := New(stubFetcher{source + xhttp}, nil)
	out, err := e.Inspect(t.Context(), ir.ConversionOptions{Target: ir.TargetSingBox, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}})
	var report inspect.Report
	if err != nil || json.Unmarshal(out.Body, &report) != nil || len(report.FilteredNodes) != 1 || !strings.Contains(string(out.Body), "xhttp") {
		t.Errorf("expected sing-box XHTTP rejection: %v, %s", err, out.Body)
	}
}

// https://nsloon.app/docs/Node/ documents v4 for Snell with an omitted version.
// https://manual.nssurge.com/policies/overview.html specifies v4 for share links.
func TestINISnellDefaults(t *testing.T) {
	const prefix = "[Proxy]\ns = snell,snell.example,6161,"
	for _, tc := range []struct {
		fields  string
		version int
		warn    bool
	}{
		{"psk=sample", 4, true},
		{`psk="sample,key",obfs=http`, 4, true},
		{"psk=sample,obfs=http,obfs-uri=/", 4, true},
		{"psk=sample,obfs-name=http", 4, true},
		{"psk=sample,tfo=true", 4, true},
		{"psk=sample,block-quic=auto", 4, true},
		{"psk=sample,block-quic=off", 4, true},
		{"psk=sample,block-quic=adaptive", 4, true},
		{"psk=sample,ip-version=dual", 4, true},
		{"psk=sample,udp-port=6162", 4, true},
		{"psk=sample,block-quic=false", 4, true},
		{"psk=sample,udp=false,tfo=true", 4, true},
		{`"sample,key"`, 4, true},
		{"psk=sample,udp=false", 4, true},
		{"psk=sample,server-dns=192.0.2.53", 4, true},
		{"psk=sample,version=1", 1, false},
		{"psk=sample,version=5", 5, false},
		{`"sample",version=4`, 4, false},
	} {
		e := New(stubFetcher{prefix + tc.fields}, nil)
		opts := ir.ConversionOptions{SourceURLs: []string{"https://source.example/sub"}, Target: ir.TargetClash, NodeListOnly: true}
		out, err := e.Convert(t.Context(), opts)
		var cfg struct {
			Proxies []struct{ Version int }
		}
		if err != nil || yaml.Unmarshal(out.Body, &cfg) != nil || len(cfg.Proxies) != 1 || cfg.Proxies[0].Version != tc.version {
			t.Errorf("%s: unexpected Snell version %v, err=%v", tc.fields, cfg.Proxies, err)
		}
		diag, err := e.Inspect(t.Context(), opts)
		var report inspect.Report
		if err != nil || json.Unmarshal(diag.Body, &report) != nil {
			t.Fatalf("inspection failed: %v", err)
		}
		warning := strings.Join(report.Warnings, " ")
		if strings.Contains(warning, "Snell") != tc.warn || strings.Contains(warning, "sample") ||
			(tc.warn && (strings.Contains(warning, "v1") || !strings.Contains(warning, "v4"))) {
			t.Errorf("%s: unexpected version diagnostic %q", tc.fields, warning)
		}
	}
}

func TestLoonSnellAndMieru(t *testing.T) {
	const prefix = "[Proxy]\ns = Snell,server.example,443,"
	const mixed = "[Proxy]\ns4 = Snell,sn.example,6161,psk=abc\ns5 = Snell,sn.example,6162,psk=abc,version=5"
	for _, tc := range []struct {
		target ir.Target
		source string
		want   []string
	}{
		{ir.TargetLoon, mixed, []string{`Snell,sn.example,6161,"abc",version=4`, `Snell,sn.example,6162,"abc",version=5`}},
		{ir.TargetClash, mixed, []string{"version: 4", "version: 5"}},
		{ir.TargetSurge6, prefix + "psk=abc", []string{"version=4"}},
		{ir.TargetSingBox, prefix + "psk=abc", []string{`"version": 4`}},
		{ir.TargetLoon, prefix + `"sample,key",version=4,obfs=http,obfs-host=cdn.example,obfs-uri=/http,udp=true`, []string{`Snell,server.example,443,"sample,key",version=4`, "obfs=http", "obfs-host=cdn.example", "obfs-uri=/http", "udp=true"}},
		{ir.TargetLoon, prefix + `psk="sample",version=5`, []string{`Snell,server.example,443,"sample",version=5`}},
		{ir.TargetSurge6, prefix + `"sample-key",version=4`, []string{"psk=sample-key"}},
		{ir.TargetSingBox, prefix + `"sample",version=4,obfs=http,obfs-host=cdn.example,udp=false`, []string{`"type": "snell"`, `"version": 4`, `"psk": "sample"`, `"obfs_mode": "http"`, `"obfs_host": "cdn.example"`, `"network": "tcp"`}},
		{ir.TargetSingBox, `{"outbounds":[{"type":"snell","tag":"s","server":"server.example","server_port":443,"version":6,"psk":"example-key-6","reuse":true,"mode":"unshaped","userkey":"fixture"}]}`, []string{`"version": 6`, `"mode": "unshaped"`, `"reuse": true`, `"userkey": "fixture"`}},
		{ir.TargetSingBox, "proxies:\n  - {name: node, server: n.example, port: 443, type: snell, version: 4, psk: example, obfs-opts: {mode: tls}}", []string{`"obfs_mode": "tls"`}},
		{ir.TargetSingBox, prefix + `psk="sample",version=5,udp=true`, []string{`"version": 4`, `"psk": "sample"`}},
		{ir.TargetLoon, `proxies:
  - {name: m, type: mieru, server: mr.example, port: 8443, username: 'user,1', password: 'a=b', transport: TCP, udp: true}`, []string{`mieru,mr.example,8443,"user,1","a=b",udp=true`}},
		{ir.TargetLoon, "[Proxy]\nm = mieru,mr.example,8443,\"user\",\"pass\"", []string{`mieru,mr.example,8443,"user","pass",udp=false`}},
		{ir.TargetLoon, `{"outbounds":[{"type":"snell","tag":"s","server":"server.example","server_port":443,"psk":"test","version":4,"obfs_mode":"http"}]}`, []string{`Snell,server.example,443,"test",version=4`, "obfs-host=bing.com"}},
	} {
		e := New(stubFetcher{tc.source}, nil)
		out, err := e.Convert(t.Context(), ir.ConversionOptions{Target: tc.target, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}})
		if err != nil {
			t.Errorf("conversion to %s: %v", tc.target, err)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(string(out.Body), want) {
				t.Errorf("%s: missing %s in %s", tc.target, want, out.Body)
			}
		}
	}
}

func TestSnellMieruIncompatibleOptions(t *testing.T) {
	for _, tc := range []struct {
		target ir.Target
		fields string
	}{
		{ir.TargetSingBox, "type: snell, version: 3, psk: example"},
		{ir.TargetSingBox, "type: snell, version: 6, psk: short"},
		{ir.TargetLoon, "type: snell, version: 6, psk: example-key-6"},
		{ir.TargetLoon, "type: snell, version: 3, psk: example"},
		{ir.TargetLoon, "type: snell, version: 4, psk: example, obfs-opts: {mode: tls}"},
		{ir.TargetSingBox, "type: snell, version: 4, psk: example, obfs-opts: {mode: unsupported}"},
		{ir.TargetLoon, "type: mieru, username: user, password: pass, transport: UDP"},
		{ir.TargetLoon, "type: mieru, username: user, password: pass, port-range: 443-445"},
	} {
		e := New(stubFetcher{"proxies:\n  - {name: node, server: n.example, port: 443, " + tc.fields + "}\n"}, nil)
		out, err := e.Inspect(t.Context(), ir.ConversionOptions{Target: tc.target, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}})
		var report inspect.Report
		if err != nil || json.Unmarshal(out.Body, &report) != nil || report.OutputNodes != 0 || len(report.FilteredNodes) != 1 {
			t.Errorf("%s: expected incompatible node to be filtered: %s", tc.target, tc.fields)
		}
	}
}
