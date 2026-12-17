package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

var lossNodesR38 = []struct {
	id, node string
	target   ir.Target
}{
	{"stls", "  - {name: Lost-38, type: trojan, server: n.example, port: 443, password: p, shadow-tls-opts: {host: n.example, password: p, version: 3}}\n", ir.TargetSingBox},
	{"ssplugin", "  - {name: Lost-38, type: ss, server: n.example, port: 443, cipher: aes-128-gcm, password: p, plugin: shadow-tls, plugin-opts: {host: n.example, password: p, version: 3}}\n", ir.TargetSingBox},
	{"pin", "  - {name: Lost-38, type: trojan, server: n.example, port: 443, password: p, fingerprint: \"aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99\"}\n", ir.TargetSingBox},
	{"socks5tls", "  - {name: Lost-38, type: socks5, server: n.example, port: 443, username: u, password: p, tls: true}\n", ir.TargetSingBox},
	{"hy2obfs", "  - {name: Lost-38, type: hysteria2, server: n.example, port: 443, password: p, obfs: salamander, obfs-password: q}\n", ir.TargetSurge6},
	{"snellv3", "  - {name: Lost-38, type: snell, server: n.example, port: 443, psk: p, version: 3}\n", ir.TargetLoon},
	{"loonmieru", "  - {name: Lost-38, type: mieru, server: n.example, port: 443, username: u, password: p, transport: TCP, multiplexing: MULTIPLEXING_LOW}\n", ir.TargetLoon},
}

func TestR38NodeLoss(t *testing.T) {
	for _, tc := range lossNodesR38 {
		t.Run(tc.id, func(t *testing.T) {
			e, opts := fidelityEngine(r32Clash+tc.node), dnsOptions(tc.target)
			out, err := e.Convert(t.Context(), opts)
			if err != nil || !strings.Contains(string(out.Body), "ok.example") {
				t.Fatalf("missing trojan control: %v", err)
			}
			diag, err := e.Inspect(t.Context(), opts)
			var report inspect.Report
			if err != nil || json.Unmarshal(diag.Body, &report) != nil || report.OutputNodes != 1 || len(report.FilteredNodes) != 1 {
				t.Fatalf("wrong loss report: %+v, %v", report, err)
			}
			reason := report.FilteredNodes[0].Reason
			for _, ws := range [][]string{out.Meta.Warnings, report.Warnings} {
				if reason == "" || !strings.Contains(strings.Join(ws, " "), "Lost-38") || !strings.Contains(strings.Join(ws, " "), reason) {
					t.Errorf("missing node name or reason %q in warnings %v", reason, ws)
				}
			}
			checkStrictFilter(t, e, tc.target, reason)
			_, err = fidelityEngine("proxies:\n"+tc.node).Convert(t.Context(), opts)
			var ce Error
			if !errors.As(err, &ce) || ce.Code != "no_nodes" || ce.Status != 400 || !strings.Contains(ce.Detail, reason) {
				t.Errorf("single node: %v", err)
			}
			opts.StrictDNS, opts.Exclude = true, "^Lost-38$"
			if excluded, err := e.Convert(t.Context(), opts); err != nil || len(excluded.Meta.Warnings) != 0 {
				t.Errorf("intentional exclusion: %v %v", err, excluded.Meta.Warnings)
			}
		})
	}
}

