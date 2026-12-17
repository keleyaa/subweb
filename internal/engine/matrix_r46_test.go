package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"go.yaml.in/yaml/v3"
)

// Each matrix uses the same two universally supported nodes. That keeps
// protocol filtering and the source's UDP defaults out of DNS assertions.
const nodes46 = `proxies:
  - {name: Entry, type: ss, server: entry.example, port: 443, cipher: aes-128-gcm, password: example, udp: true}
  - {name: Node2, type: ss, server: two.example, port: 443, cipher: aes-128-gcm, password: example, udp: true}
`

func matrix46(t *testing.T, id, src string, check func(*testing.T, *Engine, ir.ConversionOptions)) {
	t.Helper()
	input46(t, id, src, ir.TargetClash, true)
	for _, name := range strings.Fields("clash stash surge6 quanx loon singbox surfboard shadowrocket v2rayn v2rayng mixed clashr quan surge4") {
		t.Run(name, func(t *testing.T) {
			target, ok := ir.ParseTarget(name, "")
			if !ok || string(target) != name {
				t.Fatal(name)
			}
			check(t, fidelityEngine(src), dnsOptions(target))
		})
	}
}

func list46(t *testing.T, out Output, want ...string) {
	t.Helper()
	parsed, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
	if err != nil || len(parsed.Nodes) != len(want) || parsed.RejectedCount != 0 {
		t.Fatalf("invalid URI list: %v count=%d", err, len(parsed.Nodes))
	}
	for i, n := range parsed.Nodes {
		if n.Server != want[i] || n.Protocol != ir.ProtoSS || n.Port != 443 || n.DialerProxy != "" {
			t.Errorf("unexpected node %d: %q via %q", i, n.Server, n.DialerProxy)
		}
	}
}

func TestR46MatrixRCode(t *testing.T) {
	const id = "10-rcode"
	const src = nodes46 + `dns:
  enable: true
  nameserver: ['rCoDe://refused/path?test=yes#Entry']
  nameserver-policy: {other.example: ['rcode://name_error#RULES']}
`
	matrix46(t, id, src, func(t *testing.T, e *Engine, o ir.ConversionOptions) {
		switch o.Target {
		case ir.TargetClash, ir.TargetStash:
			out := intact46(t, id, e, o, 2)
			var d struct {
				DNS struct {
					Nameserver []string
					Policy     map[string][]string `yaml:"nameserver-policy"`
				}
			}
			if err := yaml.Unmarshal(out.Body, &d); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(d.DNS.Nameserver, []string{"rcode://refused"}) || !slices.Equal(d.DNS.Policy["other.example"], []string{"rcode://name_error"}) {
				t.Errorf("unresolved rcode: %+v", d.DNS)
			}
		case ir.TargetShadowrocket, ir.TargetV2RayNG, ir.TargetV2RayN, ir.TargetMixed, ir.TargetQuan:
			list46(t, intact46(t, id, e, o, 2), "entry.example", "two.example")
		default:
			_, err := e.Convert(t.Context(), o)
			checkR40Error(t, err, 422, "dns_incompatible")
			_, err = e.Inspect(t.Context(), o)
			checkR40Error(t, err, 422, "dns_incompatible")
			checkR40Strict(t, e, o, "dns_incompatible")
		}
	})
}

