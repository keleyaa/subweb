package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func r32Policy(source, ini string, target ir.Target) (*Engine, ir.ConversionOptions) {
	opts := dnsOptions(target)
	opts.ConfigURL = "https://cfg.example/test.ini"
	f := dialerFetcher{opts.SourceURLs[0]: source, opts.ConfigURL: "[custom]\n" + ini}
	return New(f, ruleset.New(f, 8, 1<<20, 0)), opts
}

func TestLocalDNSNames(t *testing.T) {
	for _, host := range []string{"localhost", "sub.LocalHost.", "router.local", "gateway.lan", "resolver.home.arpa."} {
		if !ir.IsDomesticDNS(ir.DNSServer{Type: "https", Host: host}) {
			t.Error(host)
		}
		dns := "dns:\n  enable: true\n  nameserver: ['https://" + host + "/dns-query']\n  nameserver-policy: {'home.arpa': 'tls://" + host + "'}\n"
		body := convertFixture(t, r32Clash+dns, ir.TargetSingBox, false)
		var c struct {
			DNS struct {
				Servers []struct{ Server, Detour string }
			}
		}
		if err := json.Unmarshal(body, &c); err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, s := range c.DNS.Servers {
			if strings.EqualFold(strings.TrimSuffix(s.Server, "."), strings.TrimSuffix(host, ".")) {
				count++
				if s.Detour != "" {
					t.Errorf("unexpected detour %s for %s", s.Detour, host)
				}
			}
		}
		if count < 2 {
			t.Errorf("missing local resolvers for %s", host)
		}
	}
	for _, name := range []string{"notlocalhost", "local.example", "lan.example", "nothome.arpa"} {
		if ir.IsDomesticDNS(ir.DNSServer{Host: name}) {
			t.Error(name)
		}
	}
}

func TestSingBoxDNSUsesEffectiveFinal(t *testing.T) {
	const dns = "dns:\n  enable: true\n  nameserver: ['https://1.1.1.1/dns-query']\n"
	for _, tc := range []struct{ first, final, via string }{
		{"^miss$", "Main", "Main"}, {"[]REJECT", "Main", "Main"}, {"^miss$", "", "Main"},
		{".*", "REJECT", ""}, {".*", "DIRECT", "direct"}, {"[]REJECT", "First", ""},
	} {
		ini := "custom_proxy_group=First`select`" + tc.first + "\ncustom_proxy_group=Main`select`.*\n"
		if tc.final != "" {
			ini += "ruleset=" + tc.final + ",[]FINAL\n"
		}
		e, opts := r32Policy(r32Clash+dns, ini, ir.TargetSingBox)
		for _, preserve := range []bool{true, false} {
			opts.Preserve = preserve
			out, err := e.Convert(t.Context(), opts)
			if tc.via == "" && preserve {
				var ce Error
				if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "dns_incompatible" {
					t.Errorf("%+v: %v", tc, err)
				}
				continue
			}
			if err != nil {
				t.Errorf("%+v: %v", tc, err)
				continue
			}
			var cfg struct {
				DNS struct {
					Rules   []map[string]any
					Servers []struct{ Server, Detour string }
				}
				Route struct{ Final string }
			}
			if err := json.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			reject := len(cfg.DNS.Rules) == 1 && cfg.DNS.Rules[0]["action"] == "reject"
			if reject != (tc.via == "") {
				t.Errorf("%+v reject=%v", tc, reject)
			}
			if tc.via != "" {
				found := false
				for _, s := range cfg.DNS.Servers {
					if s.Server == "1.1.1.1" && (s.Detour == tc.via || tc.via == "direct" && s.Detour == "") {
						found = true
					}
				}
				if !found || cfg.Route.Final != tc.via {
					t.Errorf("%+v final=%v servers=%+v", tc, cfg.Route.Final, cfg.DNS.Servers)
				}
			}
		}
	}
}

const r32JP = "  - {name: JP1, type: ss, server: jp.example, port: 443, password: sample, cipher: aes-128-gcm, udp-over-tcp: true, smux: {enabled: true}}\n"
const r32JPINI = "custom_proxy_group=Main`select`.*\ncustom_proxy_group=JP`select`[]JP1\nruleset=JP,[]DOMAIN,x.example\nruleset=Main,[]FINAL\n"

func TestLiteralPolicyMembers(t *testing.T) {
	for _, tc := range []struct {
		source                      string
		emoji, appendType, filtered bool
	}{
		{r32Clash + r32JP, false, false, true},
		{strings.Replace(r32Clash, "usable", "JP1", 1), true, false, false},
		{strings.Replace(r32Clash, "usable", "JP1", 1), false, true, false},
	} {
		e, opts := r32Policy(tc.source, r32JPINI, ir.TargetSingBox)
		opts.Emoji, opts.AppendType = tc.emoji, tc.appendType
		plan, _, _, err := e.plan(t.Context(), opts)
		if err != nil {
			t.Error(err)
			continue
		}
		if !strings.Contains(strings.Join(plan.Meta.Warnings, " "), "JP") {
			t.Error("missing group warning")
		}
		want := plan.Nodes[0].Name
		if tc.filtered {
			want = "REJECT"
		}
		if g := plan.Groups[1]; len(g.Proxies) != 1 || g.Proxies[0] != want {
			t.Errorf("got %+v want %s", g, want)
		}
		if tc.filtered {
			opts.Exclude = "^JP1$" // Exercise the group error independently of node incompatibility.
		}
		opts.StrictDNS = true
		_, err = e.Convert(t.Context(), opts)
		var ce Error
		if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "config_invalid" {
			t.Errorf("strict: %v", err)
		}
	}
	e, opts := r32Policy(r32Clash, r32JPINI, ir.TargetSingBox)
	_, err := e.Convert(t.Context(), opts)
	var ce Error
	if !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "config_invalid" || !strings.Contains(ce.Detail, "unknown member") {
		t.Error(err)
	}
}