func TestKernelConfigsR38(t *testing.T) {
	dir := os.Getenv("SUBWEB_R38_DUMP")
	if dir != "" {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id, src string, opts ir.ConversionOptions) {
		t.Helper()
		e := fidelityEngine(src)
		out, err := e.Convert(t.Context(), opts)
		if err != nil {
			t.Fatal(id, err)
		}
		diag, err := e.Inspect(t.Context(), opts)
		if err != nil {
			t.Fatal(id, err)
		}
		if dir != "" {
			for suffix, data := range map[string][]byte{"": out.Body, ".diag": diag.Body} {
				name := filepath.Join(dir, id+"."+string(opts.Target)+suffix)
				if err := os.WriteFile(name, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, tc := range lossNodesR38 {
		if tc.target == ir.TargetSingBox {
			check("02-"+tc.id, r32Clash+tc.node, dnsOptions(tc.target))
		}
	}
	o := dnsOptions(ir.TargetClash)
	check("03-missing", r38DNS+"  fake-ip-filter: ['*.lan', 'rule-set:cn']\n", o)
	o.RuleSetMode = true
	check("03-emitted", r38DNS+"  fake-ip-filter: ['rule-set:geosite-cn']\n", o)
	check("03-rule", r38DNS+"  fake-ip-filter-mode: rule\n  fake-ip-filter: ['RULE-SET,cn,real-ip','MATCH,fake-ip']\n", o)
	check("14-auto", autoR38, dnsOptions(ir.TargetSingBox))
	check("12-flow", r32Clash+"  - {name: V, type: vless, server: node.example, port: 443, uuid: "+r32ID+", tls: true, flow: vision}\n", dnsOptions(ir.TargetStash))
	check("13-sections", r32Clash+"tun: {}\nsniffer: {}\nlisteners: []\nexperimental: {}\nsub-rules: {}\nprofile: {}\n", dnsOptions(ir.TargetClash))
	check("09-proxy", proxyR38, dnsOptions(ir.TargetSingBox))
	check("09-policy", proxyR38+proxyPolicyR38, dnsOptions(ir.TargetSingBox))
	for _, field := range []string{"nameserver-policy", "proxy-server-nameserver-policy"} {
		check("08-"+field, policySourceR38(field, "geosite-cn"), o)
		check("08-drop-"+field, policySourceR38(field, "cn"), o)
	}
	for name, filter := range filtersR38 {
		check("04-"+name, fallbackR38+filter+"\n", dnsOptions(ir.TargetSingBox))
	}
}

const r38DNS = r32Clash + `rule-providers:
  cn:
    type: inline
    behavior: domain
    payload: ['+.example.org']
dns:
  enable: true
  enhanced-mode: fake-ip
  nameserver: [223.5.5.5]
`

func TestR38FakeIP(t *testing.T) {
	for _, tc := range []struct {
		id, extra, keep string
		mode, drop      bool
	}{
		{"missing", "  fake-ip-filter: ['*.lan', 'rule-set:cn']", "*.lan", false, true},
		{"rule", "  fake-ip-filter-mode: rule\n  fake-ip-filter: ['RULE-SET,cn,real-ip','MATCH,fake-ip']", "MATCH,fake-ip", true, true},
		{"emitted", "  fake-ip-filter: ['rule-set:geosite-cn']", "rule-set:geosite-cn", true, false},
		{"partial", "  fake-ip-filter: ['rule-set:geosite-cn,cn']", "rule-set:geosite-cn", true, true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			opts := dnsOptions(ir.TargetClash)
			opts.RuleSetMode = tc.mode
			e := fidelityEngine(r38DNS + tc.extra + "\n")
			out, err := e.Convert(t.Context(), opts)
			if err != nil || !strings.Contains(string(out.Body), tc.keep) || strings.Contains(string(out.Body), "rule-set:cn") || strings.Contains(string(out.Body), ",cn,real-ip") || strings.Contains(string(out.Body), "geosite-cn,cn") {
				t.Errorf("bad filter, err=%v", err)
			}
			if strings.Contains(strings.Join(out.Meta.Warnings, " "), "fake-ip-filter") != tc.drop {
				t.Errorf("wrong warnings %v", out.Meta.Warnings)
			}
			diag, err := e.Inspect(t.Context(), opts)
			var r inspect.Report
			if err != nil || json.Unmarshal(diag.Body, &r) != nil || (r.DNSStatus == "dns_policy_dropped") != tc.drop {
				t.Errorf("inspect status=%q err=%v", r.DNSStatus, err)
			}
			opts.StrictDNS = true
			for _, run := range []func() (Output, error){func() (Output, error) { return e.Convert(t.Context(), opts) }, func() (Output, error) { return e.Inspect(t.Context(), opts) }} {
				_, err = run()
				var ce Error
				if tc.drop && (!errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" || !strings.Contains(ce.Detail, "cn")) || !tc.drop && err != nil {
					t.Errorf("strict=%v", err)
				}
			}
		})
	}
}

const fallbackR38 = r32Clash + `dns:
  enable: true
  nameserver: [https://doh.pub/dns-query]
  fallback: [tls://8.8.8.8:853]
  fallback-filter: `

var filtersR38 = map[string]string{
	"CN":     "{geoip: true, geoip-code: CN}",
	"JP":     "{geoip: true, geoip-code: JP}",
	"ipcidr": "{ipcidr: [240.0.0.0/4]}",
}

func TestR38Fallback(t *testing.T) {
	for name, filter := range filtersR38 {
		t.Run(name, func(t *testing.T) {
			src := fallbackR38 + filter + "\n"
			checkR32DNSLoss(t, src, ir.TargetSingBox, "fallback-filter", "dns_pool_approximated")
			out, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(ir.TargetSingBox))
			if err != nil || !out.DNSPoolApproximated || !strings.Contains(strings.Join(out.Meta.Warnings, " "), name) {
				t.Errorf("missing filter diagnostic %v: %v", err, out.Meta.Warnings)
			}
		})
	}
}

func TestR38Pin(t *testing.T) {
	pin := strings.Repeat("a", 64)
	for _, target := range []ir.Target{ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG} {
		t.Run(string(target), func(t *testing.T) {
			for _, src := range []string{
				"proxies:\n  - {name: H, type: hysteria2, server: n.example, port: 443, password: p, fingerprint: " + pin + "}\n",
				"hysteria2://p@n.example:443?pinSHA256=" + pin + "#H",
			} {
				opts := dnsOptions(target)
				for _, opts.StrictDNS = range []bool{false, true} {
					out, err := fidelityEngine(src).Convert(t.Context(), opts)
					if err != nil || len(out.Meta.Warnings) != 0 {
						t.Errorf("pin lost: %v %v", err, out.Meta.Warnings)
						continue
					}
					prof, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
					if err != nil || len(prof.Nodes) != 1 || prof.Nodes[0].TLS.CertFingerprintSHA256 != pin {
						t.Errorf("bad pin roundtrip: %v", err)
					}
				}
			}
			for _, fields := range []string{"type: trojan, password: p", "type: vmess, tls: true, uuid: " + r32ID + ", cipher: auto, alterId: 0"} {
				checkStrictFilter(t, fidelityEngine(r32Clash+"  - {name: P, server: n.example, port: 443, "+fields+", fingerprint: "+pin+"}\n"), target, "SHA-256")
			}
		})
	}
}

func policySourceR38(field, name string) string {
	return r38DNS + "  proxy-server-nameserver: [223.5.5.5]\n  " + field + ": {'rule-set:" + name + "': [119.29.29.29], '+.keep.test': [223.6.6.6]}\n"
}

func TestR38Policy(t *testing.T) {
	for _, field := range []string{"nameserver-policy", "proxy-server-nameserver-policy"} {
		for _, name := range []string{"geosite-cn", "cn", "geosite-cn,cn"} {
			t.Run(field+"/"+name, func(t *testing.T) {
				src := policySourceR38(field, name)
				keep := name != "cn"
				drop := name != "geosite-cn"
				opts := dnsOptions(ir.TargetClash)
				opts.RuleSetMode = true
				e := fidelityEngine(src)
				out, err := e.Convert(t.Context(), opts)
				b := string(out.Body)
				if err != nil || strings.Contains(b, "rule-set:geosite-cn") != keep || strings.Contains(b, "rule-set:cn") || strings.Contains(b, "geosite-cn,cn") || !strings.Contains(b, "+.keep.test") || strings.Contains(b, "119.29.29.29") != keep || strings.Contains(strings.Join(out.Meta.Warnings, " "), field) != drop {
					t.Errorf("retention error %v warnings %v", err, out.Meta.Warnings)
				}
				diag, err := e.Inspect(t.Context(), opts)
				var report inspect.Report
				if err != nil || json.Unmarshal(diag.Body, &report) != nil || (report.DNSStatus == "dns_policy_dropped") != drop {
					t.Errorf("status=%s err=%v", report.DNSStatus, err)
				}
				opts.StrictDNS = true
				for _, run := range []func() (Output, error){func() (Output, error) { return e.Convert(t.Context(), opts) }, func() (Output, error) { return e.Inspect(t.Context(), opts) }} {
					_, err = run()
					var ce Error
					if drop && (!errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" || !strings.Contains(ce.Detail, "cn")) || !drop && err != nil {
						t.Errorf("strict error %v", err)
					}
				}
			})
		}
	}
}

const proxyR38 = r32Clash + `  - {name: other, type: trojan, server: other.test, port: 443, password: p}
dns:
  enable: true
  nameserver: [223.5.5.5]
  proxy-server-nameserver: [https://dns.alidns.com/dns-query]
`
const proxyPolicyR38 = "  proxy-server-nameserver-policy: {'+.example': [tls://1.1.1.1]}\n"

func TestR38ProxyDNS(t *testing.T) {
	for _, suffix := range []string{"", proxyPolicyR38} {
		opts := dnsOptions(ir.TargetSingBox)
		e := fidelityEngine(proxyR38 + suffix)
		for _, opts.StrictDNS = range []bool{false, true} {
			out, err := e.Convert(t.Context(), opts)
			if err != nil || len(out.Meta.Warnings) != 0 {
				t.Errorf("strict=%t proxy DNS %v, %v", opts.StrictDNS, err, out.Meta.Warnings)
				continue
			}
			var doc struct {
				Route struct {
					Resolver struct{ Server string } `json:"default_domain_resolver"`
				}
				DNS struct {
					Servers []struct {
						Type, Tag, Server, Path, Detour string
						Resolver                        string `json:"domain_resolver"`
					}
					Rules []struct {
						Domain []string
						Server string
					}
					Final string
				}
				Outbounds []struct {
					Server   string
					Resolver string `json:"domain_resolver"`
				}
			}
			if json.Unmarshal(out.Body, &doc) != nil || doc.Route.Resolver.Server != "dns-direct" || doc.DNS.Final == "dns-proxy" {
				t.Fatalf("wrong route resolver: %+v", doc.Route)
			}
			found := false
			for _, s := range doc.DNS.Servers {
				if s.Tag == "dns-proxy" && s.Type == "https" && s.Server == "dns.alidns.com" && s.Path == "/dns-query" && s.Detour == "" && s.Resolver == "dns-bootstrap" {
					found = true
				}
			}
			if !found {
				t.Error("missing direct DoH transport")
			}
			for _, ob := range doc.Outbounds {
				if ob.Server == "" {
					continue
				}
				want := "dns-proxy"
				if suffix != "" && ob.Server == "ok.example" {
					want = "dns-proxy-policy-0"
					if ob.Resolver != want {
						t.Errorf("policy not applied to outbound: %s", ob.Resolver)
					}
				}
				var got string
				for _, r := range doc.DNS.Rules {
					for _, h := range r.Domain {
						if h == ob.Server {
							got = r.Server
						}
					}
				}
				if got != want {
					t.Errorf("server %s DNS rule=%s want=%s", ob.Server, got, want)
				}
			}
			if _, err := e.Inspect(t.Context(), opts); err != nil {
				t.Error(err)
			}
		}
	}
	checkR32DNSLoss(t, strings.Replace(proxyR38, "dns-query]", "dns-query, 1.1.1.1]", 1), ir.TargetSingBox, "proxy-server-nameserver", "dns_pool_approximated")
	checkR32DNSLoss(t, proxyR38+"  proxy-server-nameserver-policy: {'rule-set:absent': [1.1.1.1]}\n", ir.TargetSingBox, "代理", "dns_policy_dropped")
	for _, frag := range []string{"#RULES", "#usable"} {
		_, err := fidelityEngine(strings.Replace(proxyR38, "dns-query]", "dns-query"+frag+"]", 1)).Convert(t.Context(), dnsOptions(ir.TargetSingBox))
		var ce Error
		if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" {
			t.Errorf("recursive proxy resolver %s accepted: %v", frag, err)
		}
	}
}

const autoR38 = r32Clash + `  - {name: other, type: trojan, server: other.example, port: 443, password: p}
proxy-groups:
  - {name: AUTO, type: url-test, proxies: [usable, other], url: https://health.example/check, interval: 180, tolerance: 27}
dns:
  enable: true
  nameserver: ['https://dns.example/dns-query#AUTO']
`

func TestR38DNSAuto(t *testing.T) {
	for _, interval := range []string{"180s", "300s"} {
		src := isolateProxyDNS(autoR38)
		if interval == "300s" {
			src = strings.Replace(src, ", interval: 180", "", 1)
		}
		e := fidelityEngine(src)
		opts := dnsOptions(ir.TargetSingBox)
		out, err := e.Convert(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		tag, members := renderedDNSGroup(t, out.Body, opts.Target, "dns.example")
		if tag != "AUTO" || strings.Join(members, ",") != "usable,other" || out.DNSGroupApproximated {
			t.Errorf("got %s %v warnings %v", tag, members, out.Meta.Warnings)
		}
		var doc struct {
			Outbounds []struct {
				Type, Tag, URL, Interval string
				Tolerance                int
			}
		}
		if err := json.Unmarshal(out.Body, &doc); err != nil {
			t.Fatal(err)
		}
		for _, g := range doc.Outbounds {
			if g.Tag == tag && (g.Type != "urltest" || g.URL != "https://health.example/check" || g.Interval != interval || g.Tolerance != 27) {
				t.Errorf("urltest lost: %+v", g)
			}
		}
		checkDNSApproximation(t, e, opts, false)
		opts.Exclude = "^other$"
		checkDNSApproximation(t, e, opts, true)
	}
}
