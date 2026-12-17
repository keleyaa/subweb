package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

// Keep negative inputs, OS-specific inputs and compatibility-mode probes out
// of the portable, expected-success kernel corpus.
func probeR42(t *testing.T, id, src string, format ir.Target) {
	t.Helper()
	dumpKernelFixture(t, os.Getenv("SUBWEB_R42_PROBES"), id, format, []byte(src), inspect.Report{})
}

func checkBoundDirect42(t *testing.T, out Output, nested bool, want map[string]any) {
	t.Helper()
	var doc struct {
		Proxies []map[string]any
		Groups  []map[string]any `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	var dialer, name string
	var direct map[string]any
	for _, p := range doc.Proxies {
		if p["server"] == "exit.example" {
			dialer, _ = p["dialer-proxy"].(string)
		}
		if p["type"] == "direct" {
			direct = p
			name, _ = p["name"].(string)
			delete(p, "name")
			delete(p, "type")
		}
	}
	if len(doc.Proxies) != 3 || name == "" || ir.ReservedPolicyName(name) || !reflect.DeepEqual(direct, want) {
		t.Fatalf("direct %q=%v, want %v, proxies=%d", name, direct, want, len(doc.Proxies))
	}
	for _, g := range doc.Groups {
		if g["name"] == name {
			t.Errorf("direct also emitted as a group: %v", g)
		}
	}
	if nested {
		g, entry := chainGroup40(t, out)
		if g["default-selected"] != name || fmt.Sprint(g["proxies"]) != "["+entry+" "+name+"]" {
			t.Errorf("bad selector: %v", g)
		}
	} else if dialer != name {
		t.Errorf("bad binding %q to %q", dialer, name)
	}
}

func TestR42DirectMapping(t *testing.T) {
	for _, tc := range []struct {
		id, opt  string
		want     map[string]any
		separate bool
	}{
		{"bind", `"bind_interface":"lo0"`, map[string]any{"interface-name": "lo0"}, false},
		{"tcp", `"tcp_fast_open":true,"tcp_multi_path":true,"routing_mark":"0x0"`, map[string]any{"tfo": true, "mptcp": true, "routing-mark": 0}, false},
		{"mark", `"routing_mark":"0x2a","tcp_multi_path":false`, map[string]any{"routing-mark": 42, "mptcp": false}, true},
		{"int", `"routing_mark":123`, map[string]any{"routing-mark": 123}, true},
		{"v4", `"domain_strategy":"prefer_ipv4"`, map[string]any{"ip-version": "ipv4-prefer"}, true},
		{"v6", `"domain_strategy":"prefer_ipv6"`, map[string]any{"ip-version": "ipv6-prefer"}, true},
		{"only4", `"domain_strategy":"ipv4_only"`, map[string]any{"ip-version": "ipv4"}, true},
		{"only6", `"domain_strategy":"ipv6_only"`, map[string]any{"ip-version": "ipv6"}, true},
		{"dual", `"domain_strategy":"as_is"`, map[string]any{"ip-version": "dual"}, false},
	} {
		for _, nested := range []bool{false, true} {
			tag := "local"
			if nested {
				tag = "DIRECT"
			}
			group := `{"type":"direct","tag":"` + tag + `",` + tc.opt + `}`
			ref := tag
			if nested {
				ref = "Proxy"
				group = strings.ReplaceAll(select40, "local", tag) + "," + group
			}
			src := detour40(ref, group)
			id := fmt.Sprintf("02-%s-%t", tc.id, nested)
			if tc.separate {
				probeR42(t, id+"-input", src, ir.TargetSingBox)
			} else {
				inputR42(t, id, src, ir.TargetSingBox)
			}
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					opts := dnsOptions(target)
					opts.AppendType = true
					checkBoundDirect42(t, intactR42(t, id, src, opts), nested, tc.want)
				})
			}
		}
	}
}

func TestR42DirectMappingLoss(t *testing.T) {
	for i, tc := range []struct{ options, fields string }{
		{`"network_type":"wifi","tcp_multi_path":true`, "network_type"},
		{`"bind_interface":"lo0","domain_resolver":"main","connect_timeout":"7s"`, "connect_timeout, domain_resolver"},
	} {
		src := directSource41(tc.options)
		id := fmt.Sprintf("02-loss-%d", i)
		inputR42(t, id, src, ir.TargetSingBox)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out, rep := convertR42(t, id, src, opts)
				if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit" || !strings.Contains(rep.FilteredNodes[0].Reason, tc.fields) || strings.Contains(strings.Join(rep.Warnings, " "), "lo0") || strings.Contains(string(out.Body), "dialer-proxy:") {
					t.Errorf("unexpected loss %v", rep.FilteredNodes)
				}
				checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit", tc.fields)
			})
		}
	}
}

func directLoss42(t *testing.T, id, options, reason string) {
	t.Helper()
	src := directSource41(options)
	probeR42(t, id+"-input", src, ir.TargetSingBox)
	opts := dnsOptions(ir.TargetSingBox)
	out, rep := convertR42(t, id, src, opts)
	if rep.InputNodes != 2 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit" || !strings.Contains(rep.FilteredNodes[0].Reason, reason) {
		t.Errorf("wrong loss: %v", rep.FilteredNodes)
	}
	for _, list := range [][]string{out.Meta.Warnings, rep.Warnings} {
		if len(list) != 1 || !strings.Contains(list[0], reason) || !strings.Contains(list[0], "Exit") || strings.Contains(list[0], "do-not-print") {
			t.Errorf("warnings: %v", list)
		}
	}
	checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit", reason)
}

func TestR42EmptyFallbackNetwork(t *testing.T) {
	const common = `"bind_interface":"lo0","network_type":["wifi"],"fallback_delay":"0s"`
	for i, opt := range []string{common + `,"fallback_network_type":[]`, common, common + `,"fallback_network_type":null`, `"tcp_fast_open":true,"network_type":"wifi","fallback_network_type":[]`} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			directLoss42(t, fmt.Sprintf("05-conflict-%d", i), opt, "冲突")
		})
	}
	for i, opt := range []string{common + `,"fallback_network_type":["cellular"]`, common + `,"fallback_network_type":"cellular"`, `"bind_interface":"lo0"`, `"network_type":"wifi","fallback_network_type":[]`, strings.Replace(common, "0s", "1s", 1)} {
		t.Run(fmt.Sprint(i, "-valid"), func(t *testing.T) {
			src := directSource41(opt)
			id := fmt.Sprintf("05-valid-%d", i)
			inputR42(t, id, src, ir.TargetSingBox)
			out := intactR42(t, id, src, dnsOptions(ir.TargetSingBox))
			all, root, _ := inspectOutbound40(t, out.Body)
			if all[root].Type != "direct" || i < 2 && !strings.Contains(string(out.Body), "cellular") {
				t.Errorf("lost direct fallback %v", all[root])
			}
		})
	}
}

func TestR42DirectUint32(t *testing.T) {
	for _, tc := range []struct{ id, format, field string }{
		{"mark", `"routing_mark":%s`, "routing_mark"},
		{"ttl", `"domain_resolver":{"server":"main","rewrite_ttl":%s}`, "domain_resolver"},
	} {
		for i, v := range []string{"-0", "-0.0", "-0e2", "-1", "4294967296", "0", "1", "4294967295"} {
			id := fmt.Sprintf("06-%s-%d", tc.id, i)
			t.Run(id, func(t *testing.T) {
				opt := fmt.Sprintf(tc.format, v)
				if i < 5 {
					directLoss42(t, id, opt, tc.field)
					return
				}
				src := directSource41(opt)
				target := ir.TargetSingBox
				if tc.id == "mark" && v != "0" {
					probeR42(t, id+"-input", src, target)
					e := fidelityEngine(src)
					opts := dnsOptions(target)
					out, err := e.Convert(t.Context(), opts)
					if err != nil || len(out.Meta.Warnings) != 0 || !strings.Contains(string(out.Body), `"routing_mark": `+v) {
						t.Fatalf("lost mark %v: %v", err, out.Meta.Warnings)
					}
					checkR40Strict(t, e, opts, "")
					probeR42(t, id, string(out.Body), target)
					return
				}
				inputR42(t, id, src, target)
				out := intactR42(t, id, src, dnsOptions(target))
				key := "rewrite_ttl"
				if tc.id == "mark" {
					key = "routing_mark"
				}
				if !strings.Contains(string(out.Body), `"`+key+`": `+v) {
					t.Errorf("lost %s=%s", tc.field, v)
				}
			})
		}
	}
}

func TestR42DirectDefaults(t *testing.T) {
	for i, tc := range []struct{ opt, keep string }{
		{`"detour":null`, ""},
		{`"detour":""`, ""},
		{`"override_address":""`, ""},
		{`"override_port":0`, ""},
		{`"proxy_protocol":0`, ""},
		{`"override_address":null,"override_port":null,"proxy_protocol":null`, ""},
		{`"inet4_bind_address":"::1"`, `"inet4_bind_address": "::1"`},
		{`"inet6_bind_address":"127.0.0.1"`, `"inet6_bind_address": "127.0.0.1"`},
		{`"domain_resolver":{"server":"main","unknown":null}`, `"server": "dns-dialer-0"`},
	} {
		id := fmt.Sprintf("08-default-%d", i)
		t.Run(id, func(t *testing.T) {
			src := directSource41(tc.opt)
			inputR42(t, id, src, ir.TargetSingBox)
			out := intactR42(t, id, src, dnsOptions(ir.TargetSingBox))
			if tc.keep != "" {
				if !strings.Contains(string(out.Body), tc.keep) || strings.Contains(string(out.Body), `"unknown"`) {
					t.Errorf("incorrect handling for %s", tc.opt)
				}
			} else {
				var doc struct{ Outbounds []outbound40 }
				if err := json.Unmarshal(out.Body, &doc); err != nil {
					t.Fatal(err)
				}
				for _, ob := range doc.Outbounds {
					if ob.Server == "exit.example" && ob.Detour != "" || ob.Type == "direct" && ob.Tag != "direct" {
						t.Errorf("zero options not omitted: %v", ob)
					}
				}
			}
		})
	}
}

func TestR42DirectStrategy(t *testing.T) {
	for i, tc := range []struct{ opt, strategy, server string }{
		{`"domain_strategy":"prefer_ipv4"`, "prefer_ipv4", "192.0.2.1"},
		{`"domain_strategy":"ipv4_only","domain_resolver":"main"`, "ipv4_only", "192.0.2.55"},
		{`"domain_strategy":"prefer_ipv6","domain_resolver":{"server":"main","strategy":"as_is","timeout":"2s"}`, "prefer_ipv6", "192.0.2.55"},
		{`"domain_strategy":"ipv6_only","domain_resolver":{"server":"main","strategy":"ipv4_only","timeout":"2s"}`, "ipv4_only", "192.0.2.55"},
	} {
		id := fmt.Sprintf("08-strategy-%d", i)
		t.Run(id, func(t *testing.T) {
			src := directSource41(tc.opt)
			probeR42(t, id+"-input", src, ir.TargetSingBox)
			out := intactR42(t, id, src, dnsOptions(ir.TargetSingBox))
			_, root, _ := inspectOutbound40(t, out.Body)
			var doc struct {
				DNS       struct{ Servers []map[string]any }
				Outbounds []map[string]any
			}
			if err := json.Unmarshal(out.Body, &doc); err != nil {
				t.Fatal(err)
			}
			var resolver map[string]any
			for _, ob := range doc.Outbounds {
				if ob["tag"] == root {
					resolver, _ = ob["domain_resolver"].(map[string]any)
				}
			}
			if strings.Contains(string(out.Body), `"domain_strategy"`) || resolver["strategy"] != tc.strategy || i >= 2 && resolver["timeout"] != "2s" {
				t.Errorf("wrong strategy: %v", resolver)
			}
			count := 0
			for _, srv := range doc.DNS.Servers {
				if srv["tag"] == resolver["server"] && srv["server"] == tc.server {
					count++
				}
			}
			if count != 1 {
				t.Errorf("wrong resolver tag %v", resolver)
			}
		})
	}
}

func TestR42DirectInvalid(t *testing.T) {
	for i, opt := range []string{`"detour":"Entry"`, `"override_address":"do-not-print"`, `"override_port":443`, `"proxy_protocol":1`, `"domain_strategy":"do-not-print"`, `"inet4_bind_address":"do-not-print"`, `"inet6_bind_address":"do-not-print"`, `"domain_resolver":{"server":"main","timeout":null}`} {
		id := fmt.Sprintf("08-invalid-%d", i)
		key, _, _ := strings.Cut(opt, ":")
		t.Run(id, func(t *testing.T) { directLoss42(t, id, opt, strings.Trim(key, `"`)) })
	}
}
