package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func dumpR39(t *testing.T, id string, target ir.Target, out, diag Output) {
	t.Helper()
	dir := os.Getenv("SUBWEB_R39_DUMP")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for suffix, body := range map[string][]byte{"": out.Body, ".diag": diag.Body} {
		if err := os.WriteFile(filepath.Join(dir, id+"."+string(target)+suffix), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

const r39Exit = "  - {name: Exit39, type: trojan, server: exit.example, port: 443, password: p, dialer-proxy: "
const r39Group = "proxy-groups:\n  - {name: Chain39, type: select, proxies: [usable, DIRECT]}\n"

func TestR39Dialer(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetLoon, ir.TargetSurge6} {
		for _, tc := range []struct{ id, ref, extra string }{
			{"node", "usable", ""}, {"group", "Chain39", r39Group}, {"missing", "absent", ""}, {"cycle", "Exit39", ""},
			{"groupcycle", "Chain39", "proxy-groups:\n  - {name: Chain39, type: select, proxies: [Exit39, usable]}\n"},
			{"nested", "Chain39", "proxy-groups:\n  - {name: Chain39, type: select, proxies: [Entry39]}\n  - {name: Entry39, type: select, proxies: [usable]}\n"},
		} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				e := fidelityEngine(r32Clash + r39Exit + tc.ref + "}\n" + tc.extra)
				opts := dnsOptions(target)
				keep := tc.id == "node" && (target == ir.TargetClash || target == ir.TargetSingBox) || (tc.id == "group" || tc.id == "nested") && (target == ir.TargetClash || target == ir.TargetStash)
				out, err := e.Convert(t.Context(), opts)
				if err != nil || !strings.Contains(string(out.Body), "ok.example") {
					t.Fatalf("control: %v", err)
				}
				diag, err := e.Inspect(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				if target == ir.TargetClash || target == ir.TargetStash || target == ir.TargetSingBox {
					dumpR39(t, "01-"+tc.id, target, out, diag)
				}
				if strings.Contains(string(out.Body), "exit.example") != keep {
					t.Errorf("retained != %v", keep)
				}
				if !keep {
					for _, s := range []string{strings.Join(out.Meta.Warnings, " "), string(diag.Body)} {
						if !strings.Contains(s, "Exit39") || !strings.Contains(s, "dialer-proxy") {
							t.Errorf("missing named loss: %v", out.Meta.Warnings)
						}
					}
				} else if target == ir.TargetSingBox {
					var v struct {
						Outbounds []struct{ Tag, Detour string }
					}
					if json.Unmarshal(out.Body, &v) != nil {
						t.Fatal("json")
					}
					found := false
					for _, o := range v.Outbounds {
						if o.Tag == "Exit39" && o.Detour == tc.ref {
							found = true
						}
					}
					if !found {
						t.Error("detour lost")
					}
				} else {
					var v struct {
						Proxies []struct {
							Name   string
							Dialer string `yaml:"dialer-proxy"`
						}
						Groups []struct {
							Name    string
							Proxies []string
						} `yaml:"proxy-groups"`
					}
					if err := yaml.Unmarshal(out.Body, &v); err != nil {
						t.Fatal(err)
					}
					found := false
					for _, p := range v.Proxies {
						if p.Name == "Exit39" && p.Dialer == tc.ref {
							found = true
						}
					}
					if !found {
						t.Error("reference lost")
					}
					if tc.id != "node" {
						groups := map[string]string{}
						for _, g := range v.Groups {
							groups[g.Name] = strings.Join(g.Proxies, ",")
						}
						if tc.id == "group" && groups[tc.ref] != "usable,DIRECT" || tc.id == "nested" && (groups[tc.ref] != "Entry39" || groups["Entry39"] != "usable") {
							t.Error("group chain lost")
						}
					}
				}
				opts.StrictDNS = true
				for _, run := range []func() (Output, error){func() (Output, error) { return e.Convert(t.Context(), opts) }, func() (Output, error) { return e.Inspect(t.Context(), opts) }} {
					_, err = run()
					var ce Error
					if keep && err != nil || !keep && (!errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" || !strings.Contains(ce.Detail, "dialer-proxy")) {
						t.Errorf("strict %v", err)
					}
				}
			})
		}
		_, err := fidelityEngine("proxies:\n"+r39Exit+"missing}\n").Convert(t.Context(), dnsOptions(target))
		var ce Error
		if !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "no_nodes" || !strings.Contains(ce.Detail, "Exit39") || !strings.Contains(ce.Detail, "dialer-proxy") {
			t.Errorf("%s single node: %v", target, err)
		}
	}
}

