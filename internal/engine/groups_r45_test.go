package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

const other45 = "  - {name: Node2, type: trojan, server: two.example, port: 443, password: example}\n"
const direct245 = "  - {name: d2, type: direct, interface-name: eth0}\n"

func groupSource45(extra, members, options string) string {
	return base44 + extra + "proxy-groups:\n  - {name: sel, type: select, proxies: [" + members + "]" + options + "}\ndns:\n  enable: true\n  nameserver: ['192.0.2.1#sel']\n"
}

// Resolve the actual DNS reference, rather than just checking that the
// configured group name occurs somewhere in the output.
func nativeGroup45(t *testing.T, out Output) (map[string]any, string) {
	t.Helper()
	var doc struct {
		Groups []map[string]any                `yaml:"proxy-groups"`
		Nodes  []struct{ Name, Server string } `yaml:"proxies"`
		DNS    struct{ Nameserver []string }
	}
	if err := yaml.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	var entry string
	for _, n := range doc.Nodes {
		if n.Server == "entry.example" {
			entry = n.Name
		}
	}
	for _, addr := range doc.DNS.Nameserver {
		_, tag, ok := strings.Cut(addr, "#")
		if !ok {
			continue
		}
		for _, g := range doc.Groups {
			if g["name"] == tag {
				return g, entry
			}
		}
	}
	t.Fatalf("no bound DNS group: %v", doc.DNS.Nameserver)
	return nil, ""
}

func TestR45DNSSelect(t *testing.T) {
	const ss = "  - {name: Cipher, type: ss, server: ss.example, port: 443, cipher: aes-128-gcm, password: example}\n"
	for _, tc := range []struct {
		id, extra, members, options, want string
		fields                            map[string]any
		nodes                             int
		rename                            bool
	}{
		{"default", direct44, "Entry, local", "default-selected: local", "Entry local", map[string]any{"default-selected": "local"}, 1, false},
		{"two", direct44 + direct245, "local, d2", "default-selected: d2", "local d2", map[string]any{"default-selected": "d2"}, 1, false},
		{"renamed", direct44, "local, Entry", "default-selected: Entry, empty-fallback: Entry", "local $entry", map[string]any{"default-selected": "$entry", "empty-fallback": "$entry"}, 1, true},
		{"filter", direct44, "Entry, local", "exclude-filter: '^Entry$', default-selected: Entry", "local", map[string]any{"exclude-filter": "^Entry$", "default-selected": nil}, 1, false},
		{"type", direct44, "Entry, local", "exclude-type: Trojan", "local", map[string]any{"exclude-type": "Trojan"}, 1, false},
		{"alias", ss, "Entry, Cipher", "exclude-type: 'shadowsocks|Direct'", "Entry", map[string]any{"exclude-type": "shadowsocks|Direct"}, 2, false},
		{"flags", direct44, "Entry, local", "disable-udp: true, hidden: false, icon: 'https://i.example/icon'", "Entry local", map[string]any{"disable-udp": true, "hidden": false, "icon": "https://i.example/icon"}, 1, false},
		{"legacy", direct44, "Entry, local", "tfo: true, mptcp: false, interface-name: lo0, routing-mark: 42", "Entry local", map[string]any{"tfo": true, "mptcp": false, "interface-name": "lo0", "routing-mark": 42}, 1, false},
		{"include", other45, "Entry", "include-all: true, default-selected: Node2", "Entry Node2", map[string]any{"default-selected": "Node2", "include-all": nil}, 2, false},
		{"sorted", direct44 + other45, "", "include-all-proxies: true", "Entry Node2 local", nil, 2, false},
		{"include-filter", other45, "Entry", "include-all: true, filter: '^Node'", "Entry Node2", nil, 2, false},
		{"fallback", direct44, "Entry", "exclude-type: Trojan, empty-fallback: local", "local", map[string]any{"empty-fallback": "local"}, 1, false},
	} {
		id := "01-" + tc.id
		src := groupSource45(tc.extra, tc.members, ", "+tc.options)
		input45(t, id, src, ir.TargetClash, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				opts.AppendType = tc.rename
				out := intact45(t, id, fidelityEngine(src), opts, tc.nodes)
				g, entry := nativeGroup45(t, out)
				if out.DNSGroupApproximated || g["type"] != "select" || fmt.Sprint(g["proxies"]) != "["+strings.ReplaceAll(tc.want, "$entry", entry)+"]" || tc.rename && (entry == "" || entry == "Entry") {
					t.Errorf("wrong members %v, entry=%q", g, entry)
				}
				for key, want := range tc.fields {
					if want == "$entry" {
						want = entry
					}
					if g[key] != want {
						t.Errorf("%s got %v want %v", key, g[key], want)
					}
				}
				// Rendered direct controls must also survive a second import.
				if tc.id == "default" || tc.id == "two" {
					round := intact45(t, id+"-again", fidelityEngine(string(out.Body)), dnsOptions(target), tc.nodes)
					g2, _ := nativeGroup45(t, round)
					if g2["default-selected"] != g["default-selected"] || fmt.Sprint(g2["proxies"]) != fmt.Sprint(g["proxies"]) {
						t.Errorf("round trip %v vs %v", g, g2)
					}
				}
			})
		}
	}
}

