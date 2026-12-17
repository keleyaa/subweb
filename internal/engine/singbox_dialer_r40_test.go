package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func detour40(tag, groups string) string {
	return `{"outbounds":[` + baseSB40 + `,{"type":"trojan","tag":"Exit","server":"exit.example","server_port":443,"password":"example","tls":{"enabled":true},"detour":"` + tag + `"},` + groups + `]}`
}

type outbound40 struct {
	Type, Tag, Server, Default, URL, Interval, Detour string
	Members                                           []string `json:"outbounds"`
	Bind                                              string   `json:"bind_interface"`
	Idle                                              string   `json:"idle_timeout"`
	Interrupt                                         *bool    `json:"interrupt_exist_connections"`
	Tolerance                                         int
}

func inspectOutbound40(t *testing.T, body []byte) (map[string]outbound40, string, string) {
	t.Helper()
	var doc struct{ Outbounds []outbound40 }
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	groups := map[string]outbound40{}
	var root, entry string
	for _, ob := range doc.Outbounds {
		if _, ok := groups[ob.Tag]; ok {
			t.Errorf("duplicate tag %q", ob.Tag)
		}
		groups[ob.Tag] = ob
		switch ob.Server {
		case "entry.example":
			entry = ob.Tag
		case "exit.example":
			root = ob.Detour
		}
	}
	if root == "" || entry == "" {
		t.Fatal("missing detour or entry")
	}
	return groups, root, entry
}

const local40 = `{"type":"direct","tag":"local"}`
const select40 = `{"type":"selector","tag":"Proxy","outbounds":["Entry","local"],"default":"local"}`
const test40 = `{"type":"urltest","tag":"Proxy","outbounds":["Entry","local"],"url":"https://check.example/ping","interval":"90s","tolerance":17}`

func TestR40SourceDetours(t *testing.T) {
	for _, tc := range []struct{ id, ref, groups, reason string }{
		{"selector", "Proxy", select40 + "," + local40, ""},
		{"urltest", "Proxy", test40 + "," + local40, ""},
		{"nested", "Proxy", strings.Replace(select40, `"Entry"`, `"Auto"`, 1) + "," + strings.Replace(test40, "Proxy", "Auto", 1) + "," + local40, ""},
		{"interrupt", "Proxy", strings.Replace(select40, `"local"}`, `"local","interrupt_exist_connections":true}`, 1) + "," + local40, "interrupt_exist_connections"},
		{"idle", "Proxy", strings.Replace(test40, `17}`, `17,"idle_timeout":"10m","interrupt_exist_connections":false}`, 1) + "," + local40, "idle_timeout"},
		{"direct", "direct", `{"type":"direct","tag":"direct","bind_interface":"lo0"}`, ""},
		{"member-direct", "Proxy", select40 + `,{"type":"direct","tag":"local","bind_interface":"lo0"}`, ""},
	} {
		src := detour40(tc.ref, tc.groups)
		dumpR40(t, "08-input-"+tc.id, ir.TargetSingBox, Output{Body: []byte(src)}, Output{Body: []byte("{}")})
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				opts.AppendType = true
				out, rep := convertR40(t, "08-"+tc.id, src, opts)
				if tc.reason != "" && target != ir.TargetSingBox {
					if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || !strings.Contains(rep.FilteredNodes[0].Reason, tc.reason) {
						t.Errorf("wrong loss: %v", rep.FilteredNodes)
					}
					checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit", tc.reason)
					return
				}
				if rep.OutputNodes != 2 || len(rep.Warnings) != 0 || len(out.Meta.Warnings) != 0 {
					t.Fatalf("chain dropped: %v", rep)
				}
				checkR40Strict(t, fidelityEngine(src), opts, "")
				if target != ir.TargetSingBox {
					if tc.id == "direct" || tc.id == "member-direct" {
						checkBoundDirect42(t, out, tc.id == "member-direct", map[string]any{"interface-name": "lo0"})
						return
					}
					g, entry := chainGroup40(t, out)
					if tc.id == "nested" {
						entry = "Auto"
					}
					if fmt.Sprint(g["proxies"]) != "["+entry+" DIRECT]" {
						t.Errorf("wrong members: %v", g)
					}
					if tc.id == "urltest" {
						if g["type"] != "url-test" || g["interval"] != 90 || g["tolerance"] != 17 || g["url"] != "https://check.example/ping" {
							t.Errorf("lost test options: %v", g)
						}
					} else if g["default-selected"] != "DIRECT" {
						t.Errorf("lost default: %v", g)
					}
					return
				}
				all, root, entry := inspectOutbound40(t, out.Body)
				g := all[root]
				if tc.id == "direct" {
					if root == "direct" || g.Type != "direct" || g.Bind != "lo0" {
						t.Errorf("lost direct options: %+v", g)
					}
					return
				}
				if tc.id == "member-direct" {
					if len(g.Members) != 2 || g.Members[0] != entry || g.Default != g.Members[1] || all[g.Default].Bind != "lo0" {
						t.Errorf("bad bound direct: %+v", g)
					}
					return
				}
				if tc.id == "nested" {
					if !slices.Equal(g.Members, []string{"Auto", "direct"}) || g.Default != "direct" {
						t.Fatalf("bad parent %+v", g)
					}
					g = all["Auto"]
				}
				if !slices.Equal(g.Members, []string{entry, "direct"}) {
					t.Errorf("bad members: %+v", g)
				}
				switch tc.id {
				case "urltest", "idle", "nested":
					if g.Type != "urltest" || g.Interval != "90s" || g.Tolerance != 17 || g.URL != "https://check.example/ping" || tc.id == "idle" && (g.Idle != "10m" || g.Interrupt == nil || *g.Interrupt) {
						t.Errorf("bad options %+v", g)
					}
				default:
					if g.Type != "selector" || g.Default != "direct" || tc.id == "interrupt" && (g.Interrupt == nil || !*g.Interrupt) {
						t.Errorf("bad selector %+v", g)
					}
				}
			})
		}
	}
}

func TestR40BadSourceDetours(t *testing.T) {
	for i, tc := range []struct{ group, why string }{
		{`{"type":"selector","tag":"Proxy","outbounds":["Entry","missing"]}`, "成员"},
		{`{"type":"selector","tag":"Proxy","outbounds":["Entry"],"default":"absent"}`, "default"},
		{`{"type":"urltest","tag":"Proxy","outbounds":["Entry"],"interval":"30m","idle_timeout":"2m"}`, "idle_timeout"},
		{`{"type":"selector","tag":"Proxy","outbounds":["Exit"]}`, "成环"},
		{`{"type":"direct","tag":"Proxy","protect_path":"DO_NOT_REPORT"}`, "直连"},
		{`{"type":"selector","tag":"Proxy","outbounds":["Entry"],"future_option":"DO_NOT_REPORT"}`, "选项"},
	} {
		src := detour40("Proxy", tc.group)
		opts := dnsOptions(ir.TargetSingBox)
		out, rep := convertR40(t, fmt.Sprintf("08-reject-%d", i), src, opts)
		if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || !strings.Contains(rep.FilteredNodes[0].Reason, tc.why) || strings.Contains(string(out.Body)+strings.Join(out.Meta.Warnings, " "), "DO_NOT_REPORT") {
			t.Errorf("case %d: %v", i, rep.FilteredNodes)
		}
		checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit", tc.why)
	}
}
