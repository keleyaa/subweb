package parser

import (
	"slices"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR47MihomoPolicyKeys(t *testing.T) {
	for _, tc := range []struct {
		key  string
		want []string
	}{
		{"+.example,RULE-SET:missing", []string{"domain:RULE-SET:missing", "domain_suffix:example"}},
		{"+.example,GEOSITE:cn", []string{"domain:GEOSITE:cn", "domain_suffix:example"}},
		{"+.example,Rule-Set:missing", []string{"domain:Rule-Set:missing", "domain_suffix:example"}},
		{"+.example,rule-set:missing", []string{"domain_suffix:example", "rule_set:missing"}},
		{"+.example,rule-set:missing,RULE-SET:literal", []string{"domain:RULE-SET:literal", "domain_suffix:example", "rule_set:missing"}},
		{"+.example,geosite:cn,rule-set:cn,ordinary", []string{"domain:ordinary", "domain_suffix:example", "geosite:cn", "rule_set:cn"}},
		{"rule-set:geosite-cn,rule-set:geosite-openai", []string{"rule_set:geosite-cn", "rule_set:rule-set"}},
		{"rule-set:geosite-cn,geosite-openai", []string{"rule_set:geosite-openai", "rule_set:geosite-cn"}},
		{"rule-set:geosite-cn:trailing", []string{"rule_set:geosite-cn:trailing"}},
		{"rule-set:geosite-cn,x:ignored,y", []string{"rule_set:geosite-cn", "rule_set:x"}},
		{"Rule-Set:missing", []string{"rule_set:missing"}},
		{"GeoSite:cn,abc.def,us:ignored,other", []string{"geosite:abc.def", "geosite:cn", "geosite:us"}},
		{"geosite:cn:trailing", []string{"geosite:cn:trailing"}},
		{"x,geosite:cn:tail,rule-set:abc:tail,y", []string{"domain:x", "domain:y", "geosite:cn:tail", "rule_set:abc:tail"}},
		{"full:foo,*.abc,.x,domain:xyz,keyword:word,*bar*", []string{"domain:foo", "domain_suffix:abc", "domain_suffix:xyz", "domain_suffix:x", "domain_keyword:word", "domain_keyword:bar"}},
		{"geosite:cn,!,@empty,!@tag", []string{"geosite:cn"}},
		{"rule-set:,cn,", []string{"rule_set:cn"}},
	} {
		t.Run(tc.key, func(t *testing.T) {
			raw := map[string]any{tc.key: []any{"192.0.2.53", "192.0.2.53"}}
			d, err := parseMihomoDNS(t.Context(), map[string]any{"nameserver-policy": raw, "proxy-server-nameserver-policy": raw}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, policies := range [][]ir.DNSPolicyRule{d.Policies, d.ProxyPolicies} {
				var got []string
				for _, p := range policies {
					if len(p.Servers) != 1 || p.Servers[0].Host != "192.0.2.53" {
						t.Fatal("resolver deduplication changed")
					}
					got = append(got, p.MatchType+":"+p.Pattern)
				}
				if !slices.Equal(got, tc.want) {
					t.Fatalf("got %v want %v", got, tc.want)
				}
			}
		})
	}
}
