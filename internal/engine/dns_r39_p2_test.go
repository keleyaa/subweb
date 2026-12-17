package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR39ProxyScopedResolver(t *testing.T) {
	source := proxyR38 + "  nameserver-policy: {'+.corp.example': [https://dns.corp.example/dns-query]}\n" + proxyPolicyR38
	opts := dnsOptions(ir.TargetSingBox)
	e := fidelityEngine(source)
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	dumpR39(t, "04-scoped", opts.Target, out, diag)
	var doc struct {
		Route struct {
			Resolver struct{ Server string } `json:"default_domain_resolver"`
			RuleSets []struct {
				DownloadDetour string `json:"download_detour"`
			} `json:"rule_set"`
		} `json:"route"`
		Outbounds []struct {
			Tag, Server string
			Resolver    string `json:"domain_resolver"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Route.Resolver.Server != "dns-direct" {
		t.Errorf("global resolver %q", doc.Route.Resolver.Server)
	}
	if len(doc.Route.RuleSets) == 0 {
		t.Error("missing downloaded rule-set")
	}
	for _, rs := range doc.Route.RuleSets {
		if rs.DownloadDetour != "direct" {
			t.Errorf("rule-set download detour %q", rs.DownloadDetour)
		}
	}
	for _, ob := range doc.Outbounds {
		if ob.Server == "" {
			continue
		}
		want := "dns-proxy"
		if ob.Server == "ok.example" {
			want = "dns-proxy-policy-0"
		}
		if ob.Resolver != want {
			t.Errorf("%s resolver %q want %q", ob.Tag, ob.Resolver, want)
		}
	}
	if !out.DNSPoolApproximated || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "nameserver-policy") {
		t.Errorf("unreported direct policy loss %v", out.Meta.Warnings)
	}
	opts.StrictDNS = true
	_, err = e.Convert(t.Context(), opts)
	var ce Error
	if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" {
		t.Errorf("strict=%v", err)
	}
}

func TestR39ImplicitFallback(t *testing.T) {
	implicit := strings.TrimSuffix(fallbackR38, "  fallback-filter: ")
	explicit := fallbackR38 + "{geoip: true, geoip-code: CN}\n"
	opts := dnsOptions(ir.TargetSingBox)
	e := fidelityEngine(implicit)
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	dumpR39(t, "05-implicit", opts.Target, out, diag)
	explicitOut, err := fidelityEngine(explicit).Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if string(out.Body) != string(explicitOut.Body) {
		t.Error("default and explicit CN conversion differ")
	}
	if !out.DNSPoolApproximated || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "fallback-filter") {
		t.Errorf("default filter loss absent: %v", out.Meta.Warnings)
	}
	opts.StrictDNS = true
	_, err = e.Convert(t.Context(), opts)
	var ce Error
	if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" {
		t.Errorf("strict=%v", err)
	}
}

func TestR39ImplicitProxyResolver(t *testing.T) {
	source := r32Clash + "dns:\n  enable: true\n  nameserver: [https://doh.pub/dns-query]\n"
	opts := dnsOptions(ir.TargetSingBox)
	e := fidelityEngine(source)
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	dumpR39(t, "06-implicit", opts.Target, out, diag)
	var doc struct {
		Route struct {
			Resolver struct{ Server string } `json:"default_domain_resolver"`
		} `json:"route"`
		DNS struct {
			Servers []struct {
				Tag, Server string
				Resolver    string `json:"domain_resolver"`
			} `json:"servers"`
			Rules []struct {
				Domain []string
				Server string
			} `json:"rules"`
		} `json:"dns"`
		Outbounds []struct {
			Server   string
			Resolver string `json:"domain_resolver"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Route.Resolver.Server != "dns-direct" {
		t.Errorf("global resolver=%q", doc.Route.Resolver.Server)
	}
	var found bool
	for _, r := range doc.DNS.Rules {
		for _, h := range r.Domain {
			if h == "ok.example" {
				found = true
				if r.Server != "dns-direct" {
					t.Errorf("host resolver=%q", r.Server)
				}
			}
		}
	}
	if !found {
		t.Error("missing host rule")
	}
	for _, ob := range doc.Outbounds {
		if ob.Server == "ok.example" && ob.Resolver == "dns-bootstrap" {
			t.Error("proxy outbound uses bootstrap")
		}
	}
	for _, srv := range doc.DNS.Servers {
		if srv.Tag == "dns-direct" && srv.Server == "doh.pub" && srv.Resolver != "dns-bootstrap" {
			t.Errorf("DoH host bootstrap=%q", srv.Resolver)
		}
	}
	opts.StrictDNS = true
	if _, err = e.Convert(t.Context(), opts); err != nil {
		t.Fatalf("strict=%v", err)
	}
}

func TestR39ImplicitRemoteProxyResolver(t *testing.T) {
	source := r32Clash + "dns:\n  enable: true\n  nameserver: [https://dns.google/dns-query]\n"
	opts := dnsOptions(ir.TargetSingBox)
	e := fidelityEngine(source)
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	dumpR39(t, "06-remote", opts.Target, out, diag)
	if out.DNSPoolApproximated || !strings.Contains(string(out.Body), `"server": "dns-source-main"`) || !strings.Contains(string(out.Body), `"tag": "dns-source-main"`) {
		t.Errorf("missing direct copy of main resolver %v", out.Meta.Warnings)
	}
	opts.StrictDNS = true
	if _, err = e.Convert(t.Context(), opts); err != nil {
		t.Errorf("strict=%v", err)
	}
}

func TestR39DependentMainResolverWarning(t *testing.T) {
	source := r32Clash + "dns:\n  enable: true\n  nameserver: ['https://dns.google/dns-query#usable']\n"
	opts := dnsOptions(ir.TargetSingBox)
	e := fidelityEngine(source)
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	dumpR39(t, "06-dependent", opts.Target, out, diag)
	if !out.DNSPoolApproximated || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "代理域名") {
		t.Errorf("missing bootstrap fallback warning %v", out.Meta.Warnings)
	}
	opts.StrictDNS = true
	_, err = e.Convert(t.Context(), opts)
	var ce Error
	if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" {
		t.Errorf("strict=%v", err)
	}
}

