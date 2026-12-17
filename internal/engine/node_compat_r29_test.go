package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func convertFixture(t *testing.T, input string, target ir.Target, list bool) []byte {
	t.Helper()
	opts := dnsOptions(target)
	opts.NodeListOnly = list
	out, err := dnsFixtureEngine(input).Convert(t.Context(), opts)
	if err != nil {
		t.Fatalf("convert to %s (list=%t): %v", target, list, err)
	}
	return out.Body
}

func inspectFixture(t *testing.T, input string, target ir.Target) inspect.Report {
	t.Helper()
	opts := dnsOptions(target)
	opts.NodeListOnly = true
	out, err := dnsFixtureEngine(input).Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var report inspect.Report
	if err := json.Unmarshal(out.Body, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func fixtureOutbounds(t *testing.T, input string, list bool) map[string]map[string]any {
	t.Helper()
	var cfg struct{ Outbounds []map[string]any }
	body := convertFixture(t, input, ir.TargetSingBox, list)
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	nodes := map[string]map[string]any{}
	for _, ob := range cfg.Outbounds {
		tag, ok := ob["tag"].(string)
		if !ok || tag == "" || nodes[tag] != nil {
			t.Fatalf("invalid or duplicate tag: %v", ob)
		}
		nodes[tag] = ob
	}
	return nodes
}

func TestSingBoxTUICHeartbeatValidation(t *testing.T) {
	const source = `{"type":"tuic","tag":"VALUE","server":"n.example","server_port":443,"uuid":"11111111-1111-1111-1111-111111111111","password":"fixture","heartbeat":"VALUE","tls":{"enabled":true}}`
	var nodes []string
	for _, value := range []string{"2s", "500us", "500", "9223372036854", "9223372036855", "1e15", "-1s", "0ms", "bad"} {
		nodes = append(nodes, strings.ReplaceAll(source, "VALUE", value))
	}
	input := `{"outbounds":[` + strings.Join(nodes, ",") + `]}`
	out := fixtureOutbounds(t, input, true)
	if len(out) != 4 || out["2s"]["heartbeat"] != "2s" || out["500us"]["heartbeat"] != "500us" || out["500"]["heartbeat"] != "500ms" || out["9223372036854"]["heartbeat"] != "9223372036854ms" {
		t.Errorf("unexpected TUIC output: %v", out)
	}
	report := inspectFixture(t, input, ir.TargetSingBox)
	if report.OutputNodes != 4 || len(report.FilteredNodes) != 5 {
		t.Fatalf("unexpected counts: %+v", report)
	}
	for _, filtered := range report.FilteredNodes {
		if !strings.Contains(filtered.Reason, "心跳") {
			t.Error(filtered)
		}
	}
}

func TestSingBoxSOCKSVersions(t *testing.T) {
	const input = `{"outbounds":[
 {"type":"socks","tag":"four","server":"a.example","server_port":1080,"version":"4","username":"fixture","network":"tcp"},
 {"type":"socks","tag":"four-a","server":"b.example","server_port":1080,"version":"4a"},
 {"type":"socks","tag":"five","server":"c.example","server_port":1080,"version":"5"},
 {"type":"socks","tag":"default-version","server":"d.example","server_port":1080},
 {"type":"socks","tag":"unknown","server":"e.example","server_port":1080,"version":"6"}]}`
	for _, list := range []bool{true, false} {
		out := fixtureOutbounds(t, input, list)
		if out["four"]["version"] != "4" || out["four"]["username"] != "fixture" || out["four"]["network"] != "tcp" || out["four-a"]["version"] != "4a" || out["five"]["version"] != "5" || out["default-version"]["version"] != "5" || out["unknown"] != nil {
			t.Errorf("list=%t: %+v", list, out)
		}
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetMixed, ir.TargetSurge6} {
		report := inspectFixture(t, input, target)
		if report.InputNodes != 5 || report.OutputNodes != 2 || len(report.FilteredNodes) != 3 || !strings.Contains(strings.ToLower(report.FilteredNodes[0].Reason), "socks4") || !strings.Contains(report.FilteredNodes[2].Reason, "version") {
			t.Errorf("%s: %+v", target, report)
		}
	}
}

func TestSingBoxImplicitTagReferences(t *testing.T) {
	const input = `{"outbounds":[{"type":"direct"},{"type":"socks","server":"a.example","server_port":1080,"detour":"0"},{"type":"http","tag":"other","server":"b.example","server_port":80,"detour":"1"}],
 "dns":{"servers":[{"type":"udp","server":"192.0.2.53","detour":"1"}],"rules":[{"domain":"test.example","server":"0"},{"domain":"unset.example","server":""}]}}`
	p, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 2 || p.Nodes[0].Name != "1" || p.Nodes[0].DialerProxy != "" || p.Nodes[1].DialerProxy != "1" || len(p.DNS.Policies) != 1 || p.DNS.Policies[0].Pattern != "test.example" || p.DNS.DroppedPolicies != 1 || p.DNS.FinalServer == nil || p.DNS.FinalServer.DetourTag != "1" {
		t.Fatalf("profile=%+v error=%v", p, err)
	}
	out := fixtureOutbounds(t, input, true)
	if out["1"]["detour"] != nil || out["other"]["detour"] != "1" {
		t.Error(out)
	}
	alone := fixtureOutbounds(t, `{"outbounds":[{"type":"socks","server":"n.example","server_port":1080}]}`, true)
	if len(alone) != 1 || alone["0"]["server"] != "n.example" {
		t.Error(alone)
	}
	dup := strings.Replace(input, `{"type":"direct"}`, `{"type":"direct","tag":"1"}`, 1)
	p, err = parser.ParseSubscription([]byte(dup), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 2 || p.Nodes[0].Name == "1" || p.Nodes[1].Name != "other" || p.Nodes[1].DialerProxy != "" {
		t.Errorf("explicit direct tag did not take precedence over the implicit index: %+v, %v", p.Nodes, err)
	}
}

func TestHysteriaEncodedAuthRoundTrip(t *testing.T) {
	const sg = `{"outbounds":[
 {"type":"hysteria","tag":"text","auth":"Zml4dHVyZQ==","server":"a.example","server_port":443,"tls":{"enabled":true}},
 {"type":"hysteria","tag":"bytes","auth":"/wAB","server":"b.example","server_port":443,"tls":{"enabled":true}},
 {"type":"hysteria","tag":"invalid","auth":"bad!","server":"c.example","server_port":443,"tls":{"enabled":true}},
 {"type":"hysteria","tag":"literal","auth_str":"Zml4dHVyZQ==","server":"d.example","server_port":443,"tls":{"enabled":true}}]}`
	const mh = `proxies:
 - {name: text, type: hysteria, auth: "Zml4dHVyZQ==", server: a.example, port: 443, up: 10, down: 10}
 - {name: bytes, type: hysteria, auth: "/wAB", server: b.example, port: 443, up: 10, down: 10}
 - {name: invalid, type: hysteria, auth: "bad!", server: c.example, port: 443, up: 10, down: 10}
 - {name: literal, type: hysteria, auth-str: "Zml4dHVyZQ==", server: d.example, port: 443, up: 10, down: 10}`
	for _, input := range []string{sg, mh} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
			converted := convertFixture(t, input, target, true)
			out := fixtureOutbounds(t, string(converted), true)
			if len(out) != 3 || out["text"]["auth_str"] != "fixture" || out["literal"]["auth_str"] != "Zml4dHVyZQ==" || out["bytes"]["auth"] != "/wAB" || out["bytes"]["auth_str"] != nil {
				t.Errorf("%s: %+v", target, out)
			}
		}
		report := inspectFixture(t, input, ir.TargetMixed)
		if report.OutputNodes != 2 || len(report.FilteredNodes) != 2 || !strings.Contains(report.FilteredNodes[0].Reason, "Hysteria") ||
			!strings.Contains(report.FilteredNodes[1].Reason, "auth") {
			t.Errorf("share result: %+v", report)
		}
	}
}

func TestHysteriaAuthPrecedence(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{`{"outbounds":[{"type":"hysteria","tag":"n","server":"n.example","server_port":443,"auth_str":"literal","auth":"Zml4dHVyZQ==","tls":{"enabled":true}}]}`, "literal"},
		{`proxies: [{type: hysteria, name: n, server: n.example, port: 443, auth-str: literal, auth: "Zml4dHVyZQ=="}]`, "fixture"},
		{`hysteria://n.example:443?auth=Zml4dHVyZQ%3D%3D#n`, "Zml4dHVyZQ=="},
	} {
		if got := fixtureOutbounds(t, tc.source, true)["n"]["auth_str"]; got != tc.want {
			t.Errorf("got %v, want %v", got, tc.want)
		}
	}
}
