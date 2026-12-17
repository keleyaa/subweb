package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dlclark/regexp2"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

const chain40 = r32Clash + r39Exit + "Chain}\nproxy-groups:\n  - {name: Chain, proxies: [usable], "

func chainGroup40(t *testing.T, out Output) (map[string]any, string) {
	t.Helper()
	var doc struct {
		Proxies []struct {
			Name, Server string
			Dialer       string `yaml:"dialer-proxy"`
		}
		Groups []map[string]any `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	var chain, entry string
	for _, n := range doc.Proxies {
		switch n.Server {
		case "exit.example":
			chain = n.Dialer
		case "ok.example", "entry.example":
			entry = n.Name
		}
	}
	for _, g := range doc.Groups {
		if chain != "" && g["name"] == chain && entry != "" {
			return g, entry
		}
	}
	t.Fatalf("missing bound dialer: chain=%q entry=%q", chain, entry)
	return nil, ""
}

func TestR40DialerOptions(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		opts := dnsOptions(target)
		opts.AppendType = true
		for _, tc := range []struct {
			kind, fallback, status string
			enabled                bool
			failed                 int
		}{
			{"select", "DIRECT", "204", true, 3},
			{"url-test", "usable", "'200-299/304'", false, 0},
			{"fallback", "usable", "'204,301'", true, 2},
			{"load-balance", "REJECT", "'*'", false, 1},
		} {
			t.Run(tc.kind+"/"+string(target), func(t *testing.T) {
				src := chain40 + fmt.Sprintf("type: %s, empty-fallback: %s, disable-udp: %t, expected-status: %s, max-failed-times: %d, hidden: %t, icon: 'https://x.example/i.png'}\n", tc.kind, tc.fallback, tc.enabled, tc.status, tc.failed, tc.enabled)
				out, rep := convertR40(t, "03-"+tc.kind, src, opts)
				g, entry := chainGroup40(t, out)
				fallback := tc.fallback
				if strings.Contains(fallback, "usable") {
					fallback = entry
				}
				if len(out.Meta.Warnings) != 0 || rep.OutputNodes != 2 || g["empty-fallback"] != fallback || g["disable-udp"] != tc.enabled || fmt.Sprint(g["expected-status"]) != strings.Trim(tc.status, "'") || g["max-failed-times"] != tc.failed || g["hidden"] != tc.enabled || g["icon"] != "https://x.example/i.png" || fmt.Sprint(g["proxies"]) != "["+entry+"]" {
					t.Errorf("lost options or references: %v (%v)", g, out.Meta.Warnings)
				}
				checkR40Strict(t, fidelityEngine(src), opts, "")
			})
		}
		for i, bad := range []string{"future-option: opaque", "empty-fallback: [DIRECT, REJECT]", "empty-fallback: Chain", "empty-fallback: Missing", "empty-fallback: Exit39", "disable-udp: [true]", "hidden: bad", "icon: [bad]", "max-failed-times: '3.5'", "expected-status: invalid"} {
			t.Run(bad+"/"+string(target), func(t *testing.T) {
				src := chain40 + "type: select, " + bad + "}\n"
				out, rep := convertR40(t, fmt.Sprintf("03-loss-%d", i), src, opts)
				warnings := strings.Join(out.Meta.Warnings, " ")
				if strings.Contains(string(out.Body), "exit.example") || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || !strings.Contains(warnings, "Exit39") || strings.Contains(warnings, "opaque") {
					t.Errorf("silent option loss: %v", warnings)
				}
				checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit39")
			})
		}
	}
}

func TestR40StaticDialer(t *testing.T) {
	for i, tc := range []struct {
		options, member, field, value string
		reject                        bool
	}{
		{"type: fallback, timeout: 0", "", "", "", false},
		{"type: select", ", PASS-RULE", "", "", false},
		{"type: select", ", PASS, REJECT-DROP, COMPATIBLE", "", "", false},
		{"type: select, filter: '.*'", "", "", "", false},
		{"type: select, filter: '^no-match$', exclude-filter: '^usable$'", "", "exclude-filter", "^usable$", false},
		{"type: select, exclude-type: 'Trojan|Vmess'", "", "exclude-type", "Trojan|Vmess", false},
		{"type: load-balance, hash-key: in-user", "", "hash-key", "in-user", false},
		{"type: select, default-selected: usable", "", "default-selected", "usable", false},
		{"type: select, timeout: 0, lazy: false", "", "lazy", "false", false},
		{"type: select, use: [dynamic], filter: '.*'", "", "", "", true},
		{"type: select, include-all: true", "", "", "", true},
		{"type: select, exclude-filter: '['", "", "", "", true},
		{"type: load-balance, hash-key: in-user, strategy: round-robin", "", "", "", true},
	} {
		id := fmt.Sprintf("06-static-%d", i)
		src := strings.Replace(chain40, "[usable]", "[usable"+tc.member+"]", 1) + tc.options + "}\n"
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out, rep := convertR40(t, id, src, opts)
				if target == ir.TargetClashR || tc.reject {
					if rep.OutputNodes != 1 || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "Exit39") || strings.Contains(string(out.Body), "exit.example") {
						t.Errorf("unsupported reference retained without warning: %v", rep)
					}
					checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit39")
					return
				}
				if rep.OutputNodes != 2 || len(out.Meta.Warnings) != 0 {
					t.Errorf("static chain lost: %v", rep)
				}
				g, entry := chainGroup40(t, out)
				want := "[usable" + strings.ReplaceAll(tc.member, ",", "") + "]"
				if tc.field == "exclude-filter" || tc.field == "exclude-type" {
					// Both cases exclude the sole proxy. Mihomo uses this
					// built-in when no explicit empty-fallback is configured.
					want = "[COMPATIBLE]"
				}
				if entry != "usable" || fmt.Sprint(g["proxies"]) != want || tc.field != "" && fmt.Sprint(g[tc.field]) != tc.value {
					t.Errorf("group=%v", g)
				}
				checkR40Strict(t, fidelityEngine(src), opts, "")
			})
		}
	}
}

func TestR40DialerReasons(t *testing.T) {
	const m = "  - {name: M39, type: mieru, server: m.example, port: 443, username: u, password: p, transport: TCP}\n"
	const group = "  - {name: Chain, type: select, proxies: [M39]}\n"
	for i, tc := range []struct {
		nodes, groups, why string
		hasOutput          bool
	}{
		{"", group, "成员不存在", false},
		{"", group + group, "重名", false},
		{m, group, "成员被过滤", false},
		{m, "  - {name: Chain, type: select, proxies: [Inner]}\n  - {name: Inner, type: select, proxies: [M39]}\n", "成员被过滤", false},
		{"", "  - {name: Chain, type: select, proxies: [DIRECT], include-all: true}\n", "动态", false},
		{"", "  - {name: Chain, type: select, proxies: [DIRECT], use: [dynamic]}\n", "动态", false},
		{"", "  - {name: Chain, type: select, proxies: [DIRECT], future_option: hidden}\n", "选项", false},
		{"", "  - {name: Chain, type: select, proxies: [Exit39]}\n", "成环", false},
		{"", "  - {name: Chain, type: unknown, proxies: [DIRECT]}\n", "组类型", false},
		{strings.Replace(m, "type: mieru", "type: trojan", 1) + strings.Replace(m, "type: mieru", "type: trojan", 1), group, "重名", true},
	} {
		t.Run(tc.why, func(t *testing.T) {
			opts := dnsOptions(ir.TargetStash)
			body := r39Exit + "Chain}\n" + tc.nodes + "proxy-groups:\n" + tc.groups
			src := r32Clash + body
			out, rep := convertR40(t, fmt.Sprintf("11-cause-%d", i), src, opts)
			found := false
			for _, n := range rep.FilteredNodes {
				if n.Name == "Exit39" && strings.Contains(n.Reason, tc.why) && !strings.Contains(n.Reason, "不存在、") {
					found = true
				}
			}
			if !found || !strings.Contains(strings.Join(out.Meta.Warnings, " "), tc.why) {
				t.Errorf("inaccurate reason: %v", rep.FilteredNodes)
			}
			checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit39", tc.why)
			if !tc.hasOutput {
				_, err := fidelityEngine("proxies:\n"+body).Convert(t.Context(), opts)
				checkR40Error(t, err, 400, "no_nodes", "Exit39", tc.why)
			}
		})
	}
}

func TestR40DialerReview(t *testing.T) {
	opts := dnsOptions(ir.TargetClash)
	for _, tc := range []struct {
		id, expr string
		excluded bool
	}{
		{"preserve", "^usable$", true},
		{"avoid-new-match", "^\\[Trojan\\]", false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			opts := opts
			opts.AppendType = true
			src := chain40 + "type: select, exclude-filter: '" + tc.expr + "'}\n"
			out, rep := convertR40(t, "06-rename-"+tc.id, src, opts)
			g, entry := chainGroup40(t, out)
			if entry == "usable" || rep.OutputNodes != 2 || len(rep.Warnings) > 0 {
				t.Fatal("missing rename")
			}
			pattern, _ := g["exclude-filter"].(string)
			if pattern == "" {
				t.Fatal("missing exclusion")
			}
			re, err := regexp2.Compile(pattern, regexp2.None)
			if err != nil {
				t.Fatal(err)
			}
			match, err := re.MatchString(entry)
			if err != nil || match != tc.excluded {
				t.Errorf("member %q filter %q matched=%t, want %t", entry, pattern, match, tc.excluded)
			}
			checkR40Strict(t, fidelityEngine(src), opts, "")
		})
	}
	bad := strings.Repeat("  - {name: Missing, type: ssh, server: synthetic.example, port: 22}\n", 100)
	for _, tc := range []struct{ id, src, reason string }{
		{"late", r32Clash + bad + "  - {name: Late, type: ssh, server: entry.example, port: 22}\n" + r39Exit + "Late}\n", "被过滤"},
		{"ambiguous", r32Clash + bad + "  - {name: usable, type: ssh, server: entry.example, port: 22}\n" + r39Exit + "usable}\n", "重名"},
		{"malformed-use", chain40 + "type: select, use: {bad: true}}\n", "选项"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			out, rep := convertR40(t, "11-review-"+tc.id, tc.src, opts)
			if rep.OutputNodes != 1 || strings.Contains(string(out.Body), "exit.example") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), tc.reason) {
				t.Errorf("lost cause: output=%d, want %s, warnings=%v", rep.OutputNodes, tc.reason, out.Meta.Warnings)
			}
			checkR40Strict(t, fidelityEngine(tc.src), opts, "node_incompatible", "Exit39", tc.reason)
		})
	}
}

func TestR40LateINIDialer(t *testing.T) {
	const first = "[Proxy]\nEntry = trojan, entry.example, 443, password=sample\n"
	const exit = "Exit = trojan, exit.example, 443, password=sample, underlying-proxy="
	prefix := first + strings.Repeat("Ignored = invalid\n", ir.MaxNodeDiagnostics)
	for _, tc := range []struct{ id, tail, reason string }{
		{"filtered", "Lost = invalid\n" + exit + "Lost\n", "被过滤"},
		{"duplicate", exit + "Entry\nEntry = invalid\n", "重名"},
		{"unrelated", "Other = invalid\n" + exit + "Entry\n[General]\nEntry = invalid\n", ""},
		{"unnamed", "Entry\n" + exit + "Entry\n", ""},
	} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				src := prefix + tc.tail
				out, rep := convertR40(t, "11-ini-"+tc.id, src, opts)
				if rep.InputNodes != 103 || len(rep.FilteredNodes) != ir.MaxNodeDiagnostics {
					t.Errorf("wrong totals: %d input, %d filtered samples", rep.InputNodes, len(rep.FilteredNodes))
				}
				if tc.reason == "" {
					if rep.OutputNodes != 2 || !strings.Contains(string(out.Body), "exit.example") {
						t.Fatal("unrelated line removed a valid dialer")
					}
					return
				}
				if rep.OutputNodes != 1 || strings.Contains(string(out.Body), "exit.example") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), tc.reason) {
					t.Errorf("incorrect late INI dependency: %d outputs, want %s", rep.OutputNodes, tc.reason)
				}
				checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit", tc.reason)
			})
		}
	}
}
