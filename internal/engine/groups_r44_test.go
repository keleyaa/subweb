package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

var dnsTargets44 = []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox}

// Follow the rendered DNS reference through its group, not just a substring
// match for an unrelated direct with the same source name.
func checkControl44(t *testing.T, out Output, target ir.Target, host, kind, bind string, mixed, shared bool) {
	t.Helper()
	tag, members := renderedDNSGroup(t, out.Body, target, host)
	leaf := tag
	if mixed {
		if len(members) != 2 || members[0] != "Entry" {
			t.Fatalf("wrong DNS group %q %v", tag, members)
		}
		leaf = members[1]
	} else if len(members) > 0 {
		if len(members) != 1 {
			t.Fatalf("wrong members: %q %v", tag, members)
		}
		leaf = members[0]
	}
	if leaf == "" {
		t.Fatal("missing DNS control")
	}
	bound, node := 0, ""
	groups := map[string][]string{}
	if target == ir.TargetSingBox {
		var data struct{ Outbounds []outbound40 }
		if err := json.Unmarshal(out.Body, &data); err != nil {
			t.Fatal(err)
		}
		for _, ob := range data.Outbounds {
			if ob.Tag == leaf && ob.Type == kind && ob.Bind == bind {
				bound++
			}
			if ob.Server == "exit.example" {
				node = ob.Detour
			}
			groups[ob.Tag] = ob.Members
		}
	} else {
		var data struct {
			Proxies []map[string]any
			Groups  []struct {
				Name    string
				Proxies []string
			} `yaml:"proxy-groups"`
		}
		if err := yaml.Unmarshal(out.Body, &data); err != nil {
			t.Fatal(err)
		}
		if kind == "block" && leaf == "REJECT" {
			bound++
		}
		for _, p := range data.Proxies {
			if p["name"] == leaf && p["type"] == "direct" && p["interface-name"] == bind && kind == "direct" {
				bound++
			}
			if p["server"] == "exit.example" {
				node, _ = p["dialer-proxy"].(string)
			}
		}
		for _, g := range data.Groups {
			groups[g.Name] = g.Proxies
		}
	}
	if bound != 1 {
		t.Errorf("DNS control %q not bound to %s %q", leaf, kind, bind)
	}
	if shared && (node == "" || node != leaf && !slices.Contains(groups[node], leaf)) {
		t.Errorf("node %q and DNS %q no longer share %q", node, tag, leaf)
	}
}

func TestR44SingBoxGroup(t *testing.T) {
	for _, kind := range []string{"direct", "block"} {
		bind := ""
		control := `{"type":"block","tag":"local"}`
		if kind == "direct" {
			bind = "lo0"
			control = `{"type":"direct","tag":"local","bind_interface":"lo0"}`
		}
		for _, tc := range []struct {
			typ           string
			mixed, shared bool
		}{
			{"selector", false, false}, {"urltest", false, false}, {"selector", false, true}, {"selector", true, false}, {"selector", true, true},
		} {
			id := fmt.Sprintf("02-%s-%s-%t-%t", kind, tc.typ, tc.mixed, tc.shared)
			members := `"local"`
			if tc.mixed {
				members = `"Entry","local"`
			}
			group := fmt.Sprintf(`{"type":%q,"tag":"sel","outbounds":[%s]}`, tc.typ, members)
			src := strings.Replace(dnsLeafSource42("sel", group+","+control, tc.shared), `"type":"udp","tag":"m","server":"192.0.2.1"`, `"type":"https","tag":"m","server":"dns.example","path":"/dns-query"`, 1)
			input44(t, id, src, ir.TargetSingBox, true)
			for _, target := range dnsTargets44 {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					e, opts := fidelityEngine(src), dnsOptions(target)
					out, rep := convert44(t, id, e, opts)
					checkControl44(t, out, target, "dns.example", kind, bind, tc.mixed, tc.shared)
					if rep.InputNodes != 2 || rep.OutputNodes != 2 || len(rep.FilteredNodes) != 0 || out.DNSGroupApproximated {
						t.Errorf("nodes=%d/%d filtered=%v warnings=%v", rep.OutputNodes, rep.InputNodes, rep.FilteredNodes, rep.Warnings)
					}
					// A selectable proxy still needs independent bootstrap DNS.
					if tc.mixed && target == ir.TargetSingBox {
						if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "引导解析器") {
							t.Errorf("wrong dependent warning: %v", rep.Warnings)
						}
						checkR40Strict(t, e, opts, "dns_incompatible")
					} else {
						if len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
							t.Errorf("unexpected loss %v", rep.Warnings)
						}
						checkR40Strict(t, e, opts, "")
					}
				})
			}
		}
	}
}

