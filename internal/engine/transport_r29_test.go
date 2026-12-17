package engine

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func fixtureMihomoNode(t *testing.T, input string) map[string]any {
	t.Helper()
	var cfg struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	body := convertFixture(t, input, ir.TargetClash, true)
	if err := yaml.Unmarshal(body, &cfg); err != nil || len(cfg.Proxies) != 1 {
		t.Fatalf("expected one proxy: %v %s", err, body)
	}
	return cfg.Proxies[0]
}

func requireFiltered(t *testing.T, input string, target ir.Target, reason string) {
	t.Helper()
	report := inspectFixture(t, input, target)
	if report.OutputNodes != 0 || len(report.FilteredNodes) != 1 || !strings.Contains(report.FilteredNodes[0].Reason, reason) {
		t.Errorf("%s: expected %q, got %+v", target, reason, report.FilteredNodes)
	}
}

func TestHTTPProxyRequestOptions(t *testing.T) {
	const single = `proxies: [{type: http, name: n, server: proxy.example, port: 443, tls: true, headers: {Host: edge.example, X-Region: "one, two"}}]`
	const multi = `{"outbounds":[{"type":"http","tag":"n","server":"proxy.example","server_port":443,"path":"/connect","headers":{"Host":"edge.example","X-Region":["one","two"]}}]}`
	expected := map[string]any{"Host": "edge.example", "X-Region": "one, two"}
	if got := fixtureMihomoNode(t, single)["headers"]; !reflect.DeepEqual(got, expected) {
		t.Error(got)
	}
	sg := fixtureOutbounds(t, single, true)["n"]
	if !reflect.DeepEqual(sg["headers"], expected) || sg["transport"] != nil {
		t.Error(sg)
	}
	if got := fixtureMihomoNode(t, string(convertFixture(t, single, ir.TargetSingBox, true)))["headers"]; !reflect.DeepEqual(got, expected) {
		t.Error(got)
	}
	for _, list := range []bool{true, false} {
		got := fixtureOutbounds(t, multi, list)["n"]
		if got["path"] != "/connect" || got["transport"] != nil || !reflect.DeepEqual(got["headers"], map[string]any{"Host": "edge.example", "X-Region": []any{"one", "two"}}) {
			t.Error(got)
		}
	}
	requireFiltered(t, multi, ir.TargetClash, "路径")
	requireFiltered(t, strings.ReplaceAll(multi, `"path":"/connect",`, ""), ir.TargetClash, "多值")
	requireFiltered(t, single, ir.TargetMixed, "请求头")
}

const wsSG = `{"outbounds":[{"type":"vless","tag":"n","server":"proxy.example","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111","transport":{"type":"ws","path":"/chat","headers":{"Host":"edge.example"},"max_early_data":2048,"early_data_header_name":"Sec-WebSocket-Protocol"}}]}`
const wsMH = `proxies: [{name: n, type: vless, uuid: 11111111-1111-4111-8111-111111111111, server: proxy.example, port: 443, network: ws, ws-opts: {path: /chat, headers: {Host: edge.example}, max-early-data: 2048, early-data-header-name: Sec-WebSocket-Protocol}}]`

func TestWebSocketEarlyDataRoundTrip(t *testing.T) {
	for _, src := range []string{wsSG, wsMH} {
		ob := fixtureOutbounds(t, src, true)["n"]
		transport, _ := ob["transport"].(map[string]any)
		if transport["max_early_data"] != float64(2048) || transport["early_data_header_name"] != "Sec-WebSocket-Protocol" || transport["path"] != "/chat" {
			t.Error(transport)
		}
		ws, _ := fixtureMihomoNode(t, src)["ws-opts"].(map[string]any)
		if ws["max-early-data"] != 2048 || ws["early-data-header-name"] != "Sec-WebSocket-Protocol" || ws["path"] != "/chat" {
			t.Error(ws)
		}
		if report := inspectFixture(t, src, ir.TargetMixed); report.OutputNodes != 1 {
			t.Error(report.FilteredNodes)
		}
		requireFiltered(t, strings.ReplaceAll(src, "Sec-WebSocket-Protocol", "X-Custom"), ir.TargetMixed, "首包")
		disabled := strings.ReplaceAll(src, "2048", "0")
		if report := inspectFixture(t, disabled, ir.TargetMixed); report.OutputNodes != 1 {
			t.Error(report.FilteredNodes)
		}
	}
}

