package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestUnmatchedPolicyNeverBecomesDirect(t *testing.T) {
	const cfg = "https://cfg.example/a.ini"
	const groups = "[custom]\ncustom_proxy_group=Main`select`.*\ncustom_proxy_group=Nope`select`^ZZ$"
	const rules = "\nruleset=Nope,[]DOMAIN-SUFFIX,nope.example\nruleset=Main,[]FINAL\n"
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox, ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX} {
		t.Run(string(target), func(t *testing.T) {
			for _, explicit := range []bool{false, true} {
				ini := groups
				if explicit {
					ini += "`[]DIRECT"
				}
				f := stubFetcher{ini + rules}
				e := New(f, ruleset.New(f, 8, 1<<20, 0))
				opts := ir.ConversionOptions{Target: target, SourceURLs: []string{"trojan://fixture@n.example:443#n"}, ConfigURL: cfg}
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				warning := strings.Join(out.Meta.Warnings, " ")
				if explicit {
					if strings.Contains(warning, "Nope") {
						t.Errorf("warned on explicit DIRECT: %s", warning)
					}
					continue
				}
				if !strings.Contains(warning, "Nope") || !strings.Contains(warning, "1 条") {
					t.Errorf("missing named warning and count: %s", warning)
				}
				if target == ir.TargetSingBox {
					var config struct {
						Route struct {
							Rules []struct {
								Action string
								Suffix []string `json:"domain_suffix"`
							}
						}
					}
					if err := json.Unmarshal(out.Body, &config); err != nil {
						t.Fatal(err)
					}
					found := false
					for _, rule := range config.Route.Rules {
						if len(rule.Suffix) > 0 && strings.TrimPrefix(rule.Suffix[0], ".") == "nope.example" && rule.Action == "reject" {
							found = true
						}
					}
					if !found {
						t.Error("missing reject action")
					}
				} else if !strings.Contains(strings.ToLower(string(out.Body)), "nope.example,reject") && !strings.Contains(strings.ToLower(string(out.Body)), "nope.example, reject") {
					t.Error("missing reject route")
				}
				report, err := e.Inspect(t.Context(), opts)
				if err != nil || !strings.Contains(strings.Join(report.Meta.Warnings, " "), "Nope") {
					t.Errorf("inspection warning missing: %v", err)
				}
				opts.StrictDNS = true
				_, err = e.Convert(t.Context(), opts)
				var problem Error
				if !errors.As(err, &problem) || problem.Status != 422 || problem.Code != "config_invalid" || !strings.Contains(problem.Detail, "Nope") {
					t.Errorf("strict error: %v", err)
				}
			}
		})
	}
}

func TestSingBoxFilteredGroupRejects(t *testing.T) {
	const cfg = "https://cfg.example/group.ini"
	opts := dnsOptions(ir.TargetSingBox)
	opts.ConfigURL = cfg
	f := dialerFetcher{
		opts.SourceURLs[0]: "proxies:\n  - {name: n, type: trojan, server: n.example, port: 443, password: fixture}\n  - {name: JP1, type: ss, server: jp.example, port: 443, password: fixture, cipher: aes-128-gcm, udp-over-tcp: true, smux: {enabled: true}}\n",
		cfg:                "[custom]\ncustom_proxy_group=Main`select`.*\ncustom_proxy_group=JP`select`^JP\nruleset=JP,[]DOMAIN,jp.example\nruleset=JP,[]FINAL\n",
	}
	out, err := New(f, ruleset.New(f, 8, 1<<20, 0)).Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	warnings := strings.Join(out.Meta.Warnings, " ")
	if !strings.Contains(warnings, "JP") || !strings.Contains(warnings, "2 条") || strings.Contains(string(out.Body), `"tag": "JP"`) || strings.Count(string(out.Body), `"action": "reject"`) < 2 {
		t.Errorf("missing rejection: %s", warnings)
	}
}

func TestConvertRepeatedINISelectors(t *testing.T) {
	opts := dnsOptions(ir.TargetClash)
	opts.ConfigURL = "https://cfg.example/group.ini"
	const source = "proxies: [{name: n, type: trojan, server: n.example, port: 443, password: fixture}]"
	f := dialerFetcher{opts.SourceURLs[0]: source, opts.ConfigURL: "[custom]\ncustom_proxy_group=Main`select`^n$" + strings.Repeat("`z", 200000) + "\n"}
	e := NewWithTimeout(f, ruleset.New(f, 8, 1<<20, 0), 3*time.Second)
	if _, err := e.Convert(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
}

func TestEmptyPolicyWithAllNodesFiltered(t *testing.T) {
	const ini = "[custom]\ncustom_proxy_group=Main`select`.*\ncustom_proxy_group=Nope`select`^JP\nruleset=Nope,[]FINAL\n"
	for _, tc := range []struct {
		target ir.Target
		source string
	}{
		{ir.TargetQuan, "trojan://fixture@one.example:443#JP"},
		{ir.TargetSingBox, "proxies:\n  - {name: JP, type: ss, server: jp.example, port: 443, password: fixture, cipher: aes-128-gcm, udp-over-tcp: true, smux: {enabled: true}}\n"},
	} {
		opts := dnsOptions(tc.target)
		opts.ConfigURL = "https://cfg.example/check.ini"
		f := dialerFetcher{opts.SourceURLs[0]: tc.source, opts.ConfigURL: ini}
		e := New(f, ruleset.New(f, 8, 1<<20, 0))
		_, err := e.Convert(t.Context(), opts)
		var ce Error
		if !errors.As(err, &ce) || ce.Code != "no_nodes" || !strings.Contains(ce.Detail, "Nope") {
			t.Errorf("%s missing group in conversion: %v", tc.target, err)
		}
		diag, err := e.Inspect(t.Context(), opts)
		if err != nil || !strings.Contains(string(diag.Body), "Nope") || !strings.Contains(string(diag.Body), "1 条") || !strings.Contains(string(diag.Body), `"outputNodes": 0`) {
			t.Errorf("%s missing zero-output diagnostics: %v", tc.target, err)
		}
		opts.StrictDNS = true
		_, err = e.Convert(t.Context(), opts)
		if !errors.As(err, &ce) || ce.Code != "node_incompatible" || ce.Status != 422 {
			t.Errorf("%s missing node incompatibility: %v", tc.target, err)
		}
		// User exclusion bypasses target compatibility but still empties the group.
		opts.Exclude = "^JP$"
		_, err = e.Convert(t.Context(), opts)
		if !errors.As(err, &ce) || ce.Code != "config_invalid" || ce.Status != 422 || !strings.Contains(ce.Detail, "Nope") {
			t.Errorf("%s unnamed strict result: %v", tc.target, err)
		}
	}
}
