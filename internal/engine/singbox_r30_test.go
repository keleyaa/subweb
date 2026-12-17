package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestSingBoxRejectGroupsAndFinal(t *testing.T) {
	const groups = "[custom]\ncustom_proxy_group=Main`select`.*\n" +
		"custom_proxy_group=AdBlock`select`[]REJECT`[]DIRECT\n" +
		"custom_proxy_group=Nested`select`[]PureReject\n" +
		"custom_proxy_group=PureReject`select`[]REJECT\n" +
		"custom_proxy_group=Combined`url-test`[]Nested`[]Main`https://example.test/test`300\n"
	const rules = "ruleset=Nested,[]DOMAIN,ads.example\nruleset=REJECT,[]DOMAIN,other.example\n"
	for _, tc := range []struct {
		target, final string
		rejects       int
	}{
		{"Main", "Main", 2}, {"DIRECT", "direct", 2}, {"REJECT", "Main", 3}, {"PureReject", "Main", 3}, {"Combined", "Combined", 2},
	} {
		t.Run(tc.target, func(t *testing.T) {
			f := stubFetcher{groups + rules + "ruleset=" + tc.target + ",[]FINAL\n"}
			e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
			opts := ir.ConversionOptions{Target: ir.TargetSingBox, SourceURLs: []string{"trojan://sample@node.example:443#node"}, ConfigURL: "https://config.example/custom.ini"}
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct {
				Outbounds []struct {
					Type, Tag string
					Outbounds []string
				}
				Route struct {
					Final string
					Rules []map[string]any
				}
			}
			if err := json.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			members := map[string]string{}
			for _, ob := range cfg.Outbounds {
				if ob.Type == "block" || ob.Tag == "PureReject" || ob.Tag == "Nested" {
					t.Errorf("unexpected outbound %q %q", ob.Type, ob.Tag)
				}
				members[ob.Tag] = strings.Join(ob.Outbounds, ",")
			}
			if members["AdBlock"] != "direct" || members["Combined"] != "Main" {
				t.Errorf("unexpected groups: %v", members)
			}
			count := 0
			for _, rule := range cfg.Route.Rules {
				if rule["action"] == "reject" {
					count++
				}
				if rule["action"] == "route" && len(rule) == 2 {
					t.Errorf("redundant catch-all: %v", rule)
				}
			}
			if count != tc.rejects || cfg.Route.Final != tc.final {
				t.Errorf("got %d reject actions and final %q", count, cfg.Route.Final)
			}
			report, err := e.Inspect(t.Context(), opts)
			if err != nil || !strings.Contains(string(report.Body), "REJECT") {
				t.Errorf("missing warning for discarded choice: %v", err)
			}
		})
	}
}

func TestSingBoxSSMultiplexAndUDPOverTCP(t *testing.T) {
	const node = "  - {name: both, type: ss, server: proxy.example, port: 443, cipher: aes-128-gcm, password: fixture, udp-over-tcp: true, smux: {enabled: true}}\n"
	const src = "proxies:\n" + node
	const valid = "  - {name: ok, type: trojan, server: node.example, port: 443, password: fixture}\n"
	r := inspectFixture(t, src+valid, ir.TargetSingBox)
	if r.OutputNodes != 1 || len(r.FilteredNodes) != 1 || !strings.Contains(r.FilteredNodes[0].Reason, "multiplex") {
		t.Errorf("invalid filtering: %+v", r.FilteredNodes)
	}
	e := dnsFixtureEngine(src)
	opts := dnsOptions(ir.TargetSingBox)
	var fail Error
	if _, err := e.Convert(t.Context(), opts); !errors.As(err, &fail) || fail.Code != "no_nodes" {
		t.Errorf("expected no_nodes, got %v", err)
	}
	opts.UDP = new(false)
	out, err := e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(string(out.Body), `"multiplex"`) || strings.Contains(string(out.Body), `"udp_over_tcp"`) {
		t.Errorf("udp=false failed: %v", err)
	}
	if proxy := fixtureMihomoNode(t, src); proxy["smux"] == nil || proxy["udp-over-tcp"] != true {
		t.Error("Mihomo options dropped")
	}
}

