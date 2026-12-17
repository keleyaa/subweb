package parser

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestURIHostAndHoppingValidation(t *testing.T) {
	for _, host := range []string{"a,b", `a"b`, "a:b", "a b", "-bad.test", "bad..test", "[proxy.example]", "2001:db8::1", "[fe80::1%25en,0]"} {
		line := "trojan://fixture@" + host + ":443"
		if _, err := ParseShareURI(line); err == nil {
			t.Errorf("invalid host %q accepted", host)
		}
		p, err := ParseSubscription([]byte(line+"\ntrojan://fixture@ok.example:443"), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Server != "ok.example" || len(p.Meta.Warnings) == 0 {
			t.Errorf("no skip warning for %q: %v", host, err)
		}
	}
	for _, line := range []string{
		"vmess://" + base64.RawStdEncoding.EncodeToString([]byte(`{"add":"a,b","port":"443"}`)),
		"ssr://" + base64.RawStdEncoding.EncodeToString([]byte("a:b:443:origin:aes-128-cfb:plain:cHc")),
		"ss://YWVzLTEyOC1nY206cHc@a,b:443",
	} {
		if _, err := ParseShareURI(line); err == nil {
			t.Error("invalid structured host accepted")
		}
	}
	for _, host := range []string{"localhost", "a_2.a-b.test", "[2001:db8::1]", "192.0.2.1", "a.example."} {
		n, err := ParseShareURI("trojan://fixture@" + host + ":443")
		if err != nil || n.Server != strings.Trim(host, "[]") {
			t.Errorf("valid host %q rejected: %v", host, err)
		}
	}
	for _, host := range []string{"proxy.example", "[2001:db8::1]"} {
		n, err := ParseShareURI("hy2://user:fixture@" + host + ":443,5000:6000?alpn=h3#edge")
		if err != nil || n.Server != strings.Trim(host, "[]") || n.Port != 443 || n.Ports != "443,5000-6000" || n.Name != "edge" {
			t.Errorf("bad port range: %s/%d/%s %v", n.Server, n.Port, n.Ports, err)
		}
	}
	for _, ports := range []string{"443,5000:1", "443,5:6:7", "443,bad:6000", "443,100:70000"} {
		if _, err := ParseShareURI("hy2://fixture@h.example:" + ports); err == nil || !strings.Contains(err.Error(), "invalid hy2 port range") {
			t.Errorf("invalid range %q: %v", ports, err)
		}
	}
}

func TestSSRawPluginSeparators(t *testing.T) {
	const prefix = "ss://YWVzLTEyOC1nY206cHc@ss.example:443/?"
	for _, plugin := range []string{"obfs-local;obfs=http", "v2ray-plugin;mode=websocket;host=a.com", "v2ray-plugin;mode=websocket;path=/a%3Fb%3Dc"} {
		a, err := ParseShareURI(prefix + "unused=abc=def&plugin=" + plugin + "#example")
		if err != nil {
			t.Errorf("unescaped separators: %v", err)
			continue
		}
		b, err := ParseShareURI(prefix + "plugin=" + strings.ReplaceAll(plugin, ";", "%3B") + "#example")
		if err != nil || !reflect.DeepEqual(a, b) || len(a.PluginOpts) == 0 {
			t.Errorf("plugin mismatch for %q: %v", plugin, err)
		}
	}
	for _, suffix := range []string{"plugin=obfs-local;obfs=%zz", "plugin=obfs-local;obfs=http&%zz=bad", "plugin=%"} {
		if _, err := ParseShareURI(prefix + suffix); err == nil {
			t.Errorf("invalid escapes accepted %q", suffix)
		}
	}
	if _, err := ParseShareURI("trojan://fixture@ok.example:443?type=ws;bad=true"); err == nil {
		t.Error("semicolon handling changed for other protocols")
	}
}
