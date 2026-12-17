package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"go.yaml.in/yaml/v3"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestSingBoxDNSDetourGroup(t *testing.T) {
	for _, tc := range []struct{ kind, members string }{
		{"selector", `"node"`}, {"urltest", `"node"`}, {"selector", `"node","node2"`}, {"urltest", `"node","node2","node3"`},
		{"selector", `"auto"`},
	} {
		input := fmt.Sprintf(`{"outbounds":[
			{"type":%q,"tag":"proxy","outbounds":[%s]},
			{"type":"urltest","tag":"auto","outbounds":["node","node2"]},
   {"type":"trojan","tag":"node2","server":"n2.example","server_port":443,"password":"pw"},
   {"type":"trojan","tag":"node3","server":"n3.example","server_port":443,"password":"pw"},
   {"type":"trojan","tag":"node","server":"node.example","server_port":443,"password":"pw"}
			],"dns":{"servers":[{"type":"https","tag":"remote","server":"dns.example","detour":"proxy"}],"final":"remote"}}`, tc.kind, tc.members)
		fetcher := stubFetcher{input}
		e := New(fetcher, ruleset.New(fetcher, 8, 1<<20, 0))
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash} {
			t.Run(tc.kind+"/"+string(target), func(t *testing.T) {
				opts := ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://source.example/test"}}
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatalf("conversion: %v", err)
				}
				if target == ir.TargetSingBox {
					var cfg struct {
						DNS struct {
							Servers []struct{ Tag, Detour string }
						} `json:"dns"`
					}
					if err := json.Unmarshal(out.Body, &cfg); err != nil {
						t.Fatal(err)
					}
					found := false
					for _, server := range cfg.DNS.Servers {
						if server.Tag == "dns-source-final" && server.Detour != "" && server.Detour != "direct" {
							found = true
						}
					}
					if !found {
						t.Fatalf("missing proxy detour: %s", out.Body)
					}
				} else if !strings.Contains(string(out.Body), "dns.example/dns-query#") || strings.Contains(string(out.Body), "dns.example/dns-query#DIRECT") {
					t.Fatalf("missing proxy detour: %s", out.Body)
				}
				reportOut, err := e.Inspect(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				var report inspect.Report
				if err := json.Unmarshal(reportOut.Body, &report); err != nil {
					t.Fatal(err)
				}
				if tc.kind == "urltest" || tc.kind == "selector" && tc.members == `"node","node2"` {
					detour, members := renderedDNSGroup(t, out.Body, target, "dns.example")
					var want []string
					if err := json.Unmarshal([]byte("["+tc.members+"]"), &want); err != nil {
						t.Fatal(err)
					}
					if tc.kind == "urltest" {
						assertURLTest45(t, out, target, detour)
					}
					if detour != "proxy" || !slices.Equal(members, want) {
						t.Fatalf("selector changed: %q %v", detour, members)
					}
					if target == ir.TargetSingBox {
						if out.DNSGroupApproximated || !out.DNSPoolApproximated || report.DNSStatus != "dns_pool_approximated" ||
							len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "引导解析器") {
							t.Errorf("intact selector with dependent final: %+v", report)
						}
						checkR40Strict(t, e, opts, "dns_incompatible")
						return
					}
					if out.DNSGroupApproximated || len(report.Warnings) != 0 || report.DNSStatus != "translated" {
						t.Errorf("intact selector reported as lossy: %+v", report)
					}
					opts.StrictDNS = true
					if _, err := e.Convert(t.Context(), opts); err != nil {
						t.Errorf("intact selector rejected in strict mode: %v", err)
					}
					return
				}
				if len(report.Warnings) == 0 || report.DNSStatus != "dns_group_approximated" {
					t.Fatalf("missing diagnostic: %+v", report)
				}
				opts.StrictDNS = true
				_, err = e.Convert(t.Context(), opts)
				var failure Error
				if !errors.As(err, &failure) || failure.Status != http.StatusUnprocessableEntity || failure.Code != "dns_incompatible" {
					t.Fatalf("strict conversion: %v", err)
				}
			})
		}
	}
}

func TestSingBoxDNSDetourGroupMustRemainUnambiguous(t *testing.T) {
	for name, outbounds := range map[string]string{
		"unknown group":    `{"type":"selector","tag":"other","outbounds":["node"]}`,
		"duplicate group":  `{"type":"selector","tag":"proxy","outbounds":["node"]},{"type":"selector","tag":"proxy","outbounds":["node"]}`,
		"duplicate node":   `{"type":"selector","tag":"proxy","outbounds":["node"]},{"type":"trojan","tag":"node","server":"node2.example","server_port":443,"password":"pw"}`,
		"missing node":     `{"type":"selector","tag":"proxy","outbounds":["missing"]}`,
		"self reference":   `{"type":"selector","tag":"proxy","outbounds":["proxy"]}`,
		"empty group":      `{"type":"selector","tag":"proxy","outbounds":[]}`,
		"ambiguous direct": `{"type":"selector","tag":"proxy","outbounds":["d"]},{"type":"direct","tag":"d"},{"type":"direct","tag":"d"}`,
	} {
		t.Run(name, func(t *testing.T) {
			input := fmt.Sprintf(`{"outbounds":[%s,{"type":"trojan","tag":"node","server":"node.example","server_port":443,"password":"pw"}],
				"dns":{"servers":[{"type":"https","tag":"remote","server":"dns.example","detour":"proxy"}],"final":"remote"}}`, outbounds)
			fetcher := stubFetcher{input}
			e := New(fetcher, ruleset.New(fetcher, 8, 1<<20, 0))
			for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash} {
				_, err := e.Convert(t.Context(), ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://source.example/test"}})
				var failure Error
				if !errors.As(err, &failure) || failure.Code != "dns_incompatible" {
					t.Errorf("%s: expected DNS incompatibility, got %v", target, err)
				}
			}
		})
	}
}