func TestR45DNSDynamic(t *testing.T) {
	const provider = "proxy-providers:\n  Dynamic:\n    type: inline\n    payload:\n      - {name: Ext, type: trojan, server: dynamic.example, port: 443, password: example}\n"
	for i, option := range []string{"use: [Dynamic]", "include-all-providers: true", "include-all: true", "future-setting: true"} {
		id := fmt.Sprintf("01-dynamic-%d", i)
		src := groupSource45(other45, "Entry, Node2", ", "+option) + provider
		input45(t, id, src, ir.TargetClash, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts, e := dnsOptions(target), fidelityEngine(src)
				out, rep := convert45(t, id, e, opts)
				if !out.DNSGroupApproximated || len(out.Meta.Warnings) == 0 || rep.DNSStatus != "dns_group_approximated" || len(rep.Warnings) == 0 {
					t.Errorf("silent dynamic loss %q: %v", rep.DNSStatus, rep.Warnings)
				}
				checkR40Strict(t, e, opts, "dns_incompatible")
			})
		}
	}
}

func TestR45DNSBuiltins(t *testing.T) {
	for _, tc := range []struct {
		id, extra, members, options string
		isolated                    bool
	}{
		{"reject", "", "REJECT, Entry", "", true},
		{"middle", direct44, "Entry, REJECT, local", ", default-selected: REJECT", true},
		{"direct", "", "DIRECT, Entry", "", true},
		{"only", "", "REJECT, DIRECT", ", default-selected: DIRECT", false},
		{"drop", "", "REJECT-DROP, Entry", "", true},
		{"fallback", "", "Entry", ", exclude-type: Trojan, empty-fallback: REJECT", false},
		{"literal", "", "PASS, Entry", "", true},
	} {
		id := "02-" + tc.id
		src := groupSource45(tc.extra, tc.members, tc.options)
		if tc.isolated {
			src = isolateProxyDNS(src)
		}
		input45(t, id, src, ir.TargetClash, true)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				e, opts := fidelityEngine(src), dnsOptions(target)
				out, rep := convert45(t, id, e, opts)
				if rep.InputNodes != 1 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 0 {
					t.Errorf("node loss: %+v", rep)
				}
				if target == ir.TargetSingBox && tc.id == "literal" {
					if !out.DNSGroupApproximated || len(rep.Warnings) == 0 {
						t.Errorf("unmapped PASS disappeared: %v", rep.Warnings)
					}
					checkR40Strict(t, e, opts, "dns_incompatible")
					return
				}
				tag, members := renderedDNSGroup(t, out.Body, target, "192.0.2.1")
				var def string
				if target == ir.TargetSingBox {
					var body struct {
						Outbounds []struct {
							Type, Tag, Default string
							Bind               string `json:"bind_interface"`
						}
					}
					if err := json.Unmarshal(out.Body, &body); err != nil {
						t.Fatal(err)
					}
					labels := map[string]string{}
					for _, o := range body.Outbounds {
						if o.Tag == tag {
							def = o.Default
						}
						switch o.Type {
						case "block":
							labels[o.Tag] = "REJECT"
						case "direct":
							if o.Bind == "lo0" {
								labels[o.Tag] = "local"
							} else {
								labels[o.Tag] = "DIRECT"
							}
						}
					}
					if labels[def] != "" {
						def = labels[def]
					}
					for i, name := range members {
						if labels[name] != "" {
							members[i] = labels[name]
						}
					}
				} else {
					g, _ := nativeGroup45(t, out)
					def, _ = g["default-selected"].(string)
				}
				want := tc.members
				if tc.id == "fallback" {
					want = "REJECT"
				}
				if target == ir.TargetSingBox && tc.id == "drop" {
					want = "REJECT, Entry"
				}
				if strings.Join(members, ", ") != want {
					t.Errorf("members=%v detour=%q want=%q", members, tag, want)
				}
				if tc.id == "middle" && def != "REJECT" || tc.id == "only" && def != "DIRECT" {
					t.Errorf("default=%q", def)
				}
				if target == ir.TargetSingBox && tc.id == "drop" {
					if !out.DNSGroupApproximated || len(rep.Warnings) == 0 {
						t.Error("REJECT-DROP is not identical to block")
					}
					checkR40Strict(t, e, opts, "dns_incompatible")
					return
				}
				if out.DNSGroupApproximated || len(out.Meta.Warnings)+len(rep.Warnings) != 0 {
					t.Errorf("unexpected loss: %v %v", rep.Warnings, out.Meta.Warnings)
				}
				checkR40Strict(t, e, opts, "")
			})
		}
	}
}

