package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR47DirectOnlyReplacementOrder(t *testing.T) {
	const full = "https://full.example/sub"
	const direct = "https://direct.example/sub"
	const other = "https://other.example/sub"
	const hosts = "https://hosts.example/sub"
	const dns = "dns:\n  enable: true\n"
	e := New(dialerFetcher{
		full:   r32Clash + dns + "  nameserver: [223.5.5.5]\n",
		direct: r32Clash + dns + "  direct-nameserver: [119.29.29.29]\n",
		other:  r32Clash + dns + "  direct-nameserver: [192.0.2.53]\n",
		hosts:  r32Clash + "hosts: {static.example: 192.0.2.51}\n",
	}, nil)
	for _, tc := range []struct {
		name     string
		urls     []string
		resolver string
		replaced bool
	}{
		{"complete-first", []string{full, direct}, "223.5.5.5", false},
		{"direct-first", []string{direct, full}, "223.5.5.5", true},
		{"all-direct", []string{direct, other}, "119.29.29.29", false},
		{"hosts-first", []string{hosts, full, direct}, "223.5.5.5", false},
		{"multiple", []string{hosts, direct, other, full}, "223.5.5.5", true},
	} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				for _, strict := range []bool{false, true} {
					opts := ir.ConversionOptions{Target: target, SourceURLs: tc.urls, Preserve: true, StrictDNS: strict}
					out, err := e.Convert(t.Context(), opts)
					if err != nil || !strings.Contains(string(out.Body), tc.resolver) || slices.Contains(tc.urls, hosts) && !strings.Contains(string(out.Body), "static.example") {
						t.Fatalf("strict=%v resolver or host lost: %v", strict, err)
					}
					diag, err := e.Inspect(t.Context(), opts)
					var rep inspect.Report
					if err != nil || json.Unmarshal(diag.Body, &rep) != nil {
						t.Fatalf("invalid inspection: %v", err)
					}
					want := "preserved"
					if tc.replaced {
						want = "translated"
					}
					if rep.DNSStatus != want || !slices.Equal(rep.Warnings, out.Meta.Warnings) || strings.Contains(strings.Join(rep.Warnings, " "), "省略其他来源的直连专用解析池") != tc.replaced {
						t.Errorf("strict=%v status=%s, want %s, warnings=%v / %v", strict, rep.DNSStatus, want, rep.Warnings, out.Meta.Warnings)
					}
				}
			})
		}
	}
}
