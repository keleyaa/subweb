package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestR48PolicyConsistency(t *testing.T) {
	for _, tc := range []struct {
		key, native string
		singBox     []string
	}{
		{"a.com, b.com,c.com", "a.com,c.com", []string{"domain:a.com", "domain:c.com"}},
		{"a.com,rule-set:cn ,b.com", "a.com,b.com", []string{"domain:a.com", "domain:b.com"}},
		{"+.example, rule-set:missing", "+.example", []string{"domain_suffix:example"}},
		{" rule-set:geosite-cn", "", nil},
		{"geosite:cn, private", "geosite:cn", []string{"rule_set:geosite-cn"}},
		{"geosite:cn ,openai", "geosite:openai", []string{"rule_set:geosite-openai"}},
		{"rule-set:geosite-cn, geosite-openai", "rule-set:geosite-cn", []string{"rule_set:geosite-cn"}},
		{"+.example,geosite:cn,other", "+.example,geosite:cn,other", []string{"domain:other", "domain_suffix:example", "rule_set:geosite-cn"}},
		{"+.example,RULE-SET:missing", "+.example,RULE-SET:missing", []string{"domain:RULE-SET:missing", "domain_suffix:example"}},
		{"+.", "", nil},
		{"geosite:", "", nil},
		{"rule-set:,cn,", "", nil}, // the default rule sets do not include a provider named cn
		{"domain:,full:,keyword:,a..b,bad.*wild,*bar*,keep", "keep", []string{"domain:keep"}},
		{"keyword:bar,domain: example,full:ok", "keyword:bar,full:ok", []string{"domain:ok", "domain_keyword:bar"}},
	} {
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
			t.Run(tc.key+"/"+string(target), func(t *testing.T) {
				source := r32Clash + "dns:\n  enable: true\n  nameserver: [223.5.5.5]\n  nameserver-policy: {'" + tc.key + "': 192.0.2.51}\n"
				opts := dnsOptions(target)
				opts.RuleSetMode = true
				drop := tc.key != tc.native
				// ClashR drops all routing policies. The main sing-box pool
				// has its own approximation even if every pattern is valid.
				out := policyResult48(t, source, opts, drop || target == ir.TargetClashR, drop || target == ir.TargetClashR || target == ir.TargetSingBox)
				if target == ir.TargetSingBox {
					if got := singBoxMatches48(t, out.Body); !slices.Equal(got, tc.singBox) {
						t.Errorf("sing-box matches=%v, want %v", got, tc.singBox)
					}
				} else {
					checkNativePolicy48(t, out, target, "nameserver-policy", tc.native, drop)
				}
			})
		}
	}
}

func TestR48ProxyPolicyConsistency(t *testing.T) {
	for _, key := range []string{"a.com, ok.example", "ok.example,geosite: cn", "ok.example,domain:", "ok.example,RULE-SET:literal"} {
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
			t.Run(key+"/"+string(target), func(t *testing.T) {
				source := r32Clash + "dns:\n  enable: true\n  nameserver: [223.5.5.5]\n  proxy-server-nameserver: [192.0.2.50]\n  proxy-server-nameserver-policy: {'" + key + "': 192.0.2.51}\n"
				drop := !strings.HasSuffix(key, "RULE-SET:literal")
				want := key
				if drop {
					want, _, _ = strings.Cut(key, ",")
				}
				loss := drop || target == ir.TargetClashR
				out := policyResult48(t, source, dnsOptions(target), loss, loss)
				if target == ir.TargetSingBox {
					match := strings.Contains(string(out.Body), `"domain_resolver": "dns-proxy-policy-`)
					if match != strings.HasPrefix(want, "ok.example") {
						t.Errorf("unexpected policy match for ok.example: %t", match)
					}
				} else {
					checkNativePolicy48(t, out, target, "proxy-server-nameserver-policy", want, drop)
				}
			})
		}
	}
}

func policyResult48(t *testing.T, source string, opts ir.ConversionOptions, dropped, strictFails bool) Output {
	t.Helper()
	e := dnsFixtureEngine(source)
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	var rep inspect.Report
	if err != nil || json.Unmarshal(diag.Body, &rep) != nil {
		t.Fatalf("invalid diagnostic: %v", err)
	}
	if (rep.DNSStatus == "dns_policy_dropped") != dropped || dropped && len(rep.Warnings) == 0 || !slices.Equal(out.Meta.Warnings, rep.Warnings) {
		t.Errorf("drop=%t, got %s: %v / %v", dropped, rep.DNSStatus, out.Meta.Warnings, rep.Warnings)
	}
	code := ""
	if strictFails {
		code = "dns_incompatible"
	}
	checkR40Strict(t, e, opts, code)
	return out
}

func checkNativePolicy48(t *testing.T, out Output, target ir.Target, field, want string, invalid bool) {
	t.Helper()
	var cfg struct{ DNS map[string]any }
	if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
		t.Fatal(err)
	}
	if target == ir.TargetClashR {
		want = ""
	}
	keys, _ := cfg.DNS[field].(map[string]any)
	if want == "" && len(keys) != 0 || want != "" && (len(keys) != 1 || keys[want] == nil) || out.Meta.DNSRuleSetDropped != invalid {
		t.Errorf("%s=%v dropped=%t, want %q dropped=%t", field, keys, out.Meta.DNSRuleSetDropped, want, invalid)
	}
}

func singBoxMatches48(t *testing.T, body []byte) []string {
	t.Helper()
	var cfg struct {
		DNS struct{ Rules []map[string]any }
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	var matches []string
	for _, rule := range cfg.DNS.Rules {
		server, _ := rule["server"].(string)
		if !strings.HasPrefix(server, "dns-policy-") {
			continue
		}
		for _, key := range []string{"domain", "domain_suffix", "domain_keyword", "rule_set"} {
			values, _ := rule[key].([]any)
			for _, value := range values {
				matches = append(matches, key+":"+value.(string))
			}
		}
	}
	return matches
}
