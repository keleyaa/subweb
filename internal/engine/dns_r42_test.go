package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

func TestR42MixedPolicyCase(t *testing.T) {
	for _, field := range []string{"nameserver-policy", "proxy-server-nameserver-policy", "fake-ip-filter"} {
		for i, tc := range []struct{ key, want string }{
			{"+.example,RULE-SET:missing", "+.example,RULE-SET:missing"},
			{"+.example,Rule-Set:missing", "+.example,Rule-Set:missing"},
			{"+.example,rule-set:missing", "+.example"},
			{"Rule-Set:missing", ""},
			{"+.example,rule-set:missing,RULE-SET:literal", "+.example,RULE-SET:literal"},
		} {
			src := r38DNS + "  proxy-server-nameserver: [223.5.5.5]\n  " + field + ": "
			if field == "fake-ip-filter" {
				if i != 3 {
					continue
				}
				src += "['" + tc.key + "']\n"
			} else {
				src += "{'" + tc.key + "': [1.1.1.1]}\n"
			}
			id := fmt.Sprintf("03-%s-%d", field, i)
			if tc.want == tc.key {
				inputR42(t, id, src, ir.TargetClash)
			} else {
				probeR42(t, id+"-input", src, ir.TargetClash)
			}
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					opts := dnsOptions(target)
					out, rep := convertR42(t, id, src, opts)
					if target == ir.TargetClashR {
						// ClashR also omits the proxy-specific DNS pool and policies.
						for _, w := range [][]string{rep.Warnings, out.Meta.Warnings} {
							detail := strings.Join(w, " ")
							if strings.Contains(detail, `"missing"`) != (tc.want != tc.key) || strings.Contains(detail, `"literal"`) {
								t.Errorf("wrong rule-set diagnostic: %v", w)
							}
						}
						checkR40Strict(t, fidelityEngine(src), opts, "dns_incompatible")
						return
					}
					var cfg struct{ DNS map[string]any }
					if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
						t.Fatal(err)
					}
					if field == "fake-ip-filter" {
						if fmt.Sprint(cfg.DNS[field]) != "[]" {
							t.Errorf("filter %v", cfg.DNS[field])
						}
					} else {
						keys, _ := cfg.DNS[field].(map[string]any)
						if tc.want == "" && len(keys) != 0 || tc.want != "" && (len(keys) != 1 || keys[tc.want] == nil) {
							t.Errorf("got %v want %q", keys, tc.want)
						}
					}
					if tc.want == tc.key {
						if len(out.Meta.Warnings)+len(rep.Warnings) != 0 || rep.DNSStatus == "dns_policy_dropped" {
							t.Errorf("false loss %s: %v", rep.DNSStatus, rep.Warnings)
						}
						checkR40Strict(t, fidelityEngine(src), opts, "")
					} else {
						for _, w := range [][]string{rep.Warnings, out.Meta.Warnings} {
							if len(w) != 1 || !strings.Contains(w[0], field) || !strings.Contains(w[0], `"missing"`) || rep.DNSStatus != "dns_policy_dropped" {
								t.Errorf("missing rule-set loss %s: %v", rep.DNSStatus, w)
							}
						}
						checkR40Strict(t, fidelityEngine(src), opts, "dns_incompatible", "missing")
					}
				})
			}
		}
	}
}

