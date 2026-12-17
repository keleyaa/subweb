package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func directSource44(fields string, entry bool) string {
	nodes := "proxies:\n"
	if entry {
		nodes = base44
	}
	return nodes + "  - {name: local, type: direct, " + fields + "}\n  - {name: Exit, type: trojan, server: exit.example, port: 443, password: example, dialer-proxy: local}\n"
}

func TestR44DirectOptions(t *testing.T) {
	for i, tc := range []struct {
		fields, ip string
		chain      bool
	}{
		{"ip-version: IPv4-Prefer", "ipv4-prefer", false},
		{"ip-version: IpV6", "ipv6", false},
		{"interface-name: ''", "dual", false},
		{"interface-name: null", "dual", false},
		{"tfo: null", "dual", false},
		{"mptcp: null", "dual", false},
		{"routing-mark: null", "dual", false},
		{"ip-version: null", "dual", false},
		{"ip-version: ''", "dual", false},
		{"interface-name: lo0, udp: true", "", false},
		{"interface-name: lo0, udp: false, tfo: null, ip-version: DuAl", "dual", false},
		{"interface-name: lo0, dialer-proxy: Entry", "", true},
		{"interface-name: lo0, dialer-proxy: Up", "", true},
	} {
		id := fmt.Sprintf("05-option-%d", i)
		src := directSource44(tc.fields, tc.chain)
		n := 1
		if tc.chain {
			n++
		}
		group := strings.Contains(tc.fields, "proxy: Up")
		if group {
			src += "proxy-groups:\n  - {name: Up, type: select, proxies: [Entry]}\n"
		}
		input44(t, id, src, ir.TargetClash, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				opts.AppendType = true
				mid := intact44(t, id, fidelityEngine(src), opts, n)
				for _, out := range []Output{mid, intact44(t, id+"-again", fidelityEngine(string(mid.Body)), dnsOptions(target), n)} {
					var doc struct {
						Proxies []map[string]any
						Groups  []struct {
							Name    string
							Proxies []string
						} `yaml:"proxy-groups"`
					}
					if err := yaml.Unmarshal(out.Body, &doc); err != nil {
						t.Fatal(err)
					}
					var leaf map[string]any
					var entry, exit string
					for _, p := range doc.Proxies {
						if p["type"] == "direct" {
							leaf = p
						}
						if p["server"] == "entry.example" {
							entry, _ = p["name"].(string)
						}
						if p["server"] == "exit.example" {
							exit, _ = p["dialer-proxy"].(string)
						}
					}
					if exit != "local" || leaf["name"] != exit || len(doc.Proxies) != n+1 {
						t.Errorf("lost direct or Exit %q %v", exit, leaf)
					}
					if tc.ip != "" && leaf["ip-version"] != tc.ip || strings.Contains(tc.fields, "lo0") && leaf["interface-name"] != "lo0" {
						t.Errorf("wrong options %v", leaf)
					}
					if tc.chain {
						want := entry
						if group {
							want = "Up"
							found := false
							for _, g := range doc.Groups {
								if g.Name == "Up" && fmt.Sprint(g.Proxies) == "["+entry+"]" {
									found = true
								}
							}
							if !found {
								t.Error("lost upstream group")
							}
						}
						if want == "" || leaf["dialer-proxy"] != want {
							t.Errorf("unbound dialer %v want %s", leaf, want)
						}
					}
				}
			})
		}
	}
}

func TestR44DirectInvalid(t *testing.T) {
	for i, field := range []string{"dialer-proxy: [private-value]", "dialer-proxy: local", "dialer-proxy: missing", "ip-version: private-value", "routing-mark: 4294967296", "interface-name: [private-value]", "mptcp: 'private-value'"} {
		id := fmt.Sprintf("05-invalid-%d", i)
		key, _, _ := strings.Cut(field, ":")
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				e, opts := fidelityEngine(directSource44(field, true)), dnsOptions(target)
				out, rep := convert44(t, id, e, opts)
				if key == "ip-version" || key == "routing-mark" {
					// R45 keeps native int marks and applies DNSPrefer's dual fallback.
					want := any("dual")
					if key == "routing-mark" {
						want = int64(4294967296)
					}
					assertWeakDirect45(t, out, key, want)
					if rep.InputNodes != 2 || rep.OutputNodes != 2 || len(rep.Warnings)+len(rep.FilteredNodes)+len(out.Meta.Warnings) != 0 {
						t.Fatalf("unexpected loss %v", rep)
					}
					checkR40Strict(t, e, opts, "")
					only := fidelityEngine(directSource44(field, false))
					one, err := only.Convert(t.Context(), opts)
					if err != nil || len(one.Meta.Warnings) != 0 {
						t.Fatalf("single exit rejected %v %v", err, one.Meta.Warnings)
					}
					assertWeakDirect45(t, one, key, want)
					checkR40Strict(t, only, opts, "")
					return
				}
				if rep.InputNodes != 2 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit" || !strings.Contains(rep.FilteredNodes[0].Reason, key) || strings.Contains(fmt.Sprint(out.Meta.Warnings), "private-value") {
					t.Errorf("bad diagnosis %v", rep.FilteredNodes)
				}
				checkR40Strict(t, e, opts, "node_incompatible", "Exit", key)
				_, err := fidelityEngine(directSource44(field, false)).Convert(t.Context(), opts)
				checkR40Error(t, err, 400, "no_nodes", "Exit", key)
			})
		}
	}
	opts := dnsOptions(ir.TargetSingBox)
	e := fidelityEngine(directSource44("interface-name: lo0, dialer-proxy: Entry", true))
	_, rep := convert44(t, "05-unmapped", e, opts)
	if len(rep.FilteredNodes) != 1 || !strings.Contains(rep.FilteredNodes[0].Reason, "直连出站的 dialer-proxy") {
		t.Errorf("wrong field: %v", rep.FilteredNodes)
	}
	checkR40Strict(t, e, opts, "node_incompatible", "Exit", "dialer-proxy")
}
