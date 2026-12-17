package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func fidelityEngine(source string) *Engine {
	f := stubFetcher{source}
	return New(f, ruleset.New(f, 8, 1<<20, 0))
}

func checkStrictFilter(t *testing.T, e *Engine, target ir.Target, reason string) {
	t.Helper()
	opts := dnsOptions(target)
	out, err := e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(strings.Join(out.Meta.Warnings, " "), reason) {
		t.Errorf("%s: missing warning for %q: %v, %v", target, reason, out.Meta.Warnings, err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil || !strings.Contains(string(diag.Body), reason) || !strings.Contains(string(diag.Body), `"outputNodes": 1`) || !strings.Contains(string(diag.Body), `"filteredNodes": [`) {
		t.Errorf("%s: inspection must explain the missing node: %v", target, err)
	}
	opts.StrictDNS = true
	for _, run := range []func() (Output, error){func() (Output, error) { return e.Convert(t.Context(), opts) }, func() (Output, error) { return e.Inspect(t.Context(), opts) }} {
		_, err = run()
		var ce Error
		if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" || !strings.Contains(ce.Detail, reason) {
			t.Errorf("%s: wrong strict error %v", target, err)
		}
	}
}

func TestSurgeSnellReuse(t *testing.T) {
	const base = "[Proxy]\nF = ss, ss.example, 443, encrypt-method=aes-128-gcm, password=fixture\nN = snell, node.example, 443, psk=fixture, version=4"
	for _, suffix := range []string{"", ", reuse=false", ", ReUse=TrUE", ", reuse=true"} {
		e := fidelityEngine(base + suffix + "\n")
		out, err := e.Convert(t.Context(), dnsOptions(ir.TargetSingBox))
		on := strings.HasSuffix(strings.ToLower(suffix), "true")
		if err != nil || !strings.Contains(string(out.Body), `"type": "snell"`) || strings.Contains(string(out.Body), `"reuse": true`) != on {
			t.Errorf("Snell %q: %v", suffix, err)
		}
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSurge6, ir.TargetLoon} {
			if on {
				checkStrictFilter(t, e, target, "reuse")
				continue
			}
			body, err := e.Convert(t.Context(), dnsOptions(target))
			if err != nil || !strings.Contains(string(body.Body), "node.example") {
				t.Errorf("lost Snell %s %q: %v", target, suffix, err)
			}
		}
	}
}

func TestAnyTLSIdleSessionOptions(t *testing.T) {
	const mihomo = "proxies:\n  - {name: N, type: anytls, server: node.example, port: 443, password: fixture, idle-session-check-interval: 45, idle-session-timeout: 90, min-idle-session: 0}\n"
	const sing = `{"outbounds":[{"tag":"N","type":"anytls","server":"node.example","server_port":443,"password":"fixture","tls":{"enabled":true},"idle_session_check_interval":"45s","idle_session_timeout":"1m30s","min_idle_session":0}]}`
	for _, src := range []string{mihomo, sing} {
		e := fidelityEngine(src)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox, ir.TargetStash, ir.TargetMixed} {
			opts := dnsOptions(target)
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Errorf("%s: %v", target, err)
				continue
			}
			body := string(out.Body)
			switch target {
			case ir.TargetClash:
				for _, key := range []string{"idle-session-check-interval: 45", "idle-session-timeout: 90", "min-idle-session: 0"} {
					if !strings.Contains(body, key) {
						t.Errorf("%s missing %s", target, key)
					}
				}
			case ir.TargetSingBox:
				if !strings.Contains(body, `"idle_session_check_interval": "45s"`) || !strings.Contains(body, `"min_idle_session": 0`) || (!strings.Contains(body, `"idle_session_timeout": "90s"`) && !strings.Contains(body, `"idle_session_timeout": "1m30s"`)) {
					t.Error("sing-box lost idle session options")
				}
			default:
				if strings.Contains(body, "idle-session") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "AnyTLS") {
					t.Errorf("%s missing idle settings warning", target)
				}
				opts.StrictDNS = true
				_, err = e.Convert(t.Context(), opts)
				var ce Error
				if !errors.As(err, &ce) || ce.Status != 422 {
					t.Errorf("expected strict error, got %v", err)
				}
			}
		}
	}
	subsec := fidelityEngine(strings.Replace(sing, "45s", "450ms", 1))
	out, err := subsec.Convert(t.Context(), dnsOptions(ir.TargetClash))
	if err != nil || strings.Contains(string(out.Body), "idle-session-check-interval") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "idle_session_check_interval") {
		t.Errorf("precision loss not explained: %v", err)
	}
	bad := fidelityEngine(strings.Replace(mihomo, "interval: 45", "interval: invalid", 1))
	_, err = bad.Convert(t.Context(), dnsOptions(ir.TargetClash))
	var ce Error
	if !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "no_nodes" || !strings.Contains(ce.Detail, "idle-session-check-interval") {
		t.Errorf("invalid AnyTLS interval must explain the rejection: %v", err)
	}
}