func TestMihomoNamedDNSGroup(t *testing.T) {
	f := stubFetcher{`proxies:
  - {name: node, type: trojan, server: node.example, port: 443, password: fixture}
proxy-groups:
  - {name: DNSGRP, type: select, proxies: [node]}
dns:
  nameserver: ["https://doh.pub/dns-query#DNSGRP"]
`}
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetSurge6} {
		targetFeed := f
		if target == ir.TargetSingBox {
			targetFeed = stubFetcher{isolateProxyDNS(f.body)}
		}
		converter := New(targetFeed, ruleset.New(targetFeed, 8, 1<<20, 0))
		opts := ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}}
		out, err := converter.Inspect(t.Context(), opts)
		if err != nil {
			t.Error(err)
			continue
		}
		var report inspect.Report
		if err := json.Unmarshal(out.Body, &report); err != nil {
			t.Fatal(err)
		}
		opts.StrictDNS = true
		_, err = converter.Convert(t.Context(), opts)
		if target == ir.TargetSurge6 {
			if report.DNSStatus != "dns_group_approximated" || len(report.Warnings) == 0 || err == nil {
				t.Errorf("%s: missing group downgrade diagnostic or rejection: %+v, %v", target, report, err)
			}
		} else if report.DNSStatus == "dns_group_approximated" || err != nil {
			t.Errorf("%s: preserved unique member rejected: %+v, %v", target, report, err)
		}
	}
}

func TestMihomoDNSGroupDetourKeepsSpecifiedGroup(t *testing.T) {
	for _, sourceGroup := range []string{"DNSGRP", "🚀 节点选择", "PROXY"} {
		dnsURL := "https://doh.pub/dns-query#" + (&url.URL{Fragment: sourceGroup}).EscapedFragment()
		f := stubFetcher{fmt.Sprintf(`proxies:
  - {name: hk, type: trojan, server: hk.example, port: 443, password: test}
  - {name: jp, type: trojan, server: jp.example, port: 443, password: test}
  - {name: us, type: trojan, server: us.example, port: 443, password: test}
proxy-groups:
  - {name: %q, type: select, proxies: [hk, jp]}
dns:
  enable: true
  nameserver: [192.0.2.53, %q]
  proxy-server-nameserver: [223.5.5.5]
`, sourceGroup, dnsURL)}
		e := New(f, ruleset.New(f, 8, 1<<20, 0))
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
			for _, exclude := range []string{"", "^jp$", "^(hk|jp)$"} {
				t.Run(sourceGroup+"/"+string(target)+"/"+exclude, func(t *testing.T) {
					opts := ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}, Exclude: exclude}
					out, err := e.Convert(t.Context(), opts)
					if err != nil {
						t.Fatal(err)
					}
					fallback := exclude == "^(hk|jp)$"
					if fallback && !strings.Contains(strings.Join(out.Meta.Warnings, " "), "主组") {
						t.Error("missing primary fallback warning")
					}
					detour, members := renderedDNSGroup(t, out.Body, target, "doh.pub")
					if exclude == "" && !slices.Equal(members, []string{"hk", "jp"}) {
						t.Errorf("source group members changed: detour=%s members=%v", detour, members)
					}
					if exclude == "^jp$" && detour != "hk" {
						t.Errorf("unique source member lost: %s", detour)
					}
					renamed := exclude == "" && sourceGroup == "🚀 节点选择"
					if renamed {
						if detour == sourceGroup || len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], "重建") {
							t.Errorf("expected separate rebuilt group: detour=%q warnings=%v", detour, out.Meta.Warnings)
						}
					} else if exclude == "" && (detour != sourceGroup || len(out.Meta.Warnings) > 0) {
						t.Errorf("unoccupied group changed: detour=%q warnings=%v", detour, out.Meta.Warnings)
					}
					if out.DNSGroupApproximated != (fallback || renamed) {
						t.Errorf("unexpected approximation=%t", out.DNSGroupApproximated)
					}
					checkDNSApproximation(t, e, opts, fallback || renamed)
					if fallback || renamed {
						return
					}
					opts.StrictDNS = true
					reportOut, err := e.Inspect(t.Context(), opts)
					if err != nil {
						t.Fatal(err)
					}
					var report inspect.Report
					if err := json.Unmarshal(reportOut.Body, &report); err != nil {
						t.Fatal(err)
					}
					wantStatus := "translated"
					if target == ir.TargetClash || target == ir.TargetStash {
						wantStatus = "preserved"
					}
					if report.DNSStatus != wantStatus || strings.Contains(strings.Join(report.Warnings, " "), "原组的选择状态未保留") {
						t.Errorf("preserved group reported as approximated: %+v", report)
					}
				})
			}
		}
	}
}

