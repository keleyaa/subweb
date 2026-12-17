package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

const matrix44 = "proxies:\n  - {name: Safe, udp: true, type: ss, server: node.example, port: 443, cipher: aes-128-gcm, password: sample}\n" + direct44 +
	"dns:\n  enable: true\n  nameserver: ['192.0.2.1#local']\n  nameserver-policy: {private.example: ['rcode://name_error']}\n"

func TestR44ModeMatrix(t *testing.T) {
	input44(t, "16-main", matrix44, ir.TargetClash, true)
	targets := strings.Fields("clash stash surge6 quanx loon singbox surfboard shadowrocket v2rayn v2rayng mixed clashr quan surge4")
	if len(targets) != 14 {
		t.Fatal("incomplete target matrix")
	}
	for _, mode := range []string{"full", "list", "provider", "rules"} {
		for _, name := range targets {
			t.Run(mode+"/"+name, func(t *testing.T) {
				target, ok := ir.ParseTarget(name, "")
				if !ok {
					t.Fatal(name)
				}
				e, opts := fidelityEngine(matrix44), dnsOptions(target)
				opts.NodeListOnly = mode == "list"
				opts.RuleSetMode = mode == "rules"
				opts.ProviderMode = mode == "provider"
				native := target == ir.TargetClash || target == ir.TargetStash
				share := ir.IsURIListTarget(target)
				id := "16-" + mode
				if opts.ProviderMode {
					if !native && target != ir.TargetSurge6 {
						for _, strict := range []bool{false, true} {
							opts.StrictDNS = strict
							_, err := e.Convert(t.Context(), opts)
							checkR40Error(t, err, 400, "provider_unsupported")
							_, err = e.Inspect(t.Context(), opts)
							checkR40Error(t, err, 400, "provider_unsupported")
						}
						return
					}
					// Provider mode emits the client URL, never the fetched data.
					out, rep := convert44(t, id, e, opts)
					body := string(out.Body)
					if !rep.ProviderMode || rep.OutputNodes != 0 || rep.InputNodes != 0 || !strings.Contains(body, opts.SourceURLs[0]) || strings.Contains(body, "node.example") || strings.Contains(body, "rcode://") || strings.Contains(body, "lo0") {
						t.Errorf("client provider fetched or lost its source: %v", rep)
					}
					checkR40Strict(t, e, opts, "")
					return
				}
				if !native && !share && !opts.NodeListOnly {
					_, err := e.Convert(t.Context(), opts)
					checkR40Error(t, err, 422, "dns_incompatible")
					_, err = e.Inspect(t.Context(), opts)
					checkR40Error(t, err, 422, "dns_incompatible")
					checkR40Strict(t, e, opts, "dns_incompatible")
					return
				}
				out, rep := convert44(t, id, e, opts)
				if rep.OutputNodes != 1 || rep.InputNodes != 1 || len(rep.FilteredNodes) != 0 {
					t.Errorf("wrong node accounting: %+v", rep)
				}
				body := string(out.Body)
				if share {
					p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
					if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Server != "node.example" || p.Nodes[0].DialerProxy != "" || p.RejectedCount != 0 {
						t.Errorf("URI did not round trip: %v", err)
					}
				} else if !strings.Contains(body, "node.example") {
					t.Error("lost Safe")
				}
				if share || opts.NodeListOnly {
					if strings.Contains(body, "rcode://") || strings.Contains(body, "lo0") || strings.Contains(body, "192.0.2.1") {
						t.Error("DNS emitted for node list")
					}
				} else {
					if !strings.Contains(body, "rcode://name_error") {
						t.Error("missing response")
					}
					checkControl44(t, out, target, "192.0.2.1", "direct", "lo0", false, false)
				}
				checkR40Strict(t, e, opts, "")
			})
		}
	}
}

func TestR44MultiSource(t *testing.T) {
	const a, b = "https://first.example/sub", "https://second.example/sub"
	first := strings.ReplaceAll(detour40("local", `{"type":"direct","tag":"local","bind_interface":"lo1"}`), ".example", ".example.net")
	second := base44 + direct44 + "proxy-groups:\n  - {name: sel, type: select, proxies: [local]}\ndns:\n  enable: true\n  nameserver: ['192.0.2.1#sel']\n"
	input44(t, "16-first", first, ir.TargetSingBox, true)
	input44(t, "16-second", second, ir.TargetClash, true)
	f := dialerFetcher{a: first, b: second}
	e := New(f, ruleset.New(f, 8, 1<<20, 0))
	for i, urls := range [][]string{{a, b}, {b, a}} {
		opts := dnsOptions(ir.TargetSingBox)
		opts.SourceURLs = urls
		opts.Sort, opts.AppendType = true, true
		out := intact44(t, fmt.Sprintf("16-multi-%d", i), e, opts, 3)
		checkControl44(t, out, ir.TargetSingBox, "192.0.2.1", "direct", "lo0", false, false)
		var doc struct{ Outbounds []outbound40 }
		if err := json.Unmarshal(out.Body, &doc); err != nil {
			t.Fatal(err)
		}
		nodes := make(map[string]outbound40)
		for _, n := range doc.Outbounds {
			if _, duplicate := nodes[n.Tag]; duplicate {
				t.Errorf("duplicate %s", n.Tag)
			}
			nodes[n.Tag] = n
		}
		found := false
		for _, n := range nodes {
			if n.Server == "exit.example.net" && nodes[n.Detour].Bind == "lo1" {
				found = true
			}
		}
		if !found {
			t.Error("rebound unrelated node to DNS control")
		}
	}
}