func TestR46MatrixWeakDirect(t *testing.T) {
	const id = "10-direct"
	const src = nodes46 + `  - {name: local, type: direct, interface-name: 12.5, tfo: 2, mptcp: 0}
  - {name: Exit, type: ss, server: exit.example, port: 443, cipher: aes-128-gcm, password: example, udp: true, dialer-proxy: local}
`
	matrix46(t, id, src, func(t *testing.T, e *Engine, o ir.ConversionOptions) {
		const iface = "1.25E+01"
		if o.Target == ir.TargetClash || o.Target == ir.TargetStash || o.Target == ir.TargetSingBox {
			out := intact46(t, id, e, o, 3)
			if o.Target == ir.TargetSingBox {
				local, exit := sbGroup46(t, out, "local"), sbGroup46(t, out, "Exit")
				if local["type"] != "direct" || local["bind_interface"] != iface || local["tcp_fast_open"] != true || local["tcp_multi_path"] != false || exit["detour"] != "local" {
					t.Errorf("weak dialer: %v via %v", local, exit["detour"])
				}
			} else {
				assertWeakDirect45(t, out, "interface-name", iface)
				assertWeakDirect45(t, out, "tfo", true)
				assertWeakDirect45(t, out, "mptcp", false)
			}
			back, next := dnsOptions(ir.TargetClash), fidelityEngine(string(out.Body))
			if o.Target == ir.TargetSingBox {
				// sing-box adds a DNS strategy and resolver to the full config.
				// Check the expected DNS loss independently of the node round trip.
				full, r := convert46(t, id+"-full-singbox", next, back)
				if r.InputNodes != 3 || r.OutputNodes != 3 || len(r.FilteredNodes) != 0 || !strings.Contains(strings.Join(r.Warnings, " "), "DNS") || !slices.Equal(full.Meta.Warnings, r.Warnings) {
					t.Errorf("missing DNS diagnostics: %v", r.Warnings)
				}
				assertWeakDirect45(t, full, "interface-name", iface)
				checkR40Strict(t, next, back, "dns_incompatible")
				assertWeakDirect45(t, full, "tfo", true)
				assertWeakDirect45(t, full, "mptcp", false)
				back.NodeListOnly = true
				_, list := convert46(t, id+"-list-singbox", next, back)
				if list.OutputNodes != 2 || len(list.FilteredNodes) != 1 || list.FilteredNodes[0].Name != "Exit" || !strings.Contains(list.FilteredNodes[0].Reason, "dialer-proxy") {
					t.Errorf("dialer must not detach in list mode: %v", list.FilteredNodes)
				}
				checkR40Strict(t, next, back, "node_incompatible", "Exit", "dialer-proxy")
				// Isolate the emitted outbounds without changing direct or detour.
				var doc struct {
					Outbounds json.RawMessage `json:"outbounds"`
				}
				if err := json.Unmarshal(out.Body, &doc); err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				input46(t, id+"-outbounds", string(data), ir.TargetSingBox, true)
				next, back = fidelityEngine(string(data)), dnsOptions(ir.TargetClash)
			}
			again := intact46(t, id+"-again-"+string(o.Target), next, back, 3)
			assertWeakDirect45(t, again, "interface-name", iface)
			assertWeakDirect45(t, again, "tfo", true)
			assertWeakDirect45(t, again, "mptcp", false)
			return
		}
		out, r := convert46(t, id, e, o)
		if r.InputNodes != 3 || r.OutputNodes != 2 || len(r.FilteredNodes) != 1 || r.FilteredNodes[0].Name != "Exit" || !strings.Contains(r.FilteredNodes[0].Reason, "dialer-proxy") || !slices.Equal(out.Meta.Warnings, r.Warnings) || !strings.Contains(strings.Join(r.Warnings, " "), "Exit") {
			t.Errorf("wrong accounting: %d/%d %v warnings=%v", r.InputNodes, r.OutputNodes, r.FilteredNodes, r.Warnings)
		}
		if ir.IsURIListTarget(o.Target) {
			list46(t, out, "entry.example", "two.example")
		} else {
			body := string(out.Body)
			if !strings.Contains(body, "entry.example") || !strings.Contains(body, "two.example") || strings.Contains(body, "exit.example") {
				t.Error("unexpected retained nodes")
			}
		}
		checkR40Strict(t, e, o, "node_incompatible", "Exit", "dialer-proxy")
	})
}

