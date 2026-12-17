package engine

import (
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestSurgeR35RoundTrip(t *testing.T) {
	for _, tc := range []struct{ line, password, path, host, plugin string }{
		{`S = snell, node.example, 443, abc+def/ghi==, version=4, obfs=HTTP, obfs-host=front.example`, "abc+def/ghi==", "", "", "http"},
		{`T = trojan, node.example, 443, abc+def/ghi==, ws=TRUE, path=/ws, ws-headers=host:front.example`, "abc+def/ghi==", "/ws", "front.example", ""},
	} {
		for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetClash} {
			out, err := fidelityEngine("[Proxy]\n"+tc.line+"\n").Convert(t.Context(), dnsOptions(target))
			if err != nil {
				t.Errorf("%s: %v", target, err)
				continue
			}
			profile, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
			if err != nil || len(profile.Nodes) != 1 {
				t.Errorf("%s: reparse: %v", target, err)
				continue
			}
			n := profile.Nodes[0]
			if n.Password != tc.password || n.Transport.Path != tc.path || n.Transport.Host != tc.host || (tc.plugin != "" && n.PluginOpts["mode"] != tc.plugin) {
				t.Errorf("%s: changed node %+v", target, n)
			}
		}
	}
}
