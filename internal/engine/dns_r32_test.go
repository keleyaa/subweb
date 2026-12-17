package engine

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

const r32DNS = r32Clash + "dns:\n  enable: true\n  nameserver: [223.5.5.5]\n"
const r32SingDNS = `{"outbounds":[{"type":"trojan","tag":"A","server":"ok.example","server_port":443,"password":"test","tls":{"enabled":true}}],"dns":{"servers":[{"tag":"base","type":"udp","server":"223.5.5.5"}],"final":"base",`

func checkR32DNSLoss(t *testing.T, src string, target ir.Target, detail, status string) {
	t.Helper()
	e := fidelityEngine(src)
	opts := dnsOptions(target)
	out, err := e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(strings.Join(out.Meta.Warnings, " "), detail) {
		t.Errorf("%s %q conversion %v warnings %v", target, detail, err, out.Meta.Warnings)
	}
	diag, err := e.Inspect(t.Context(), opts)
	var got struct {
		DNSStatus string `json:"dnsStatus"`
	}
	if err != nil || json.Unmarshal(diag.Body, &got) != nil || got.DNSStatus != status || !strings.Contains(string(diag.Body), detail) {
		t.Errorf("%s %q inspect %v status %s", target, detail, err, got.DNSStatus)
	}
	opts.StrictDNS = true
	for _, run := range []func() error{func() error { _, err := e.Convert(t.Context(), opts); return err }, func() error { _, err := e.Inspect(t.Context(), opts); return err }} {
		var ce Error
		if err := run(); !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" {
			t.Errorf("%s strict %q: %v", target, detail, err)
		}
	}
}

func r32RenderedDNS(t *testing.T, src string, target ir.Target) map[string]any {
	t.Helper()
	out, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(target))
	var doc struct {
		DNS map[string]any `yaml:"dns"`
	}
	if err != nil || yaml.Unmarshal(out.Body, &doc) != nil || doc.DNS == nil {
		t.Fatalf("%s %v missing DNS", target, err)
	}
	return doc.DNS
}

func TestR32DNSRoutingAndFamily(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		for _, v := range []string{"ipv6_only", "ipv4_only", "prefer_ipv4", "prefer_ipv6", "unknown"} {
			src := r32SingDNS + `"strategy":"` + v + `"}}`
			if v == "unknown" || strings.HasPrefix(v, "prefer_") {
				checkR32DNSLoss(t, src, target, "strategy", "dns_pool_approximated")
			}
			if v != "unknown" && r32RenderedDNS(t, src, target)["ipv6"] != (v != "ipv4_only") {
				t.Errorf("%s incorrect %s", target, v)
			}
		}
		if target != ir.TargetClashR {
			checkR32DNSLoss(t, r32SingDNS+`"rules":[{"domain_keyword":"test","server":"base","action":"route"}]}}`, target, "分流策略", "dns_policy_dropped")
			for _, block := range []string{"  enable: false\n", "  nameserver: []\n", "  enable: false\n  nameserver: []\n"} {
				e := fidelityEngine(r32Clash + "dns:\n" + block)
				opts := dnsOptions(target)
				out, err := e.Convert(t.Context(), opts)
				w := strings.Join(out.Meta.Warnings, " ")
				if err != nil || !strings.Contains(w, "dns.enable") || strings.Contains(block, "nameserver") != strings.Contains(w, "空的 nameserver") {
					t.Errorf("%s %q warnings %q %v", target, block, w, err)
				}
			}
		}
	}
	mh := r32DNS + "  ipv6: true\n  fallback: [1.1.1.1]\n"
	dns := r32RenderedDNS(t, mh, ir.TargetClashR)
	if dns["ipv6"] != true || !reflect.DeepEqual(dns["nameserver"], []any{"223.5.5.5"}) || !reflect.DeepEqual(dns["fallback"], []any{"1.1.1.1"}) {
		t.Errorf("ClashR %v", dns)
	}
	dns = r32RenderedDNS(t, "[General]\ndns-server = 223.5.5.5, 2400:3200::1\nencrypted-dns-server = https://1.1.1.1/dns-query\n"+r32Surge, ir.TargetClash)
	want := []any{"223.5.5.5#DIRECT", "[2400:3200::1]#DIRECT"}
	policies, _ := dns["nameserver-policy"].(map[string]any)
	if dns["respect-rules"] != true || !reflect.DeepEqual(dns["proxy-server-nameserver"], want) || !reflect.DeepEqual(policies["+.cn"], want) || !reflect.DeepEqual(policies["+.local"], want) {
		t.Errorf("Surge %v", dns)
	}
}

func TestR32DNSFakeIPAndStrategy(t *testing.T) {
	const fake = r32DNS + "  enhanced-mode: fake-ip\n  fake-ip-range: 198.18.0.1/16\n  fake-ip-filter: ['*.lan', '+.local', example.com]\n"
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX} {
		status := "dns_pool_approximated"
		if target == ir.TargetSurge4 || target == ir.TargetSurfboard {
			status = "dns_resolver_replaced"
		}
		checkR32DNSLoss(t, fake, target, "fake-ip", status)
		checkR32DNSLoss(t, r32SingDNS+`"strategy":"ipv6_only"}}`, target, "strategy", status)
	}
	checkR32DNSLoss(t, strings.Replace(fake, "*.lan", "geosite:cn", 1), ir.TargetSingBox, "fake-ip", "dns_pool_approximated")
	checkR32DNSLoss(t, strings.Replace(fake, "198.18.0.1/16", "198.18.0.1/32", 1), ir.TargetSingBox, "fake-ip", "dns_pool_approximated")
	checkR32DNSLoss(t, r32SingDNS+`"strategy":"invalid"}}`, ir.TargetSingBox, "strategy", "dns_pool_approximated")
	opts := dnsOptions(ir.TargetSingBox)
	opts.StrictDNS = true
	out, err := fidelityEngine(fake).Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`"type": "fakeip"`, `"inet4_range": "198.18.0.0/16"`, `"server": "dns-fakeip"`, `"query_type"`, `"invert": true`, `"example.com"`, `"local"`, `"domain_regex"`} {
		if !strings.Contains(string(out.Body), part) {
			t.Errorf("missing %s", part)
		}
	}
	if got := r32RenderedDNS(t, r32DNS+"  ipv6: false\n", ir.TargetSingBox)["strategy"]; got != "ipv4_only" {
		t.Errorf("strategy %v", got)
	}
	for _, v := range []string{"ipv4_only", "ipv6_only", "prefer_ipv4", "prefer_ipv6"} {
		if got := r32RenderedDNS(t, r32SingDNS+`"strategy":"`+v+`"}}`, ir.TargetSingBox)["strategy"]; got != v {
			t.Errorf("strategy %v", got)
		}
	}
}
