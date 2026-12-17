package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const base44 = `proxies:
  - {name: Entry, type: trojan, server: entry.example, port: 443, password: example}
`
const direct44 = `  - {name: local, type: direct, interface-name: lo0}
`

type resolverConfig44 struct {
	Route struct {
		Default struct{ Server string } `json:"default_domain_resolver"`
	}
	DNS struct {
		Final   string
		Servers []struct {
			Type, Tag, Server, Detour, Path string
			Resolver                        any `json:"domain_resolver"`
		}
	}
	Outbounds []struct {
		Type, Tag, Server string
		Bind              string `json:"bind_interface"`
		Resolver          string `json:"domain_resolver"`
	}
}

func resolver44(t *testing.T, out Output) resolverConfig44 {
	t.Helper()
	var cfg resolverConfig44
	if err := json.Unmarshal(out.Body, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func assertResolver44(t *testing.T, cfg resolverConfig44, tag, host, bind string) {
	t.Helper()
	found := 0
	for _, s := range cfg.DNS.Servers {
		if s.Tag != tag {
			continue
		}
		if s.Server != host || s.Detour == "" {
			t.Errorf("wrong resolver %v", s)
		}
		if host == "dns.example" && (s.Type != "https" || s.Path != "/dns-query" || s.Resolver != "dns-bootstrap") {
			t.Errorf("bad DoH bootstrap %v", s)
		}
		for _, ob := range cfg.Outbounds {
			if ob.Tag == s.Detour && ob.Type == "direct" && ob.Bind == bind {
				found++
			}
		}
	}
	if found != 1 {
		t.Errorf("resolver %q not bound exactly once to %s", tag, bind)
	}
}

func TestR44MainResolver(t *testing.T) {
	for i, host := range []string{"192.0.2.53", "dns.example", "223.5.5.5", "2001:db8::53"} {
		addr := host
		if host == "dns.example" {
			addr = "https://dns.example/dns-query"
		}
		if strings.Contains(host, ":") {
			addr = "[" + host + "]"
		}
		for _, proxy := range []bool{false, true} {
			id := fmt.Sprintf("03-%d-%t", i, proxy)
			t.Run(id, func(t *testing.T) {
				controls, tag := direct44, "local"
				if proxy {
					controls, tag = "", "Entry"
				}
				src := base44 + controls + "dns:\n  enable: true\n  nameserver: ['" + addr + "#" + tag + "']\n"
				input44(t, id, src, ir.TargetClash, true)
				opts := dnsOptions(ir.TargetSingBox)
				e := fidelityEngine(src)
				if proxy {
					out, rep := convert44(t, id, e, opts)
					if resolver44(t, out).Route.Default.Server != "dns-bootstrap" || !out.DNSPoolApproximated || !strings.Contains(strings.Join(rep.Warnings, " "), "依赖代理") {
						t.Errorf("missing cycle guard: %v", rep.Warnings)
					}
					checkR40Strict(t, e, opts, "dns_incompatible")
					return
				}
				out := intact44(t, id, e, opts, 1)
				cfg := resolver44(t, out)
				if cfg.Route.Default.Server != cfg.DNS.Final || out.DNSPoolApproximated {
					t.Errorf("route=%q final=%q", cfg.Route.Default.Server, cfg.DNS.Final)
				}
				assertResolver44(t, cfg, cfg.Route.Default.Server, host, "lo0")
			})
		}
	}
}

func TestR44ProxyResolver(t *testing.T) {
	for _, policy := range []bool{false, true} {
		for i, ref := range []string{"local", "global", "Entry"} {
			for j, host := range []string{"192.0.2.1", "dns.example"} {
				id := fmt.Sprintf("04-%t-%d-%d", policy, i, j)
				t.Run(id, func(t *testing.T) {
					addr := host
					if j == 1 {
						addr = "https://dns.example/dns-query"
					}
					controls := strings.Replace(direct44, "local", ref, 1)
					if ref == "Entry" {
						controls = ""
					}
					src := base44 + controls + "dns:\n  enable: true\n  nameserver: [223.5.5.5]\n  proxy-server-nameserver: "
					want := "dns-proxy"
					if policy {
						src += "[119.29.29.29]\n  proxy-server-nameserver-policy:\n    entry.example: "
						want = "dns-proxy-policy-0"
					}
					src += "['" + addr + "#" + ref + "']\n"
					input44(t, id, src, ir.TargetClash, true)
					e, opts := fidelityEngine(src), dnsOptions(ir.TargetSingBox)
					if ref == "Entry" {
						_, err := e.Convert(t.Context(), opts)
						checkR40Error(t, err, 422, "dns_incompatible")
						checkR40Strict(t, e, opts, "dns_incompatible")
						return
					}
					out := intact44(t, id, e, opts, 1)
					cfg := resolver44(t, out)
					if cfg.Route.Default.Server != "dns-direct" {
						t.Errorf("proxy DNS overrode the global default %q", cfg.Route.Default.Server)
					}
					assertResolver44(t, cfg, want, host, "lo0")
					found := false
					for _, ob := range cfg.Outbounds {
						if ob.Server == "entry.example" && ob.Resolver == want {
							found = true
						}
					}
					if !found {
						t.Errorf("expected %q on proxy", want)
					}
				})
			}
		}
	}
}