func TestMihomoDNSGroupApproximationRemainsStrictlyRejected(t *testing.T) {
	for _, tc := range []struct {
		name, kind, members, extra string
	}{
		{"direct member", "select", "hk, DIRECT", ""},
		{"nested group", "select", "hk, nested", "  - {name: nested, type: select, proxies: [jp]}\n"},
		{"missing member", "select", "hk, missing", ""},
		{"urltest member", "url-test", "hk", ""},
		{"duplicate group", "select", "hk", "  - {name: DNSGRP, type: select, proxies: [jp]}\n"},
	} {
		f := stubFetcher{fmt.Sprintf(`proxies:
  - {name: hk, type: trojan, server: hk.example, port: 443, password: test}
  - {name: jp, type: trojan, server: jp.example, port: 443, password: test}
proxy-groups:
  - {name: DNSGRP, type: %s, proxies: [%s]}
%sdns:
  nameserver: ["https://doh.pub/dns-query#DNSGRP"]
`, tc.kind, tc.members, tc.extra)}
		e := New(f, ruleset.New(f, 8, 1<<20, 0))
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				opts := ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}}
				out, err := e.Convert(t.Context(), opts)
				if tc.name == "direct member" || tc.name == "urltest member" {
					if err != nil || out.DNSGroupApproximated {
						t.Fatalf("lost intact group: %v %v", err, out.Meta.Warnings)
					}
					tag, members := renderedDNSGroup(t, out.Body, target, "doh.pub")
					want := "DIRECT"
					if target == ir.TargetSingBox {
						want = "direct"
					}
					expected := []string{"hk", want}
					if tc.kind == "url-test" {
						expected = []string{"hk"}
						if target == ir.TargetSingBox {
							assertURLTest45(t, out, target, tag)
						} else if g, _ := nativeGroup45(t, out); g["type"] != "url-test" || g["interval"] != 300 {
							t.Errorf("single URL test: %v", g)
						}
					}
					if tag != "DNSGRP" || !slices.Equal(members, expected) {
						t.Fatalf("wrong group %q %v", tag, members)
					}
					if target == ir.TargetSingBox {
						if !out.DNSPoolApproximated || len(out.Meta.Warnings) != 2 || !strings.Contains(out.Meta.Warnings[0], "引导解析器") || !strings.Contains(out.Meta.Warnings[1], "dns.enable") {
							t.Fatalf("missing cycle guard: %v", out.Meta.Warnings)
						}
						checkR40Strict(t, e, opts, "dns_incompatible")
					} else {
						if len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], "dns.enable") {
							t.Fatalf("unexpected approximation: %v", out.Meta.Warnings)
						}
						checkR40Strict(t, e, opts, "")
					}
					return
				}
				if err != nil || !out.DNSGroupApproximated || len(out.Meta.Warnings) == 0 {
					t.Fatalf("approximation=%t warnings=%v error=%v", out.DNSGroupApproximated, out.Meta.Warnings, err)
				}
				opts.StrictDNS = true
				_, err = e.Convert(t.Context(), opts)
				var failure Error
				if !errors.As(err, &failure) || failure.Code != "dns_incompatible" {
					t.Errorf("strict accepted approximated source group: %v", err)
				}
			})
		}
	}
}

func renderedDNSGroup(t *testing.T, body []byte, target ir.Target, host string) (string, []string) {
	t.Helper()
	var members []string
	var detour string
	if target == ir.TargetClash || target == ir.TargetStash {
		var cfg struct {
			DNS    struct{ Nameserver []string }
			Groups []struct {
				Name    string
				Proxies []string
			} `yaml:"proxy-groups"`
		}
		if err := yaml.Unmarshal(body, &cfg); err != nil {
			t.Fatal(err)
		}
		for _, name := range cfg.DNS.Nameserver {
			if strings.Contains(name, host) {
				u, err := url.Parse(name)
				if err != nil {
					t.Fatal(err)
				}
				detour = u.Fragment
			}
		}
		for _, group := range cfg.Groups {
			if group.Name == detour {
				members = group.Proxies
			}
		}
	} else {
		var cfg struct {
			DNS struct {
				Servers []struct{ Server, Detour string }
			}
			Outbounds []struct {
				Tag       string
				Outbounds []string
			}
		}
		if err := json.Unmarshal(body, &cfg); err != nil {
			t.Fatal(err)
		}
		for _, server := range cfg.DNS.Servers {
			if server.Server == host {
				detour = server.Detour
			}
		}
		for _, group := range cfg.Outbounds {
			if group.Tag == detour {
				members = group.Outbounds
			}
		}
	}
	return detour, members
}