func TestEmptyLiteralAndTransitiveGroup(t *testing.T) {
	const all = "proxies:\n" + r32JP
	const nested = "custom_proxy_group=Parent`select`[]Child\ncustom_proxy_group=Child`select`[]JP1\nruleset=Parent,[]FINAL\n"
	for _, input := range []string{all, r32Clash + r32JP} {
		e, opts := r32Policy(input, nested, ir.TargetSingBox)
		out, err := e.Convert(t.Context(), opts)
		if input == all {
			var ce Error
			if !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "no_nodes" || !strings.Contains(ce.Detail, "Child") || !strings.Contains(ce.Detail, "Parent") || !strings.Contains(ce.Detail, "1 条") {
				t.Errorf("all filtered: %v", err)
			}
		} else if err != nil || !strings.Contains(string(out.Body), `"action": "reject"`) {
			t.Errorf("missing reject: %v", err)
		}
		report, err := e.Inspect(t.Context(), opts)
		w := strings.Join(report.Meta.Warnings, " ")
		if err != nil || !strings.Contains(w, "Child") || !strings.Contains(w, "Parent") || !strings.Contains(w, "影响 1 条") || strings.Contains(w, "影响 0 条") {
			t.Errorf("nested: %s, %v", w, err)
		}
		opts.StrictDNS = true
		opts.Exclude = "^JP1$"
		_, err = e.Convert(t.Context(), opts)
		var ce Error
		if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "config_invalid" || !strings.Contains(ce.Detail, "Parent") {
			t.Errorf("strict: %v", err)
		}
	}
	mixed := strings.Replace(nested, "[]Child", "[]Child`[]usable", 1)
	e, opts := r32Policy(r32Clash+r32JP, mixed, ir.TargetSingBox)
	p, _, _, err := e.plan(t.Context(), opts)
	if err != nil || p.Rules[0].Target != "Parent" || strings.Contains(strings.Join(p.Meta.Warnings, " "), "Parent") {
		t.Errorf("mixed group rejected: %v", err)
	}
}

func TestLiteralBuiltinMembers(t *testing.T) {
	// Both controls must be supported by all targets, including legacy Quan.
	const both = "proxies:\n  - {name: usable, udp: true, type: ss, server: ok.example, port: 443, cipher: aes-128-gcm, password: sample}\n" +
		"  - {name: ss, udp: true, type: ss, server: n.example, port: 443, cipher: aes-128-gcm, password: sample}\n"
	for _, target := range strings.Fields("clash stash surge6 quanx loon singbox surfboard shadowrocket v2rayn v2rayng mixed clashr quan surge4") {
		for _, policy := range []string{"PASS", "COMPATIBLE"} {
			for _, extra := range []string{"", "`[]ss"} {
				e, opts := r32Policy(both, "custom_proxy_group=Choice`select`[]"+policy+extra+"\nruleset=Choice,[]FINAL\n", ir.Target(target))
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Errorf("%s %s%s: %v", target, policy, extra, err)
					continue
				}
				native := target == "clash" || target == "stash"
				if native && !strings.Contains(string(out.Body), policy) {
					t.Error("missing builtin", target, policy)
				}
				if !native && !strings.Contains(strings.Join(out.Meta.Warnings, " "), policy) {
					t.Error("ignored member", target, policy, extra)
				}
				opts.StrictDNS = true
				_, err = e.Convert(t.Context(), opts)
				var ce Error
				if native && err != nil || !native && (!errors.As(err, &ce) || ce.Status != 422 || ce.Code != "config_invalid") {
					t.Errorf("%s %s strict: %v", target, policy, err)
				}
			}
		}
	}
}

func TestR32StrictTextPolicyDetail(t *testing.T) {
	for _, tc := range []struct{ ini, want string }{
		{"custom_proxy_group=Main`select`.*\nruleset=REJECT-DROP,[]DOMAIN,redacted.example\n", "第 1 条规则的 REJECT-DROP"},
		{"custom_proxy_group=Main`select`[]REJECT-TINYGIF`.*\nruleset=Main,[]FINAL\n", "策略组中的 REJECT-TINYGIF"},
	} {
		e, opts := r32Policy(r32Clash, tc.ini, ir.TargetQuanX)
		opts.StrictDNS = true
		for _, run := range []func() (Output, error){
			func() (Output, error) { return e.Convert(t.Context(), opts) },
			func() (Output, error) { return e.Inspect(t.Context(), opts) },
		} {
			_, err := run()
			var ce Error
			if !errors.As(err, &ce) || ce.Code != "rule_incompatible" || ce.Status != 422 ||
				!strings.Contains(ce.Detail, tc.want) || strings.Contains(ce.Detail, "redacted.example") {
				t.Errorf("expected policy detail %q without payload, got %v", tc.want, err)
			}
		}
	}
}
