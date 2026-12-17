package engine

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func r36DoH3(scheme string) string {
	return "[General]\ndns-server = 223.5.5.5\ndoh3-server = " + scheme + "://dns.google/dns-query\n" + r32Surge + "[Proxy Group]\nSEL = select, usable\n[Rule]\nFINAL, SEL\n"
}

func TestDoH3ServerR36(t *testing.T) {
	for _, scheme := range []string{"https", "h3"} {
		src := r36DoH3(scheme)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetSurge6, ir.TargetLoon} {
			verifyDNSR33(t, src, target, "translated")
			if target == ir.TargetSurge6 || target == ir.TargetLoon {
				if body := string(convertFixture(t, src, target, false)); !strings.Contains(body, "h3://dns.google/dns-query") {
					t.Errorf("%s: lost %s HTTP/3", target, scheme)
				}
			}
		}
		checkR32DNSLoss(t, src, ir.TargetClashR, "HTTP/3", "dns_group_approximated")
		checkR32DNSLoss(t, src, ir.TargetQuanX, "HTTP/3", "dns_pool_approximated")
	}
	src := strings.Replace(r36DoH3("https"), "doh3-server", "doh-server", 1)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetSurge6, ir.TargetLoon} {
		body := string(convertFixture(t, src, target, false))
		if !strings.Contains(body, "dns.google") || strings.Contains(body, "h3=true") || strings.Contains(body, "h3://") || strings.Contains(body, `"type": "h3"`) {
			t.Errorf("%s: changed ordinary DoH", target)
		}
	}
}

const r36Disabled = r32Clash + "dns:\n  enable: false\n  enhanced-mode: fake-ip\n  fake-ip-range: 198.18.0.1/16\n  nameserver: ['https://dns.google/dns-query']\n"
const r36Policy = "  nameserver-policy: {'+.private.example': ['https://policy.example/dns-query']}\n  default-nameserver: [192.0.2.20]\n"

func TestDisabledMihomoDNSR36(t *testing.T) {
	for _, src := range []string{r36Disabled, r36Disabled + r36Policy, strings.Replace(r36Disabled, "false", "'off'", 1), r32Clash + "dns: {enable: false, direct-nameserver: [192.0.2.20]}\n"} {
		checkR32DNSLoss(t, src, ir.TargetSingBox, "dns.enable", "dns_resolver_replaced")
		out, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(ir.TargetSingBox))
		if err != nil || !out.DNSPoolApproximated || !strings.Contains(string(out.Body), "dns.alidns.com") {
			t.Errorf("expected default resolvers and pool warning: %v, %v", out.Meta.Warnings, err)
		}
		for _, inactive := range []string{"fakeip", "dns.google", "dns-policy", "private.example", "policy.example", "192.0.2.20"} {
			if strings.Contains(string(out.Body), inactive) {
				t.Errorf("disabled source activated %s", inactive)
			}
		}
	}
	for _, src := range []string{strings.Replace(r36Disabled, "false", "true", 1), strings.Replace(r36Disabled, "  enable: false\n", "", 1)} {
		verifyDNSR33(t, src, ir.TargetSingBox, "translated")
		body := string(convertFixture(t, src, ir.TargetSingBox, false))
		if strings.Count(body, "dns-fakeip") != 2 || !strings.Contains(body, "198.18.0.0/16") || !strings.Contains(body, "dns.google") {
			t.Error("lost active fake-ip server or rule")
		}
	}
	verifyDNSR33(t, r36Disabled, ir.TargetClash, "translated", "dns.enable")
	hosts := r36Disabled + "hosts: {static.example: 192.0.2.42}\n"
	if body := string(convertFixture(t, hosts, ir.TargetSingBox, false)); !strings.Contains(body, "static.example") || !strings.Contains(body, "192.0.2.42") || strings.Contains(body, "fakeip") {
		t.Error("explicitly disabled resolver pool must not discard top-level hosts")
	}
	for _, list := range []bool{false, true} {
		opts := dnsOptions(ir.TargetSingBox)
		opts.StrictDNS, opts.Preserve, opts.NodeListOnly = true, list, list
		out, err := fidelityEngine(r36Disabled).Convert(t.Context(), opts)
		if err != nil || out.DNSPoolApproximated || strings.Contains(strings.Join(out.Meta.Warnings, " "), "dns.enable") {
			t.Errorf("inactive preservation: %v, %v", err, out.Meta.Warnings)
		}
	}
	e, opts := r32Policy(r36Disabled, "custom_proxy_group=Proxy`select`.*\nruleset=REJECT,[]FINAL\n", ir.TargetSingBox)
	out, err := e.Convert(t.Context(), opts)
	if err != nil || strings.Contains(string(out.Body), "dns-remote") || !strings.Contains(string(out.Body), `"action": "reject"`) {
		t.Errorf("all-reject DNS protection: %v", err)
	}
}
