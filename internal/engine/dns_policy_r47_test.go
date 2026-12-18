package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR47SingBoxMihomoPolicyKeys(t *testing.T) {
	for _, tc := range []struct {
		key         string
		ruleSetMode bool
		want        []string
		drop        bool
	}{
		{"+.example,RULE-SET:missing", false, []string{"domain:RULE-SET:missing", "domain_suffix:example"}, false},
		{"+.example,GEOSITE:cn", true, []string{"domain:GEOSITE:cn", "domain_suffix:example"}, false},
		{"+.example,rule-set:missing", true, []string{"domain_suffix:example"}, true},
		{"+.example,rule-set:missing,RULE-SET:literal", true, []string{"domain:RULE-SET:literal", "domain_suffix:example"}, true},
		{"+.example,geosite:cn,rule-set:geosite-openai,host", true, []string{"domain:host", "domain_suffix:example", "rule_set:geosite-cn", "rule_set:geosite-openai"}, false},
		{"rule-set:geosite-cn,rule-set:geosite-openai", true, []string{"rule_set:geosite-cn"}, true},
		{"rule-set:geosite-cn,geosite-openai", true, []string{"rule_set:geosite-openai", "rule_set:geosite-cn"}, false},
		{"rule-set:geosite-cn:trailing", true, nil, true},
		{"rule-set:geosite-cn,x:ignored,y", true, []string{"rule_set:geosite-cn"}, true},
		{"Rule-Set:missing", true, nil, true},
		{"GEOSITE:cn,openai:ignored,x", true, []string{"rule_set:geosite-openai", "rule_set:geosite-cn"}, false},
		{"geosite:cn,!@x", true, []string{"rule_set:geosite-cn"}, true},
		{"a,rule-set:", true, []string{"domain:a"}, true},
	} {
		t.Run(tc.key, func(t *testing.T) {
			src := r32Clash + "dns:\n  enable: true\n  nameserver: [223.5.5.5]\n  nameserver-policy: {'" + tc.key + "': 192.0.2.51}\n"
			opts := dnsOptions(ir.TargetSingBox)
			opts.RuleSetMode = tc.ruleSetMode
			e := dnsFixtureEngine(src)
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct {
				DNS struct {
					Rules []struct {
						Server  string
						Domain  []string
						Suffix  []string `json:"domain_suffix"`
						RuleSet []string `json:"rule_set"`
					}
				}
			}
			if err := json.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range cfg.DNS.Rules {
				if !strings.HasPrefix(r.Server, "dns-policy-") {
					continue
				}
				for _, s := range r.Domain {
					got = append(got, "domain:"+s)
				}
				for _, s := range r.Suffix {
					got = append(got, "domain_suffix:"+s)
				}
				for _, s := range r.RuleSet {
					got = append(got, "rule_set:"+s)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("DNS matches %v, want %v", got, tc.want)
			}
			diag, err := e.Inspect(t.Context(), opts)
			var rep inspect.Report
			if err != nil || json.Unmarshal(diag.Body, &rep) != nil {
				t.Fatalf("invalid report: %v", err)
			}
			// The direct dialer always uses the main pool. This independent
			// approximation is still reported and rejected in strict mode.
			hasDrop := strings.Contains(strings.Join(rep.Warnings, " "), "已省略")
			if (rep.DNSStatus == "dns_policy_dropped") != tc.drop || hasDrop != tc.drop || !slices.Equal(rep.Warnings, out.Meta.Warnings) {
				t.Errorf("drop=%v, got %s %v / %v", tc.drop, rep.DNSStatus, rep.Warnings, out.Meta.Warnings)
			}
			if !tc.drop && (rep.DNSStatus != "dns_pool_approximated" || len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "nameserver-policy")) {
				t.Errorf("unexpected warnings %v", rep.Warnings)
			}
			checkR40Strict(t, e, opts, "dns_incompatible")
		})
	}
}

func TestR47ProxyPolicyMixedLiteralStrict(t *testing.T) {
	for _, part := range []string{"RULE-SET:missing", "GEOSITE:cn", "Rule-Set:literal"} {
		src := r32Clash + "dns:\n  enable: true\n  nameserver: [223.5.5.5]\n  proxy-server-nameserver: [192.0.2.50]\n  proxy-server-nameserver-policy: {'+.example," + part + "': 192.0.2.51}\n"
		opts := dnsOptions(ir.TargetSingBox)
		e := dnsFixtureEngine(src)
		checkR40Strict(t, e, opts, "")
		out, err := e.Convert(t.Context(), opts)
		if err != nil || len(out.Meta.Warnings) > 0 || !strings.Contains(string(out.Body), `"domain_resolver": "dns-proxy-policy-1"`) {
			t.Errorf("%s: warnings=%v error=%v", part, out.Meta.Warnings, err)
		}
	}
}
