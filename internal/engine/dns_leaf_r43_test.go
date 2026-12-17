package engine

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

func checkDNSBinding43(t *testing.T, out Output, bind string, shared bool) {
	t.Helper()
	var doc struct {
		DNS struct {
			Nameserver []string
			Policy     map[string][]string `yaml:"nameserver-policy"`
		}
		Proxies []map[string]any
	}
	if err := yaml.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.DNS.Nameserver) != 1 {
		t.Fatalf("bad primary %v", doc.DNS.Nameserver)
	}
	addr, encoded, _ := strings.Cut(doc.DNS.Nameserver[0], "#")
	name, err := url.PathUnescape(encoded)
	if err != nil || name == "" || addr != "192.0.2.1" {
		t.Fatalf("wrong DNS entry %v", doc.DNS.Nameserver)
	}
	if bind == "" && name != "REJECT" || bind != "" && (ir.ReservedPolicyName(name) || strings.ContainsAny(name, "&=") || strings.EqualFold(name, "RULES")) {
		t.Errorf("bad DNS detour %q", name)
	}
	matches := 0
	for _, p := range doc.Proxies {
		if p["name"] == name {
			matches++
			if p["type"] != "direct" || p["interface-name"] != bind {
				t.Errorf("DNS points to %v", p)
			}
		}
		if p["server"] == "exit.example" && (p["dialer-proxy"] == name) != shared {
			t.Errorf("unexpected node binding %v", p)
		}
	}
	if bind == "" && matches != 0 || bind != "" && matches != 1 {
		t.Errorf("bad direct proxy count %d", matches)
	}
	if list, ok := doc.DNS.Policy["test.example"]; ok && fmt.Sprint(list) != "[192.0.2.1#"+encoded+"]" {
		t.Errorf("wrong policy %v", list)
	}
}

func TestR43DNSMihomoLeaf(t *testing.T) {
	for _, tc := range []struct {
		id, tag, bind string
		shared        bool
	}{
		{"direct", "local", "lo0", false}, {"block", "blk", "", false}, {"shared", "direct", "lo0", true},
		{"shared-block", "REJECT", "", true}, {"reserved", "RULES", "lo0", false}, {"separator", "a&b", "lo0", true},
	} {
		id := "04-" + tc.id
		control := fmt.Sprintf(`{"type":"block","tag":%q}`, tc.tag)
		if tc.bind != "" {
			control = fmt.Sprintf(`{"type":"direct","tag":%q,"bind_interface":%q}`, tc.tag, tc.bind)
		}
		src := dnsLeafSource42(tc.tag, control, tc.shared)
		src = strings.Replace(src, `"final":"m"`, `"final":"m","rules":[{"domain":["test.example"],"server":"m"}]`, 1)
		inputR43(t, id, src, ir.TargetSingBox, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out := intactR43(t, id, fidelityEngine(src), opts, 2)
				checkDNSBinding43(t, out, tc.bind, tc.shared)
				if !strings.Contains(string(out.Body), "test.example:") {
					t.Error("lost DNS policy")
				}
				next := fidelityEngine(string(out.Body))
				if target == ir.TargetStash && tc.shared && tc.bind == "" {
					// R39 rejects a literal dialer-proxy: REJECT in Stash.
					// This must not discard the independent #REJECT DNS policy.
					again, rep := convertR43(t, id+"-again", next, opts)
					if rep.InputNodes != 2 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit" || !strings.Contains(rep.FilteredNodes[0].Reason, "目标不支持 dialer-proxy") {
						t.Errorf("wrong Stash literal loss: %v", rep.FilteredNodes)
					}
					checkDNSBinding43(t, again, "", false)
					checkR40Strict(t, next, opts, "node_incompatible", "Exit", "dialer-proxy")
					return
				}
				again := intactR43(t, id+"-again", next, opts, 2)
				checkDNSBinding43(t, again, tc.bind, tc.shared)
			})
		}
	}
}