func TestR44Boundaries(t *testing.T) {
	for _, n := range []int{256, 257} {
		id := fmt.Sprintf("16-limit-%d", n)
		src := base44 + "dns:\n  enable: true\n  nameserver: [192.0.2.1" + strings.Repeat(", 'rcode://success'", n-1) + "]\n"
		input44(t, id, src, ir.TargetClash, true)
		e := fidelityEngine(src)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			opts := dnsOptions(target)
			if n == 256 {
				out := intact44(t, id, e, opts, 1)
				if strings.Count(string(out.Body), "rcode://success") != 255 {
					t.Error("changed native list at limit")
				}
				continue
			}
			for _, strict := range []bool{false, true} {
				opts.StrictDNS = strict
				_, err := e.Convert(t.Context(), opts)
				checkR40Error(t, err, 502, "parse_failed")
				_, err = e.Inspect(t.Context(), opts)
				checkR40Error(t, err, 502, "parse_failed")
			}
		}
	}
	var src strings.Builder
	src.WriteString(base44)
	for i := 0; i < 113; i++ {
		fmt.Fprintf(&src, "  - {name: bad%03d, type: invalid}\n", i)
	}
	src.WriteString(direct44 + "dns:\n  enable: true\n  nameserver: ['192.0.2.1#local','rcode://refused']\n")
	input44(t, "16-warnings", src.String(), ir.TargetClash, false)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		e, opts := fidelityEngine(src.String()), dnsOptions(target)
		out, rep := convert44(t, "16-warnings", e, opts)
		if rep.InputNodes != 114 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 100 || len(rep.Warnings) != 101 || len(out.Meta.Warnings) != 101 || !slices.Equal(rep.Warnings[:99], out.Meta.Warnings[:99]) {
			t.Fatalf("wrong warning counts %d %d %d %d", rep.InputNodes, rep.OutputNodes, len(rep.FilteredNodes), len(rep.Warnings))
		}
		for i, node := range rep.FilteredNodes {
			want := fmt.Sprintf("bad%03d", i)
			if node.Name != want || !strings.Contains(out.Meta.Warnings[i], want) {
				t.Errorf("warning order %d %q %q", i, node.Name, out.Meta.Warnings[i])
			}
		}
		// Inspection additionally reports filtered nodes beyond the 100
		// detail slots. This priority notice displaces one normal warning.
		if out.Meta.Warnings[100] != "另有 13 种告警已省略（共 13 次）" || rep.Warnings[99] != "另有 13 个节点被过滤" || rep.Warnings[100] != "另有 14 种告警已省略（共 14 次）" {
			t.Errorf("wrong overflow %q %q", out.Meta.Warnings[100], rep.Warnings[99:])
		}
		checkControl44(t, out, target, "192.0.2.1", "direct", "lo0", false, false)
		checkR40Strict(t, e, opts, "node_incompatible", "bad000")
	}
}

func TestR44FieldFidelity(t *testing.T) {
	src := strings.Replace(base44, "password: example", "password: example, sni: tls.example, ech-opts: {enable: true, query-server-name: lookup.example}", 1) + direct44 + "dns:\n  enable: true\n  nameserver: ['192.0.2.1#local','rcode://success']\n"
	input44(t, "16-ech", src, ir.TargetClash, true)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		e, opts := fidelityEngine(src), dnsOptions(target)
		out, rep := convert44(t, "16-ech", e, opts)
		p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || rep.ECHInputNodes != 1 || rep.ECHOutputNodes != 1 || !p.Nodes[0].TLS.ECH.Enabled || p.Nodes[0].TLS.ECH.QueryServerName != "lookup.example" || p.Nodes[0].TLS.SNI != "tls.example" {
			t.Errorf("SNI/ECH changed: %v, %d/%d", err, rep.ECHInputNodes, rep.ECHOutputNodes)
		}
		checkR40Strict(t, e, opts, "")
	}
	text := strings.Replace(base44, "password: example", "password: example, sni: tls.example", 1) + "  - {name: Broken, type: trojan, server: 'a=b', port: 443, password: sample}\n" + direct44 + "dns:\n  enable: true\n  nameserver: ['192.0.2.1#local','rcode://success']\n"
	input44(t, "16-text", text, ir.TargetClash, true)
	for _, target := range []ir.Target{ir.TargetLoon, ir.TargetSurge6, ir.TargetSurfboard, ir.TargetSurge4, ir.TargetQuanX} {
		e, opts := fidelityEngine(text), dnsOptions(target)
		opts.NodeListOnly = true
		out, rep := convert44(t, "16-text", e, opts)
		if !strings.Contains(string(out.Body), "tls.example") || strings.Contains(string(out.Body), "a=b") || rep.InputNodes != 2 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Broken" || !strings.Contains(rep.FilteredNodes[0].Reason, "等号") {
			t.Errorf("wrong text filtering for %s: %v", target, rep.FilteredNodes)
		}
		checkR40Strict(t, e, opts, "node_incompatible", "Broken", "等号")
	}
}
