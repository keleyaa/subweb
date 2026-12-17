package engine

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR41StaticExclusions(t *testing.T) {
	const mieru = "  - {name: M39, type: mieru, server: m.example, port: 443, username: u, password: p, transport: TCP}\n"
	for _, tc := range []struct{ id, option string }{
		{"type", "exclude-type: 'Mieru'"},
		{"name", "exclude-filter: '^M39$'"},
		{"union", "exclude-type: 'Vmess|mIeRu', exclude-filter: '^not-matched$'"},
	} {
		src := r32Clash + mieru + r39Exit + "Chain}\nproxy-groups:\n  - {name: Chain, type: select, proxies: [M39, usable], default-selected: M39, " + tc.option + "}\n"
		id := "02-" + tc.id
		dumpR41(t, id+"-input", ir.TargetClash, []byte(src), inspect.Report{})
		for _, target := range []ir.Target{ir.TargetStash, ir.TargetClash} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out, rep := convertR41(t, id, src, opts)
				if rep.InputNodes != 3 || !strings.Contains(string(out.Body), "exit.example") {
					t.Fatalf("lost exit: %v", rep.FilteredNodes)
				}
				g, entry := chainGroup40(t, out)
				if fmt.Sprint(g["proxies"]) != "["+entry+"]" || g["default-selected"] != nil && g["default-selected"] != entry {
					t.Errorf("bad members or default: %v", g)
				}
				if tc.id == "name" && g["exclude-filter"] != "^M39$" || tc.id == "type" && g["exclude-type"] != "Mieru" {
					t.Errorf("lost exclusions: %v", g)
				}
				if target == ir.TargetStash {
					if rep.OutputNodes != 2 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "M39" || len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], "M39") || strings.Contains(out.Meta.Warnings[0], "Exit39") {
						t.Errorf("wrong attribution: %v", rep)
					}
					checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "M39")
				} else {
					if rep.OutputNodes != 3 || len(rep.Warnings) != 0 || len(out.Meta.Warnings) != 0 {
						t.Errorf("unexpected loss: %v", rep)
					}
					checkR40Strict(t, fidelityEngine(src), opts, "")
				}
			})
		}
	}
}

func TestR41EffectiveMembers(t *testing.T) {
	for _, tc := range []struct{ id, members, options, want string }{
		{"implicit", "usable", "exclude-filter: '^usable$'", "COMPATIBLE"},
		{"fallback", "usable", "exclude-type: Trojan, empty-fallback: REJECT", "REJECT"},
		{"renamed", "DIRECT", "exclude-type: Direct, empty-fallback: usable", "$entry"},
		{"builtin", "PASS-RULE, REJECT-DROP, usable", "exclude-type: PassRule|RejectDrop", "$entry"},
		{"nested", "Inner, usable", "exclude-type: Selector", "$entry"},
		{"union-builtin", "DIRECT, REJECT, usable", "exclude-type: Reject, exclude-filter: '^DIRECT$'", "$entry"},
		{"unknown", "DIRECT, usable", "exclude-type: Unknown", "DIRECT $entry"},
	} {
		src := r32Clash + r39Exit + "Chain}\nproxy-groups:\n  - {name: Chain, type: select, proxies: [" + tc.members + "], " + tc.options + "}\n  - {name: Inner, type: select, proxies: [DIRECT]}\n"
		id := "02-" + tc.id
		dumpR41(t, id+"-input", ir.TargetClash, []byte(src), inspect.Report{})
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				opts.AppendType = true
				out := intactR41(t, id, src, opts)
				g, entry := chainGroup40(t, out)
				if fmt.Sprint(g["proxies"]) != "["+strings.ReplaceAll(tc.want, "$entry", entry)+"]" || tc.id == "renamed" && g["empty-fallback"] != entry {
					t.Errorf("wrong effective group: %v", g)
				}
			})
		}
	}
}

