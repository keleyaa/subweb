package ruleset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/renderer"
	"go.yaml.in/yaml/v3"
)

func TestINIReportsMalformedRulesetDeclarations(t *testing.T) {
	for _, declaration := range []string{
		"ruleset=Proxy",
		"ruleset=Proxy,",
		"ruleset=,https://example.com/list",
	} {
		f := mapFetcher{"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\n" + declaration + "\n"}
		c := New(f, 4, 1024, time.Minute)
		_, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
		var compileErr Error
		if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
			t.Errorf("%q was silently omitted: %v", declaration, err)
		}
	}
}

func TestINIAutomaticGroupPreservesTimeoutAndTolerance(t *testing.T) {
	config := "[custom]\ncustom_proxy_group=Auto`url-test`.*`https://example.com/check`300,5,100\n"
	f := mapFetcher{"https://example.com/config": config}
	c := New(f, 4, 1024, time.Minute)
	res, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, []ir.ProxyNode{{Name: "node"}})
	if err != nil {
		t.Fatal(err)
	}
	group := res.Groups[0]
	if group.Interval != 300 || group.Timeout != 5000 || group.Tolerance != 100 {
		t.Fatalf("incorrect automatic group timing: %+v", group)
	}
	node := ir.ProxyNode{Name: "node", Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443, Password: "fixture"}
	plan := ir.CompiledPlan{Target: ir.TargetClash, Nodes: []ir.ProxyNode{node}, Groups: res.Groups, Rules: res.Rules, PrimaryGroup: res.Primary}
	body, _, err := renderer.Render(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var output struct {
		Groups []struct {
			Timeout   int `yaml:"timeout"`
			Tolerance int `yaml:"tolerance"`
		} `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(body, &output); err != nil || len(output.Groups) != 1 || output.Groups[0].Timeout != 5000 || output.Groups[0].Tolerance != 100 {
		t.Fatalf("rendered timing was not preserved: %v", err)
	}
	if path := os.Getenv("SUBWEB_GROUP_TIMING_DUMP"); path != "" {
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestINIRejectsUnsupportedSpecialSelectorsAndInvalidTiming(t *testing.T) {
	for _, group := range []string{
		"Proxy`select`!!GROUPID=1",
		"Proxy`select`!!INSERT=0",
		"Proxy`select`!!PROVIDER=name",
		"Proxy`select`script:/path/to/filter.js",
		"Proxy`url-test`.*`https://example.com/check`300,broken,100",
		"Proxy`url-test`.*`https://example.com/check`300,5,broken",
		"Proxy`url-test`.*`https://example.com/check`300,5,100,9",
		"Proxy`url-test`.*`https://example.com/check",
	} {
		f := mapFetcher{"https://example.com/config": "[custom]\ncustom_proxy_group=" + group + "\n"}
		c := New(f, 4, 1024, time.Minute)
		_, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, []ir.ProxyNode{{Name: "node"}})
		var compileErr Error
		if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
			t.Errorf("%q was silently changed: %v", group, err)
		}
	}
}

func TestINIAndClassicRejectInvalidCIDRPayload(t *testing.T) {
	for _, rule := range []string{
		"IP-CIDR,192.0.2.0/99",
		"IP-CIDR,2001:db8::/32",
		"IP-CIDR6,192.0.2.0/24",
		"IP6-CIDR,invalid",
	} {
		t.Run(rule, func(t *testing.T) {
			for _, literal := range []bool{true, false} {
				source := "https://example.com/list"
				if literal {
					source = "[]" + rule
				}
				f := mapFetcher{
					"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy," + source + "\n",
					"https://example.com/list":   rule + "\n",
				}
				c := New(f, 4, 4096, time.Minute)
				_, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
				var compileErr Error
				if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
					t.Errorf("literal=%v invalid CIDR accepted: %v", literal, err)
				}
			}
		})
	}
}

