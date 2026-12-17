package engine

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func directSource41(opts string) string {
	src := detour40("local", `{"type":"direct","tag":"local",`+opts+`}`)
	return `{"route":{"default_domain_resolver":"other"},"dns":{"servers":[{"type":"udp","tag":"other","server":"192.0.2.1"},{"type":"udp","tag":"main","server":"192.0.2.55","server_port":5353}],"final":"other"},` + src[1:]
}

func TestR41DirectOptions(t *testing.T) {
	for _, tc := range []struct{ id, options string }{
		{"network", `"network_type":["wifi","ethernet"]`},
		{"signed", `"connect_timeout":"-1s","tcp_keep_alive":"-1s","tcp_keep_alive_interval":"-1s","fallback_delay":"-1s","domain_resolver":{"server":"main","timeout":"-1s"}`},
		{"null-resolver-options", `"domain_resolver":{"server":"main","strategy":null,"disable_cache":null,"disable_optimistic_cache":null,"client_subnet":null,"rewrite_ttl":null}`},
		{"strategy", `"network_strategy":"hybrid"`},
		{"fallback", `"network_strategy":"fallback","network_type":"wifi","fallback_network_type":["cellular","other"],"fallback_delay":"2s"`},
		{"resolver", `"domain_resolver":{"server":"main","strategy":"prefer_ipv4","timeout":"7s","disable_cache":true,"disable_optimistic_cache":true,"rewrite_ttl":3600,"client_subnet":"192.0.2.0/24"}`},
		{"string", `"domain_resolver":"main"`},
		{"tcp", `"connect_timeout":"2s","tcp_multi_path":false,"tcp_fast_open":true,"udp_fragment":false`},
		{"mark", `"routing_mark":"0x0","tcp_keep_alive":"2m","tcp_keep_alive_interval":"1m"`},
	} {
		t.Run(tc.id, func(t *testing.T) {
			src := directSource41(tc.options)
			id := "03-" + tc.id
			dumpR41(t, id+"-input", ir.TargetSingBox, []byte(src), inspect.Report{})
			out := intactR41(t, id, src, dnsOptions(ir.TargetSingBox))
			_, root, _ := inspectOutbound40(t, out.Body)
			var cfg struct {
				DNS       struct{ Servers []map[string]any }
				Outbounds []map[string]any
			}
			if err := json.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			var want, got map[string]any
			if err := json.Unmarshal([]byte("{"+tc.options+"}"), &want); err != nil {
				t.Fatal(err)
			}
			if tc.id == "null-resolver-options" {
				want["domain_resolver"] = map[string]any{"server": "main"}
			}
			for _, ob := range cfg.Outbounds {
				if ob["tag"] == root {
					got = ob
				}
			}
			if got["type"] != "direct" || root == "direct" {
				t.Fatalf("missing direct %v", got)
			}
			delete(got, "type")
			delete(got, "tag")
			if r := got["domain_resolver"]; r != nil {
				tag := r
				if obj, ok := r.(map[string]any); ok {
					tag = obj["server"]
					obj["server"] = "main"
				} else {
					got["domain_resolver"] = "main"
				}
				matched := 0
				for _, s := range cfg.DNS.Servers {
					if s["tag"] == tag && s["type"] == "udp" && s["server"] == "192.0.2.55" && s["server_port"] == float64(5353) {
						matched++
					}
				}
				if matched != 1 || tag == "main" {
					t.Errorf("unbound resolver %v: %v", tag, cfg.DNS.Servers)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %v want %v", got, want)
			}
		})
	}
}

func TestR41DirectOptionLoss(t *testing.T) {
	for i, tc := range []struct{ options, why string }{
		{`"network_type":["wifi","do-not-print"]`, "network_type"},
		{`"network_strategy":false`, "network_strategy"},
		{`"fallback_network_type":{"nested":"do-not-print"}`, "fallback_network_type"},
		{`"domain_resolver":{"server":"main","rewrite_ttl":-1}`, "domain_resolver"},
		{`"domain_resolver":{"server":"main","timeout":null}`, "domain_resolver"},
		{`"domain_resolver":{"server":"main","unknown":"do-not-print"}`, "domain_resolver"},
		{`"connect_timeout":null`, "connect_timeout"},
		{`"routing_mark":null`, "routing_mark"},
		{`"domain_resolver":{"server":"main","timeout":"do-not-print"}`, "domain_resolver"},
		{`"domain_resolver":"do-not-print"`, "无法重绑 DNS 解析器"},
		{`"domain_resolver":{"server":"main","client_subnet":"do-not-print"}`, "domain_resolver"},
		{`"network_strategy":"hybrid","bind_interface":"lo0"`, "冲突"},
		{`"netns":"do-not-print"`, "暂不支持"},
		{`"protect_path":"do-not-print"`, "暂不支持"},
		{`"do-not-print":"unknown"`, "暂不支持"},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := directSource41(tc.options)
			opts := dnsOptions(ir.TargetSingBox)
			out, rep := convertR41(t, fmt.Sprintf("03-loss-%d", i), src, opts)
			if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit" || !strings.Contains(rep.FilteredNodes[0].Reason, tc.why) || strings.Contains(string(out.Body)+strings.Join(rep.Warnings, " "), "do-not-print") {
				t.Errorf("loss: %v", rep.FilteredNodes)
			}
			checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Exit", tc.why)
		})
	}
}