func TestVisionNeedsTLSOrReality(t *testing.T) {
	const base = "proxies:\n  - {name: F, type: ss, server: ss.example, port: 443, cipher: aes-128-gcm, password: fixture}\n  - {name: V, type: vless, server: node.example, port: 443, uuid: 11111111-1111-4111-8111-111111111111, flow: xtls-rprx-vision"
	e := fidelityEngine(base + "}\n")
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash, ir.TargetLoon, ir.TargetQuanX, ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG} {
		checkStrictFilter(t, e, target, "Vision")
		for _, extra := range []string{", tls: true", ", reality-opts: {public-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA, short-id: '01'}"} {
			good := fidelityEngine(base + extra + "}\n")
			report, err := good.Inspect(t.Context(), dnsOptions(target))
			if err != nil || !strings.Contains(string(report.Body), `"outputNodes": 2`) {
				t.Errorf("%s lost valid Vision %s: %v", target, extra, err)
			}
		}
	}
}

func TestUnsupportedECHReportsFilteredNodes(t *testing.T) {
	const other = "proxies:\n  - {name: F, type: ss, server: ss.example, port: 443, cipher: aes-128-gcm, password: fixture}\n"
	const vm = "  - {name: E, type: vmess, server: ech.example, port: 443, uuid: 11111111-1111-4111-8111-111111111111, tls: true, ech-opts: {enable: true, config: AQID}}\n"
	e := fidelityEngine(other + vm)
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetQuan, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX, ir.TargetSurge4, ir.TargetClashR} {
		checkStrictFilter(t, e, target, "ECH")
		opts := dnsOptions(target)
		opts.Preserve = false
		diag, err := e.Inspect(t.Context(), opts)
		if err != nil || !strings.Contains(string(diag.Body), `"outputNodes": 2`) {
			t.Errorf("%s: unexpected filtering with preserve=0: %v", target, err)
		}
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetSurge6} {
		diag, err := e.Inspect(t.Context(), dnsOptions(target))
		if err != nil || !strings.Contains(string(diag.Body), `"echOutputNodes": 1`) {
			t.Errorf("%s: ECH lost: %v", target, err)
		}
	}
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG} {
		e := fidelityEngine(other + strings.Replace(vm, "type: vmess", "type: vless", 1))
		diag, err := e.Inspect(t.Context(), dnsOptions(target))
		if err != nil || !strings.Contains(string(diag.Body), `"echOutputNodes": 1`) {
			t.Errorf("%s: representable URI ECH lost: %v", target, err)
		}
	}
}

