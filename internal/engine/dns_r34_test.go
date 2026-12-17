package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestHostsOnlyDefaultDNSR34(t *testing.T) {
	const hosts = "hosts: {a.example: 192.0.2.1}"
	const only = r32Clash + "dns: {" + hosts + "}\n"
	const note = "仅含静态 hosts"
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		for _, strict := range []bool{false, true} {
			opts := dnsOptions(target)
			opts.StrictDNS = strict
			e := fidelityEngine(only)
			out, err := e.Convert(t.Context(), opts)
			diag, diagErr := e.Inspect(t.Context(), opts)
			if err != nil || diagErr != nil || !strings.Contains(string(out.Body), "\nhosts:\n") || !strings.Contains(string(out.Body), "a.example") ||
				!strings.Contains(string(out.Body), "enhanced-mode: fake-ip") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), note) ||
				!strings.Contains(string(diag.Body), note) || !strings.Contains(string(diag.Body), `"dnsStatus": "translated"`) {
				t.Errorf("%s strict=%t: expected hosts and default DNS notice, %v, %v, %v", target, strict, err, diagErr, out.Meta.Warnings)
			}
		}
		for _, src := range []string{r32Clash + "dns: {enable: true, " + hosts + "}\n", r32DNS + "  " + hosts + "\n"} {
			out, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(target))
			if err != nil || !strings.Contains(string(out.Body), "a.example") || strings.Contains(string(out.Body), "fake-ip-range") || strings.Contains(strings.Join(out.Meta.Warnings, " "), note) {
				t.Errorf("%s: unexpected defaults for explicit DNS settings: %v %v", target, err, out.Meta.Warnings)
			}
		}
		for _, list := range []bool{false, true} {
			opts := dnsOptions(target)
			opts.Preserve, opts.NodeListOnly = list, list
			if out, err := fidelityEngine(only).Convert(t.Context(), opts); err != nil || strings.Contains(strings.Join(out.Meta.Warnings, " "), note) {
				t.Errorf("%s: unexpected notice when DNS not preserved: %v", target, err)
			}
		}
	}
}

func TestSingBoxDNSZoneR34(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		for _, zone := range []string{"en0", "25en0", "25"} {
			host := "fe80::1%" + zone
			src := strings.Replace(r32SingDNS, `"type":"udp","server":"223.5.5.5"`, `"type":"tls","server":"`+host+`","server_port":8853`, 1)
			src = strings.TrimSuffix(src, ",") + "}}"
			verifyDNSR33(t, src, target, "translated")
			opts := dnsOptions(target)
			opts.StrictDNS = true
			out, err := fidelityEngine(src).Convert(t.Context(), opts)
			if err != nil || len(out.Meta.Warnings) != 0 || !strings.Contains(string(out.Body), "tls://[fe80::1%25"+zone+"]:8853") {
				t.Errorf("%s %s: lost zone, err %v, warnings %v", target, zone, err, out.Meta.Warnings)
				continue
			}
			dns := r32RenderedDNS(t, src, target)
			got, ok := parser.ParseDNSServerString(dns["nameserver"].([]any)[0].(string))
			if !ok || got.Host != host || got.Port != 8853 {
				t.Errorf("%s %s: wrong readback %+v", target, host, got)
			}
			if !strings.Contains(string(convertFixture(t, string(out.Body), ir.TargetSingBox, false)), `"server": "`+host+`"`) {
				t.Errorf("%s %s: zone changed on reimport", target, host)
			}
		}
	}
}

func TestEnhancedModeCaseR34(t *testing.T) {
	for _, mode := range []string{"Fake-IP", "FAKE-IP", "Fake-Ip", "Redir-Host"} {
		src := r32DNS + "  enhanced-mode: " + mode + "\n  use-hosts: true\n"
		fake := strings.EqualFold(mode, "fake-ip")
		if fake {
			src += "  fake-ip-range: 198.19.0.1/16\n  fake-ip-filter: ['*.home', 'special.example']\n"
		}
		for _, target := range []ir.Target{ir.TargetClashR, ir.TargetClash, ir.TargetStash} {
			opts := dnsOptions(target)
			opts.StrictDNS = true
			out, err := fidelityEngine(src).Convert(t.Context(), opts)
			if err != nil || len(out.Meta.Warnings) != 0 {
				t.Errorf("%s %s: warnings %v, err %v", target, mode, out.Meta.Warnings, err)
			}
			dns := r32RenderedDNS(t, src, target)
			if dns["enhanced-mode"] != mode || dns["use-hosts"] != true || fmt.Sprint(dns["nameserver"]) != "[223.5.5.5]" {
				t.Errorf("%s %s: changed native settings %v", target, mode, dns)
			}
			if fake && (dns["fake-ip-range"] != "198.19.0.1/16" || fmt.Sprint(dns["fake-ip-filter"]) != "[*.home special.example]") ||
				!fake && (dns["fake-ip-range"] != nil || dns["fake-ip-filter"] != nil) {
				t.Errorf("%s %s: wrong fake-ip settings %v", target, mode, dns)
			}
		}
	}
}
