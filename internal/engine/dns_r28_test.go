package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSingBoxDNSPolicySpecificity(t *testing.T) {
	e := dnsFixtureEngine(`proxies:
  - {name: node, type: trojan, server: n.example, port: 443, password: pw}
dns:
  nameserver: [192.0.2.53]
  nameserver-policy:
    'geosite:cn': 192.0.2.1
    '+.baidu.com': 192.0.2.2
    'a.cn': 192.0.2.3
`)
	o := dnsOptions(ir.TargetSingBox)
	o.RuleSetMode = true
	out, err := e.Convert(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS struct{ Rules []map[string]any }
	}
	if err := json.Unmarshal(out.Body, &cfg); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, rule := range cfg.DNS.Rules {
		if s, _ := rule["server"].(string); strings.HasPrefix(s, "dns-policy-") {
			for _, k := range []string{"domain", "domain_suffix", "rule_set"} {
				if rule[k] != nil {
					got = append(got, k)
				}
			}
		}
	}
	if !slices.Equal(got, []string{"domain", "domain_suffix", "rule_set"}) {
		t.Errorf("rule order: %v", cfg.DNS.Rules)
	}
}