func TestR45DNSGroupMetadata(t *testing.T) {
	const first = `{"type":"direct","tag":"d1","bind_interface":"lo0"}`
	const both = first + `,{"type":"block","tag":"blk"}`
	const probe = "https://test.example/generate_204"
	for _, tc := range []struct {
		id, kind, fields string
		single, loss     bool
	}{
		{"url", "urltest", `,"url":"` + probe + `","interval":"5m","tolerance":65`, false, false},
		{"single", "urltest", `,"url":"` + probe + `","interval":"5m","tolerance":65`, true, false},
		{"default", "selector", `,"default":"blk"`, false, false},
		{"idle", "urltest", `,"url":"` + probe + `","interval":"5m","tolerance":65,"idle_timeout":"1h"`, false, true},
		{"interrupt", "selector", `,"default":"blk","interrupt_exist_connections":true`, false, true},
	} {
		id := "03-" + tc.id
		leaves, members := both, `"d1","blk"`
		if tc.single {
			leaves, members = first, `"d1"`
		}
		group := fmt.Sprintf(`{"type":%q,"tag":"sel","outbounds":[%s]%s}`, tc.kind, members, tc.fields)
		src := dnsLeafSource42("sel", group+","+leaves, false)
		input45(t, id, src, ir.TargetSingBox, true)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts, e := dnsOptions(target), fidelityEngine(src)
				out, rep := convert45(t, id, e, opts)
				if rep.InputNodes != 2 || rep.OutputNodes != 2 || len(rep.FilteredNodes) != 0 {
					t.Errorf("node loss %+v", rep)
				}
				if tc.loss && target != ir.TargetSingBox {
					if !out.DNSGroupApproximated || len(rep.Warnings) == 0 || len(out.Meta.Warnings) == 0 {
						t.Error("missing cross-client metadata diagnostic")
					}
					checkR40Strict(t, e, opts, "dns_incompatible")
				} else {
					if out.DNSGroupApproximated || out.DNSPoolApproximated || len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
						t.Errorf("intact group reported lossy: %v", rep.Warnings)
					}
					checkR40Strict(t, e, opts, "")
				}
				tag, refs := renderedDNSGroup(t, out.Body, target, "192.0.2.1")
				want := "[d1 REJECT]"
				if target == ir.TargetSingBox {
					want = "[d1 blk]"
				}
				if tc.single {
					want = "[d1]"
				}
				if tag != "sel" || fmt.Sprint(refs) != want {
					t.Errorf("DNS reference %q -> %v want %s", tag, refs, want)
				}
				if target == ir.TargetSingBox {
					var data struct{ Outbounds []map[string]any }
					if err := json.Unmarshal(out.Body, &data); err != nil {
						t.Fatal(err)
					}
					var g map[string]any
					for _, ob := range data.Outbounds {
						if ob["tag"] == tag {
							g = ob
						}
					}
					if g["type"] != tc.kind || tc.kind == "selector" && g["default"] != "blk" || tc.kind == "urltest" && (g["url"] != probe || g["interval"] != "5m" || g["tolerance"] != float64(65)) || tc.id == "idle" && g["idle_timeout"] != "1h" || tc.id == "interrupt" && g["interrupt_exist_connections"] != true {
						t.Errorf("lost native metadata: %v", g)
					}
					return
				}
				g, _ := nativeGroup45(t, out)
				if tc.kind == "selector" && (g["type"] != "select" || g["default-selected"] != "REJECT") ||
					tc.kind == "urltest" && (g["type"] != "url-test" || g["url"] != probe || g["interval"] != 300 || g["tolerance"] != 65) {
					t.Errorf("lost metadata: %v", g)
				}
			})
		}
	}
}

