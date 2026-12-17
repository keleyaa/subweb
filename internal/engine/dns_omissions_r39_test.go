package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestR39ProxyPoolNotice(t *testing.T) {
	for id, extra := range map[string]string{"only": "", "partial": ", '+.left.example': [119.29.29.29]"} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				e := fidelityEngine(r38DNS + "  proxy-server-nameserver-policy: {'rule-set:cn': [119.29.29.29]" + extra + "}\n")
				o := dnsOptions(target)
				out, err := e.Convert(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				diag, err := e.Inspect(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				dumpR39(t, "11-"+id, target, out, diag)
				var cfg struct{ DNS map[string]any }
				if err = yaml.Unmarshal(out.Body, &cfg); err != nil {
					t.Fatal(err)
				}
				_, has := cfg.DNS["proxy-server-nameserver"]
				var r inspect.Report
				if err = json.Unmarshal(diag.Body, &r); err != nil {
					t.Fatal(err)
				}
				for _, w := range [][]string{out.Meta.Warnings, r.Warnings} {
					warnings := strings.Join(w, " ")
					if has != (extra != "") || has != strings.Contains(warnings, "已补充 proxy-server-nameserver") || has != out.DNSPoolApproximated || !strings.Contains(warnings, "省略该引用") || r.DNSStatus != "dns_policy_dropped" {
						t.Errorf("has=%v approx=%v warnings=%v", has, out.DNSPoolApproximated, w)
					}
				}
				o.StrictDNS = true
				_, err = e.Convert(t.Context(), o)
				var ce Error
				if !errors.As(err, &ce) || ce.Status != 422 || !strings.Contains(ce.Detail, "cn") {
					t.Errorf("strict %v", err)
				}
			})
		}
	}
}

func TestR39InactiveFakeIP(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		for _, mode := range []string{"redir-host", "default", "fake-ip"} {
			t.Run(mode+"/"+string(target), func(t *testing.T) {
				line := "  enhanced-mode: " + mode + "\n"
				if mode == "default" {
					line = ""
				}
				src := strings.Replace(r38DNS, "  enhanced-mode: fake-ip\n", line, 1) + "  fake-ip-filter: ['rule-set:cn','*.lan']\n"
				e, o := fidelityEngine(src), dnsOptions(target)
				out, err := e.Convert(t.Context(), o)
				active := mode == "fake-ip"
				if err != nil || strings.Contains(string(out.Body), "rule-set:cn") == active || out.Meta.DNSRuleSetDropped != active || strings.Contains(strings.Join(out.Meta.Warnings, " "), "fake-ip-filter") != active {
					t.Errorf("mode=%s loss=%v err=%v", mode, out.Meta.Warnings, err)
				}
				diag, err := e.Inspect(t.Context(), o)
				if err != nil || strings.Contains(string(diag.Body), "dns_policy_dropped") != active {
					t.Errorf("inspection %v", err)
				}
				dumpR39(t, "12-"+mode, target, out, diag)
				o.StrictDNS = true
				_, err = e.Convert(t.Context(), o)
				var ce Error
				if active && (!errors.As(err, &ce) || ce.Code != "dns_incompatible" || ce.Status != 422) || !active && err != nil {
					t.Errorf("strict %v", err)
				}
			})
		}
	}
}

func TestR39DNSQuery(t *testing.T) {
	const main = "  nameserver: [223.5.5.5]\n"
	const doh = "['https://1.1.1.1/custom-path?test=redacted']"
	cases := map[string]string{}
	for key, pool := range map[string]string{
		"nameserver":              "  nameserver: " + doh,
		"default-nameserver":      main + "  default-nameserver: " + doh,
		"proxy-server-nameserver": main + "  proxy-server-nameserver: " + doh,
		"proxy-policy":            main + "  proxy-server-nameserver: [119.29.29.29]\n  proxy-server-nameserver-policy: {'+.example': " + doh + "}",
	} {
		cases[key] = r32Clash + "dns:\n  enable: true\n" + pool + "\n"
	}
	const address = "https://1.1.1.1/custom-path?test=redacted"
	for _, k := range []string{"dns-server", "encrypted-dns-server", "doh-server", "doh3-server"} {
		cases["ini-"+k] = "[General]\n" + k + " = " + address + "\n" + r32Surge
	}
	cases["singbox-address"] = `{"outbounds":[` + baseSB40 + `],"dns":{"servers":[{"tag":"q","address":"` + address + `"}],"final":"q"}}`
	for key, src := range cases {
		t.Run(key, func(t *testing.T) {
			e := fidelityEngine(src)
			o := dnsOptions(ir.TargetSingBox)
			out, err := e.Convert(t.Context(), o)
			if err != nil {
				t.Fatalf("ordinary conversion: %v", err)
			}
			diag, err := e.Inspect(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(key, "ini-") || key == "singbox-address" {
				dumpR40(t, "12-"+key, o.Target, out, diag)
			} else {
				dumpR39(t, "13-"+key, o.Target, out, diag)
			}
			var r inspect.Report
			if err = json.Unmarshal(diag.Body, &r); err != nil {
				t.Fatal(err)
			}
			warnings := strings.Join(out.Meta.Warnings, " ")
			if !out.DNSPoolApproximated || r.DNSStatus != "dns_pool_approximated" || !strings.Contains(warnings, "查询串") || !strings.Contains(strings.Join(r.Warnings, " "), "查询串") || !strings.Contains(string(out.Body), "/custom-path") || strings.Contains(string(out.Body)+string(diag.Body)+warnings, "redacted") {
				t.Errorf("status=%s approx=%t warnings=%v", r.DNSStatus, out.DNSPoolApproximated, out.Meta.Warnings)
			}
			o.StrictDNS = true
			_, inspectErr := e.Inspect(t.Context(), o)
			checkR40Error(t, inspectErr, 422, "dns_incompatible")
			if inspectErr != nil && strings.Contains(inspectErr.Error(), "redacted") {
				t.Error("inspect leaked the query")
			}
			_, err = e.Convert(t.Context(), o)
			var ce Error
			if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" || strings.Contains(ce.Detail, "redacted") {
				t.Errorf("strict: %v", err)
			}
		})
	}
}
