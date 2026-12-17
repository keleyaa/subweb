package engine

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestR39Pin(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	colon := strings.Repeat("AB:", 31) + "AB"
	src := func(value string) string {
		return "proxies:\n  - {name: P39, type: hysteria2, server: pin.example, port: 443, password: p, fingerprint: '" + value + "'}\n"
	}
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurfboard, ir.TargetLoon, ir.TargetClash, ir.TargetMixed} {
		t.Run(string(target), func(t *testing.T) {
			for id, source := range map[string]string{"bare": src(pin), "colon": src(colon), "alias": strings.Replace(src(colon), "fingerprint:", "server-cert-fingerprint:", 1), "uri": "hy2://p@pin.example:443?pinSHA256=" + colon + "#P39", "lower": "hy2://p@pin.example:443?pinsha256=" + colon + "#P39"} {
				opts := dnsOptions(target)
				e := fidelityEngine(source)
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Errorf("%s: %v", id, err)
					continue
				}
				if target == ir.TargetMixed {
					p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
					if err != nil || len(p.Nodes) != 1 || p.Nodes[0].TLS.CertFingerprintSHA256 != pin {
						t.Errorf("%s: share pin lost: %v", id, err)
					}
				} else if !strings.Contains(string(out.Body), pin) {
					t.Errorf("%s: missing normalized pin", id)
				}
				if target == ir.TargetClash {
					diag, err := e.Inspect(t.Context(), opts)
					if err != nil {
						t.Fatal(err)
					}
					dumpR39(t, "03-"+id, target, out, diag)
					back, err := fidelityEngine(string(out.Body)).Convert(t.Context(), dnsOptions(ir.TargetSurge6))
					if err != nil || !strings.Contains(string(back.Body), "server-cert-fingerprint-sha256="+pin) {
						t.Errorf("readback %v", err)
					}
				}
			}
			for _, bad := range []string{"AB:CD", strings.Repeat("zz", 32)} {
				control := r32Clash + strings.TrimPrefix(src(bad), "proxies:\n")
				out, err := fidelityEngine(control).Convert(t.Context(), dnsOptions(target))
				if err != nil || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "P39") {
					t.Errorf("invalid pin missing warning %v, %v", err, out.Meta.Warnings)
				}
			}
		})
	}
}
