package engine

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR43DirectRoundTrip(t *testing.T) {
	for i, tc := range []struct {
		options string
		want    map[string]any
	}{
		{`"bind_interface":"lo0"`, map[string]any{"interface-name": "lo0"}},
		{`"tcp_fast_open":false,"tcp_multi_path":true,"routing_mark":"0x2a"`, map[string]any{"tfo": false, "mptcp": true, "routing-mark": 42}},
		{`"tcp_fast_open":true,"tcp_multi_path":false,"routing_mark":0`, map[string]any{"tfo": true, "mptcp": false, "routing-mark": 0}},
		{`"domain_strategy":"prefer_ipv4"`, map[string]any{"ip-version": "ipv4-prefer"}},
		{`"domain_strategy":"prefer_ipv6"`, map[string]any{"ip-version": "ipv6-prefer"}},
		{`"domain_strategy":"ipv4_only"`, map[string]any{"ip-version": "ipv4"}},
		{`"domain_strategy":"ipv6_only"`, map[string]any{"ip-version": "ipv6"}},
		{`"domain_strategy":"as_is"`, map[string]any{"ip-version": "dual"}},
	} {
		for _, nested := range []bool{false, true} {
			leaf := `{"type":"direct","tag":"local",` + tc.options + `}`
			src := detour40("local", leaf)
			if nested {
				src = detour40("Proxy", select40+","+leaf)
			}
			// Use the actual R42 output, including generated groups and DNS.
			id := fmt.Sprintf("02-%d-%t", i, nested)
			for _, from := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				mid := intactR43(t, id+"-mid", fidelityEngine(src), dnsOptions(from), 2)
				checkBoundDirect42(t, mid, nested, tc.want)
				for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
					t.Run(id+"/"+string(from)+"/"+string(target), func(t *testing.T) {
						opts := dnsOptions(target)
						opts.AppendType = true
						out := intactR43(t, id+"-"+string(from), fidelityEngine(string(mid.Body)), opts, 2)
						checkBoundDirect42(t, out, nested, tc.want)
					})
				}
			}
		}
	}
}

func TestR43DirectValidation(t *testing.T) {
	for i, tc := range []struct{ fields, reason string }{
		{"tfo: [private-value]", "tfo"},
		{"interface-name: lo0, routing-mark: 1.5", "routing-mark"},
		{"ip-version: private-value", "ip-version"},
		{"mptcp: true, private-value: 7", "不支持"},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := r32Clash + r39Exit + "local}\n  - {name: local, type: direct, " + tc.fields + "}\n"
			e := fidelityEngine(src)
			opts := dnsOptions(ir.TargetClash)
			out, rep := convertR43(t, fmt.Sprintf("02-invalid-%d", i), e, opts)
			if tc.reason == "routing-mark" || tc.reason == "ip-version" {
				// These original fixtures are valid in Mihomo's weak decoder.
				key, want := "routing-mark", any(1)
				if tc.reason == "ip-version" {
					key, want = "ip-version", "dual"
				}
				assertWeakDirect45(t, out, key, want)
				if rep.InputNodes != 2 || rep.OutputNodes != 2 || len(rep.FilteredNodes)+len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
					t.Fatalf("unexpected loss %v", rep)
				}
				checkR40Strict(t, e, opts, "")
				return
			}
			if rep.InputNodes != 2 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit39" || !strings.Contains(rep.FilteredNodes[0].Reason, tc.reason) || strings.Contains(strings.Join(rep.Warnings, " "), "private-value") || strings.Contains(string(out.Body), "dialer-proxy:") {
				t.Errorf("unexpected diagnostics: %v", rep.FilteredNodes)
			}
			checkR40Strict(t, e, opts, "node_incompatible", "Exit39", tc.reason)
		})
	}
}

func TestR43DirectBindings(t *testing.T) {
	const local = "  - {name: local, type: direct, interface-name: lo0}\n"
	for _, tc := range []struct{ id, definition string }{
		{"empty", "proxies: [usable], exclude-type: Trojan, empty-fallback: local"},
		{"standby", "proxies: [usable], empty-fallback: local"},
		{"exclude", "proxies: [usable, local], exclude-type: Direct"},
		{"unrelated", "proxies: [usable]}\n  - {name: Other, type: select, proxies: [local]"},
	} {
		id := "02-" + tc.id
		src := r32Clash + local + r39Exit + "Chain}\nproxy-groups:\n  - {name: Chain, type: select, " + tc.definition + "}\n"
		inputR43(t, id, src, ir.TargetClash, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				e, opts := fidelityEngine(src), dnsOptions(target)
				if tc.id == "unrelated" {
					_, rep := convertR43(t, id, e, opts)
					if rep.OutputNodes != 2 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "local" {
						t.Fatalf("unrelated adapter disappeared: %+v", rep.FilteredNodes)
					}
					checkR40Strict(t, e, opts, "node_incompatible", "local")
					return
				}
				out := intactR43(t, id, e, opts, 2)
				g, entry := chainGroup40(t, out)
				if tc.id == "empty" || tc.id == "standby" {
					member := "local"
					if tc.id == "standby" {
						member = entry
					}
					if g["empty-fallback"] != "local" || fmt.Sprint(g["proxies"]) != "["+member+"]" || !strings.Contains(string(out.Body), "interface-name: lo0") {
						t.Errorf("bad direct fallback %v", g)
					}
				} else if fmt.Sprint(g["proxies"]) != "["+entry+"]" || strings.Contains(string(out.Body), "interface-name: lo0") {
					t.Errorf("ineffective exclusion %v", g)
				}
			})
		}
	}
}

func TestR43NetworkStrategy(t *testing.T) {
	for i, field := range []string{`"bind_interface":"lo0"`, `"inet4_bind_address":"127.0.0.1"`, `"inet6_bind_address":"::1"`, `"tcp_fast_open":true`} {
		for _, strategy := range []string{"default", "hybrid", "fallback"} {
			id := fmt.Sprintf("05-%d-%s", i, strategy)
			t.Run(id, func(t *testing.T) {
				// A non-zero fallback_delay and an absent network_type do not avoid this conflict.
				src := directSource41(fmt.Sprintf(`%s,"network_strategy":%q,"fallback_delay":"1s"`, field, strategy))
				inputR43(t, id, src, ir.TargetSingBox, false)
				opts := dnsOptions(ir.TargetSingBox)
				e := fidelityEngine(src)
				_, rep := convertR43(t, id, e, opts)
				if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit" || !strings.Contains(rep.FilteredNodes[0].Reason, "冲突") {
					t.Errorf("wrong conflict %v", rep.FilteredNodes)
				}
				checkR40Strict(t, e, opts, "node_incompatible", "Exit", "冲突")
			})
		}
	}
	raw, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "`network_strategy`") && strings.Contains(line, "冲突") &&
			strings.Contains(line, "`bind_interface`") && strings.Contains(line, "`inet4_bind_address`") &&
			strings.Contains(line, "`inet6_bind_address`") && strings.Contains(line, "`tcp_fast_open`") &&
			strings.Contains(line, "`fallback_delay`") && strings.Contains(line, "`network_type`") {
			return
		}
	}
	t.Error("missing standalone network_strategy binding/TFO conflict in configuration manual")
}