func matrixGroup46(t *testing.T, id, groups string) {
	t.Helper()
	nodes := nodes46
	if strings.Contains(groups, "include-all") {
		nodes += direct44
	}
	src := isolateProxyDNS(nodes + "proxy-groups:\n" + groups + "dns:\n  enable: true\n  nameserver: ['192.0.2.1#sel']\n")
	matrix46(t, id, src, func(t *testing.T, e *Engine, o ir.ConversionOptions) {
		if ir.IsURIListTarget(o.Target) {
			list46(t, intact46(t, id, e, o, 2), "entry.example", "two.example")
			return
		}
		native := o.Target == ir.TargetClash || o.Target == ir.TargetStash
		sb := o.Target == ir.TargetSingBox
		if !native && !sb {
			out, r := convert46(t, id, e, o)
			if r.InputNodes != 2 || r.OutputNodes != 2 || len(r.FilteredNodes) != 0 || !slices.Equal(r.Warnings, out.Meta.Warnings) || len(r.Warnings) == 0 || !strings.Contains(strings.Join(r.Warnings, " "), "DNS") || strings.Contains(string(out.Body), "#sel") {
				t.Errorf("missing DNS diagnosis: %d/%d %v %v", r.InputNodes, r.OutputNodes, r.DNSStatus, r.Warnings)
			}
			checkR40Strict(t, e, o, "dns_incompatible")
			return
		}
		out := dnsCheck46(t, id, src, o, 2, sb && id == "10-url-test")
		tag, refs := renderedDNSGroup(t, out.Body, o.Target, "192.0.2.1")
		if tag != "sel" {
			t.Fatalf("lost binding %q", tag)
		}
		switch id {
		case "10-select":
			assertSelector46(t, out, o.Target, tag, "Entry Node2", "Node2")
		case "10-nested":
			assertSelector46(t, out, o.Target, tag, "Entry inner", "inner")
			assertSelector46(t, out, o.Target, "inner", "Node2 Entry", "Entry")
		case "10-url-test":
			g := group46(t, out, o.Target, tag)
			if fmt.Sprint(refs) != "[Entry Node2]" || g["url"] != testURL46 {
				t.Errorf("bad url test: %v", g)
			}
			if sb {
				if g["type"] != "urltest" || g["interval"] != "120s" || g["tolerance"] != float64(25) || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "expected-status") {
					t.Errorf("silently lost options: %v %v", g, out.Meta.Warnings)
				}
			} else if g["type"] != "url-test" || g["interval"] != 120 || g["tolerance"] != 25 || fmt.Sprint(g["expected-status"]) != "201" {
				t.Errorf("bad native options: %v", g)
			}
		default:
			t.Fatal("unknown matrix")
		}
	})
}

func TestR46MatrixDNSSelect(t *testing.T) {
	matrixGroup46(t, "10-select", `  - {name: sel, type: select, proxies: [Entry], include-all-proxies: true, exclude-type: Direct, default-selected: Node2, hidden: false}
`)
}
func TestR46MatrixNested(t *testing.T) {
	matrixGroup46(t, "10-nested", `  - {name: sel, type: select, proxies: [Entry, inner], default-selected: inner}
  - {name: inner, type: select, proxies: [Node2], include-all: true, exclude-type: Direct, default-selected: Entry}
`)
}
func TestR46MatrixURLTest(t *testing.T) {
	matrixGroup46(t, "10-url-test", `  - {name: sel, type: url-test, proxies: [Entry, Node2], url: 'https://probe.example/204', interval: 120, tolerance: 25, expected-status: 201}
`)
}

func TestR46SelectExpansion(t *testing.T) {
	for _, tc := range []struct{ id, members, opt, order, selected string }{
		{"sorted", "", ", include-all-proxies: true", "Entry Node2 local", ""},
		{"filtered", "Entry, local", ", exclude-filter: '^Entry$', default-selected: Entry", "local", ""},
		{"fallback", "Entry", ", exclude-type: Trojan, empty-fallback: local", "local", ""},
		{"default", "local, Entry", ", default-selected: Entry", "local Entry", "Entry"},
	} {
		id := "10-" + tc.id
		src := isolateProxyDNS(groupSource45(direct44+other45, tc.members, tc.opt))
		input46(t, id, src, ir.TargetClash, true)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				out := dnsCheck46(t, id, src, dnsOptions(target), 2, false)
				tag, _ := renderedDNSGroup(t, out.Body, target, "192.0.2.1")
				if tag != "sel" {
					t.Fatalf("wrong group %q", tag)
				}
				assertSelector46(t, out, target, tag, tc.order, tc.selected)
			})
		}
	}
	const provider = "proxy-providers:\n  Dynamic:\n    type: inline\n    payload:\n      - {name: Ext, type: trojan, server: dynamic.example, port: 443, password: example}\n"
	src := isolateProxyDNS(groupSource45(other45, "Entry, Node2", ", use: [Dynamic]") + provider)
	input46(t, "10-dynamic", src, ir.TargetClash, true)
	out := dnsCheck46(t, "10-dynamic", src, dnsOptions(ir.TargetSingBox), 2, true)
	assertSelector46(t, out, ir.TargetSingBox, "sel", "Entry Node2", "")
}
