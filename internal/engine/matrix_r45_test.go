package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

// Complement the R44 sing-box replay without changing its archived counters.
// Both sources define "local" and "Entry". Follow the emitted connections
// after sorting, renaming, deduplication and reversal of the source order.
func TestR45MultiSource(t *testing.T) {
	const a, b = "https://first.example/sub", "https://second.example/sub"
	first := strings.ReplaceAll(detour40("local", `{"type":"direct","tag":"local","bind_interface":"lo1"}`), ".example", ".example.net")
	input45(t, "10-first", first, ir.TargetSingBox, true)
	for _, tc := range []struct{ id, options string }{
		{"multi", ""},
		{"scope", ", include-all: true, default-selected: Entry"},
	} {
		second := groupSource45(direct44, "local", tc.options)
		input45(t, "10-"+tc.id, second, ir.TargetClash, true)
		f := dialerFetcher{a: first, b: second}
		e := New(f, ruleset.New(f, 8, 1<<20, 0))
		for i, urls := range [][]string{{a, b}, {b, a}} {
			id := fmt.Sprintf("10-%s-%d", tc.id, i)
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					opts := dnsOptions(target)
					opts.SourceURLs = urls
					opts.Sort, opts.AppendType = true, true
					out := intact45(t, id, e, opts, 3)
					var doc struct {
						Proxies []struct {
							Name, Server, Type string
							Bind               string `yaml:"interface-name"`
							Via                string `yaml:"dialer-proxy"`
						}
					}
					if err := yaml.Unmarshal(out.Body, &doc); err != nil {
						t.Fatal(err)
					}
					controls := map[string]string{}
					names := map[string]bool{}
					var via, local string
					for _, node := range doc.Proxies {
						if node.Name == "" || names[node.Name] {
							t.Fatalf("empty or duplicate proxy %q", node.Name)
						}
						names[node.Name] = true
						if node.Type == "direct" {
							controls[node.Name] = node.Bind
							if node.Bind == "lo0" {
								local = node.Name
							}
						}
						if node.Server == "exit.example.net" {
							via = node.Via
						}
					}
					if len(controls) != 2 || controls[via] != "lo1" || local == "" {
						t.Fatalf("via=%s controls=%v", via, controls)
					}
					if tc.id == "multi" {
						checkControl44(t, out, target, "192.0.2.1", "direct", "lo0", false, false)
					} else {
						g, entry := nativeGroup45(t, out)
						if entry == "" || g["default-selected"] != entry || fmt.Sprint(g["proxies"]) != "["+local+" "+entry+"]" || g["include-all"] != nil {
							t.Errorf("members escaped their source or lost default: entry=%q local=%q group=%v", entry, local, g)
						}
					}
				})
			}
		}
	}
}

// Legacy Quantumult uses a base64 list of URIs. Its host/escaping rules
// differ from those of Quantumult X's line format.
func TestR45QuanFields(t *testing.T) {
	const nodes = `proxies:
  - {name: 'VM = 甲', udp: true, type: vmess, server: v.example, port: 443, uuid: 11111111-1111-4111-8111-111111111111, alterId: 0, cipher: auto, tls: true, servername: tls.example, network: ws, ws-opts: {path: '/app?a=b', headers: {Host: ws.example}}}
  - {name: 'Safe,#=乙', udp: true, type: ss, server: ss.example, port: 8443, cipher: aes-128-gcm, password: 'a=b,#sample'}
`
	const invalid = "  - {name: Broken, type: ss, server: 'a=b', port: 443, cipher: aes-128-gcm, password: sample}\n"
	for i, src := range []string{nodes, nodes + invalid} {
		id := fmt.Sprintf("10-quan-%d", i)
		input45(t, id, src, ir.TargetClash, true)
		for _, list := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/list-%t", id, list), func(t *testing.T) {
				e, opts := fidelityEngine(src), dnsOptions(ir.TargetQuan)
				opts.NodeListOnly = list
				out, rep := convert45(t, id, e, opts)
				if rep.InputNodes != 2+i || rep.OutputNodes != 2 || len(rep.FilteredNodes) != i {
					t.Fatalf("wrong accounting: %d/%d %v", rep.InputNodes, rep.OutputNodes, rep.FilteredNodes)
				}
				if i == 1 {
					const reason = "服务器地址无效"
					if rep.FilteredNodes[0].Name != "Broken" || !strings.Contains(rep.FilteredNodes[0].Reason, reason) {
						t.Errorf("wrong reason: %v", rep.FilteredNodes)
					}
					checkR40Strict(t, e, opts, "node_incompatible", "Broken", reason)
				} else {
					checkR40Strict(t, e, opts, "")
				}
				parsed, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
				if err != nil || len(parsed.Nodes) != 2 || parsed.RejectedCount != 0 {
					t.Fatalf("invalid URI round trip: %v", err)
				}
				vm, ss := parsed.Nodes[0], parsed.Nodes[1]
				if vm.Protocol != ir.ProtoVMess || vm.Name != "VM = 甲" || vm.Server != "v.example" || vm.Port != 443 || !vm.TLS.Enabled || vm.TLS.SNI != "tls.example" || vm.Transport.Network != "ws" || vm.Transport.Path != "/app?a=b" || vm.Transport.Host != "ws.example" {
					t.Errorf("VMess fields changed: %q %q %q %q", vm.Name, vm.TLS.SNI, vm.Transport.Path, vm.Transport.Host)
				}
				if ss.Protocol != ir.ProtoSS || ss.Name != "Safe,#=乙" || ss.Server != "ss.example" || ss.Port != 8443 || ss.Password != "a=b,#sample" {
					t.Error("SS fields changed")
				}
			})
		}
	}
}