func TestR39RemoteMainWithProxyDNS(t *testing.T) {
	e := fidelityEngine(strings.Replace(proxyR38, "[223.5.5.5]", "[https://1.1.1.1/dns-query]", 1))
	o := dnsOptions(ir.TargetSingBox)
	out, err := e.Convert(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	dumpR39(t, "04-main-remote", o.Target, out, diag)
	var doc struct {
		Route struct {
			Resolver struct{ Server string } `json:"default_domain_resolver"`
		} `json:"route"`
		DNS struct {
			Servers []struct{ Tag, Server, Detour string }
		} `json:"dns"`
		Outbounds []struct {
			Server   string
			Resolver string `json:"domain_resolver"`
		}
	}
	if err := json.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range doc.DNS.Servers {
		if s.Tag == doc.Route.Resolver.Server && s.Server == "1.1.1.1" && (s.Detour == "" || s.Detour == "direct") {
			found = true
		}
	}
	if !found {
		t.Errorf("default resolver must use independent main DNS, got %q", doc.Route.Resolver.Server)
	}
	for _, ob := range doc.Outbounds {
		if ob.Server != "" && ob.Resolver != "dns-proxy" {
			t.Errorf("wrong proxy resolver %q", ob.Resolver)
		}
	}
}

func TestR39MixedMainDNS(t *testing.T) {
	e := fidelityEngine(r32Clash + "dns:\n  enable: true\n  nameserver: [https://dns.google/dns-query, https://doh.pub/dns-query]\n")
	o := dnsOptions(ir.TargetSingBox)
	out, err := e.Convert(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	dumpR39(t, "06-main-mixed", o.Target, out, diag)
	if !out.DNSPoolApproximated || !strings.Contains(string(diag.Body), "dns_pool_approximated") {
		t.Errorf("mixed resolver pool silently reduced: %v", out.Meta.Warnings)
	}
	o.StrictDNS = true
	_, err = e.Convert(t.Context(), o)
	var ce Error
	if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" {
		t.Errorf("strict=%v", err)
	}
}