func TestR41ResolverBinding(t *testing.T) {
	src := directSource41(`"domain_resolver":"main"`)
	for _, tc := range []struct {
		id, src  string
		preserve bool
	}{
		{"no-preserve", src, false},
		{"ambiguous", strings.Replace(src, `"tag":"other"`, `"tag":"main"`, 1), true},
		{"dependent", strings.Replace(src, `"tag":"main"`, `"tag":"main","detour":"Exit"`, 1), true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			opts := dnsOptions(ir.TargetSingBox)
			opts.Preserve = tc.preserve
			_, rep := convertR41(t, "03-bind-"+tc.id, tc.src, opts)
			if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || !strings.Contains(rep.FilteredNodes[0].Reason, "无法重绑 DNS 解析器") {
				t.Errorf("unbound resolver: %v", rep.FilteredNodes)
			}
			checkR40Strict(t, fidelityEngine(tc.src), opts, "node_incompatible", "Exit", "无法重绑 DNS 解析器")
		})
	}
}

func TestR41OptionalNull(t *testing.T) {
	for _, tc := range []struct{ id, kind, option string }{
		{"default", "selector", `"default":null`},
		{"url", "urltest", `"url":null`},
		{"tolerance", "urltest", `"tolerance":null`},
		{"interrupt", "selector", `"interrupt_exist_connections":null`},
		{"null", "direct", `"bind_interface":null`},
		{"empty", "direct", `"bind_interface":""`},
		{"empty-resolver", "direct", `"domain_resolver":""`},
		{"network", "direct", `"network_type":null,"network_strategy":null,"fallback_network_type":null`},
		{"unset-local", "direct", `"netns":null,"protect_path":null`},
		{"optional", "direct", `"udp_fragment":null,"tcp_fast_open":null,"domain_resolver":null`},
	} {
		t.Run(tc.id, func(t *testing.T) {
			group := `{"type":"` + tc.kind + `","tag":"Proxy","outbounds":["Entry"],` + tc.option + `}`
			if tc.kind == "direct" {
				group = `{"type":"selector","tag":"Proxy","outbounds":["Entry","local"]},{"type":"direct","tag":"local",` + tc.option + `}`
			}
			src := detour40("Proxy", group)
			id := "05-" + tc.id
			dumpR41(t, id+"-input", ir.TargetSingBox, []byte(src), inspect.Report{})
			out := intactR41(t, id, src, dnsOptions(ir.TargetSingBox))
			all, root, entry := inspectOutbound40(t, out.Body)
			g := all[root]
			if g.Default != "" || g.Interrupt != nil || g.Tolerance != 0 || g.URL != "" || len(g.Members) == 0 || g.Members[0] != entry || tc.kind == "direct" && (len(g.Members) != 2 || g.Members[1] != "direct") {
				t.Errorf("optional not omitted: %v", g)
			}
			var doc struct{ Outbounds []map[string]any }
			if err := json.Unmarshal(out.Body, &doc); err != nil {
				t.Fatal(err)
			}
			for _, ob := range doc.Outbounds {
				if ob["tag"] == root {
					for _, key := range []string{"default", "interrupt_exist_connections", "url", "tolerance"} {
						if _, ok := ob[key]; ok {
							t.Errorf("%s must be absent", key)
						}
					}
				}
			}
		})
	}
	for i, field := range []string{"interval", "idle_timeout"} {
		src := detour40("Proxy", `{"type":"urltest","tag":"Proxy","outbounds":["Entry"],"`+field+`":null}`)
		opts := dnsOptions(ir.TargetSingBox)
		_, rep := convertR41(t, fmt.Sprintf("05-invalid-%d", i), src, opts)
		if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 {
			t.Errorf("invalid duration retained: %v", rep)
		}
		checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", field)
	}
}
