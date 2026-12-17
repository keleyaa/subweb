package renderer

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestMihomoDoesNotEmitNullPluginOptions(t *testing.T) {
	profile, err := parser.ParseSubscription([]byte(`proxies:
  - {name: ss, type: ss, server: proxy.example, port: 443, cipher: aes-128-gcm, password: fixture, plugin: v2ray-plugin, plugin-opts: {mode: websocket, host: null, path: null}}
`), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 {
		t.Fatalf("parse fixture: %v", err)
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		out, _, err := Render(ir.CompiledPlan{Target: target, Nodes: profile.Nodes}, ir.ConversionOptions{NodeListOnly: true})
		if err != nil || strings.Contains(string(out), ": null") || !strings.Contains(string(out), "mode: websocket") {
			t.Errorf("%s: plugin options invalid: %s (%v)", target, out, err)
		}
	}
}