func TestR42DNSMalformed(t *testing.T) {
	for i, tc := range []struct{ field, raw, kept, cause string }{
		{"nameserver-policy", "a.com,,b.com", "a.com,b.com", "空"},
		{"nameserver-policy", " rule-set:geosite-cn", "", "空白"},
		{"proxy-server-nameserver-policy", "a.com, b.com,c.com", "a.com,c.com", "空白"},
		{"nameserver-policy", "bad.example ", "", "空白"},
		{"nameserver-policy", "bad..example", "", "域名"},
		{"nameserver-policy", "bad.*wild", "", "域名"},
		{"nameserver-policy", "a.com,rule-set:geosite-cn ,b.com", "a.com,b.com", "geosite-cn"},
		{"fake-ip-filter", "rule-set:geosite-cn ", "", "geosite-cn"},
		{"fake-ip-filter", " *.example", "", "空白"},
		{"fake-ip-filter", "", "", "空"},
		{"rule", "RULE-SET,geosite-cn", "", "动作"},
		{"rule", "RULE-SET,geosite-cn,badaction", "", "动作"},
		{"rule", "MATCH,do-not-print", "", "动作"},
		{"rule", "DOMAIN-SUFFIX,bad.example", "", "动作"},
		{"rule", "IP-CIDR,192.0.2.0/24,fake-ip", "", "类型"},
		{"rule", "DOMAIN-REGEX,[,real-ip", "", "正则"},
		{"rule", "RULE-SET,,fake-ip", "", "空"},
		{"rule", "DOMAIN-REGEX,a{1,2},bad", "", "动作"},
		{"nameserver-policy", ",rule-set:geosite-cn,b.com", "b.com,rule-set:geosite-cn", "空"},
		{"nameserver-policy", ",RULE-SET:missing,b.com", "b.com,RULE-SET:missing", "空"},
		{"nameserver-policy", ",rule-set:geosite-cn,rule-set:geosite-openai", "rule-set:geosite-cn,geosite-openai", "空"},
	} {
		id := fmt.Sprintf("10-bad-%d", i)
		src := strings.Replace(r38DNS, "  cn:", "  geosite-cn:", 1) + "  proxy-server-nameserver: [223.5.5.5]\n"
		field := tc.field
		sibling := "keep.example"
		policy := strings.Contains(field, "policy")
		if policy {
			src += "  " + field + ": {'" + tc.raw + "': [1.1.1.1], 'keep.example': [9.9.9.9]}\n"
		} else {
			if field == "rule" {
				field = "fake-ip-filter"
				sibling = "MATCH,fake-ip"
				src += "  fake-ip-filter-mode: rule\n"
			}
			src += "  " + field + ": ['" + tc.raw + "','" + sibling + "']\n"
		}
		probeR42(t, id+"-input", src, ir.TargetClash)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				opts.RuleSetMode = true
				out, rep := convertR42(t, id, src, opts)
				var cfg struct{ DNS map[string]any }
				if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
					t.Fatal(err)
				}
				if policy {
					keys, _ := cfg.DNS[field].(map[string]any)
					if keys[sibling] == nil || keys[tc.raw] != nil || tc.kept != "" && fmt.Sprint(keys[tc.kept]) != "[1.1.1.1]" || tc.kept == "" && len(keys) != 1 {
						t.Errorf("wrong policy: %v", keys)
					}
				} else if fmt.Sprint(cfg.DNS[field]) != "["+sibling+"]" {
					t.Errorf("wrong filter: %v", cfg.DNS[field])
				}
				for _, w := range [][]string{out.Meta.Warnings, rep.Warnings} {
					if len(w) != 1 || !strings.Contains(w[0], field) || !strings.Contains(w[0], tc.cause) || strings.Contains(w[0], "do-not-print") || rep.DNSStatus != "dns_policy_dropped" {
						t.Errorf("missing field/cause %s: %s %v", tc.cause, rep.DNSStatus, w)
					}
				}
				checkR40Strict(t, fidelityEngine(src), opts, "dns_incompatible", field, tc.cause)
			})
		}
	}
}

func TestR42DNSRuleActions(t *testing.T) {
	lines := []string{" DOMAIN-SUFFIX, example.org , ReAl-IP ", "RULE-SET,geosite-cn,real-ip,no-resolve", "domain-regex,^foo{1,3}[.]example$,fake-ip", "DOMAIN-WILDCARD,*.example,fake-ip", "DOMAIN-KEYWORD,test,real-ip", "DOMAIN,ok.example,real-ip", "match,FAKE-IP"}
	src := strings.Replace(r38DNS, "  cn:", "  geosite-cn:", 1) + "  fake-ip-filter-mode: rule\n  fake-ip-filter: ['" + strings.Join(lines, "','") + "']\n"
	inputR42(t, "10-rule", src, ir.TargetClash)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		opts := dnsOptions(target)
		opts.RuleSetMode = true
		out, rep := convertR42(t, "10-rule", src, opts)
		var cfg struct {
			DNS struct {
				Filter []string `yaml:"fake-ip-filter"`
			}
		}
		if err := yaml.Unmarshal(out.Body, &cfg); err != nil || !slices.Equal(cfg.DNS.Filter, lines) || len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
			t.Errorf("changed valid rules: %v %v %v", err, cfg.DNS.Filter, rep.Warnings)
		}
		checkR40Strict(t, fidelityEngine(src), opts, "")
	}
}

