package engine

import (
	"net/url"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestLiteralWSPathRoundTrip(t *testing.T) {
	const begin = `{"outbounds":[{"type":"trojan","tag":"ws","server":"ws.example","server_port":443,"password":"sample","tls":{"enabled":true},"transport":{"type":"ws","path":"`
	const end = `"}}]}`
	const ini = "[Proxy]\nws = trojan, ws.example, 443, password=sample, ws=true, ws-path="
	for _, path := range []string{"/ws?ed=256&x=1", "/ws?ed=0", "/ws?x=1&ed=1024", "/ws%3Fed=256&x=1", "/ws?ed=abc", "/ws?ed=12?ed=13"} {
		for _, source := range []string{begin + path + end, ini + path + "\n"} {
			for _, target := range []ir.Target{ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetClash, ir.TargetStash} {
				body := convertFixture(t, source, target, true)
				p, err := parser.ParseSubscription(body, ir.SourceMeta{})
				if err != nil || len(p.Nodes) != 1 {
					t.Fatalf("%s readback %v: %s", target, err, body)
				}
				tr := p.Nodes[0].Transport
				// A URL consumer must see only the literal path, no query or
				// fragment. Compare decoded bytes as well as the request target.
				u, err := url.Parse(tr.Path)
				want, _ := url.PathUnescape(path)
				if err != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != want || u.RequestURI() != strings.ReplaceAll(path, "?", "%3F") || tr.MaxEarlyData != 0 || tr.EarlyDataHeaderName != "" {
					t.Errorf("%s path %q became %q with %d early bytes", target, path, tr.Path, tr.MaxEarlyData)
				}
				outbound := fixtureOutbounds(t, string(body), true)[p.Nodes[0].Name]
				ws, _ := outbound["transport"].(map[string]any)
				got, _ := ws["path"].(string)
				decoded, _ := url.PathUnescape(got)
				if decoded != want || ws["max_early_data"] != nil || ws["early_data_header_name"] != nil {
					t.Errorf("%s lost %q: %v", target, path, ws)
				}
			}
		}
	}
}

func TestWSExplicitEarlyDataWinsInMihomo(t *testing.T) {
	const src = `{"outbounds":[{"type":"vless","tag":"v","server":"v.example","server_port":443,"uuid":"` + r32ID + `","transport":{"type":"ws","path":"/ws?x=1&ed=16","max_early_data":512,"early_data_header_name":"Sec-WebSocket-Protocol"}}]}`
	body := convertFixture(t, src, ir.TargetClash, true)
	p, err := parser.ParseSubscription(body, ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Transport.MaxEarlyData != 512 || p.Nodes[0].Transport.Path != "/ws%3Fx=1" {
		t.Errorf("explicit value lost %v", err)
	}
	// Stash does not support explicit early data.
	diag, err := fidelityEngine(src).Inspect(t.Context(), dnsOptions(ir.TargetStash))
	if err != nil || !strings.Contains(string(diag.Body), "首包") || !strings.Contains(string(diag.Body), `"outputNodes": 0`) {
		t.Errorf("Stash must explain omission: %v", err)
	}
}