func TestR44DNSControlGroup(t *testing.T) {
	for _, tc := range []struct {
		id, ref, group, extra string
		mixed                 bool
	}{
		{"one", "sel", "local", "", false},
		{"both", "sel", "Entry,local", "", true},
		{"nested", "sel", "inner", "  - {name: inner, type: select, proxies: [local]}\n", false},
		{"nested-both", "sel", "Entry,inner", "  - {name: inner, type: select, proxies: [local]}\n", true},
	} {
		id := "06-" + tc.id
		src := base44 + direct44 + "proxy-groups:\n  - {name: " + tc.ref + ", type: select, proxies: [" + tc.group + "]}\n" + tc.extra +
			"dns:\n  enable: true\n  nameserver: ['192.0.2.1#" + tc.ref + "']\n"
		input44(t, id, src, ir.TargetClash, true)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				e, opts := fidelityEngine(src), dnsOptions(target)
				out, rep := convert44(t, id, e, opts)
				if rep.InputNodes != 1 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 0 || out.DNSGroupApproximated {
					t.Errorf("control miscounted or lost: %d/%d %v %v", rep.OutputNodes, rep.InputNodes, rep.FilteredNodes, rep.Warnings)
				}
				checkControl44(t, out, target, "192.0.2.1", "direct", "lo0", tc.mixed, false)
				if tc.mixed && target == ir.TargetSingBox {
					if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "引导解析器") {
						t.Errorf("wrong proxy handling %v", rep.Warnings)
					}
					checkR40Strict(t, e, opts, "dns_incompatible")
				} else {
					if len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
						t.Errorf("loss %v", rep.Warnings)
					}
					checkR40Strict(t, e, opts, "")
					if target == ir.TargetSingBox {
						cfg := resolver44(t, out)
						if cfg.Route.Default.Server != cfg.DNS.Final {
							t.Error("direct-only selector bypassed")
						}
					}
				}
			})
		}
	}
}

func TestR44NestedSingBoxControl(t *testing.T) {
	for i, leaf := range []string{"direct", "block"} {
		id := fmt.Sprintf("06-sb-%d", i)
		bind := "lo0"
		control := `{"type":"direct","tag":"local","bind_interface":"lo0"}`
		if leaf == "block" {
			control = `{"type":"block","tag":"local"}`
			bind = ""
		}
		groups := `{"type":"selector","tag":"sel","outbounds":["inner"]},{"type":"selector","tag":"inner","outbounds":["local"]},`
		src := dnsLeafSource42("sel", groups+control, false)
		input44(t, id, src, ir.TargetSingBox, true)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				out := intact44(t, id, fidelityEngine(src), dnsOptions(target), 2)
				checkControl44(t, out, target, "192.0.2.1", leaf, bind, false, false)
			})
		}
	}
}

func TestR44AmbiguousDNSControl(t *testing.T) {
	for _, tc := range []struct{ id, extra string }{
		{"control", direct44},
		{"proxy", strings.Replace(base44, "proxies:\n  - {name: Entry", "  - {name: local", 1)},
	} {
		id := "06-duplicate-" + tc.id
		src := base44 + direct44 + tc.extra + "proxy-groups:\n  - {name: sel, type: select, proxies: [Entry, local]}\ndns:\n  enable: true\n  nameserver: ['192.0.2.1#sel']\n"
		input44(t, id, src, ir.TargetClash, false)
		for _, target := range dnsTargets44 {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				e, opts := fidelityEngine(src), dnsOptions(target)
				_, err := e.Convert(t.Context(), opts)
				checkR40Error(t, err, 422, "dns_incompatible")
				_, err = e.Inspect(t.Context(), opts)
				checkR40Error(t, err, 422, "dns_incompatible")
				checkR40Strict(t, e, opts, "dns_incompatible")
			})
		}
	}
}
