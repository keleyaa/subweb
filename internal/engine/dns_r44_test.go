package engine

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestR44NativeRCode(t *testing.T) {
	for _, code := range []string{"success", "format_error", "server_failure", "name_error", "not_implemented", "refused", "wrong"} {
		id := "07-" + code
		rc := "rcode://" + code
		src := strings.Replace(base44, "type: trojan", "type: trojan, udp: true", 1) + "dns:\n  enable: true\n  nameserver: [192.0.2.1, '" + rc + "']\n  nameserver-policy:\n    a.example: ['" + rc + "']\n    b.example: '" + rc + "'\n    c.example: [192.0.2.2, '" + rc + "']\n"
		valid := code != "wrong"
		input44(t, id, src, ir.TargetClash, valid)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				e, opts := fidelityEngine(src), dnsOptions(target)
				out, rep := convert44(t, id, e, opts)
				var body struct {
					DNS struct {
						Nameserver []string
						Policy     map[string]any `yaml:"nameserver-policy"`
					}
				}
				if err := yaml.Unmarshal(out.Body, &body); err != nil {
					t.Fatal(err)
				}
				d := body.DNS
				if !valid {
					if len(rep.Warnings) == 0 || len(out.Meta.Warnings) == 0 || strings.Contains(string(out.Body), rc) || !slices.Equal(d.Nameserver, []string{"192.0.2.1"}) || fmt.Sprint(d.Policy["c.example"]) != "[192.0.2.2]" {
						t.Errorf("bad code not filtered: %+v %v", d, rep.Warnings)
					}
					checkR40Strict(t, e, opts, "dns_incompatible")
					return
				}
				if len(rep.Warnings)+len(out.Meta.Warnings) != 0 || !slices.Equal(d.Nameserver, []string{"192.0.2.1", rc}) || fmt.Sprint(d.Policy["a.example"]) != "["+rc+"]" || d.Policy["b.example"] != rc || fmt.Sprint(d.Policy["c.example"]) != "[192.0.2.2 "+rc+"]" {
					t.Errorf("lost native response %+v %v", d, rep.Warnings)
				}
				checkR40Strict(t, e, opts, "")
			})
		}
		if valid {
			for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClashR, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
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
}

func TestR44DormantFakeIPOptions(t *testing.T) {
	for _, mode := range []string{"", "  enhanced-mode: redir-host\n", "  enhanced-mode: fake-ip\n"} {
		active := strings.Contains(mode, "fake-ip")
		for index, setting := range []string{"fake-ip-filter-mode: rule", "fake-ip-range: 198.18.0.1/16", "fake-ip-range6: 'fc00::1/64'", "fake-ip-filter-mode: rule\n  fake-ip-range: 198.18.0.1/16\n  fake-ip-range6: 'fc00::1/64'"} {
			id := fmt.Sprintf("08-%t-%t-%d", mode == "", active, index)
			src := strings.Replace(nativeDNS43, "  enhanced-mode: fake-ip\n", mode, 1) + "  " + setting + "\n  fake-ip-filter: ['', '  ']\n"
			input44(t, id, src, ir.TargetClash, !active)
			for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX, ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					e, opts := fidelityEngine(src), dnsOptions(target)
					if active {
						out, rep := convert44(t, id, e, opts)
						if !strings.Contains(strings.Join(rep.Warnings, " "), "fake-ip") || len(out.Meta.Warnings) == 0 {
							t.Errorf("active filter silently lost: %v", rep.Warnings)
						}
						checkR40Strict(t, e, opts, "dns_incompatible")
						return
					}
					out := intact44(t, id, e, opts, 1)
					if out.DNSPoolApproximated {
						t.Error("inactive settings reported as loss")
					}
					if target == ir.TargetClash || target == ir.TargetStash {
						var before, after struct{ DNS map[string]any }
						if yaml.Unmarshal([]byte(src), &before) != nil || yaml.Unmarshal(out.Body, &after) != nil {
							t.Fatal("invalid YAML")
						}
						for _, k := range []string{"fake-ip-filter", "fake-ip-range", "fake-ip-range6", "fake-ip-filter-mode"} {
							if !reflect.DeepEqual(before.DNS[k], after.DNS[k]) {
								t.Errorf("%s changed: %v", k, after.DNS[k])
							}
						}
					}
				})
			}
		}
	}
}

