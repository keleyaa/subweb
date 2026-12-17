package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

// Separate invalid inputs and platform-dependent probes from the portable
// success corpus. Never mix later test cases into the R35–R42 manifests.
func inputR43(t *testing.T, id, source string, target ir.Target, valid bool) {
	t.Helper()
	env := "SUBWEB_R43_DUMP"
	if !valid {
		env = "SUBWEB_R43_PROBES"
	}
	dumpKernelFixture(t, os.Getenv(env), id+"-input", target, []byte(source), inspect.Report{})
}

func convertR43(t *testing.T, id string, e *Engine, opts ir.ConversionOptions) (Output, inspect.Report) {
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
	case ir.TargetClash, ir.TargetClashR, ir.TargetStash, ir.TargetSingBox:
		dumpKernelFixture(t, os.Getenv("SUBWEB_R43_DUMP"), id, opts.Target, out.Body, rep)
	}
	return out, rep
}

func intactR43(t *testing.T, id string, e *Engine, opts ir.ConversionOptions, n int) Output {
	t.Helper()
	out, rep := convertR43(t, id, e, opts)
	if rep.InputNodes != n || rep.OutputNodes != n || len(rep.FilteredNodes) != 0 || len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
		t.Errorf("got %d/%d nodes, filtered=%v warnings=%v %v", rep.OutputNodes, rep.InputNodes, rep.FilteredNodes, rep.Warnings, out.Meta.Warnings)
	}
	checkR40Strict(t, e, opts, "")
	return out
}

func TestR43DNSMain(t *testing.T) {
	for _, role := range []string{"direct", "block", "proxy"} {
		for _, tc := range []struct {
			kind, host, path string
			port             int
		}{
			{"https", "dns.example", "/custom-query", 8443},
			{"tls", "dot.example", "", 8853},
			{"tcp", "tcp.example", "", 5353},
			{"https", "2001:db8::53", "/dns-query", 4443},
		} {
			id := fmt.Sprintf("01-%s-%s-%d", role, tc.kind, tc.port)
			t.Run(id, func(t *testing.T) {
				detour := "local"
				controls := `,{"type":"direct","tag":"local","bind_interface":"lo0"}`
				switch role {
				case "block":
					controls = `,{"type":"block","tag":"local"}`
				case "proxy":
					detour = "Entry"
					controls = ""
				}
				fields := ""
				if tc.path != "" {
					fields = `,"path":"` + tc.path + `"`
				}
				src := fmt.Sprintf(`{"outbounds":[%s%s],"dns":{"servers":[{"type":%q,"tag":"m","server":%q,"server_port":%d,"detour":%q%s}],"final":"m"}}`, baseSB40, controls, tc.kind, tc.host, tc.port, detour, fields)
				inputR43(t, id, src, ir.TargetSingBox, true)
				opts := dnsOptions(ir.TargetSingBox)
				e := fidelityEngine(src)
				out, rep := convertR43(t, id, e, opts)
				var cfg struct {
					DNS struct {
						Final   string
						Servers []struct {
							Tag, Type, Server, Path, Detour string
							Port                            int    `json:"server_port"`
							Resolver                        string `json:"domain_resolver"`
						}
					}
					Route struct {
						Resolver struct{ Server string } `json:"default_domain_resolver"`
					}
					Outbounds []struct {
						Tag, Type, Server string
						Bind              string `json:"bind_interface"`
					}
				}
				if err := json.Unmarshal(out.Body, &cfg); err != nil {
					t.Fatal(err)
				}
				if rep.InputNodes != 1 || rep.OutputNodes != 1 || len(rep.FilteredNodes) > 0 {
					t.Errorf("unexpected node loss %v", rep.FilteredNodes)
				}
				dependent := role == "proxy"
				want := "dns-source-final"
				if dependent {
					want = "dns-bootstrap"
				}
				if cfg.DNS.Final != "dns-source-final" || cfg.Route.Resolver.Server != want || out.DNSPoolApproximated != dependent || (rep.DNSStatus == "dns_pool_approximated") != dependent {
					t.Errorf("final=%q default=%q approx=%v status=%s", cfg.DNS.Final, cfg.Route.Resolver.Server, out.DNSPoolApproximated, rep.DNSStatus)
				}
				matches := 0
				for _, s := range cfg.DNS.Servers {
					if s.Tag != cfg.DNS.Final {
						continue
					}
					resolver := "dns-bootstrap"
					if strings.Contains(tc.host, ":") {
						resolver = ""
					}
					if s.Type != tc.kind || s.Server != tc.host || s.Port != tc.port || s.Path != tc.path || s.Resolver != resolver || s.Detour == "" {
						t.Errorf("resolver transport changed: %+v", s)
					}
					for _, ob := range cfg.Outbounds {
						if ob.Tag != s.Detour {
							continue
						}
						if dependent && ob.Server == "entry.example" || !dependent && ob.Type == role && (role != "direct" || ob.Bind == "lo0") {
							matches++
						}
					}
				}
				if matches != 1 {
					t.Errorf("expected one bound resolver detour, got %d", matches)
				}
				for _, warnings := range [][]string{out.Meta.Warnings, rep.Warnings} {
					if dependent {
						if len(warnings) != 1 || !strings.Contains(warnings[0], "依赖代理") {
							t.Errorf("wrong proxy warning: %v", warnings)
						}
					} else if len(warnings) > 0 {
						t.Errorf("leaf is not proxy-dependent: %v", warnings)
					}
				}
				if dependent {
					checkR40Strict(t, e, opts, "dns_incompatible")
				} else {
					checkR40Strict(t, e, opts, "")
				}
			})
		}
	}
}