func TestUDPOverTCPVersions(t *testing.T) {
	const sb = `{"outbounds":[{"tag":"n","type":"shadowsocks","server":"proxy.example","server_port":443,"method":"aes-128-gcm","password":"fixture","udp_over_tcp":OPTION}]}`
	const mh = `proxies: [{name: n, type: ss, server: proxy.example, port: 443, cipher: aes-128-gcm, password: fixture, udp-over-tcp: OPTION}]`
	for _, tc := range []struct {
		input, option string
		version       int
	}{
		{sb, "true", 2}, {sb, `{"enabled":true,"version":1}`, 1}, {sb, `{"enabled":true}`, 2},
		{mh, "true", 1}, {mh, "true, udp-over-tcp-version: 2", 2},
		{sb, "false", 0}, {sb, `{"enabled":false,"version":1}`, 0}, {mh, "false, udp-over-tcp-version: 1", 0},
	} {
		input := strings.ReplaceAll(tc.input, "OPTION", tc.option)
		sg := fixtureOutbounds(t, input, true)["n"]
		cl := fixtureMihomoNode(t, input)
		if tc.version == 0 {
			if sg["udp_over_tcp"] != nil || cl["udp-over-tcp"] != nil {
				t.Error(sg, cl)
			}
			continue
		}
		if !reflect.DeepEqual(sg["udp_over_tcp"], map[string]any{"enabled": true, "version": float64(tc.version)}) || cl["udp-over-tcp"] != true || cl["udp-over-tcp-version"] != tc.version {
			t.Error(sg, cl)
		}
		requireFiltered(t, input, ir.TargetMixed, "UDP over TCP")
		opts := dnsOptions(ir.TargetSingBox)
		opts.NodeListOnly = true
		disabled := false
		opts.UDP = &disabled
		out, err := dnsFixtureEngine(input).Convert(t.Context(), opts)
		if err != nil || strings.Contains(string(out.Body), "udp_over_tcp") || !strings.Contains(string(out.Body), `"network"`) {
			t.Errorf("disabled UDP: %v %s", err, out.Body)
		}
	}
	const socks = `{"outbounds":[{"type":"socks","tag":"n","server":"proxy.example","server_port":1080,"udp_over_tcp":true}]}`
	if got := fixtureOutbounds(t, socks, true)["n"]; got["udp_over_tcp"] == nil {
		t.Error(got)
	}
	requireFiltered(t, socks, ir.TargetClash, "UDP over TCP")
}

func TestTransportHeaderListsAndPathWarnings(t *testing.T) {
	const template = `{"outbounds":[{"type":"vmess","tag":"n","server":"proxy.example","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111","transport":{"type":"NET","path":"/one","headers":{"Host":"edge.example","X-Region":["west","east, central"]}}}]}`
	for _, network := range []string{"http", "ws", "httpupgrade"} {
		src := strings.ReplaceAll(template, "NET", network)
		tr, _ := fixtureOutbounds(t, src, true)["n"]["transport"].(map[string]any)
		h, _ := tr["headers"].(map[string]any)
		if !reflect.DeepEqual(h["X-Region"], []any{"west", "east, central"}) || network != "ws" && h["Host"] != nil || network == "ws" && h["Host"] != "edge.example" {
			t.Errorf("%s: %v", network, tr)
		}
		if network != "http" {
			requireFiltered(t, src, ir.TargetClash, "多值")
		}
	}
	const mh = `proxies: [{name: n, type: vmess, server: n.example, port: 443, uuid: 11111111-1111-4111-8111-111111111111, network: http, http-opts: {path: [/one, /two], headers: {Host: [a.example, b.example], X-Region: [one, two]}}}]`
	sg := fixtureOutbounds(t, mh, true)["n"]
	tr, _ := sg["transport"].(map[string]any)
	if tr["path"] != "/one" || !reflect.DeepEqual(tr["host"], []any{"a.example", "b.example"}) {
		t.Error(tr)
	}
	if !strings.Contains(strings.Join(inspectFixture(t, mh, ir.TargetSingBox).Warnings, " "), "首个路径") {
		t.Error("no path warning")
	}
	back := fixtureMihomoNode(t, string(convertFixture(t, mh, ir.TargetSingBox, true)))
	raw, _ := json.Marshal(back["http-opts"])
	if !strings.Contains(string(raw), `"X-Region":["one","two"]`) || !strings.Contains(string(raw), `"Host":["a.example","b.example"]`) {
		t.Error(string(raw))
	}
}

func TestEarlyDataQueryAndFieldValidation(t *testing.T) {
	src := strings.Replace(wsMH, "path: /chat", `path: "/chat?ed=512&key=one%20two"`, 1)
	tr, _ := fixtureOutbounds(t, src, true)["n"]["transport"].(map[string]any)
	if tr["max_early_data"] != float64(512) || tr["path"] != "/chat?key=one%20two" || tr["early_data_header_name"] != "Sec-WebSocket-Protocol" {
		t.Error(tr)
	}
	ignored := strings.Replace(wsMH, "network: ws", "network: tcp", 1)
	if got := fixtureOutbounds(t, ignored, true)["n"]; got["transport"] != nil {
		t.Error(got)
	}
	const valid = `{"type":"http","tag":"ok","server":"proxy.example","server_port":80}`
	for _, value := range []string{"-1", "1.5", "4294967296", `"abc"`} {
		mixed := strings.Replace(strings.Replace(wsSG, "2048", value, 1), `"outbounds":[`, `"outbounds":[`+valid+",", 1)
		if ob := fixtureOutbounds(t, mixed, true); len(ob) != 1 || ob["ok"] == nil {
			t.Error(value, ob)
		}
	}
}

func TestUDPOverTCPAndMultiplex(t *testing.T) {
	const input = `{"outbounds":[
 {"tag":"normal","type":"shadowsocks","server":"a.example","server_port":443,"method":"aes-128-gcm","password":"test","multiplex":{"enabled":true},"udp_over_tcp":true},
 {"tag":"invalid","type":"shadowsocks","server":"b.example","server_port":443,"method":"aes-128-gcm","password":"test","udp_over_tcp":{"enabled":true,"version":3}},
 {"tag":"inactive","type":"shadowsocks","server":"c.example","server_port":443,"method":"aes-128-gcm","password":"test","udp_over_tcp":{"version":1},"multiplex":{"enabled":true}}]}`
	ob := fixtureOutbounds(t, input, true)
	if len(ob) != 2 || ob["normal"]["udp_over_tcp"] == nil || ob["normal"]["multiplex"] != nil || ob["inactive"]["udp_over_tcp"] != nil || ob["inactive"]["multiplex"] == nil {
		t.Error(ob)
	}
}