func TestR43DNSMihomoSource(t *testing.T) {
	a, b := "https://first.example/sub", "https://second.example/sub"
	f := dialerFetcher{
		a: strings.ReplaceAll(detour40("local", `{"type":"direct","tag":"local","bind_interface":"lo1"}`), ".example", ".example.net"),
		b: dnsLeafSource42("local", `{"type":"direct","tag":"local","bind_interface":"lo0"}`, false),
	}
	e := New(f, ruleset.New(f, 8, 1<<20, 0))
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		opts := dnsOptions(target)
		opts.SourceURLs = []string{a, b}
		opts.Sort = true
		out := intactR43(t, "04-multi", e, opts, 4)
		checkDNSBinding43(t, out, "lo0", false)
		if strings.Count(string(out.Body), "type: direct") != 2 {
			t.Error("merged unrelated controls")
		}
	}
}

func TestR43DNSMihomoLoss(t *testing.T) {
	src := dnsLeafSource42("local", `{"type":"direct","tag":"local","network_type":"wifi","bind_interface":"lo0","fallback_delay":"1s"}`, false)
	inputR43(t, "04-loss", src, ir.TargetSingBox, true)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		t.Run(string(target), func(t *testing.T) {
			e, opts := fidelityEngine(src), dnsOptions(target)
			out, rep := convertR43(t, "04-loss", e, opts)
			checkDNSBinding43(t, out, "", false)
			for _, w := range [][]string{rep.Warnings, out.Meta.Warnings} {
				if len(w) != 1 || !strings.Contains(w[0], "network_type") || !strings.Contains(w[0], "REJECT") || strings.Contains(w[0], "wifi") {
					t.Errorf("loss not attributed: %v", w)
				}
			}
			if !out.DNSPoolApproximated || rep.DNSStatus != "dns_pool_approximated" {
				t.Errorf("wrong loss status %s", rep.DNSStatus)
			}
			checkR40Strict(t, e, opts, "dns_incompatible")
		})
	}
}

func TestR43DNSControlEdges(t *testing.T) {
	const control = `{"type":"direct","tag":"local","bind_interface":"lo0"}`
	base := dnsLeafSource42("local", control, false)
	for _, tc := range []struct{ id, server, expected string }{
		{"native-local", "", "system://#local"},
		{"host", `"type":"https","server":"dns.example","path":"/custom-query","server_port":8443`, "https://dns.example:8443/custom-query#local"},
		{"ipv6", `"type":"udp","server":"2001:db8::53"`, "[2001:db8::53]#local"},
	} {
		id := "04-edge-" + tc.id
		src := strings.Replace(base, `"type":"udp","tag":"m","server":"192.0.2.1"`, tc.server+`,"tag":"m"`, 1)
		n := 2
		if tc.id == "native-local" {
			// A native system fragment is inert. Preserve the source text on
			// a native round trip, without claiming cross-client equivalence.
			src = r32Clash + "  - {name: local, type: direct, interface-name: lo0}\ndns:\n  enable: true\n  nameserver: ['system://#local']\n"
			inputR43(t, id, src, ir.TargetClash, true)
			n = 1
		} else {
			inputR43(t, id, src, ir.TargetSingBox, true)
		}
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out := intactR43(t, id, fidelityEngine(src), opts, n)
				if !strings.Contains(string(out.Body), tc.expected) || !strings.Contains(string(out.Body), "interface-name: lo0") {
					t.Errorf("lost %s detour", tc.expected)
				}
				again := intactR43(t, id+"-again", fidelityEngine(string(out.Body)), opts, n)
				if !strings.Contains(string(again.Body), tc.expected) || !strings.Contains(string(again.Body), "interface-name: lo0") {
					t.Error("lost DNS-only control on re-import")
				}
			})
		}
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		t.Run(string(target), func(t *testing.T) {
			opts := dnsOptions(target)
			opts.Preserve = false
			out := intactR43(t, "04-none", fidelityEngine(base), opts, 2)
			if strings.Contains(string(out.Body), "interface-name: lo0") {
				t.Error("unreferenced direct emitted")
			}
			opts.Preserve = true
			for _, bad := range []string{strings.Replace(base, control, control+","+control, 1), strings.Replace(base, `"detour":"local"`, `"detour":"missing"`, 1)} {
				e := fidelityEngine(bad)
				_, err := e.Convert(t.Context(), opts)
				checkR40Error(t, err, 422, "dns_incompatible")
				checkR40Strict(t, e, opts, "dns_incompatible")
			}
		})
	}
}

