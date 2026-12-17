package engine

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/renderer"
)

func TestHTTPMethodAndHeaderCompatibility(t *testing.T) {
	const input = `{"outbounds":[{"type":"vless","tag":"n","server":"edge.example","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111","transport":{"type":"http","method":"POST","path":"/one","headers":{"x-test":"value"}}}]}`
	got, _ := fixtureMihomoNode(t, input)["http-opts"].(map[string]any)
	headers, _ := got["headers"].(map[string]any)
	if got["method"] != "POST" || !reflect.DeepEqual(headers["X-Test"], []any{"value"}) {
		t.Errorf("lost HTTP fields: %v", got)
	}
	for _, target := range []ir.Target{ir.TargetLoon, ir.TargetV2RayN, ir.TargetMixed} {
		requireFiltered(t, input, target, "请求方法")
		requireFiltered(t, strings.ReplaceAll(input, "POST", "GET"), target, "请求头")
	}
	const h2 = `proxies: [{name: n, type: vless, uuid: 11111111-1111-4111-8111-111111111111, server: edge.example, port: 443, network: h2, h2-opts: {path: /one, host: [edge.example], headers: {host: ignored.example, x-test: [one, two]}}}]`
	tr, _ := fixtureOutbounds(t, h2, true)["n"]["transport"].(map[string]any)
	h, _ := tr["headers"].(map[string]any)
	if tr["type"] != "http" || !reflect.DeepEqual(tr["host"], []any{"edge.example"}) || !reflect.DeepEqual(h["X-Test"], []any{"one", "two"}) || h["Host"] != nil {
		t.Errorf("lost H2 options: %v", tr)
	}
	post := strings.Replace(h2, "headers: {host: ignored.example, x-test: [one, two]}", "method: POST", 1)
	tr, _ = fixtureOutbounds(t, post, true)["n"]["transport"].(map[string]any)
	if tr["method"] != "POST" {
		t.Errorf("lost H2 method: %v", tr)
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetV2RayN, ir.TargetMixed} {
		requireFiltered(t, h2, target, "请求头")
		requireFiltered(t, post, target, "请求方法")
		if got := inspectFixture(t, strings.Replace(post, "POST", "get", 1), target); got.OutputNodes != 1 {
			t.Errorf("%s: GET and host rejected: %v", target, got.FilteredNodes)
		}
	}
}

func TestXHTTPHeaderCompatibility(t *testing.T) {
	const input = `proxies: [{name: n, type: vless, uuid: 11111111-1111-4111-8111-111111111111, server: edge.example, port: 443, network: xhttp, xhttp-opts: {path: /one, host: edge.example, headers: {host: ignored.example, x-test: value}}}]`
	opts, _ := fixtureMihomoNode(t, input)["xhttp-opts"].(map[string]any)
	if opts["host"] != "edge.example" || !reflect.DeepEqual(opts["headers"], map[string]any{"X-Test": "value"}) {
		t.Errorf("unexpected xhttp-opts: %v", opts)
	}
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetV2RayN, ir.TargetMixed} {
		requireFiltered(t, input, target, "请求头")
	}
	for _, bad := range []string{"{nested: true}", "[one, {nested: true}]", "one, X-Test: two"} {
		src := strings.Replace(input, "value", bad, 1)
		src = strings.Replace(src, "proxies: [", "proxies: [{name: ok, type: trojan, server: ok.example, port: 443, password: fixture}, ", 1)
		p, err := parser.ParseSubscription([]byte(src), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Name != "ok" || len(p.Meta.Warnings) == 0 {
			t.Errorf("invalid header not rejected with warning: nodes=%d warnings=%v err=%v", len(p.Nodes), p.Meta.Warnings, err)
		}
	}
}