func TestR44GeoSiteListName(t *testing.T) {
	for i, name := range []string{"!", "@foo", "!@cn", "!  @cn", "cn", "!cn", "cn@ads"} {
		ok := i >= 4
		for _, kind := range []string{"policy", "mixed", "proxy", "filter", "list", "rule"} {
			id := fmt.Sprintf("09-%s-%d", kind, i)
			value := "geosite:" + name
			field := "nameserver-policy"
			src := nativeDNS43 + "  proxy-server-nameserver: [192.0.2.4]\n"
			switch kind {
			case "filter", "list", "rule":
				field = "fake-ip-filter"
				if kind == "list" {
					value += ",cn"
				}
				keep := "keep.example"
				if kind == "rule" {
					src += "  fake-ip-filter-mode: rule\n"
					value = "GEOSITE," + name + ",fake-ip"
					keep = "MATCH,real-ip"
				}
				src += "  fake-ip-filter: ['" + value + "','" + keep + "']\n"
			default:
				if kind == "mixed" {
					value = "keep.example," + value
				}
				if kind == "proxy" {
					field = "proxy-server-nameserver-policy"
				}
				src += "  " + field + ": {'" + value + "': [192.0.2.2], other.example: [192.0.2.3]}\n"
			}
			input44(t, id, src, ir.TargetClash, ok)
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					e, opts := fidelityEngine(src), dnsOptions(target)
					if ok {
						out := intact44(t, id, e, opts, 1)
						if !strings.Contains(string(out.Body), value) {
							t.Errorf("valid geosite lost: %q", value)
						}
						return
					}
					out, rep := convert44(t, id, e, opts)
					for _, ws := range [][]string{rep.Warnings, out.Meta.Warnings} {
						if len(ws) != 1 || !strings.Contains(ws[0], field) || !strings.Contains(ws[0], "GEOSITE 名称为空") {
							t.Errorf("wrong geosite warning: %v", ws)
						}
					}
					if rep.DNSStatus != "dns_policy_dropped" || strings.Contains(string(out.Body), value) {
						t.Errorf("malformed geosite retained %q %s", value, rep.DNSStatus)
					}
					var doc struct{ DNS map[string]any }
					if err := yaml.Unmarshal(out.Body, &doc); err != nil {
						t.Fatal(err)
					}
					if field == "fake-ip-filter" {
						want := map[string]string{"filter": "[keep.example]", "list": "[geosite:cn keep.example]", "rule": "[MATCH,real-ip]"}[kind]
						if fmt.Sprint(doc.DNS[field]) != want {
							t.Errorf("want %s, got %v", want, doc.DNS[field])
						}
					} else {
						policy, _ := doc.DNS[field].(map[string]any)
						if fmt.Sprint(policy["other.example"]) != "[192.0.2.3]" || kind == "mixed" && fmt.Sprint(policy["keep.example"]) != "[192.0.2.2]" {
							t.Errorf("lost valid siblings: %v", policy)
						}
					}
					checkR40Strict(t, e, opts, "dns_incompatible", field, "GEOSITE 名称为空")
				})
			}
		}
	}
}

func TestR44SystemLossWarnings(t *testing.T) {
	const control = `{"type":"direct","tag":"local","bind_interface":"lo0","network_type":["wifi"],"fallback_delay":"1s"}`
	const local = `{"type":"local","tag":"sys","detour":"local"}`
	ordinary := `{"route":{"default_domain_resolver":"m"},` + dnsLeafSource42("local", control, false)[1:]
	for _, tc := range []struct {
		id, src          string
		system, ordinary bool
	}{
		{"local", local44("local", ","+control, false), true, false},
		{"selector", local44("sel", `,{"type":"selector","tag":"sel","outbounds":["local"]},`+control, false), true, false},
		{"transport", ordinary, false, true},
		{"both", strings.Replace(ordinary, `],"final":"m"`, ","+local+`],"final":"m","rules":[{"domain":["private.example"],"server":"sys"}]`, 1), true, true},
		{"both-first", strings.Replace(strings.Replace(ordinary, `"servers":[`, `"servers":[`+local+",", 1), `"final":"m"`, `"final":"m","rules":[{"domain":["private.example"],"server":"sys"}]`, 1), true, true},
	} {
		id := "15-" + tc.id
		input44(t, id, tc.src, ir.TargetSingBox, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				e, opts := fidelityEngine(tc.src), dnsOptions(target)
				out, rep := convert44(t, id, e, opts)
				body := string(out.Body)
				if strings.Contains(body, "rcode://refused") != tc.system || strings.Contains(body, "#REJECT") != tc.ordinary || strings.Contains(body, "system://#") {
					t.Errorf("wrong substitute for %s", tc.id)
				}
				n := 1
				if tc.ordinary && tc.system {
					n++
				}
				for _, warnings := range [][]string{rep.Warnings, out.Meta.Warnings} {
					text := strings.Join(warnings, " ")
					if len(warnings) != n || strings.Contains(text, "rcode://refused") != tc.system || strings.Contains(text, "REJECT") != tc.ordinary ||
						strings.Contains(text, "network_type") != tc.ordinary || strings.Contains(text, "fallback_delay") != tc.ordinary {
						t.Errorf("substitution mismatch: %v", warnings)
					}
				}
				checkR40Strict(t, e, opts, "dns_incompatible")
			})
		}
	}
}
