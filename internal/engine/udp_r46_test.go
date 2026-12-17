package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

const wg46 = "type: wireguard, server: 192.0.2.23, port: 51820, private-key: " + wgPrivate + ", public-key: " + wgPublic + ", ip: 10.0.0.1"
const baseUDP46 = `  - {name: Sock, type: socks5, server: socks.example, port: 1080}
  - {name: SS, type: ss, server: ss.example, port: 443, cipher: aes-128-gcm, password: sample}
`
const vmUDP46 = `  - {name: VMess, type: vmess, server: vm.example, port: 443, uuid: 11111111-1111-4111-8111-111111111111, alterId: 0, cipher: auto}
  - {name: VLESS, type: vless, server: vl.example, port: 443, uuid: 11111111-1111-4111-8111-111111111111}
`
const udpNodes46 = baseUDP46 + vmUDP46 + `  - {name: SSR, type: ssr, server: ssr.example, port: 443, cipher: aes-128-cfb, password: sample, protocol: origin, obfs: plain}
  - {name: Snell, type: snell, server: snell.example, port: 443, psk: sample, version: 3}
  - {name: Any, type: anytls, server: any.example, port: 443, password: sample}
  - {name: WG, ` + wg46 + `}
`

var udpFlags46 = []struct {
	id, flag string
	override *bool
	want     any
}{
	{"omitted", "", nil, nil}, {"on", ", udp: true", nil, true}, {"off", ", udp: false", nil, false},
	{"force-on", ", udp: false", new(true), true}, {"force-off", "", new(false), false},
}

func TestR46MemberUDP(t *testing.T) {
	for _, tc := range udpFlags46 {
		for _, mode := range []string{"common", "mieru"} {
			extra, members, targets := udpNodes46, "Sock, SSR, Snell, Any, WG, SS, VMess, VLESS, Entry", []ir.Target{ir.TargetClash, ir.TargetStash}
			if mode == "mieru" {
				extra = "  - {name: Mieru, type: mieru, server: m.example, port: 443, username: user, password: fixture, transport: TCP}\n"
				members, targets = "Mieru, Entry", targets[:1]
			}
			id := "01-" + mode + "-" + tc.id
			src := strings.ReplaceAll(base44+extra, "}\n", tc.flag+"}\n") + strings.TrimPrefix(groupSource45("", members, ", hidden: true"), base44)
			input46(t, id, src, ir.TargetClash, true)
			for _, target := range targets {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					o := dnsOptions(target)
					o.UDP = tc.override
					names := strings.Split(members, ", ")
					out := intact46(t, id, fidelityEngine(src), o, len(names))
					var doc struct{ Proxies []map[string]any }
					if err := yaml.Unmarshal(out.Body, &doc); err != nil {
						t.Fatal(err)
					}
					if len(doc.Proxies) != len(names) {
						t.Fatalf("proxies=%d", len(doc.Proxies))
					}
					for _, p := range doc.Proxies {
						if udp, ok := p["udp"]; udp != tc.want || ok != (tc.want != nil) {
							t.Errorf("%s udp=%v present=%t want=%v", p["name"], udp, ok, tc.want)
						}
					}
					if g, _ := nativeGroup45(t, out); fmt.Sprint(g["proxies"]) != fmt.Sprint(names) || g["hidden"] != true {
						t.Errorf("selector=%v", g)
					}
				})
			}
		}
	}
}

func TestR46CrossUDP(t *testing.T) {
	const more = `  - {name: Snell, type: snell, server: snell.example, port: 443, psk: example-key, version: 4}
`
	for _, tc := range udpFlags46 {
		src := strings.ReplaceAll(base44+baseUDP46+vmUDP46+more, "}\n", tc.flag+"}\n")
		id := "01-network-" + tc.id
		input46(t, id, src, ir.TargetClash, true)
		t.Run(id, func(t *testing.T) {
			o := dnsOptions(ir.TargetSingBox)
			o.UDP = tc.override
			out := intact46(t, id, fidelityEngine(src), o, 6)
			type outbound struct{ Tag, Network string }
			var d struct{ Outbounds []outbound }
			if err := json.Unmarshal(out.Body, &d); err != nil {
				t.Fatal(err)
			}
			for _, name := range strings.Fields("Entry Sock SS VMess VLESS Snell") {
				want := "tcp"
				if tc.want == true {
					want = ""
				}
				if !slices.Contains(d.Outbounds, outbound{name, want}) {
					t.Errorf("%s want network=%q: %v", name, want, d.Outbounds)
				}
			}
		})
	}
	for _, target := range []ir.Target{ir.TargetClashR, ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX} {
		t.Run("text/"+string(target), func(t *testing.T) {
			src := "proxies:\n" + baseUDP46
			id := "01-text"
			o := dnsOptions(target)
			if target == ir.TargetClashR {
				input46(t, id, src, ir.TargetClash, true)
			}
			out := intact46(t, id, fidelityEngine(src), o, 2)
			key := "udp-relay=false"
			if target == ir.TargetLoon {
				key = "udp=false"
			} else if target == ir.TargetClashR {
				key = "udp: false"
			}
			if strings.Count(string(out.Body), key) != 2 {
				t.Errorf("expected two %q", key)
			}
		})
	}
	for _, tc := range []struct {
		id, fields string
		target     ir.Target
	}{
		{"anytls", "type: anytls, server: a.example, port: 443, password: example", ir.TargetSingBox},
		{"wireguard", wg46, ir.TargetSingBox},
		{"surge", "type: trojan, server: t.example, port: 443, password: fixture", ir.TargetSurge6},
		{"uri", "type: ss, server: s.example, port: 443, cipher: aes-128-gcm, password: sample", ir.TargetMixed},
	} {
		for _, f := range udpFlags46[:3] {
			id := "01-loss-" + tc.id + "-" + f.id
			src := "proxies:\n  - {name: Named, " + tc.fields + f.flag + "}\n"
			input46(t, id, src, ir.TargetClash, true)
			t.Run(id, func(t *testing.T) {
				o := dnsOptions(tc.target)
				e := fidelityEngine(src)
				if f.want == true {
					intact46(t, id, e, o, 1)
					return
				}
				out, r := convert46(t, id, e, o)
				msg := strings.Join(r.Warnings, " ")
				if r.OutputNodes != 1 || !slices.Equal(out.Meta.Warnings, r.Warnings) || !strings.Contains(msg, "Named") || !strings.Contains(msg, "UDP") {
					t.Errorf("expected named UDP warning: %v", r.Warnings)
				}
				checkR40Strict(t, e, o, "node_incompatible", "Named", "UDP")
			})
		}
	}
}

