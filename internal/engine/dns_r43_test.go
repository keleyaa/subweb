package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

const nativeDNS43 = r32Clash + "dns:\n  enable: true\n  nameserver: [192.0.2.1]\n  enhanced-mode: fake-ip\n"

func checkDNSIssue43(t *testing.T, id, src, field, reason string, check func(*testing.T, map[string]any)) {
	t.Helper()
	inputR43(t, id, src, ir.TargetClash, false)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		t.Run(id+"/"+string(target), func(t *testing.T) {
			e, opts := fidelityEngine(src), dnsOptions(target)
			out, rep := convertR43(t, id, e, opts)
			var doc struct{ DNS map[string]any }
			if err := yaml.Unmarshal(out.Body, &doc); err != nil {
				t.Fatal(err)
			}
			check(t, doc.DNS)
			if rep.DNSStatus != "dns_policy_dropped" || rep.InputNodes != 1 || rep.OutputNodes != 1 {
				t.Errorf("wrong status %s, nodes %d/%d", rep.DNSStatus, rep.OutputNodes, rep.InputNodes)
			}
			for _, list := range [][]string{rep.Warnings, out.Meta.Warnings} {
				if len(list) != 1 || !strings.Contains(list[0], field) || !strings.Contains(list[0], reason) || strings.Contains(list[0], "private-value") {
					t.Errorf("wrong warning %v", list)
				}
			}
			checkR40Strict(t, e, opts, "dns_incompatible", field, reason)
		})
	}
}

func TestR43FakeIPPayload(t *testing.T) {
	keep := []string{"DOMAIN-REGEX,^n{1,3}[.]example$,real-ip", "MATCH,fake-ip"}
	for _, kind := range []string{"DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-WILDCARD", "DOMAIN-REGEX"} {
		for i, value := range []string{"", "   "} {
			id := fmt.Sprintf("06-%s-%d", kind, i)
			src := nativeDNS43 + "  fake-ip-filter-mode: rule\n  fake-ip-filter: ['" + kind + "," + value + ",fake-ip','" + strings.Join(keep, "','") + "']\n"
			checkDNSIssue43(t, id, src, "fake-ip-filter", kind+" 规则内容为空", func(t *testing.T, dns map[string]any) {
				entries, _ := dns["fake-ip-filter"].([]any)
				if !slices.Equal(entries, []any{keep[0], keep[1]}) {
					t.Errorf("changed valid siblings or retained empty payload: %v", entries)
				}
			})
		}
	}
}

func TestR43GeoSite(t *testing.T) {
	for _, field := range []string{"nameserver-policy", "proxy-server-nameserver-policy", "fake-ip-filter"} {
		for i, tc := range []struct{ raw, kept string }{
			{"geosite:", ""}, {"geosite:   ", ""}, {"GeOsItE:\t", ""},
			{"geosite:,cn", "geosite:cn"}, {"GEOSITE:cn, ", "GEOSITE:cn"},
			{"a.example,geosite:", "a.example"}, {"a.example,geosite: ,geosite:cn", "a.example,geosite:cn"},
		} {
			policy := field != "fake-ip-filter"
			if !policy && strings.HasPrefix(tc.raw, "a.example") {
				continue
			}
			src := nativeDNS43 + "  proxy-server-nameserver: [192.0.2.2]\n  " + field + ": "
			if policy {
				src += "{'" + tc.raw + "': [192.0.2.3], keep.example: [192.0.2.4]}\n"
			} else {
				src += "['" + tc.raw + "','keep.example']\n"
			}
			checkDNSIssue43(t, fmt.Sprintf("07-%s-%d", field, i), src, field, "GEOSITE 名称为空", func(t *testing.T, dns map[string]any) {
				if policy {
					mapping, _ := dns[field].(map[string]any)
					if mapping[tc.raw] != nil || fmt.Sprint(mapping["keep.example"]) != "[192.0.2.4]" || tc.kept != "" && fmt.Sprint(mapping[tc.kept]) != "[192.0.2.3]" || tc.kept == "" && len(mapping) != 1 {
						t.Errorf("wrong policy siblings: %v", mapping)
					}
				} else {
					want := []any{"keep.example"}
					if tc.kept != "" {
						want = append([]any{tc.kept}, want...)
					}
					got, _ := dns[field].([]any)
					if !slices.Equal(got, want) {
						t.Errorf("want %v, got %v", want, got)
					}
				}
			})
		}
	}
	for i, raw := range []string{"", "   ", "\t"} {
		src := nativeDNS43 + "  fake-ip-filter-mode: rule\n  fake-ip-filter: ['GEOSITE," + raw + ",fake-ip','GEOSITE,cn,real-ip','MATCH,fake-ip']\n"
		checkDNSIssue43(t, fmt.Sprintf("07-rule-%d", i), src, "fake-ip-filter", "GEOSITE 名称为空", func(t *testing.T, dns map[string]any) {
			got, _ := dns["fake-ip-filter"].([]any)
			if !slices.Equal(got, []any{"GEOSITE,cn,real-ip", "MATCH,fake-ip"}) {
				t.Errorf("wrong GEOSITE rules %v", got)
			}
		})
	}
}