func TestShareWebSocketPathEarlyData(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	for _, tc := range []struct {
		path, want string
		size       int
	}{
		{"/ws?ed=2048", "/ws", 2048}, {"/ws?ed=0", "/ws", 0}, {"/ws?ed=128&v=one", "/ws?v=one", 128}, {"/ws?ed=abc", "/ws?ed=abc", 0},
		{"/ws?ed=2048&token=a%20b", "/ws?token=a%20b", 2048},
		{"/a%2fb?z=1&ed=1024&x=%2f&x=a+b&bare#tail", "/a%2fb?z=1&x=%2f&x=a+b&bare#tail", 1024},
		{"/ws?z=a;b&empty=&ed=512", "/ws?z=a;b&empty=", 512},
		{"/ws?x=1&&ed=5&x=3", "/ws?x=1&&x=3", 5},
		{"/ws?ed=foo&ed=5&ed=5", "/ws?ed=foo", 5},
	} {
		vmess, _ := json.Marshal(map[string]string{"v": "2", "ps": "n", "net": "ws", "add": "ws.example", "port": "443", "id": id, "path": tc.path})
		for _, src := range []string{
			"vless://" + id + "@ws.example:443?type=ws&path=" + url.QueryEscape(tc.path) + "#n",
			"trojan://fixture@ws.example:443?type=ws&path=" + url.QueryEscape(tc.path) + "#n",
			"vmess://" + base64.StdEncoding.EncodeToString(vmess),
			strings.Replace(wsMH, "path: /chat", "path: '"+tc.path+"'", 1),
		} {
			src = strings.Replace(src, ", max-early-data: 2048, early-data-header-name: Sec-WebSocket-Protocol", "", 1)
			tr, _ := fixtureOutbounds(t, src, true)["n"]["transport"].(map[string]any)
			if tr["path"] != tc.want || tc.size == 0 && (tr["max_early_data"] != nil || tr["early_data_header_name"] != nil) ||
				tc.size > 0 && (tr["max_early_data"] != float64(tc.size) || tr["early_data_header_name"] != "Sec-WebSocket-Protocol") {
				t.Errorf("path %q: %v", tc.path, tr)
			}
		}
	}
}

func TestShareHysteriaProtocol(t *testing.T) {
	for _, proto := range []string{"faketcp", "wechat-video", "udp", ""} {
		for _, scheme := range []string{"hysteria", "hy"} {
			src := scheme + "://n.example:443?auth=fixture&upmbps=12&downmbps=42&protocol=" + proto + "#n"
			n, err := parser.ParseShareURI(src)
			if err != nil || n.Transport.Network != proto {
				t.Errorf("%s %s: got %q, %v", scheme, proto, n.Transport.Network, err)
			}
			uri, ok := renderer.EncodeShareURI(n)
			u, err := url.Parse(uri)
			want := proto
			if proto == "udp" {
				want = ""
			}
			if !ok || err != nil || u.Query().Get("protocol") != want {
				t.Errorf("%s: share protocol was not preserved", proto)
			}
			if proto != "" && proto != "udp" {
				if got := fixtureMihomoNode(t, src)["protocol"]; got != proto {
					t.Errorf("Mihomo got %v want %s", got, proto)
				}
				requireFiltered(t, src, ir.TargetSingBox, proto)
			}
		}
	}
}

func TestSimpleObfsShareAlias(t *testing.T) {
	const options = "obfs=http;obfs-host=example.com"
	src := "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:fixture")) + "@ss.example:443/?plugin=" + url.QueryEscape("simple-obfs;"+options) + "#n"
	n, err := parser.ParseShareURI(src)
	if err != nil || !n.PluginFromSIP003 || n.PluginRawOptions != options || n.Plugin != "obfs" || n.PluginOpts["mode"] != "http" || n.PluginOpts["host"] != "example.com" {
		t.Errorf("SIP003 alias lost: %s %v %v", n.Plugin, n.PluginOpts, err)
	}
	if got := fixtureMihomoNode(t, src); got["plugin"] != "obfs" || !reflect.DeepEqual(got["plugin-opts"], map[string]any{"mode": "http", "host": "example.com"}) {
		t.Error(got)
	}
	sg := fixtureOutbounds(t, src, true)["n"]
	if sg["plugin"] != "obfs-local" || sg["plugin_opts"] != options {
		t.Error(sg)
	}
	if body := string(convertFixture(t, src, ir.TargetSurge6, true)); !strings.Contains(body, "obfs=http") || !strings.Contains(body, "obfs-host=example.com") {
		t.Error(body)
	}
}