// Mihomo's system client ignores ProxyName even when -t accepts the
// fragment. A local resolver with a required outbound cannot use it.
func TestR43SystemDNSControl(t *testing.T) {
	for i, control := range []string{`{"type":"block","tag":"local"}`, `{"type":"direct","tag":"local","bind_interface":"lo0"}`} {
		src := strings.Replace(dnsLeafSource42("local", control, false), `"type":"udp","tag":"m","server":"192.0.2.1"`, `"type":"local","tag":"m"`, 1)
		id := fmt.Sprintf("04-system-%d", i)
		inputR43(t, id, src, ir.TargetSingBox, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				e, opts := fidelityEngine(src), dnsOptions(target)
				out, rep := convertR43(t, id, e, opts)
				if rep.DNSStatus != "dns_pool_approximated" || strings.Contains(string(out.Body), "system://") || !strings.Contains(string(out.Body), "rcode://refused") {
					t.Errorf("system resolver bypasses outbound: %s", rep.DNSStatus)
				}
				for _, w := range [][]string{rep.Warnings, out.Meta.Warnings} {
					if len(w) != 1 || !strings.Contains(w[0], "系统解析器") || !strings.Contains(w[0], "refused") {
						t.Errorf("missing local DNS loss %v", w)
					}
				}
				checkR40Strict(t, e, opts, "dns_incompatible")
				refused := string(out.Body)
				again := intactR43(t, id+"-refused", fidelityEngine(refused), opts, 2)
				if !strings.Contains(string(again.Body), "rcode://refused") {
					t.Error("native refusal lost")
				}
				for _, other := range []ir.Target{ir.TargetSingBox, ir.TargetClashR, ir.TargetSurge6} {
					_, err := fidelityEngine(refused).Convert(t.Context(), dnsOptions(other))
					checkR40Error(t, err, 422, "dns_incompatible")
				}
			})
		}
	}
}

func TestR43SystemSharesDNSControl(t *testing.T) {
	for _, first := range []bool{true, false} {
		id := fmt.Sprintf("04-system-shared-%t", first)
		src := dnsLeafSource42("local", `{"type":"direct","tag":"local","bind_interface":"lo0"}`, false)
		src = `{"route":{"default_domain_resolver":"m"},` + src[1:]
		local := `{"type":"local","tag":"sys","detour":"local"}`
		if first {
			src = strings.Replace(src, `"servers":[`, `"servers":[`+local+",", 1)
		} else {
			src = strings.Replace(src, `],"final":"m"`, ","+local+`],"final":"m"`, 1)
		}
		src = strings.Replace(src, `"final":"m"`, `"final":"m","rules":[{"domain":["private.example"],"server":"sys"}]`, 1)
		inputR43(t, id, src, ir.TargetSingBox, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				e, opts := fidelityEngine(src), dnsOptions(target)
				out, rep := convertR43(t, id, e, opts)
				checkDNSBinding43(t, out, "lo0", false)
				var cfg struct {
					DNS struct {
						Policy map[string][]string `yaml:"nameserver-policy"`
					}
				}
				if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
					t.Fatal(err)
				}
				if fmt.Sprint(cfg.DNS.Policy["private.example"]) != "[rcode://refused]" || len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "系统解析器") {
					t.Fatalf("shared resolver lost: %v %v", cfg.DNS, rep.Warnings)
				}
				checkR40Strict(t, e, opts, "dns_incompatible")
			})
		}
	}
}
