package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func directChain46(t *testing.T, out Output, first, ref string) {
	t.Helper()
	var d struct{ Proxies []map[string]any }
	if err := yaml.Unmarshal(out.Body, &d); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range d.Proxies {
		if n["name"] == first {
			if found || n["dialer-proxy"] != ref {
				t.Errorf("%q: dialer=%v want %q", first, n["dialer-proxy"], ref)
			}
			found = true
		}
	}
	if !found {
		t.Errorf("missing %s", first)
	}
}

func TestR46NumericDirect(t *testing.T) {
	for _, tc := range []struct{ id, literal, name string }{
		{"int", "123", "123"}, {"negative", "-42", "-42"}, {"uint", "18446744073709551615", "18446744073709551615"},
		{"float", "12.5", "1.25E+01"}, {"zero", "0", "0"}, {"quoted", "'012'", "012"}, {"exp", "1.25e-3", "1.25E-03"},
	} {
		id := "06-" + tc.id
		src := strings.Replace(directSource44("interface-name: lo0, dialer-proxy: "+tc.literal, true), "name: Entry", "name: '"+tc.name+"'", 1)
		input46(t, id, src, ir.TargetClash, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				out := intact46(t, id, fidelityEngine(src), dnsOptions(target), 2)
				directChain46(t, out, "Exit", "local")
				directChain46(t, out, "local", tc.name)
				round := intact46(t, id+"-again", fidelityEngine(string(out.Body)), dnsOptions(target), 2)
				directChain46(t, round, "local", tc.name)
			})
		}
	}
}

func TestR46NumericUpstream(t *testing.T) {
	for _, tc := range []struct {
		id, src, from, to string
		nodes             int
	}{
		{"chain", directSource44("dialer-proxy: 12.5", true) + "  - {name: '1.25E+01', type: direct, interface-name: lo0}\n", "local", "1.25E+01", 2},
		{"node", base44 + "  - {name: '1.25E+01', type: direct, interface-name: lo0}\n  - {name: Exit, type: trojan, server: exit.example, port: 443, password: sample, dialer-proxy: 12.5}\n", "Exit", "1.25E+01", 2},
		{"numeric-name", base44 + "  - {name: 12.5, type: direct, interface-name: lo0}\n  - {name: Exit, type: trojan, server: exit.example, port: 443, password: sample, dialer-proxy: '1.25E+01'}\n", "Exit", "1.25E+01", 2},
		{"dns", base44 + "  - {name: local, type: direct, interface-name: lo0, dialer-proxy: 123}\nproxy-groups:\n  - {name: '123', type: select, proxies: [Entry]}\ndns:\n  enable: true\n  nameserver: ['192.0.2.1#local']\n", "local", "123", 1},
	} {
		id := "06-" + tc.id
		input46(t, id, tc.src, ir.TargetClash, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				out := intact46(t, id, fidelityEngine(tc.src), dnsOptions(target), tc.nodes)
				directChain46(t, out, tc.from, tc.to)
				if tc.id == "dns" {
					assertSelector46(t, out, target, "123", "Entry", "")
				}
			})
		}
	}
}

func invalidDirect46(t *testing.T, id, field, value string) {
	t.Helper()
	src := directSource44("interface-name: lo0, "+field+": "+value, true)
	input46(t, id, src, ir.TargetClash, false)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		t.Run(id+"/"+string(target), func(t *testing.T) {
			o := dnsOptions(target)
			e := fidelityEngine(src)
			out, r := convert46(t, id, e, o)
			msg := fmt.Sprint(r.Warnings)
			if r.InputNodes != 2 || r.OutputNodes != 1 || len(r.FilteredNodes) != 1 || r.FilteredNodes[0].Name != "Exit" || !strings.Contains(r.FilteredNodes[0].Reason, field) || !strings.Contains(msg, "Exit") || !strings.Contains(msg, field) || strings.Contains(msg, "private-value") || strings.Contains(string(out.Body), "exit.example") {
				t.Errorf("bad control: %v %v", r.FilteredNodes, r.Warnings)
			}
			checkR40Strict(t, e, o, "node_incompatible", "Exit", field)
		})
	}
}