func TestRejectOnlyPrimaryAndRemoteDNS(t *testing.T) {
	const source = "proxies:\n  - {name: node, type: trojan, server: one.example, port: 443, password: fixture}\ndns:\n  enable: true\n  nameserver: ['https://1.1.1.1/dns-query']\n"
	const ini = "[custom]\ncustom_proxy_group=Only`select`[]REJECT\nruleset=Only,[]FINAL\n"
	opts := dnsOptions(ir.TargetSingBox)
	opts.ConfigURL = "https://cfg.example/test.ini"
	f := dialerFetcher{opts.SourceURLs[0]: source, opts.ConfigURL: ini}
	e := New(f, ruleset.New(f, 8, 1<<20, 0))
	for _, run := range []func() (Output, error){
		func() (Output, error) { return e.Convert(t.Context(), opts) },
		func() (Output, error) { return e.Inspect(t.Context(), opts) },
	} {
		_, err := run()
		var ce Error
		if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" {
			t.Fatalf("missing detour with a reject-only group: %v", err)
		}
	}

	opts.Preserve = false
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS struct {
			Final   string
			Servers []struct{ Tag, Server string }
			Rules   []map[string]any
		}
	}
	if err := json.Unmarshal(out.Body, &cfg); err != nil {
		t.Fatal(err)
	}
	d := cfg.DNS
	if len(d.Servers) != 1 || d.Servers[0].Tag != "dns-bootstrap" || d.Final != d.Servers[0].Tag ||
		len(d.Rules) != 1 || len(d.Rules[0]) != 1 || d.Rules[0]["action"] != "reject" {
		t.Fatalf("expected bootstrap and unconditional DNS reject, got %+v", d)
	}

	opts.Preserve = true
	f[opts.SourceURLs[0]] = strings.Replace(source, "/dns-query", "/dns-query#DIRECT", 1)
	out, err = e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(string(out.Body), `"server": "1.1.1.1"`) {
		t.Fatalf("lost explicit direct resolver: %v", err)
	}
}

func TestTextRejectPoliciesAndLAN(t *testing.T) {
	const ini = "[custom]\ncustom_proxy_group=Filters`select`[]REJECT-DROP`[]REJECT-TINYGIF`[]DIRECT\n" +
		"ruleset=REJECT-DROP,[]DOMAIN,drop.example\nruleset=REJECT-TINYGIF,[]DOMAIN-SUFFIX,gif.example\n" +
		"ruleset=DIRECT,[]GEOIP,LAN\nruleset=REJECT-TINYGIF,[]FINAL\n"
	for _, tc := range []struct {
		target    ir.Target
		drop, gif string
		loss      bool
	}{
		{ir.TargetSurge6, "REJECT-DROP", "REJECT-TINYGIF", false},
		{ir.TargetSurge4, "REJECT-DROP", "REJECT-TINYGIF", false},
		{ir.TargetLoon, "REJECT-DROP", "REJECT-IMG", false},
		{ir.TargetSurfboard, "REJECT", "REJECT-TINYGIF", true},
		{ir.TargetQuanX, "reject", "reject", true},
	} {
		t.Run(string(tc.target), func(t *testing.T) {
			opts := dnsOptions(tc.target)
			opts.ConfigURL = "https://cfg.example/test.ini"
			f := dialerFetcher{opts.SourceURLs[0]: "proxies:\n  - {name: REJECT-IMG, udp: true, type: trojan, server: one.example, port: 443, password: fixture}\n", opts.ConfigURL: ini}
			e := New(f, ruleset.New(f, 8, 1<<20, 0))
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			body := strings.ReplaceAll(string(out.Body), " ", "")
			key, final := "IP-CIDR6,", "FINAL,"
			if tc.target == ir.TargetQuanX {
				key, final = "ip6-cidr,", "final,"
			}
			for _, want := range []string{"drop.example," + tc.drop + "\n", "gif.example," + tc.gif + "\n", final + tc.gif + "\n", tc.drop + "," + tc.gif + ",", key + "fc00::/7,", key + "fe80::/10,", key + "::1/128,"} {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q", want)
				}
			}
			if tc.target == ir.TargetLoon && strings.Contains(body, "\nREJECT-IMG=") {
				t.Error("Loon node shadows native policy")
			}
			diag, err := e.Inspect(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			if tc.loss || tc.target == ir.TargetLoon {
				for _, want := range []string{"Filters", "REJECT-TINYGIF", "DOMAIN-SUFFIX", "MATCH"} {
					if !strings.Contains(strings.Join(out.Meta.Warnings, " "), want) || !strings.Contains(string(diag.Body), want) {
						t.Errorf("missing %q in conversion or inspection: %v", want, out.Meta.Warnings)
					}
				}
			}
			opts.StrictDNS = true
			_, err = e.Convert(t.Context(), opts)
			var ce Error
			if tc.loss && (!errors.As(err, &ce) || ce.Status != 422 || ce.Code != "rule_incompatible") || !tc.loss && err != nil {
				t.Errorf("unexpected strict result: %v", err)
			}
		})
	}
}