func TestINIAndClassicValidateDestinationPorts(t *testing.T) {
	for _, tc := range []struct {
		port, want string
		invalid    bool
	}{
		{"443", "443", false},
		{"80-443", "80-443", false},
		{"1-65535", "1-65535", false},
		{"080- 443", "80-443", false},
		{"0", "", true},
		{"+80", "", true},
		{"65536", "", true},
		{"not-a-port", "", true},
		{"443-80", "", true},
		{"80-65536", "", true},
		{"80-443-444", "", true},
	} {
		for _, literal := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/literal=%v", tc.port, literal), func(t *testing.T) {
				source := "https://example.com/list"
				if literal {
					source = "[]DST-PORT," + tc.port
				}
				f := mapFetcher{
					"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy," + source + "\n",
					"https://example.com/list":   "DST-PORT," + tc.port + "\n",
				}
				res, err := New(f, 4, 4096, time.Minute).Compile(t.Context(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
				if tc.invalid {
					var compileErr Error
					if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
						t.Fatalf("invalid port accepted: %v", err)
					}
					return
				}
				if err != nil || len(res.Rules) != 2 || res.Rules[0].Payload != tc.want {
					t.Fatalf("valid port not preserved: %+v, %v", res.Rules, err)
				}
			})
		}
	}
}

func TestDestinationPortRangeSurvivesSingBoxRendering(t *testing.T) {
	f := mapFetcher{"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy,[]DST-PORT,080- 443\n"}
	result, err := New(f, 4, 4096, time.Minute).Compile(t.Context(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	plan := ir.CompiledPlan{Target: ir.TargetSingBox, Groups: result.Groups, Rules: result.Rules, PrimaryGroup: result.Primary}
	data, _, err := renderer.Render(plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var output struct {
		Route struct {
			Rules []struct {
				PortRange []string `json:"port_range"`
			} `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(data, &output); err != nil {
		t.Fatal(err)
	}
	for _, rule := range output.Route.Rules {
		if len(rule.PortRange) == 1 && rule.PortRange[0] == "80:443" {
			return
		}
	}
	t.Fatal("port rule was not rendered")
}

func TestINIRejectsRoutingRulesAfterCatchAll(t *testing.T) {
	for _, rules := range []string{
		"ruleset=Proxy,[]FINAL\nruleset=DIRECT,[]DOMAIN,example.com\n",
		"ruleset=Proxy,https://example.com/list\nruleset=DIRECT,[]MATCH\n",
	} {
		f := mapFetcher{
			"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\n" + rules,
			"https://example.com/list":   "FINAL\n",
		}
		c := New(f, 4, 4096, time.Minute)
		_, err := c.Compile(t.Context(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
		var compileErr Error
		if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
			t.Errorf("rules following a catch-all were accepted: %v", err)
		}
	}
}

func TestINIRejectsDuplicateAndSkippedRulesAfterCatchAll(t *testing.T) {
	const configURL = "https://example.com/config"
	const listURL = "https://example.com/list"
	for _, tc := range []struct {
		name, rules, list string
	}{
		{
			name:  "duplicate literal",
			rules: "ruleset=Proxy,[]DOMAIN,example.com\nruleset=Proxy,[]FINAL\nruleset=Proxy,[]DOMAIN,example.com\n",
		},
		{
			name:  "duplicate catch all",
			rules: "ruleset=Proxy,[]FINAL\nruleset=Proxy,[]MATCH\n",
		},
		{
			name:  "omitted URL rule",
			rules: "ruleset=Proxy,[]FINAL\nruleset=Proxy,[]URL-REGEX,https://example.com\n",
		},
		{
			name:  "duplicate classic list entry",
			rules: "ruleset=Proxy," + listURL + "\n",
			list:  "DOMAIN,example.com\nFINAL\nDOMAIN,example.com\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mapFetcher{
				configURL: "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\n" + tc.rules,
				listURL:   tc.list,
			}
			_, err := New(f, 4, 4096, time.Minute).Compile(t.Context(), ir.ConversionOptions{ConfigURL: configURL}, nil)
			var compileErr Error
			if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" || !strings.Contains(compileErr.Detail, "last routing rule") {
				t.Fatalf("expected a routing order error, got %v", err)
			}
		})
	}
}

func TestClassicRuleListInlineComments(t *testing.T) {
	var rules []ir.Rule
	for _, line := range []string{
		"DOMAIN-SUFFIX,example.com # comment",
		"IP-CIDR,203.0.113.0/24,no-resolve // comment",
		"DOMAIN-KEYWORD,example ; comment",
		"PROCESS-NAME,report#1",
	} {
		if err := parseClassicRuleLine(line, "Proxy", func(r ir.Rule) error { rules = append(rules, r); return nil }); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
	}
	want := []string{"example.com", "203.0.113.0/24", "example", "report#1"}
	for i, r := range rules {
		if r.Payload != want[i] || r.NoResolve != (i == 1) {
			t.Errorf("rule %d: %+v", i, r)
		}
	}
}
