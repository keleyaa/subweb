package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const testURL46 = "https://probe.example/204"

func sbGroup46(t *testing.T, out Output, tag string) map[string]any {
	t.Helper()
	var d struct{ Outbounds []map[string]any }
	if err := json.Unmarshal(out.Body, &d); err != nil {
		t.Fatal(err)
	}
	for _, ob := range d.Outbounds {
		if ob["tag"] == tag {
			return ob
		}
	}
	t.Fatalf("missing outbound %q", tag)
	return nil
}

func dnsCheck46(t *testing.T, id, src string, o ir.ConversionOptions, n int, loss bool) Output {
	t.Helper()
	e := fidelityEngine(src)
	out, r := convert46(t, id, e, o)
	if r.InputNodes != n || r.OutputNodes != n || len(r.FilteredNodes) != 0 || !slices.Equal(out.Meta.Warnings, r.Warnings) {
		t.Fatalf("nodes=%d/%d filtered=%v warnings=%v / %v", r.OutputNodes, r.InputNodes, r.FilteredNodes, out.Meta.Warnings, r.Warnings)
	}
	if loss {
		if !out.DNSGroupApproximated || r.DNSStatus != "dns_group_approximated" || len(r.Warnings) == 0 {
			t.Errorf("missing group loss: status=%q approx=%t warnings=%v", r.DNSStatus, out.DNSGroupApproximated, r.Warnings)
		}
		checkR40Strict(t, e, o, "dns_incompatible")
	} else {
		if out.DNSGroupApproximated || out.DNSPoolApproximated || len(r.Warnings) != 0 {
			t.Errorf("intact group reported lossy: %v", r.Warnings)
		}
		checkR40Strict(t, e, o, "")
	}
	return out
}

func TestR46URLTestLoss(t *testing.T) {
	const direct = "  - {name: d1, type: direct, interface-name: lo0}\n" + direct245
	const common = ", url: '" + testURL46 + "', interval: 120, tolerance: 65"
	for _, tc := range []struct {
		id, kind, extra string
		loss            bool
	}{
		{"plain", "url-test", "", false},
		{"defaults", "url-test", ", hidden: false, lazy: true, disable-udp: false, icon: '', timeout: 0, expected-status: '*', max-failed-times: 0", false},
		{"status", "url-test", ", expected-status: 201", true},
		{"failed", "url-test", ", max-failed-times: 7", true},
		{"lazy", "url-test", ", lazy: false", true},
		{"timeout", "url-test", ", timeout: 3210", true},
		{"udp", "url-test", ", disable-udp: true", true},
		{"hidden", "url-test", ", hidden: true", true},
		{"icon", "url-test", ", icon: 'https://icon.example/private-value'", true},
		{"all", "url-test", ", expected-status: 201, max-failed-times: 7, lazy: false, disable-udp: true, hidden: true", true},
		{"fallback", "fallback", ", expected-status: 204, lazy: false", true},
		{"balance", "load-balance", ", strategy: round-robin, hidden: true", true},
	} {
		id := "02-" + tc.id
		src := strings.Replace(groupSource45(direct, "d1, d2", common+tc.extra), "type: select", "type: "+tc.kind, 1)
		input46(t, id, src, ir.TargetClash, true)
		t.Run(id, func(t *testing.T) {
			out := dnsCheck46(t, id, src, dnsOptions(ir.TargetSingBox), 1, tc.loss)
			tag, refs := renderedDNSGroup(t, out.Body, ir.TargetSingBox, "192.0.2.1")
			if tag != "sel" || fmt.Sprint(refs) != "[d1 d2]" {
				t.Fatalf("binding: %q -> %v", tag, refs)
			}
			g := sbGroup46(t, out, tag)
			if tc.kind == "url-test" && (g["type"] != "urltest" || g["url"] != testURL46 || g["interval"] != "120s" || g["tolerance"] != float64(65)) {
				t.Errorf("lost mapped fields: %v", g)
			}
			msg := strings.Join(out.Meta.Warnings, " ")
			if strings.Contains(msg, "private-value") {
				t.Error("option value in diagnostics")
			}
			if tc.loss {
				for _, field := range []string{"expected-status", "max-failed-times", "lazy", "disable-udp", "hidden", "icon", "timeout"} {
					if strings.Contains(tc.extra, field+":") && !strings.Contains(msg, field) {
						t.Errorf("missing %s diagnosis: %q", field, msg)
					}
				}
			}
		})
	}
}

