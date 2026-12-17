package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func input44(t *testing.T, id, src string, target ir.Target, valid bool) {
	t.Helper()
	dir := "SUBWEB_R44_DUMP"
	if !valid {
		dir = "SUBWEB_R44_PROBES"
	}
	dumpKernelFixture(t, os.Getenv(dir), id+"-input", target, []byte(src), inspect.Report{})
}

func convert44(t *testing.T, id string, e *Engine, opts ir.ConversionOptions) (Output, inspect.Report) {
	t.Helper()
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var rep inspect.Report
	if err := json.Unmarshal(diag.Body, &rep); err != nil {
		t.Fatal(err)
	}
	switch opts.Target {
	case ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox:
		dumpKernelFixture(t, os.Getenv("SUBWEB_R44_DUMP"), id, opts.Target, out.Body, rep)
	}
	return out, rep
}

func intact44(t *testing.T, id string, e *Engine, opts ir.ConversionOptions, n int) Output {
	t.Helper()
	out, rep := convert44(t, id, e, opts)
	if rep.InputNodes != n || rep.OutputNodes != n || len(rep.FilteredNodes) != 0 || len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
		t.Errorf("nodes %d/%d filtered=%v warnings=%v %v", rep.OutputNodes, rep.InputNodes, rep.FilteredNodes, rep.Warnings, out.Meta.Warnings)
	}
	checkR40Strict(t, e, opts, "")
	return out
}

const pair44 = baseSB40 + `,{"type":"trojan","tag":"Exit","server":"exit.example","server_port":443,"password":"example","tls":{"enabled":true}}`

func local44(detour, extra string, policy bool) string {
	srv := `{"type":"local","tag":"sys"`
	if detour != "" {
		srv += `,"detour":"` + detour + `"`
	}
	srv += "}"
	dns := `"servers":[` + srv + `],"final":"sys"`
	if policy {
		dns = `"servers":[{"type":"udp","tag":"main","server":"192.0.2.1"},` + srv + `],"final":"main","rules":[{"domain":["private.example"],"server":"sys"}]`
	}
	return `{"route":{"default_domain_resolver":"` + map[bool]string{true: "main", false: "sys"}[policy] + `"},"dns":{` + dns + `},"outbounds":[` + pair44 + extra + `]}`
}

// dns/util.go in Mihomo v1.19.32 constructs newSystemClient() without
// the configured ProxyName. A syntactically valid system://#tag is inert.
func TestR44SystemDetour(t *testing.T) {
	for _, tc := range []struct{ id, ref, extra string }{
		{"node", "Entry", ""},
		{"single", "sel", `,{"type":"selector","tag":"sel","outbounds":["Entry"]}`},
		{"many", "sel", `,{"type":"selector","tag":"sel","outbounds":["Entry","Exit"]}`},
		{"test", "sel", `,{"type":"urltest","tag":"sel","outbounds":["Entry","Exit"]}`},
		{"plain", "", ""},
	} {
		for _, policy := range []bool{false, true} {
			id := fmt.Sprintf("01-%s-%t", tc.id, policy)
			src := local44(tc.ref, tc.extra, policy)
			input44(t, id, src, ir.TargetSingBox, true)
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					e, opts := fidelityEngine(src), dnsOptions(target)
					out, rep := convert44(t, id, e, opts)
					var body struct {
						DNS struct {
							Nameserver []string
							Proxy      []string            `yaml:"proxy-server-nameserver"`
							Policy     map[string][]string `yaml:"nameserver-policy"`
						}
					}
					if err := yaml.Unmarshal(out.Body, &body); err != nil {
						t.Fatal(err)
					}
					dns := body.DNS
					if rep.InputNodes != 2 || rep.OutputNodes != 2 || len(rep.FilteredNodes) != 0 {
						t.Errorf("lost nodes %v", rep)
					}
					if tc.ref == "" {
						if len(rep.Warnings)+len(out.Meta.Warnings) != 0 || !strings.Contains(string(out.Body), "system") || strings.Contains(string(out.Body), "rcode://refused") {
							t.Errorf("plain local changed: %+v %v", dns, rep.Warnings)
						}
						checkR40Strict(t, e, opts, "")
						return
					}
					if !out.DNSPoolApproximated || rep.DNSStatus != "dns_pool_approximated" || strings.Contains(string(out.Body), "system://#") {
						t.Errorf("lost local constraint: %+v, %s", dns, rep.DNSStatus)
					}
					if policy {
						if fmt.Sprint(dns.Policy["private.example"]) != "[rcode://refused]" || !strings.Contains(fmt.Sprint(dns.Nameserver), "192.0.2.1") {
							t.Errorf("policy or primary changed: %+v", dns)
						}
					} else if fmt.Sprint(dns.Nameserver) != "[rcode://refused]" || fmt.Sprint(dns.Proxy) != "[rcode://refused]" {
						t.Errorf("unconstrained DNS: %+v", dns)
					}
					for _, ws := range [][]string{rep.Warnings, out.Meta.Warnings} {
						if len(ws) != 1 || !strings.Contains(ws[0], "系统解析器") || !strings.Contains(ws[0], "rcode://refused") {
							t.Errorf("unexpected diagnosis %v", ws)
						}
					}
					checkR40Strict(t, e, opts, "dns_incompatible")
				})
			}
		}
	}
}
