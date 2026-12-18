package parser

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR48MihomoPolicyKeys(t *testing.T) {
	for _, tc := range []struct {
		key     string
		want    []string
		invalid int
	}{
		{"a.com, b.com,c.com", []string{"domain:a.com", "domain:c.com"}, 1},
		{"a.com,rule-set:cn ,b.com", []string{"domain:a.com", "domain:b.com"}, 1},
		{"+.example, rule-set:missing", []string{"domain_suffix:example"}, 1},
		{" rule-set:geosite-cn", nil, 1},
		{"geosite:cn, private", []string{"geosite:cn"}, 1},
		{"Rule-Set:cn, private", []string{"rule_set:cn"}, 1},
		{"geosite: cn,private ", nil, 2},
		{"+.example,geosite:cn,other", []string{"domain:other", "domain_suffix:example", "geosite:cn"}, 0},
		{"+.example,GEOSITE:cn,RULE-SET:cn", []string{"domain:RULE-SET:cn", "domain:GEOSITE:cn", "domain_suffix:example"}, 0},
		{"+.", nil, 1},
		{"geosite:", nil, 1},
		{"rule-set:,cn,", []string{"rule_set:cn"}, 2},
		{"a,,b,", []string{"domain:a", "domain:b"}, 2},
		{"domain:,FULL:,keyword:,domain: example,keyword:\tword", nil, 5},
		{"bad.*wild,*.ok,bad..name,host.,*bar*,not.+.ok", []string{"domain_suffix:ok"}, 5},
		{"keyword:bar,full:a.com,domain:ok", []string{"domain:a.com", "domain_suffix:ok", "domain_keyword:bar"}, 0},
	} {
		t.Run(tc.key, func(t *testing.T) {
			raw := map[string]any{tc.key: "192.0.2.53"}
			d, err := parseMihomoDNS(t.Context(), map[string]any{"nameserver-policy": raw, "proxy-server-nameserver-policy": raw}, nil, nil)
			if err != nil || d.InvalidPolicyNames != 2*tc.invalid {
				t.Errorf("invalid=%d want %d, err=%v", d.InvalidPolicyNames, 2*tc.invalid, err)
			}
			for _, rules := range [][]ir.DNSPolicyRule{d.Policies, d.ProxyPolicies} {
				var got []string
				for _, p := range rules {
					got = append(got, p.MatchType+":"+p.Pattern)
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("matches=%v want %v", got, tc.want)
				}
			}
		})
	}
}

func TestR48InvalidPatternsConsumeBudget(t *testing.T) {
	// Empty entries still consume the shared limit across both maps.
	src := "dns:\n  nameserver-policy:\n    ? '" + strings.Repeat(",", ir.MaxDNSPolicies-1) + "'\n    : 192.0.2.51\n  proxy-server-nameserver-policy: {ok: 192.0.2.52}"
	if _, err := ParseSubscription([]byte(src), ir.SourceMeta{}); !errors.Is(err, ir.ErrTooManyDNSPolicies) {
		t.Fatalf("invalid entries bypassed policy budget: %v", err)
	}
}