func TestSingBoxDefaultRouteAndDNSPools(t *testing.T) {
	for _, pool := range []string{`"https://one.example/dns-query"`, `"https://one.example/dns-query", "https://two.example/dns-query"`, `"https://one.example/dns-query#ecs=192.0.2.0/24"`, `"https://one.example/dns-query#ecs=192.0.2.0/24", "https://two.example/dns-query"`} {
		src := strings.Replace(dnsFragmentSource, "%s", pool, 1)
		body := convertFixture(t, src, ir.TargetSingBox, false)
		var cfg struct {
			DNS, Route struct {
				Final string
				Rules []map[string]any
			}
		}
		if err := json.Unmarshal(body, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Route.Final != "🐟 漏网之鱼" {
			t.Errorf("default final %q", cfg.Route.Final)
		}
		evaluate, ecs := false, false
		for _, rule := range cfg.DNS.Rules {
			evaluate = evaluate || rule["action"] == "evaluate"
			ecs = ecs || rule["client_subnet"] == "192.0.2.0/24"
		}
		if evaluate != strings.Contains(pool, "two.example") || ecs != strings.Contains(pool, "#ecs=") || cfg.DNS.Final == "" {
			t.Errorf("pool %s: %+v", pool, cfg.DNS)
		}
	}
}

func TestSingBoxNonterminalMatchRejected(t *testing.T) {
	f := stubFetcher{"[custom]\ncustom_proxy_group=Main`select`.*\nruleset=Main,[]MATCH\nruleset=REJECT,[]DOMAIN,ads.example\n"}
	e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetSingBox, SourceURLs: []string{"trojan://sample@node.example:443#node"}, ConfigURL: "https://config.example/custom.ini"}
	var fail Error
	if _, err := e.Convert(t.Context(), opts); !errors.As(err, &fail) || fail.Code != "config_invalid" {
		t.Errorf("expected config_invalid, got %v", err)
	}
}

func TestWireGuardOnlyListHasEmptyOutbounds(t *testing.T) {
	const source = `{"endpoints":[{"type":"wireguard","tag":"wg","private_key":"AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=","address":["10.0.0.1/32"],"peers":[{"address":"wg.example","port":51820,"public_key":"IiMkJSYnKCkqKywtLi8wMTIzNDU2Nzg5Ojs8PT4/QEE=","allowed_ips":["0.0.0.0/0"]}]}]}`
	var got struct{ Outbounds, Endpoints []map[string]any }
	if err := json.Unmarshal(convertFixture(t, source, ir.TargetSingBox, true), &got); err != nil || got.Outbounds == nil || len(got.Outbounds) != 0 || len(got.Endpoints) != 1 {
		t.Errorf("expected an empty array and one endpoint: %v, outbounds=%#v endpoints=%d", err, got.Outbounds, len(got.Endpoints))
	}
}

// The built-in rule set tags are unique. Supply a conflicting compiler
// result to exercise the full Convert and Inspect error mapping.
type duplicateRuleSetCompiler struct{}

func (duplicateRuleSetCompiler) CompileWithSources(context.Context, ir.ConversionOptions, []ir.ProxyNode, []ir.ProxyNode) (ruleset.Result, error) {
	return ruleset.Result{RuleSets: []ir.RemoteRuleSet{
		{Tag: "r", SingBoxURL: "https://a.example/r.srs"},
		{Tag: "r", SingBoxURL: "https://b.example/r.srs"},
	}}, nil
}

func TestSingBoxRuleConflictStatus(t *testing.T) {
	e := dnsFixtureEngine("trojan://fixture@n.example:443#n")
	e.rules = duplicateRuleSetCompiler{}
	for _, run := range []func(context.Context, ir.ConversionOptions) (Output, error){e.Convert, e.Inspect} {
		_, err := run(t.Context(), dnsOptions(ir.TargetSingBox))
		var got Error
		if !errors.As(err, &got) || got.Status != http.StatusUnprocessableEntity || got.Code != "rule_incompatible" || strings.Contains(got.Detail, ".example") {
			t.Errorf("unexpected error %+v", got)
		}
	}
}
