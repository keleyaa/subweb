package engine

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/renderer"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

func TestSingBoxShadowsocksPluginsRemainIntact(t *testing.T) {
	source := `{"outbounds":[{"type":"shadowsocks","tag":"obfs","server":"proxy.example","server_port":443,"method":"aes-128-gcm","password":"fixture","plugin":"obfs-local","plugin_opts":"obfs=tls;obfs-host=cdn.example"}]}`
	f := stubFetcher{source}
	e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetSingBox, SourceURLs: []string{"https://source.example/sub"}, NodeListOnly: true}
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var sb struct {
		Outbounds []struct {
			Plugin  string `json:"plugin"`
			Options string `json:"plugin_opts"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(out.Body, &sb); err != nil {
		t.Fatal(err)
	}
	if len(sb.Outbounds) != 1 || sb.Outbounds[0].Plugin != "obfs-local" || sb.Outbounds[0].Options != "obfs=tls;obfs-host=cdn.example" {
		t.Fatalf("sing-box plugin was lost: %s", out.Body)
	}
	opts.Target = ir.TargetClash
	out, err = e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var clash struct {
		Proxies []struct {
			Plugin  string            `yaml:"plugin"`
			Options map[string]string `yaml:"plugin-opts"`
		} `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(out.Body, &clash); err != nil {
		t.Fatal(err)
	}
	if len(clash.Proxies) != 1 || clash.Proxies[0].Plugin != "obfs" || clash.Proxies[0].Options["mode"] != "tls" || clash.Proxies[0].Options["host"] != "cdn.example" {
		t.Fatalf("Mihomo plugin was lost: %s", out.Body)
	}
	opts.Target = ir.TargetMixed
	out, err = e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(string(out.Body))
	if err != nil {
		t.Fatal(err)
	}
	node, err := parser.ParseShareURI(strings.TrimSpace(string(data)))
	if err != nil || node.PluginFromSingBox || !node.PluginFromSIP003 || node.PluginRawOptions != "obfs=tls;obfs-host=cdn.example" {
		t.Fatalf("share link lost plugin: %+v %v", node, err)
	}
}

func TestSingBoxV2RayPluginReportsUnsupportedTargets(t *testing.T) {
	source := `{"outbounds":[{"type":"shadowsocks","tag":"ws","server":"proxy.example","server_port":443,"method":"aes-128-gcm","password":"fixture","plugin":"v2ray-plugin","plugin_opts":"tls;host=cdn.example;path=/"}]}`
	f := stubFetcher{source}
	e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{"https://source.example/sub"}, NodeListOnly: true}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		opts.Target = target
		out, err := e.Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), "plugin: v2ray-plugin") || !strings.Contains(string(out.Body), "host: cdn.example") || !strings.Contains(string(out.Body), "tls: true") {
			t.Fatalf("%s v2ray plugin not preserved: %v", target, err)
		}
	}
	opts.Target = ir.TargetSurge6
	_, err := e.Convert(t.Context(), opts)
	var convertErr Error
	if !errors.As(err, &convertErr) || convertErr.Code != "no_nodes" {
		t.Fatalf("expected explicit filtering: %v", err)
	}
	out, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var report inspect.Report
	if err := json.Unmarshal(out.Body, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.FilteredNodes) != 1 || !strings.Contains(report.FilteredNodes[0].Reason, "插件") {
		t.Fatalf("missing plugin diagnostic: %s", out.Body)
	}
	opts.Target = ir.TargetSingBox
	out, err = e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(string(out.Body), `"plugin_opts": "tls;host=cdn.example;path=/"`) {
		t.Fatalf("v2ray plugin lost: %s %v", out.Body, err)
	}
}

func TestMihomoV2RayPluginPreservesTLSAndMuxForSingBox(t *testing.T) {
	const source = `proxies:
  - name: test
    type: ss
    server: proxy.example
    port: 443
    cipher: aes-128-gcm
    password: fixture
    plugin: v2ray-plugin
    plugin-opts: {mode: websocket, tls: false, mux: false, host: cdn.example, path: /proxy}
`
	f := stubFetcher{source}
	e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetSingBox, SourceURLs: []string{"https://source.example/sub"}, NodeListOnly: true}
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var sb struct {
		Outbounds []struct {
			Plugin  string `json:"plugin"`
			Options string `json:"plugin_opts"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(out.Body, &sb); err != nil || len(sb.Outbounds) != 1 {
		t.Fatalf("invalid sing-box output: %s, %v", out.Body, err)
	}
	options := sb.Outbounds[0].Options
	if sb.Outbounds[0].Plugin != "v2ray-plugin" || strings.Contains(options, "tls=") || !strings.Contains(options, "mux=0") {
		t.Fatalf("plugin TLS or mux changed: %s", out.Body)
	}
	withUnsupportedOption := strings.Replace(source, "path: /proxy}", "path: /proxy, skip-cert-verify: true}", 1)
	f.body = withUnsupportedOption
	e = New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	var convertErr Error
	if _, err := e.Convert(t.Context(), opts); !errors.As(err, &convertErr) || convertErr.Code != "no_nodes" {
		t.Fatalf("unsupported TLS option was discarded: %v", err)
	}
}

func TestSingBoxObfsDefaultHostIsNotChanged(t *testing.T) {
	const source = `{"outbounds":[{"type":"shadowsocks","tag":"obfs","server":"proxy.example","server_port":443,"method":"aes-128-gcm","password":"fixture","plugin":"obfs-local","plugin_opts":"obfs=http"}]}`
	f := stubFetcher{source}
	e := New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{"https://source.example/sub"}, NodeListOnly: true}
	var convertErr Error
	if _, err := e.Convert(t.Context(), opts); !errors.As(err, &convertErr) || convertErr.Code != "no_nodes" {
		t.Fatalf("Mihomo would replace the empty source host with its own default: %v", err)
	}
	opts.Target = ir.TargetQuan
	if _, err := e.Convert(t.Context(), opts); err != nil {
		t.Fatalf("SIP003 share link should preserve the empty host: %v", err)
	}
}

func TestShadowsocksShareLinkPreservesEscapedPluginOptions(t *testing.T) {
	const source = `ss://YWVzLTEyOC1nY206cHc@proxy.example:443/?plugin=v2ray-plugin%3Bhost%3Dcdn.example%3Bpath%3D%2Fa%5C%3Bb%5C%3Dc%3Btls#example`
	node, err := parser.ParseShareURI(source)
	if err != nil || node.PluginOpts["path"] != "/a;b=c" {
		t.Fatalf("escaped options were not parsed: %+v %v", node, err)
	}
	encoded, ok := renderer.EncodeShareURI(node)
	if !ok {
		t.Fatal("share link was not rendered")
	}
	parsed, err := parser.ParseShareURI(encoded)
	if err != nil || parsed.PluginRawOptions != node.PluginRawOptions {
		t.Fatalf("escaped options changed on round trip: %+v %v", parsed, err)
	}
}
