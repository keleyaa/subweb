package parser

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR47DNSExpansionLimits(t *testing.T) {
	tooMany := strings.Repeat("a,", ir.MaxDNSPolicies) + "b"
	domains := strings.Repeat(`"x",`, ir.MaxDNSPolicies-1) + `"x"`
	servers := `{"dns":{"servers":[{"type":"udp","server":"192.0.2.1","tag":"s"}],"rules":[`
	for _, tc := range []struct {
		name, source string
		want         error
	}{
		{"rule count", servers + strings.Repeat(`{},`, ir.MaxDNSPolicies) + `{}]}}`, ir.ErrTooManyDNSPolicies},
		{"mixed arrays", servers + `{"server":"s","domain_suffix":[` + domains + `],"domain_keyword":["q"]}]}}`, ir.ErrTooManyDNSPolicies},
		{"across rules", servers + `{"server":"s","domain":[` + domains + `]},{"server":"s","domain_suffix":"z"}]}}`, ir.ErrTooManyDNSPolicies},
		{"scalar", servers + `{"server":"s","domain_keyword":"` + tooMany + `"}]}}`, ir.ErrTooManyDNSPolicies},
		{"both policies", "dns:\n  nameserver-policy:\n    ? '" + strings.TrimSuffix(tooMany, ",b") + "'\n    : 1.1.1.1\n  proxy-server-nameserver-policy: {z: 1.1.1.1}", ir.ErrTooManyDNSPolicies},
		{"both keys", "dns:\n  nameserver-policy:\n    ? '" + strings.TrimSuffix(tooMany, ",b") + "'\n    : 1.1.1.1\n    other: 192.0.2.1", ir.ErrTooManyDNSPolicies},
		{"proxy policy", "dns:\n  proxy-server-nameserver-policy:\n    ? '" + tooMany + "'\n    : 1.1.1.1", ir.ErrTooManyDNSPolicies},
		{"fake ip list", "dns:\n  fake-ip-filter: [" + strings.Repeat("a, ", ir.MaxDNSFakeIPFilters) + "b]", ir.ErrTooManyDNSFilters},
		{"fake ip scalar", "dns:\n  fake-ip-filter: '" + strings.Repeat("a,", ir.MaxDNSFakeIPFilters) + "b'", ir.ErrTooManyDNSFilters},
		{"fake IP group", "dns:\n  enhanced-mode: fake-ip\n  fake-ip-filter: ['geosite:" + strings.Repeat("cn,", ir.MaxDNSFakeIPFilters) + "cn']", ir.ErrTooManyDNSFilters},
		{"top hosts", "hosts: {example: '" + strings.Repeat("192.0.2.1,", ir.MaxDNSHostEntries) + "192.0.2.2'}", ir.ErrTooManyDNSHosts},
		{"nested hosts", "dns:\n  hosts: {example: '" + strings.Repeat("192.0.2.1,", ir.MaxDNSHostEntries-1) + "192.0.2.2'}\nhosts: {other: 192.0.2.1}", ir.ErrTooManyDNSHosts},
		{"predefined", `{"dns":{"servers":[{"type":"hosts","predefined":{"x":[` + strings.Repeat(`"192.0.2.1",`, ir.MaxDNSHostEntries) + `"192.0.2.2"]}}]}}`, ir.ErrTooManyDNSHosts},
		{"resolver fanout", "dns:\n  nameserver-policy:\n    ? '" + strings.TrimSuffix(tooMany, ",b") + "'\n    : [1.1.1.1, 1.1.1.2, 1.1.1.3, 1.1.1.4, 1.1.1.5]", ir.ErrTooManyDNSTargets},
		{"resolver bytes", "dns:\n  nameserver-policy:\n    ? '" + strings.TrimSuffix(tooMany, ",b") + "'\n    : https://resolver.example/" + strings.Repeat("x", ir.MaxDNSPolicyBytes/ir.MaxDNSPolicies), ir.ErrDNSPolicyBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParseSubscription([]byte(tc.source), ir.SourceMeta{})
			if !errors.Is(err, tc.want) || p.DNS.HasSourceDNS || len(p.Nodes) != 0 {
				t.Fatalf("partial=%t err=%v, want %v", p.DNS.HasSourceDNS, err, tc.want)
			}
		})
	}
}

func TestR47DNSHostAndFilterBoundary(t *testing.T) {
	source := fmt.Sprintf("dns:\n  fake-ip-filter: [%sb]\nhosts: {example: '%s192.0.2.2'}", strings.Repeat("a, ", ir.MaxDNSFakeIPFilters-1), strings.Repeat("192.0.2.1,", ir.MaxDNSHostEntries-1))
	p, err := ParseSubscription([]byte(source), ir.SourceMeta{})
	if err != nil || len(p.DNS.FakeIPFilter) != ir.MaxDNSFakeIPFilters || strings.Count(p.DNS.Hosts["example"], ",")+1 != ir.MaxDNSHostEntries {
		t.Fatalf("host/filter boundary: %v", err)
	}
}

func TestR47SingBoxRuleScope(t *testing.T) {
	rules := strings.Repeat(`{},`, ir.MaxDNSPolicies) + `{}`
	p, err := ParseSubscription([]byte(`{"route":{"rules":[`+rules+`]},"dns":{"servers":[{"type":"udp","tag":"u","server":"192.0.2.53"}],"rules":[{"server":"u","domain":"a.example"}]}}`), ir.SourceMeta{})
	if err != nil || len(p.DNS.Policies) != 1 {
		t.Fatalf("unrelated route rules consumed the DNS budget: %v", err)
	}
	_, err = ParseSubscription([]byte(`{"d\u006es":{"rul\u0065s":[`+rules+`]}}`), ir.SourceMeta{})
	if !errors.Is(err, ir.ErrTooManyDNSPolicies) {
		t.Errorf("escaped DNS keys: %v", err)
	}
}
