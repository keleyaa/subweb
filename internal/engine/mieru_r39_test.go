package engine

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR39Mieru(t *testing.T) {
	const src = "proxies:\n  - {name: M39, type: mieru, server: m.example, port: 443, username: u, password: p, transport: TCP, traffic-pattern: 'CAc=', handshake-mode: HANDSHAKE_NO_WAIT}\n"
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetLoon} {
		t.Run(string(target), func(t *testing.T) {
			e := fidelityEngine(src)
			o := dnsOptions(target)
			out, err := e.Convert(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"traffic-pattern", "CAc=", "handshake-mode", "HANDSHAKE_NO_WAIT", "m.example"} {
				if !strings.Contains(string(out.Body), key) {
					t.Errorf("missing %s", key)
				}
			}
			if target == ir.TargetClash {
				diag, err := e.Inspect(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				dumpR39(t, "09-mieru", target, out, diag)
			}
			round, err := fidelityEngine(string(out.Body)).Convert(t.Context(), dnsOptions(ir.TargetClash))
			if err != nil || !strings.Contains(string(round.Body), "CAc=") || !strings.Contains(string(round.Body), "HANDSHAKE_NO_WAIT") {
				t.Errorf("round trip failed %v", err)
			}
		})
	}
	for _, bad := range []string{strings.Replace(src, "HANDSHAKE_NO_WAIT", "unknown", 1), strings.Replace(src, "CAc=", "xG==", 1), strings.Replace(src, "'CAc='", "[bad]", 1)} {
		e := fidelityEngine(r32Clash + strings.TrimPrefix(bad, "proxies:\n"))
		reason := "traffic-pattern"
		if strings.Contains(bad, "unknown") {
			reason = "handshake-mode"
		}
		checkStrictFilter(t, e, ir.TargetClash, reason)
		out, err := e.Convert(t.Context(), dnsOptions(ir.TargetClash))
		if err != nil || strings.Contains(string(out.Body), "m.example") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "M39") {
			t.Error("bad options accepted")
		}
	}
}

func TestR39INITransport(t *testing.T) {
	for _, network := range []string{"ws", "WS", "tcp", "TCP"} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetLoon, ir.TargetSingBox} {
			t.Run(network+"/"+string(target), func(t *testing.T) {
				src := "[Proxy]\nTransport39 = trojan, t.example, 443, password=p, transport=" + network + "\n"
				e, o := fidelityEngine(src), dnsOptions(target)
				o.StrictDNS = true
				out, err := e.Convert(t.Context(), o)
				if err != nil || !strings.Contains(string(out.Body), "t.example") {
					t.Fatalf("transport rejected %v", err)
				}
				if target != ir.TargetLoon {
					diag, err := e.Inspect(t.Context(), o)
					if err != nil {
						t.Fatal(err)
					}
					prefix := "lower-"
					if network != strings.ToLower(network) {
						prefix = "upper-"
					}
					dumpR39(t, "10-"+prefix+network, target, out, diag)
				}
				if strings.EqualFold(network, "ws") && !strings.Contains(strings.ToLower(string(out.Body)), "ws") {
					t.Error("lost websocket transport")
				}
			})
		}
	}
	for _, mode := range []string{"TCP", "tcp", "UDP", "udp"} {
		src := "[Proxy]\nM39 = mieru, m.example, 443, user, password, transport=" + mode + "\n"
		e := fidelityEngine(src)
		out, err := e.Convert(t.Context(), dnsOptions(ir.TargetClash))
		if err != nil || !strings.Contains(string(out.Body), "transport: "+strings.ToUpper(mode)) {
			t.Errorf("%s: incorrect transport %v", mode, err)
		}
		if strings.EqualFold(mode, "udp") {
			if _, err := e.Convert(t.Context(), dnsOptions(ir.TargetLoon)); err == nil {
				t.Error("UDP converted to TCP")
			}
		}
	}
}
