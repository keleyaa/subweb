package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

const realityKey = "aGVsbG9Xb3JsZFNvbWVQdWJsaWNLZXkxMjM0NTY3ODk"
const realityID = "0123456789abcdef"
const realityBackup = "  - {name: backup, type: ss, server: backup.example, port: 443, cipher: aes-128-gcm, password: test}\n"

func realitySource(proto ir.Protocol) string {
	auth := "password: test"
	if proto == ir.ProtoVLESS || proto == ir.ProtoVMess {
		auth = "uuid: 11111111-1111-1111-1111-111111111111"
	}
	return fmt.Sprintf("proxies:\n  - {name: node, type: %s, server: proxy.example, port: 443, %s, tls: true, servername: demo.example, client-fingerprint: chrome, reality-opts: {public-key: %s, short-id: '%s'}}\n", proto, auth, realityKey, realityID)
}

func TestRealityTargets(t *testing.T) {
	for _, tc := range []struct {
		proto ir.Protocol
		keep  []ir.Target
	}{
		{ir.ProtoVMess, []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetQuanX}},
		{ir.ProtoTrojan, []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG}},
		{ir.ProtoVLESS, []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetQuanX, ir.TargetLoon}},
		{ir.ProtoAnyTLS, nil},
	} {
		src := realitySource(tc.proto)
		e := dnsFixtureEngine(src + realityBackup)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox,
			ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX, ir.TargetQuan,
			ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG} {
			t.Run(string(tc.proto)+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				diag, err := e.Inspect(t.Context(), opts)
				var rep inspect.Report
				if err != nil || json.Unmarshal(diag.Body, &rep) != nil || rep.InputNodes != 2 {
					t.Fatalf("inspect: %s, %v", diag.Body, err)
				}
				if !slices.Contains(tc.keep, target) {
					if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Protocol != tc.proto || !strings.Contains(rep.FilteredNodes[0].Reason, "REALITY") {
						t.Fatalf("unexpected filtering: %s", diag.Body)
					}
					_, err := dnsFixtureEngine(src).Convert(t.Context(), opts)
					var ce Error
					if !errors.As(err, &ce) || ce.Code != "no_nodes" {
						t.Errorf("all filtered: %v", err)
					}
					return
				}
				if rep.OutputNodes != 2 || len(rep.FilteredNodes) != 0 {
					t.Fatalf("unexpected filtering: %s", diag.Body)
				}
				if target == ir.TargetQuanX {
					// Quantumult X server lines are an output-only format.
					if !strings.Contains(string(out.Body), "reality-base64-pubkey="+realityKey) || !strings.Contains(string(out.Body), "reality-hex-shortid="+realityID) {
						t.Fatal("Quantumult X omitted REALITY fields")
					}
					return
				}
				p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
				if err != nil || !slices.ContainsFunc(p.Nodes, func(n ir.ProxyNode) bool {
					r := n.TLS.Reality
					return n.Protocol == tc.proto && r.Enabled && r.PublicKey == realityKey && r.ShortID == realityID
				}) {
					t.Fatalf("REALITY readback failed: %v, nodes=%d", err, len(p.Nodes))
				}
			})
		}
	}
}
