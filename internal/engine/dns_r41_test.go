package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestR41DNSPolicyColon(t *testing.T) {
	for _, field := range []string{"nameserver-policy", "proxy-server-nameserver-policy", "fake-ip-filter"} {
		for i, tc := range []struct{ key, missing, want string }{
			{"rule-set:geosite-cn,rule-set:geosite-openai", "rule-set", "rule-set:geosite-cn"},
			{"rule-set:geosite-cn,geosite-openai", "", "rule-set:geosite-cn,geosite-openai"},
			{"rule-set:geosite-cn:trailing", "geosite-cn:trailing", ""},
			{"rule-set:geosite-cn,x:ignored,y", "x", "rule-set:geosite-cn"},
		} {
			if field == "fake-ip-filter" && i == 2 {
				tc.missing = ""
				tc.want = tc.key
			}
			id := fmt.Sprintf("08-%s-%d", field, i)
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					src := r38DNS + "  proxy-server-nameserver: [223.5.5.5]\n  " + field + ": "
					if field == "fake-ip-filter" {
						src += "['" + tc.key + "']\n"
					} else {
						src += "{'" + tc.key + "': [1.1.1.1]}\n"
					}
					opts := dnsOptions(target)
					opts.RuleSetMode = true
					out, rep := convertR41(t, id, src, opts)
					var cfg struct{ DNS map[string]any }
					if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
						t.Fatal(err)
					}
					if field == "fake-ip-filter" {
						if fmt.Sprint(cfg.DNS[field]) != "["+tc.want+"]" {
							t.Errorf("filter %v", cfg.DNS[field])
						}
					} else {
						got, _ := cfg.DNS[field].(map[string]any)
						if tc.want != "" && (len(got) != 1 || got[tc.want] == nil) || tc.want == "" && len(got) > 0 {
							t.Errorf("policy %v", got)
						}
					}
					if tc.missing == "" {
						if len(rep.Warnings) != 0 || len(out.Meta.Warnings) != 0 {
							t.Errorf("spurious warning %v", rep.Warnings)
						}
						checkR40Strict(t, fidelityEngine(src), opts, "")
						return
					}
					name := fmt.Sprintf("%q", tc.missing)
					for _, w := range [][]string{out.Meta.Warnings, rep.Warnings} {
						if len(w) != 1 || !strings.Contains(w[0], name) || !strings.Contains(w[0], field) || rep.DNSStatus != "dns_policy_dropped" {
							t.Errorf("want only %s, got %v", name, w)
						}
					}
					checkR40Strict(t, fidelityEngine(src), opts, "dns_incompatible", name)
				})
			}
		}
	}
}

func TestR41NoRenderedDNS(t *testing.T) {
	const bad = "proxies:\n  - {name: NoSSH, type: ssh, server: node.example, port: 22}\n"
	for _, tc := range []struct{ id, dns, source string }{
		{"pool", "  enable: true\n  nameserver: [1.1.1.1]\n  proxy-server-nameserver-policy: {'+.test': [1.1.1.1]}\n", ""},
		{"h3", "  enable: true\n  nameserver: [1.1.1.1]\n  prefer-h3: true\n", ""},
		{"missing", "  nameserver: [1.1.1.1]\n", "源未指定 dns.enable"},
		{"off", "  enable: false\n  nameserver: [1.1.1.1]\n", "源 dns.enable 为 false"},
		{"empty", "  enable: true\n  nameserver: []\n", "空的 nameserver"},
	} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				dns := "dns:\n" + tc.dns
				e := fidelityEngine(bad + dns)
				diag, err := e.Inspect(t.Context(), opts)
				var rep inspect.Report
				if err != nil || json.Unmarshal(diag.Body, &rep) != nil || rep.DNSStatus != "not_applicable" || rep.OutputNodes != 0 || rep.InputNodes != 1 {
					t.Fatalf("inspect: %v %v", err, rep)
				}
				w := strings.Join(rep.Warnings, " ")
				if !strings.Contains(w, "NoSSH") || !strings.Contains(w, "无法生成订阅配置") || tc.source != "" && strings.Count(w, tc.source) != 1 {
					t.Errorf("missing source warning: %s", w)
				}
				for _, phrase := range []string{"已补充", "已省略", "已启用", "已将源", "已使用目标", "prefer-h3"} {
					if strings.Contains(w, phrase) {
						t.Errorf("absent output: %s", w)
					}
				}
				_, err = e.Convert(t.Context(), opts)
				checkR40Error(t, err, 400, "no_nodes", "NoSSH")
				if target != ir.TargetClash && target != ir.TargetStash {
					return
				}
				out, ok := convertR41(t, "09-"+tc.id, r32Clash+dns, opts)
				for _, list := range [][]string{out.Meta.Warnings, ok.Warnings} {
					rendered := strings.Join(list, " ")
					if strings.Contains(rendered, "已补充") != (tc.id == "pool") || strings.Contains(rendered, "已省略源 DNS 的 prefer-h3") != (tc.id == "h3" && target == ir.TargetStash) || strings.Contains(rendered, "已将源 dns.enable") != (tc.id == "off") || strings.Contains(rendered, "已省略空的 nameserver") != (tc.id == "empty") {
						t.Errorf("rendered warnings: %v", list)
					}
				}
			})
		}
	}
}
