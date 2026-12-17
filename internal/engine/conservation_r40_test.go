package engine

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestR40OtherSourceConservation(t *testing.T) {
	const ini = "[Proxy]\nControl = ss, control.example, 443, encrypt-method=aes-128-gcm, password=sample\nInvalid = unsupported, bad.example, 443\n"
	const sb = `{"outbounds":[{"type":"shadowsocks","tag":"Control","server":"control.example","server_port":443,"method":"aes-128-gcm","password":"sample"},{"type":"ssh","tag":"Invalid","server":"bad.example","server_port":22}]}`
	links := "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:sample")) + "@control.example:443#Control\nssr://notvalid"
	for source, src := range map[string]string{"ini": ini, "singbox": sb, "uri": links, "base64": base64.StdEncoding.EncodeToString([]byte(links))} {
		for _, dst := range strings.Fields("clash stash surge6 quanx loon singbox surfboard shadowrocket v2rayn v2rayng mixed clashr quan surge4") {
			t.Run(source+"/"+dst, func(t *testing.T) {
				target, ok := ir.ParseTarget(dst, "")
				if !ok {
					t.Fatal(dst)
				}
				opts := dnsOptions(target)
				out, r := convertR40(t, "16-"+source, src, opts)
				lost := "Invalid"
				if source == "uri" || source == "base64" {
					lost = "URI #2"
				}
				if r.InputNodes != 2 || r.OutputNodes != 1 || len(r.FilteredNodes) != 1 || r.FilteredNodes[0].Name != lost || r.FilteredNodes[0].Reason == "" {
					t.Fatalf("wrong accounting: %v", r)
				}
				for _, warnings := range [][]string{out.Meta.Warnings, r.Warnings} {
					if !strings.Contains(strings.Join(warnings, " "), lost) {
						t.Errorf("missing diagnostic: %v", warnings)
					}
				}
				if ir.IsURIListTarget(target) {
					p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
					if err != nil || p.RejectedCount != 0 || len(p.Nodes) != 1 || p.Nodes[0].Name != "Control" || p.Nodes[0].Server != "control.example" || p.Nodes[0].DialerProxy != "" {
						t.Errorf("unexpected URI round trip: %v", err)
					}
				} else if !strings.Contains(string(out.Body), "control.example") || strings.Contains(string(out.Body), "bad.example") {
					t.Error("lost control or leaked unconvertible node")
				}
				checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", lost)
			})
		}
	}
}