func assertURLTest45(t *testing.T, out Output, target ir.Target, tag string) {
	t.Helper()
	if target == ir.TargetSingBox {
		var doc struct{ Outbounds []struct{ Tag, Type string } }
		if err := json.Unmarshal(out.Body, &doc); err != nil {
			t.Fatal(err)
		}
		for _, ob := range doc.Outbounds {
			if ob.Tag == tag && ob.Type == "urltest" {
				return
			}
		}
	} else {
		g, _ := nativeGroup45(t, out)
		if g["name"] == tag && g["type"] == "url-test" && g["interval"] == 180 && g["tolerance"] == 50 {
			return
		}
	}
	t.Fatalf("missing sing-box URL test defaults for %q", tag)
}

// A nested selector can be collapsed through a direct control only if
// its declared singleton really is its only effective choice.
func TestR45DNSNestedOptions(t *testing.T) {
	for i, extra := range []string{"include-all: true, default-selected: Entry", "exclude-type: Direct, empty-fallback: REJECT", "disable-udp: true"} {
		id := fmt.Sprintf("01-nested-%d", i)
		src := strings.Replace(groupSource45(direct44, "inside", ""), "proxy-groups:\n", "proxy-groups:\n  - {name: inside, type: select, proxies: [local], "+extra+"}\n", 1)
		input45(t, id, src, ir.TargetClash, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts, e := dnsOptions(target), fidelityEngine(src)
				out, rep := convert45(t, id, e, opts)
				if out.DNSGroupApproximated || len(rep.Warnings)+len(out.Meta.Warnings) != 0 || rep.DNSStatus == "dns_group_approximated" {
					t.Errorf("nested selector reported lossy: %v", rep.Warnings)
				}
				outer, _ := nativeGroup45(t, out)
				if fmt.Sprint(outer["proxies"]) != "[inside]" {
					t.Errorf("lost parent binding: %v", outer)
				}
				g := group46(t, out, target, "inside")
				want := []string{"[local Entry]", "[REJECT]", "[local]"}[i]
				if fmt.Sprint(g["proxies"]) != want || i == 0 && g["default-selected"] != "Entry" || i == 2 && g["disable-udp"] != true {
					t.Errorf("effective selector options lost: %v", g)
				}
				checkR40Strict(t, e, opts, "")
			})
		}
	}
}

// The selector's UDP capability is inherited from the selected proxy
// unless the group disables it. Do not upgrade an omitted native switch.
func TestR45DNSMemberUDP(t *testing.T) {
	const extra = `  - {name: SS, type: ss, server: ss.example, port: 443, cipher: aes-128-gcm, password: sample}
  - {name: VMess, type: vmess, server: vm.example, port: 443, uuid: 11111111-1111-4111-8111-111111111111, alterId: 0, cipher: auto}
  - {name: VLESS, type: vless, server: vl.example, port: 443, uuid: 11111111-1111-4111-8111-111111111111}
`
	for _, tc := range []struct {
		id, explicit string
		override     *bool
		want         any
	}{
		{"missing", "", nil, nil}, {"on", ", udp: true", nil, true}, {"off", ", udp: false", nil, false},
		{"force-on", ", udp: false", new(true), true}, {"force-off", "", new(false), false},
	} {
		src := strings.ReplaceAll(groupSource45(extra, "Entry, SS, VMess, VLESS", ", default-selected: Entry, hidden: true"), "}\n  -", tc.explicit+"}\n  -")
		src = strings.Replace(src, "}\nproxy-groups:", tc.explicit+"}\nproxy-groups:", 1)
		id := "01-udp-" + tc.id
		input45(t, id, src, ir.TargetClash, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				opts.UDP = tc.override
				out := intact45(t, id, fidelityEngine(src), opts, 4)
				var doc struct{ Proxies []map[string]any }
				if err := yaml.Unmarshal(out.Body, &doc); err != nil {
					t.Fatal(err)
				}
				if len(doc.Proxies) != 4 {
					t.Fatalf("nodes=%d", len(doc.Proxies))
				}
				for _, n := range doc.Proxies {
					udp, set := n["udp"]
					if set != (tc.want != nil) || udp != tc.want {
						t.Errorf("%v udp=%v set=%t want %v", n["name"], udp, set, tc.want)
					}
				}
				if g, _ := nativeGroup45(t, out); g["hidden"] != true || g["default-selected"] != "Entry" {
					t.Errorf("selector: %v", g)
				}
			})
		}
	}
}