func TestR43GeoSiteBoundaries(t *testing.T) {
	src := nativeDNS43 + "  nameserver-policy: {'geosite:cn': [192.0.2.2], 'example.org,GEOSITE:': [192.0.2.3]}\n  fake-ip-filter: ['geosite:cn']\n"
	inputR43(t, "07-ok", src, ir.TargetClash, true)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		opts := dnsOptions(target)
		out := intactR43(t, "07-ok", fidelityEngine(src), opts, 1)
		if strings.Count(string(out.Body), "geosite:cn") != 2 || !strings.Contains(string(out.Body), "example.org,GEOSITE:") {
			t.Error("changed valid site or mixed-key literal")
		}
		// The converter has no GeoSite database. Do not use the runner's
		// data version to decide whether a nonempty, custom site exists.
		unknown := strings.ReplaceAll(src, "geosite:cn", "geosite:nonexistent-xyz")
		e := fidelityEngine(unknown)
		res, err := e.Convert(t.Context(), opts)
		if err != nil || len(res.Meta.Warnings) > 0 || strings.Count(string(res.Body), "geosite:nonexistent-xyz") != 2 {
			t.Fatalf("unknown site was not preserved: %v", err)
		}
		checkR40Strict(t, e, opts, "")
		inputR43(t, "07-custom", string(res.Body), target, false)
	}
}

func TestR43InactiveFilter(t *testing.T) {
	for _, mode := range []string{"", "  enhanced-mode: redir-host\n"} {
		for i, filter := range []string{"['']", "['  ']", "['', ' \t ']", "[]"} {
			id := fmt.Sprintf("08-inactive-%t-%d", mode != "", i)
			src := strings.Replace(nativeDNS43, "  enhanced-mode: fake-ip\n", mode, 1) + "  fake-ip-filter: " + filter + "\n"
			inputR43(t, id, src, ir.TargetClash, true)
			for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX, ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					out := intactR43(t, id, fidelityEngine(src), dnsOptions(target), 1)
					if out.DNSPoolApproximated {
						t.Error("dormant blank filter reported as active")
					}
					if target == ir.TargetClash || target == ir.TargetStash {
						var doc struct {
							DNS struct {
								Filters []string `yaml:"fake-ip-filter"`
							}
						}
						var want []string
						if err := yaml.Unmarshal(out.Body, &doc); err != nil {
							t.Fatal(err)
						}
						if err := yaml.Unmarshal([]byte(filter), &want); err != nil || !slices.Equal(doc.DNS.Filters, want) {
							t.Errorf("native list changed: %q want %q", doc.DNS.Filters, want)
						}
					}
				})
			}
		}
	}
}

func TestR43ActiveFilter(t *testing.T) {
	src := nativeDNS43 + "  fake-ip-filter: ['', 'keep.example']\n"
	checkDNSIssue43(t, "08-active", src, "fake-ip-filter", "空", func(t *testing.T, dns map[string]any) {
		if fmt.Sprint(dns["fake-ip-filter"]) != "[keep.example]" {
			t.Errorf("failed to clean active filter: %v", dns)
		}
	})
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		t.Run(string(target), func(t *testing.T) {
			opts := dnsOptions(target)
			e := fidelityEngine(src)
			out, rep := convertR43(t, "08-active", e, opts)
			if !out.DNSPoolApproximated || !strings.Contains(strings.Join(rep.Warnings, " "), "fake-ip") {
				t.Errorf("active filter silently lost: %v", rep.Warnings)
			}
			checkR40Strict(t, e, opts, "dns_incompatible")
		})
	}
}