func TestR39ClashRFakeIP(t *testing.T) {
	for _, tc := range []struct{ id, extra, keep string }{
		{"missing", "  fake-ip-filter: ['*.lan', 'rule-set:cn']", "*.lan"},
		{"rule", "  fake-ip-filter-mode: rule\n  fake-ip-filter: ['RULE-SET,cn,real-ip','MATCH,fake-ip']", "MATCH,fake-ip"},
		{"partial", "  fake-ip-filter: ['Rule-Set:geosite-cn,cn,cn','*.lan']", "*.lan"},
		{"emitted", "  fake-ip-filter: ['rule-set:geosite-cn']", ""},
	} {
		for _, mode := range []bool{false, true} {
			id := "02-" + tc.id
			if mode {
				id += "-mode"
			}
			t.Run(id, func(t *testing.T) {
				o := dnsOptions(ir.TargetClashR)
				o.RuleSetMode = mode
				e := fidelityEngine(r38DNS + tc.extra + "\n")
				out, err := e.Convert(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				diag, err := e.Inspect(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				dumpR39(t, id, o.Target, out, diag)
				body := strings.ToLower(string(out.Body))
				if strings.Contains(body, "rule-set:") || strings.Contains(body, "rule-set,") || strings.Contains(body, "rule-providers:") || !strings.Contains(string(out.Body), tc.keep) {
					t.Error("dangling rule-set or missing sibling")
				}
				if !out.Meta.DNSRuleSetDropped || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "fake-ip-filter") || !strings.Contains(string(diag.Body), "dns_policy_dropped") {
					t.Errorf("missing diagnosis %v", out.Meta.Warnings)
				}
				o.StrictDNS = true
				for _, run := range []func() (Output, error){func() (Output, error) { return e.Convert(t.Context(), o) }, func() (Output, error) { return e.Inspect(t.Context(), o) }} {
					_, err = run()
					var ce Error
					if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" || !strings.Contains(ce.Detail, "cn") {
						t.Errorf("strict %v", err)
					}
				}
			})
		}
	}
}

func TestR39BuiltinDialer(t *testing.T) {
	for _, dst := range []ir.Target{ir.TargetLoon, ir.TargetStash, ir.TargetSurge6, ir.TargetClashR, ir.TargetSingBox} {
		out, err := fidelityEngine(r32Clash+r39Exit+"REJECT}\n").Convert(t.Context(), dnsOptions(dst))
		if err != nil || strings.Contains(string(out.Body), "exit.example") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "dialer-proxy") {
			t.Errorf("target %s lost builtin detour, err=%v warnings=%v", dst, err, out.Meta.Warnings)
		}
	}
}

func TestR39DialerMembership(t *testing.T) {
	for _, tc := range []struct {
		id, extra string
		keep      bool
	}{
		{"dynamic", "type: select, include-all: true", false},
		{"provider", "type: select, use: [remote]", false},
		{"filtered", "type: select, exclude-filter: usable", true},
		{"invalid-filter", "type: select, exclude-filter: '['", false},
		{"health", "type: fallback, url: https://health.example/test, interval: 123, timeout: 987, lazy: false", true},
	} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				e := fidelityEngine(r32Clash + r39Exit + "Chain39}\n" + strings.Replace(r39Group, "type: select", tc.extra, 1))
				o := dnsOptions(target)
				out, err := e.Convert(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				if tc.id == "filtered" {
					g, entry := chainGroup40(t, out)
					if entry != "usable" || g["exclude-filter"] != "usable" || len(out.Meta.Warnings) != 0 {
						t.Errorf("static exclusions changed: %v, warnings=%v", g, out.Meta.Warnings)
					}
					checkR40Strict(t, e, o, "")
				} else if tc.keep {
					if !strings.Contains(string(out.Body), "exit.example") || !strings.Contains(string(out.Body), "https://health.example/test") || !strings.Contains(string(out.Body), "interval: 123") || !strings.Contains(string(out.Body), "timeout: 987") || !strings.Contains(string(out.Body), "lazy: false") {
						t.Error("lost fallback health settings")
					}
					diag, err := e.Inspect(t.Context(), o)
					if err != nil {
						t.Fatal(err)
					}
					dumpR39(t, "01-health", target, out, diag)
				} else {
					if strings.Contains(string(out.Body), "exit.example") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "Exit39") {
						t.Error("partially reconstructed group")
					}
					o.StrictDNS = true
					_, err = e.Convert(t.Context(), o)
					var ce Error
					if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" {
						t.Errorf("strict=%v", err)
					}
				}
			})
		}
	}
}