func TestHysteria2OmittedFields(t *testing.T) {
	const source = "proxies:\n  - {name: ok, type: ss, server: ok.example, port: 443, cipher: aes-128-gcm, password: fixture}\n  - {name: hy, type: hysteria2, server: hy.example, port: 443, password: fixture, up: 12, down: 100, ports: '444-450', hop-interval: 40}\n"
	for _, target := range []ir.Target{ir.TargetQuanX, ir.TargetQuan, ir.TargetMixed, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetShadowrocket, ir.TargetSurge6, ir.TargetLoon, ir.TargetSurfboard, ir.TargetClash, ir.TargetSingBox} {
		t.Run(string(target), func(t *testing.T) {
			opts := dnsOptions(target)
			e := fidelityEngine(source)
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			diag, err := e.Inspect(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			all := target == ir.TargetQuanX || ir.IsURIListTarget(target)
			for field, want := range map[string]bool{"UpMbps": all || ir.IsTextTarget(target), "DownMbps": all, "HopIntervalSeconds": all} {
				if strings.Contains(strings.Join(out.Meta.Warnings, " "), field) != want || strings.Contains(string(diag.Body), field) != want {
					t.Errorf("%s missing or misleading diagnostics: %v", field, out.Meta.Warnings)
				}
			}
			if all {
				opts.StrictDNS = true
				_, err = e.Convert(t.Context(), opts)
				var ce Error
				if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" {
					t.Errorf("expected strict loss: %v", err)
				}
			}
		})
	}
}

func TestDialerProxyReasonByCapability(t *testing.T) {
	const source = "proxies:\n  - {name: entry, type: trojan, server: ok.example, port: 443, password: fixture}\n  - {name: exit, type: trojan, server: other.example, port: 443, password: fixture, dialer-proxy: entry}\n"
	e := fidelityEngine(source)
	for _, target := range []ir.Target{ir.TargetStash, ir.TargetClash, ir.TargetSingBox} {
		opts := dnsOptions(target)
		out, err := e.Convert(t.Context(), opts)
		if err != nil || strings.Contains(string(out.Body), "other.example") == (target == ir.TargetStash) {
			t.Errorf("%s filtered wrong node: %v", target, err)
		}
		diag, err := e.Inspect(t.Context(), opts)
		if err != nil || strings.Contains(string(diag.Body), "目标不支持 dialer-proxy") != (target == ir.TargetStash) {
			t.Errorf("%s wrong reason: %v", target, err)
		}
	}
}

func TestSurgeIPv6DNSWithAndWithoutDirectFragment(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		for _, fragment := range []string{"", "#DIRECT"} {
			e := fidelityEngine("[General]\ndns-server = 2400:3200::1" + fragment + "\n[Proxy]\nn = trojan, n.example, 443, password=fixture\n")
			for _, preserve := range []bool{false, true} {
				for _, sets := range []bool{false, true} {
					opts := dnsOptions(target)
					opts.Preserve, opts.RuleSetMode = preserve, sets
					out, err := e.Convert(t.Context(), opts)
					body := string(out.Body)
					want := target != ir.TargetClashR && preserve && fragment != ""
					if err != nil || strings.Contains(body, "2400:3200::1#") || strings.Contains(body, "[2400:3200::1]#DIRECT") != want {
						t.Errorf("%s %q preserve=%v sets=%v: wrong DNS output (%v)", target, fragment, preserve, sets, err)
					}
				}
			}
		}
	}
}