func TestR41MihomoGroupBoundaries(t *testing.T) {
	for _, tc := range []struct {
		id, kind, key, value string
		want                 any
	}{
		{"empty", "select", "empty-fallback", "''", nil},
		{"nonmember", "select", "default-selected", "DIRECT", nil},
		{"fallback", "fallback", "tolerance", "100", nil},
		{"disable", "select", "disable-udp", "1", true},
		{"hidden", "select", "hidden", "null", nil},
		{"negative", "select", "max-failed-times", "-1", -1},
		{"overflow", "select", "expected-status", "'70000'", "70000"},
		{"status-range", "select", "expected-status", "'65536-70000,204'", "65536-70000,204"},
		{"false", "select", "hidden", "0", false},
		{"lazy", "url-test", "lazy", "0", false},
		{"null", "url-test", "tolerance", "null", nil},
		{"ignored", "fallback", "tolerance", "'unused'", nil},
		{"ignored-default", "url-test", "default-selected", "DIRECT", nil},
		{"ignored-strategy", "select", "strategy", "round-robin", nil},
		{"string", "select", "max-failed-times", "'0x10'", 16},
		{"zero", "select", "include-all-proxies", "0", nil},
	} {
		id := "06-" + tc.id
		src := chain40 + "type: " + tc.kind + ", " + tc.key + ": " + tc.value + "}\n"
		dumpR41(t, id+"-input", ir.TargetClash, []byte(src), inspect.Report{})
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				out := intactR41(t, id, src, dnsOptions(target))
				g, entry := chainGroup40(t, out)
				if g[tc.key] != tc.want || fmt.Sprint(g["proxies"]) != "["+entry+"]" {
					t.Errorf("lost effective option: %v", g)
				}
			})
		}
	}
	for i, option := range []string{"expected-status: '18446744073709551616'", "expected-status: '200-204-500'", "tolerance: 'bad'", "disable-udp: [1]", "include-all-proxies: 1", "future-option: null"} {
		src := chain40 + "type: url-test, " + option + "}\n"
		opts := dnsOptions(ir.TargetClash)
		_, rep := convertR41(t, fmt.Sprintf("06-invalid-%d", i), src, opts)
		reason, _, _ := strings.Cut(option, ":")
		switch reason {
		case "include-all-proxies":
			reason = "动态成员"
		case "future-option":
			reason = "组选项无效或不受支持"
		}
		if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || !strings.Contains(rep.FilteredNodes[0].Reason, reason) {
			t.Errorf("invalid group or wrong reason %s: %v", option, rep.FilteredNodes)
		}
		checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit39", reason)
	}
}

func TestR41ControlContract(t *testing.T) {
	dumpR41(t, "07-control-input", ir.TargetSingBox, []byte(controls40), inspect.Report{})
	if strings.Contains(controls40, `"type":"dns"`) {
		t.Error("removed dns outbound in 1.14.9 fixture")
	}
	for _, typ := range []string{"direct", "block", "selector", "urltest"} {
		if !strings.Contains(controls40, `"type":"`+typ+`"`) {
			t.Errorf("missing control %s", typ)
		}
	}
	for _, rule := range []string{"custom_proxy_group=Chain`select`[]PASS-RULE\n", "custom_proxy_group=PASS-RULE`select`.*\n"} {
		e, opts := r32Policy(r32Clash, rule, ir.TargetClash)
		_, err := e.Convert(t.Context(), opts)
		checkR40Error(t, err, 400, "config_invalid", "PASS-RULE")
	}
	doc, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{"自定义组名", "字面成员", "Mihomo 静态组"} {
		found := false
		for line := range strings.SplitSeq(string(doc), "\n") {
			if strings.Contains(line, topic) && strings.Contains(line, "PASS-RULE") {
				found = true
			}
		}
		if !found {
			t.Errorf("missing PASS-RULE scope: %s", topic)
		}
	}
}

func TestR41FallbackReason(t *testing.T) {
	const bad = "  - {name: M39, type: mieru, server: m.example, port: 443, username: u, password: p, transport: TCP}\n"
	for i, tc := range []struct{ nodes, reason string }{{"", "不存在"}, {bad, "被过滤"}, {bad + bad, "重名"}} {
		src := strings.Replace(chain40, "proxy-groups:", tc.nodes+"proxy-groups:", 1) + "type: select, empty-fallback: M39}\n"
		opts := dnsOptions(ir.TargetStash)
		out, rep := convertR41(t, fmt.Sprintf("07-loss-%d", i), src, opts)
		reason := "empty-fallback " + tc.reason
		if rep.OutputNodes != 1 || !strings.Contains(strings.Join(out.Meta.Warnings, " "), reason) {
			t.Errorf("missing fallback reason: %v", rep.FilteredNodes)
		}
		checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit39", reason)
	}
}

func TestR41RejectedAdapterType(t *testing.T) {
	// Parser rejections include supported Mihomo adapters that the converter
	// cannot emit as standalone nodes. Their types still affect membership.
	const custom = "  - {name: Local, type: direct}\n"
	for _, padding := range []int{0, ir.MaxNodeDiagnostics} {
		id := fmt.Sprintf("02-parser-%d", padding)
		var rejected strings.Builder
		for i := 0; i < padding; i++ {
			fmt.Fprintf(&rejected, "  - {name: Local%d, type: direct}\n", i)
		}
		src := r32Clash + rejected.String() + custom + r39Exit + "Chain}\nproxy-groups:\n  - {name: Chain, type: select, proxies: [Local, usable], exclude-type: Direct}\n"
		dumpR41(t, id+"-input", ir.TargetClash, []byte(src), inspect.Report{})
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out, rep := convertR41(t, id, src, opts)
				if rep.InputNodes != 3+padding || rep.OutputNodes != 2 || !strings.Contains(string(out.Body), "exit.example") {
					t.Fatalf("excluded parser loss broke the remaining %d-node chain, output=%d", rep.InputNodes, rep.OutputNodes)
				}
				g, entry := chainGroup40(t, out)
				if fmt.Sprint(g["proxies"]) != "["+entry+"]" || g["exclude-type"] != "Direct" {
					t.Errorf("unexpected effective group: %v", g)
				}
				checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Local")
			})
		}
	}
}