func TestR46NativeAutomatic(t *testing.T) {
	const common = ", url: '" + testURL46 + "', lazy: false, timeout: 4321, expected-status: 201, max-failed-times: 7, hidden: true, disable-udp: true"
	for _, tc := range []struct {
		id, kind, extra string
		interval        int
	}{
		{"url", "url-test", ", tolerance: 50", 300},
		{"fail", "fallback", "", 120},
		{"balance", "load-balance", ", strategy: consistent-hashing, hash-key: in-user", 180},
		{"round", "load-balance", ", strategy: round-robin", 30},
		{"signed", "url-test", ", tolerance: 65535", -1},
		{"large", "url-test", ", tolerance: 25", 10000000000},
	} {
		for _, members := range []string{"Entry, Node2", "Entry"} {
			id := fmt.Sprintf("03-%s-%t", tc.id, members == "Entry")
			src := strings.Replace(groupSource45(other45, members, common+fmt.Sprintf(", interval: %d", tc.interval)+tc.extra), "type: select", "type: "+tc.kind, 1)
			input46(t, id, src, ir.TargetClash, true)
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					out := dnsCheck46(t, id, src, dnsOptions(target), 2, false)
					g, _ := nativeGroup45(t, out)
					for key, v := range map[string]any{"type": tc.kind, "url": testURL46, "interval": tc.interval, "timeout": 4321, "max-failed-times": 7, "expected-status": "201", "lazy": false, "hidden": true, "disable-udp": true} {
						if g[key] != v {
							t.Errorf("%s=%v want %v", key, g[key], v)
						}
					}
					if fmt.Sprint(g["proxies"]) != fmt.Sprint(strings.Split(members, ", ")) {
						t.Errorf("members: %v", g["proxies"])
					}
					for _, key := range []string{"tolerance", "strategy", "hash-key"} {
						if _, v, ok := strings.Cut(tc.extra, key+": "); ok {
							v, _, _ = strings.Cut(v, ",")
							if fmt.Sprint(g[key]) != v {
								t.Errorf("%s=%v want %v", key, g[key], v)
							}
						}
					}
				})
			}
			if tc.interval < 0 || tc.interval > 1000000000 {
				sbSrc := isolateProxyDNS(src)
				input46(t, id+"-sb", sbSrc, ir.TargetClash, true)
				t.Run(id+"/singbox", func(t *testing.T) {
					out := dnsCheck46(t, id, sbSrc, dnsOptions(ir.TargetSingBox), 2, true)
					if strings.Contains(string(out.Body), fmt.Sprintf("%ds", tc.interval)) {
						t.Error("unrepresentable interval emitted")
					}
				})
			}
		}
	}
}

func TestR46SingletonURLTest(t *testing.T) {
	const id = "03-single"
	src := isolateProxyDNS(strings.Replace(groupSource45("", "Entry", ", tolerance: 12"), "type: select", "type: url-test", 1))
	input46(t, id, src, ir.TargetClash, true)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
		t.Run(string(target), func(t *testing.T) {
			out := dnsCheck46(t, id, src, dnsOptions(target), 1, false)
			if target == ir.TargetSingBox {
				tag, m := renderedDNSGroup(t, out.Body, target, "192.0.2.1")
				g := sbGroup46(t, out, tag)
				if tag != "sel" || fmt.Sprint(m) != "[Entry]" || g["type"] != "urltest" || g["interval"] != "300s" || g["tolerance"] != float64(12) {
					t.Errorf("single: %v", g)
				}
			} else {
				g, _ := nativeGroup45(t, out)
				if g["type"] != "url-test" || g["interval"] != 300 || g["tolerance"] != 12 || fmt.Sprint(g["proxies"]) != "[Entry]" {
					t.Errorf("single: %v", g)
				}
			}
		})
	}
}

func TestR46SelectDefaults(t *testing.T) {
	for _, tc := range []struct{ id, fields, key string }{
		{"udp", "disable-udp: false", ""},
		{"hidden", "hidden: false", ""},
		{"lazy", "lazy: true", ""},
		{"idle", "lazy: false", ""},
		{"no-probe", "lazy: false, timeout: 3210, max-failed-times: 7, expected-status: 201", ""},
		{"default-url", "url: 'https://www.gstatic.com/generate_204'", ""},
		{"icon", "icon: ''", ""},
		{"all", "disable-udp: false, hidden: false, icon: '', lazy: true, timeout: 0, interval: 0", ""},
		{"integers", "disable-udp: 0, hidden: 0, lazy: 1", ""},
		{"live-udp", "disable-udp: true", "disable-udp"},
		{"live-hidden", "hidden: true", "hidden"},
		{"live-icon", "icon: 'https://i.example/private-value'", "icon"},
		{"live-url", "url: 'https://probe.example/private-value'", "url"},
		{"probe", "interval: 120, expected-status: 204", "interval"},
	} {
		id := "04-" + tc.id
		src := isolateProxyDNS(groupSource45("", "Entry, DIRECT", ", default-selected: DIRECT, "+tc.fields))
		input46(t, id, src, ir.TargetClash, true)
		t.Run(id, func(t *testing.T) {
			out := dnsCheck46(t, id, src, dnsOptions(ir.TargetSingBox), 1, tc.key != "")
			tag, refs := renderedDNSGroup(t, out.Body, ir.TargetSingBox, "192.0.2.1")
			if tag != "sel" || fmt.Sprint(refs) != "[Entry direct]" {
				t.Fatalf("binding: %s %v", tag, refs)
			}
			g := sbGroup46(t, out, tag)
			if g["type"] != "selector" || g["default"] != "direct" {
				t.Errorf("selector: %v", g)
			}
			msg := strings.Join(out.Meta.Warnings, " ")
			if !strings.Contains(msg, tc.key) || strings.Contains(msg, "private-value") {
				t.Errorf("wrong fields: %s", msg)
			}
		})
	}
}
