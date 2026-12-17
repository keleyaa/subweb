package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

// Look up an actual emitted group, including a non-root selector.
func group46(t *testing.T, out Output, target ir.Target, name string) map[string]any {
	t.Helper()
	if target == ir.TargetSingBox {
		return sbGroup46(t, out, name)
	}
	var d struct {
		Groups []map[string]any `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(out.Body, &d); err != nil {
		t.Fatal(err)
	}
	for _, g := range d.Groups {
		if g["name"] == name {
			return g
		}
	}
	t.Fatalf("missing native group %q", name)
	return nil
}

func assertSelector46(t *testing.T, out Output, target ir.Target, name, want, selected string) {
	t.Helper()
	g := group46(t, out, target, name)
	typ, members, def := "select", "proxies", "default-selected"
	if target == ir.TargetSingBox {
		typ, members, def = "selector", "outbounds", "default"
	}
	fallback, _ := g[def].(string)
	if g["type"] != typ || fmt.Sprint(g[members]) != "["+want+"]" || fallback != selected {
		t.Errorf("%s: got %v want [%s] default=%q", name, g, want, selected)
	}
}

func nestedSource46(extra, outer, outerOpt, inner, innerOpt string) string {
	src := groupSource45(extra, outer, outerOpt)
	return strings.Replace(src, "dns:\n", "  - {name: inner, type: select, proxies: ["+inner+"], "+innerOpt+"}\ndns:\n", 1)
}

func TestR46NestedOptions(t *testing.T) {
	for _, tc := range []struct {
		id, extra, outer, outerOpt, inner, opts, want, def string
		n                                                  int
	}{
		{"type", direct44, "inner", "", "local, Entry", "default-selected: Entry, exclude-type: Direct", "Entry", "Entry", 1},
		{"name", other45, "inner", "", "Entry, Node2", "exclude-filter: '^Entry$'", "Node2", "", 2},
		{"default", other45, "inner", "", "Entry, Node2", "default-selected: Node2", "Entry Node2", "Node2", 2},
		{"more", other45 + direct44, "Entry, inner", ", default-selected: inner", "local, Entry", "include-all: true, exclude-type: Direct, default-selected: Node2", "Entry Node2", "Node2", 2},
		{"include", other45 + direct44, "inner", "", "Node2, Entry", "include-all-proxies: true, filter: '^loc', default-selected: local", "Node2 Entry local", "local", 2},
		{"exclude-all", other45 + direct44, "inner", "", "Node2, Entry", "exclude-type: Trojan, empty-fallback: local", "local", "", 2},
		{"duplicate", other45, "inner", "", "Node2, Entry, Node2", "default-selected: Entry", "Node2 Entry", "Entry", 2},
		{"removed-default", other45, "inner", "", "Entry, Node2", "exclude-filter: '^Node2$', default-selected: Node2", "Entry", "", 2},
		{"direct-only", direct44 + direct245, "inner", "", "local, d2", "default-selected: d2", "local d2", "d2", 1},
		{"renamed", other45, "inner", "", "Entry, Node2", "default-selected: Node2, exclude-filter: '^Never$'", "Entry Node2", "Node2", 2},
	} {
		id := "05-" + tc.id
		src := nestedSource46(tc.extra, tc.outer, tc.outerOpt, tc.inner, tc.opts)
		if tc.id != "direct-only" {
			src = isolateProxyDNS(src)
		}
		input46(t, id, src, ir.TargetClash, true)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				o := dnsOptions(target)
				o.AppendType = tc.id == "renamed"
				out := dnsCheck46(t, id, src, o, tc.n, false)
				tag, members := renderedDNSGroup(t, out.Body, target, "192.0.2.1")
				if tag != "sel" || !strings.Contains(fmt.Sprint(members), "inner") {
					t.Fatalf("outer reference lost: %q -> %v", tag, members)
				}
				want, def := tc.want, tc.def
				if o.AppendType {
					g := group46(t, out, target, "inner")
					key := "proxies"
					if target == ir.TargetSingBox {
						key = "outbounds"
					}
					m, ok := g[key].([]any)
					if !ok || len(m) != 2 || !strings.Contains(fmt.Sprint(m[0]), "Entry") || !strings.Contains(fmt.Sprint(m[1]), "Node2") || m[1] == "Node2" {
						t.Fatalf("members not renamed: %v", m)
					}
					want, def = fmt.Sprint(m[0], " ", m[1]), fmt.Sprint(m[1])
				}
				outerDef := ""
				if tc.outerOpt != "" {
					outerDef = "inner"
				}
				check := func(out Output) {
					assertSelector46(t, out, target, "sel", strings.ReplaceAll(tc.outer, ",", ""), outerDef)
					assertSelector46(t, out, target, "inner", want, def)
				}
				check(out)
				if target != ir.TargetSingBox && (tc.id == "type" || tc.id == "more" || tc.id == "include") {
					check(intact46(t, id+"-again", fidelityEngine(string(out.Body)), dnsOptions(target), tc.n))
				}
			})
		}
	}
}

func TestR46NestedShared(t *testing.T) {
	const extra = "  - {name: mid, type: select, proxies: [inner, Node2], default-selected: inner}\n"
	for _, kind := range []string{"select", "url-test", "hidden"} {
		id := "05-shared-" + kind
		opt := "default-selected: Entry"
		if kind == "url-test" {
			opt = "url: '" + testURL46 + "', interval: 600, tolerance: 42"
		}
		if kind == "hidden" {
			opt += ", hidden: true"
		}
		src := nestedSource46(other45, "mid, inner", ", default-selected: mid", "Node2, Entry", opt)
		if kind == "url-test" {
			src = strings.Replace(src, "inner, type: select", "inner, type: url-test", 1)
		}
		src = isolateProxyDNS(strings.Replace(src, "dns:\n", extra+"dns:\n", 1))
		input46(t, id, src, ir.TargetClash, true)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				out := dnsCheck46(t, id, src, dnsOptions(target), 2, kind == "hidden" && target == ir.TargetSingBox)
				assertSelector46(t, out, target, "sel", "mid inner", "mid")
				assertSelector46(t, out, target, "mid", "inner Node2", "inner")
				if kind != "url-test" {
					assertSelector46(t, out, target, "inner", "Node2 Entry", "Entry")
				} else {
					g := group46(t, out, target, "inner")
					typ, interval := "url-test", "600"
					if target == ir.TargetSingBox {
						typ, interval = "urltest", "600s"
					}
					if g["type"] != typ || g["url"] != testURL46 || fmt.Sprint(g["tolerance"]) != "42" || fmt.Sprint(g["interval"]) != interval {
						t.Errorf("probe changed: %v", g)
					}
				}
			})
		}
	}
}

// Removing a group member must not drop a separate resolver's direct
// binding. Conversely, a proxy behind a nested selector still requires
// the independent bootstrap guard even if a direct is selected now.
func TestR46NestedBindings(t *testing.T) {
	const id = "05-bindings"
	src := nestedSource46(direct44, "inner", "", "local, Entry", "exclude-type: Direct, default-selected: Entry")
	src = strings.Replace(src, "'192.0.2.1#sel'", "'192.0.2.2#local', '192.0.2.1#sel'", 1)
	input46(t, id, src, ir.TargetClash, true)
	for _, target := range dnsTargets44 {
		e, o := fidelityEngine(src), dnsOptions(target)
		out, rep := convert46(t, id, e, o)
		if out.DNSGroupApproximated || rep.InputNodes != 1 || rep.OutputNodes != 1 {
			t.Fatalf("%s: unexpected group or node loss: %v", target, rep.Warnings)
		}
		if target == ir.TargetSingBox {
			if !out.DNSPoolApproximated || len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "按顺序查询") {
				t.Errorf("missing pool diagnostic: %v", rep.Warnings)
			}
			checkR40Strict(t, e, o, "dns_incompatible")
		} else {
			if len(rep.Warnings) != 0 {
				t.Errorf("unexpected warning: %v", rep.Warnings)
			}
			checkR40Strict(t, e, o, "")
		}
		if tag, _ := renderedDNSGroup(t, out.Body, target, "192.0.2.2"); tag != "local" {
			t.Errorf("%s lost independent direct: %q", target, tag)
		}
		assertSelector46(t, out, target, "inner", "Entry", "Entry")
	}
	const mixed = "05-mixed"
	src = nestedSource46(direct44, "inner", "", "local, Entry", "default-selected: local")
	input46(t, mixed, src, ir.TargetClash, true)
	o := dnsOptions(ir.TargetSingBox)
	e := fidelityEngine(src)
	out, rep := convert46(t, mixed, e, o)
	if !out.DNSPoolApproximated || out.DNSGroupApproximated || !strings.Contains(fmt.Sprint(rep.Warnings), "引导解析器") {
		t.Errorf("expected independent bootstrap warning only: %v", rep.Warnings)
	}
	checkR40Strict(t, e, o, "dns_incompatible")
}

// Resolve a plain wrapper by its group identity before touching the
// underlying direct. A parent can select or exclude the wrapper itself.
func TestR46NestedWrapper(t *testing.T) {
	for _, tc := range []struct{ id, opt, order, def string }{
		{"default", "default-selected: inner", "Entry inner", "inner"},
		{"excluded", "exclude-filter: '^inner$'", "Entry", ""},
		{"type", "exclude-type: Direct", "Entry inner", ""},
	} {
		id := "05-wrapper-" + tc.id
		src := isolateProxyDNS(nestedSource46(direct44, "Entry, inner", ", "+tc.opt, "local", ""))
		input46(t, id, src, ir.TargetClash, true)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				out := dnsCheck46(t, id, src, dnsOptions(target), 1, false)
				tag, _ := renderedDNSGroup(t, out.Body, target, "192.0.2.1")
				if tag != "sel" {
					t.Fatalf("wrong binding %s", tag)
				}
				assertSelector46(t, out, target, "sel", tc.order, tc.def)
				if tc.id != "excluded" {
					assertSelector46(t, out, target, "inner", "local", "")
				} else if strings.Contains(string(out.Body), "lo0") {
					t.Error("unreferenced direct survived exclusion")
				}
			})
		}
	}
}

// An implicit default probe is still an automatic decision. Flattening
// this child into a manual selector changes the result even with no keys.
func TestR46NestedAutomatic(t *testing.T) {
	for _, kind := range []string{"url-test", "fallback", "load-balance"} {
		id := "05-auto-" + kind
		src := strings.Replace(isolateProxyDNS(nestedSource46(other45, "inner", "", "Node2, Entry", "")), "inner, type: select", "inner, type: "+kind, 1)
		input46(t, id, src, ir.TargetClash, true)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				sb := target == ir.TargetSingBox
				out := dnsCheck46(t, id, src, dnsOptions(target), 2, sb && kind != "url-test")
				assertSelector46(t, out, target, "sel", "inner", "")
				g := group46(t, out, target, "inner")
				types, members := kind, "proxies"
				if sb {
					types, members = "urltest", "outbounds"
					if kind != "url-test" {
						types = "selector"
					}
				}
				if g["type"] != types || fmt.Sprint(g[members]) != "[Node2 Entry]" {
					t.Errorf("lost inner automatic decision: %v", g)
				}
			})
		}
	}
}