func TestR46InvalidDialer(t *testing.T) {
	for i, v := range []string{"true", "[private-value]", "{unknown: private-value}"} {
		invalidDirect46(t, fmt.Sprintf("06-invalid-%d", i), "dialer-proxy", v)
	}
}

func TestR46NumericMember(t *testing.T) {
	const id = "06-group"
	src := directSource44("dialer-proxy: 123", true) + `  - {name: 12.5, type: trojan, server: num.example, port: 443, password: sample}
proxy-groups:
  - {name: '123', type: select, proxies: [Entry, 12.5], default-selected: 12.5}
`
	input46(t, id, src, ir.TargetClash, true)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		out := intact46(t, id, fidelityEngine(src), dnsOptions(target), 3)
		directChain46(t, out, "local", "123")
		assertSelector46(t, out, target, "123", "Entry 1.25E+01", "1.25E+01")
	}
}

func TestR46NonfiniteDirect(t *testing.T) {
	for i, tc := range []struct{ literal, want string }{
		{".nan", "NaN"}, {".inf", "+Inf"}, {"-.inf", "-Inf"},
	} {
		for _, field := range []string{"interface-name", "routing-mark"} {
			id := fmt.Sprintf("07-%s-%d", field, i)
			src := directSource44(field+": "+tc.literal, true)
			input46(t, id, src, ir.TargetClash, true)
			for _, target := range dnsTargets44 {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					o := dnsOptions(target)
					e := fidelityEngine(src)
					if target == ir.TargetSingBox && field == "routing-mark" {
						_, r := convert46(t, id, e, o)
						if r.OutputNodes != 1 || len(r.FilteredNodes) != 1 || r.FilteredNodes[0].Name != "Exit" || !strings.Contains(r.FilteredNodes[0].Reason, "routing-mark") || strings.Contains(fmt.Sprint(r.Warnings), tc.literal) {
							t.Errorf("routing mark not diagnosed: %v", r.FilteredNodes)
						}
						checkR40Strict(t, e, o, "node_incompatible", "Exit", "routing-mark")
						return
					}
					out := intact46(t, id, e, o, 2)
					if target == ir.TargetSingBox {
						if g := sbGroup46(t, out, "local"); g["bind_interface"] != tc.want {
							t.Errorf("wrong interface: %v", g)
						}
						return
					}
					for round := 0; round < 2; round++ {
						directChain46(t, out, "Exit", "local")
						var d struct{ Proxies []map[string]any }
						if err := yaml.Unmarshal(out.Body, &d); err != nil {
							t.Fatal(err)
						}
						found := false
						for _, p := range d.Proxies {
							if p["name"] != "local" {
								continue
							}
							value := p[field]
							_, number := value.(float64)
							if number != (field == "routing-mark") || fmt.Sprint(value) != tc.want {
								t.Errorf("%s=%v (%T)", field, value, value)
							}
							found = true
						}
						if !found {
							t.Error("lost direct")
						}
						if round == 0 {
							out = intact46(t, id+"-again", fidelityEngine(string(out.Body)), o, 2)
						}
					}
				})
			}
		}
	}
}

func TestR46EmptyDirect(t *testing.T) {
	for _, k := range []string{"routing-mark", "tfo", "mptcp"} {
		invalidDirect46(t, "08-empty-"+k, k, "''")
	}
	for i, k := range []string{"interface-name", "ip-version", "dialer-proxy", "routing-mark", "tfo", "mptcp"} {
		values := []string{"null"}
		if i < 3 {
			values = append(values, "''")
		}
		for j, v := range values {
			id := fmt.Sprintf("08-default-%d-%d", i, j)
			src := directSource44(k+": "+v, true)
			input46(t, id, src, ir.TargetClash, true)
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					out := intact46(t, id, fidelityEngine(src), dnsOptions(target), 2)
					assertWeakDirect45(t, out, "ip-version", "dual")
					directChain46(t, out, "Exit", "local")
				})
			}
		}
	}
}