func TestR42DisabledEmptyDNS(t *testing.T) {
	const bad = "proxies:\n  - {name: NoSSH, type: ssh, server: node.example, port: 22, username: example, password: example}\n"
	const dns = "dns:\n  enable: false\n  nameserver: []\n"
	inputR42(t, "11-disabled-empty", bad+dns, ir.TargetClash)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox} {
		for _, split := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%t", target, split), func(t *testing.T) {
				opts := dnsOptions(target)
				e := fidelityEngine(bad + dns)
				if split {
					opts.SourceURLs = []string{"https://first.example/sub", "https://second.example/sub"}
					f := dialerFetcher{opts.SourceURLs[0]: bad, opts.SourceURLs[1]: "proxies: []\n" + dns}
					e = New(f, ruleset.New(f, 8, 1<<20, 0))
				}
				diag, err := e.Inspect(t.Context(), opts)
				var rep inspect.Report
				if err != nil || json.Unmarshal(diag.Body, &rep) != nil || rep.InputNodes != 1 || rep.OutputNodes != 0 || rep.DNSStatus != "not_applicable" {
					t.Fatalf("zero-node Inspect: %v %v", err, rep)
				}
				warnings := strings.Join(rep.Warnings, " ")
				for _, want := range []string{"源 dns.enable 为 false", "源 DNS 包含空的 nameserver 列表", "NoSSH", "无法生成订阅配置"} {
					if strings.Count(warnings, want) != 1 {
						t.Errorf("missing or duplicated %q in %s", want, warnings)
					}
				}
				for _, action := range []string{"已补充", "已省略", "已启用", "已将源", "已使用目标", "prefer-h3"} {
					if strings.Contains(warnings, action) {
						t.Errorf("nonexistent output: %s", warnings)
					}
				}
				_, err = e.Convert(t.Context(), opts)
				checkR40Error(t, err, 400, "no_nodes", "NoSSH")
			})
		}
	}
}

func TestR42DNSLiteralWithoutDomain(t *testing.T) {
	// Without a domain first, a mixed-case literal becomes a provider
	// reference. It must not be rebound, or dropped without its own warning.
	src := strings.Replace(r38DNS, "  cn:", "  geosite-cn:", 1) +
		"  nameserver-policy: {',RULE-SET:literal,rule-set:geosite-cn': [1.1.1.1]}\n"
	probeR42(t, "10-literal-input", src, ir.TargetClash)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		opts := dnsOptions(target)
		opts.RuleSetMode = true
		out, rep := convertR42(t, "10-literal", src, opts)
		var cfg struct {
			DNS struct {
				Policy map[string][]string `yaml:"nameserver-policy"`
			}
		}
		if err := yaml.Unmarshal(out.Body, &cfg); err != nil || len(cfg.DNS.Policy) != 1 ||
			!slices.Equal(cfg.DNS.Policy["rule-set:geosite-cn"], []string{"1.1.1.1"}) {
			t.Fatalf("wrong surviving reference: %v %v", cfg.DNS.Policy, err)
		}
		for _, warnings := range [][]string{rep.Warnings, out.Meta.Warnings} {
			detail := strings.Join(warnings, " ")
			if len(warnings) != 2 || !strings.Contains(detail, "空域名") || !strings.Contains(detail, "字面域名") || strings.Contains(detail, "literal") {
				t.Errorf("unexpected losses: %v", warnings)
			}
		}
		checkR40Strict(t, fidelityEngine(src), opts, "dns_incompatible", "nameserver-policy")
	}
}