// A full Mihomo smux wrapper advertises UDP independently of the
// adapter. With only-tcp, the adapter's own switch remains decisive.
func TestR46MuxUDP(t *testing.T) {
	for _, only := range []bool{true, false} {
		id := fmt.Sprintf("01-smux-%t", only)
		src := strings.Replace(groupSource45(other45, "Entry, Node2", ", hidden: true"), "password: example}", fmt.Sprintf("password: example, smux: {enabled: true, only-tcp: %t}}", only), 1)
		input46(t, id, src, ir.TargetClash, true)
		out := intact46(t, id, fidelityEngine(src), dnsOptions(ir.TargetClash), 2)
		var d struct {
			Proxies []struct {
				Name string
				Smux map[string]any
				UDP  *bool
			}
		}
		if err := yaml.Unmarshal(out.Body, &d); err != nil {
			t.Fatal(err)
		}
		if p := d.Proxies[0]; p.Name != "Entry" || p.UDP != nil || p.Smux["enabled"] != true || (p.Smux["only-tcp"] == true) != only {
			t.Errorf("smux=%v", p)
		}
	}
}

func TestR46MuxUDPOverride(t *testing.T) {
	const id = "01-smux-force-off"
	src := strings.Replace(groupSource45(other45, "Entry, Node2", ", hidden: true"), "password: example}", "password: example, smux: {enabled: true}}", 1)
	input46(t, id, src, ir.TargetClash, true)
	o := dnsOptions(ir.TargetClash)
	o.UDP = new(false)
	out := intact46(t, id, fidelityEngine(src), o, 2)
	var d struct {
		Proxies []struct {
			Smux map[string]any
			UDP  *bool
		}
	}
	if err := yaml.Unmarshal(out.Body, &d); err != nil {
		t.Fatal(err)
	}
	if p := d.Proxies[0]; p.UDP == nil || *p.UDP || p.Smux["enabled"] != true || p.Smux["only-tcp"] != true {
		t.Errorf("full smux would still advertise UDP: %v", p.Smux)
	}
}

func TestR46MuxTCPOnly(t *testing.T) {
	for _, udp := range []bool{false, true} {
		id := fmt.Sprintf("01-onlytcp-%t", udp)
		src := strings.Replace(base44, "password: example}", fmt.Sprintf("password: example, udp: %t, smux: {enabled: true, only-tcp: true}}", udp), 1)
		input46(t, id, src, ir.TargetClash, true)
		e, o := fidelityEngine(src), dnsOptions(ir.TargetSingBox)
		out, r := convert46(t, id, e, o)
		node := sbGroup46(t, out, "Entry")
		if r.OutputNodes != 1 || !slices.Equal(r.Warnings, out.Meta.Warnings) || node["multiplex"] == nil {
			t.Fatalf("lost multiplex: %v", r.Warnings)
		}
		if udp {
			msg := strings.Join(r.Warnings, " ")
			if !strings.Contains(msg, "only-tcp") || !strings.Contains(msg, "Entry") || node["network"] == "tcp" {
				t.Errorf("missing UDP mux diagnosis: %v", r.Warnings)
			}
			checkR40Strict(t, e, o, "node_incompatible", "Entry", "only-tcp")
		} else {
			if node["network"] != "tcp" || len(r.Warnings) > 0 {
				t.Errorf("TCP-only changed: %v", r.Warnings)
			}
			checkR40Strict(t, e, o, "")
		}
	}
}
