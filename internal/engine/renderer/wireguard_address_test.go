package renderer

import (
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"go.yaml.in/yaml/v3"
)

const (
	wgPrivate = "AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA="
	wgPublic  = "AgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fICE="
	wgShared  = "AwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8gISI="
)

var wireGuardAddressSources = []struct {
	format, body string
	prefixes     []string
}{
	{"mihomo", `proxies:
  - name: wg
    type: wireguard
    private-key: ` + wgPrivate + `
    ip: 10.0.0.2
    ipv6: "[fd00::2]"
    peers:
      - {server: "[2001:db8::a]", port: 51820, public-key: ` + wgPublic + `, allowed-ips: [192.0.2.0/24]}`,
		[]string{"10.0.0.2/32", "fd00::2/128"}},
	{"singbox", `{"endpoints":[{"type":"wireguard","tag":"wg","private_key":"` + wgPrivate + `",
		"address":["10.0.0.2/24","[fd00::2]/64","fd00::3","fd00::4/96","[]","[]/128"],
		"peers":[{"address":"[2001:db8::a]","port":51820,"public_key":"` + wgPublic + `","allowed_ips":["192.0.2.0/24"]}]}]}`,
		[]string{"10.0.0.2/24", "fd00::2/64", "fd00::3/128", "fd00::4/96"}},
	{"uri", "wireguard://" + wgPrivate + "@[2001:db8::a]:51820?publickey=" + wgPublic + "&address=10.0.0.2,%5Bfd00::2%5D%2F80#wg",
		[]string{"10.0.0.2/32", "fd00::2/80"}},
}

func renderWireGuardSource(t *testing.T, body string, target ir.Target) []byte {
	t.Helper()
	profile, err := parser.ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 {
		t.Fatalf("parse WireGuard source: nodes=%d err=%v", len(profile.Nodes), err)
	}
	data, _, err := Render(ir.CompiledPlan{Nodes: profile.Nodes, Target: target}, ir.ConversionOptions{NodeListOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestMihomoWireGuardBareAddresses(t *testing.T) {
	for _, src := range wireGuardAddressSources {
		t.Run(src.format, func(t *testing.T) {
			data := renderWireGuardSource(t, src.body, ir.TargetClash)
			var cfg struct {
				Proxies []struct {
					IP, IPv6, Server string
					Peers            []struct{ Server string }
				}
			}
			if err := yaml.Unmarshal(data, &cfg); err != nil || len(cfg.Proxies) != 1 {
				t.Fatalf("decode proxies: count=%d err=%v", len(cfg.Proxies), err)
			}
			p := cfg.Proxies[0]
			if p.IP != "10.0.0.2" || p.IPv6 != "fd00::2" || p.Server != "2001:db8::a" {
				t.Errorf("expected bare addresses, got %+v", p)
			}
			if src.format != "uri" && (len(p.Peers) != 1 || p.Peers[0].Server != "2001:db8::a") {
				t.Errorf("expected bare peer address, got %+v", p.Peers)
			}
			parsed, err := parser.ParseSubscription(data, ir.SourceMeta{})
			if err != nil || len(parsed.Nodes) != 1 {
				t.Fatalf("parse output: nodes=%d err=%v", len(parsed.Nodes), err)
			}
			n := parsed.Nodes[0]
			if !slices.Equal(n.LocalAddresses, []string{"10.0.0.2", "fd00::2"}) || n.Server != "2001:db8::a" ||
				(src.format != "uri" && (len(n.Peers) != 1 || n.Peers[0].Server != n.Server)) {
				t.Error("WireGuard addresses changed on round trip")
			}
		})
	}
}

func TestSingBoxWireGuardEmptyPeerAddress(t *testing.T) {
	for _, host := range []string{"[]", " [ ] ", "[\t]"} {
		n := ir.ProxyNode{Protocol: ir.ProtoWireGuard, Server: host, Port: 51820, PrivateKey: wgPrivate, PublicKey: wgPublic, LocalAddresses: []string{"10.0.0.2"}}
		if _, ok := singboxWireGuardEndpoint(n); ok || ir.WireGuardEndpointIncompatibility(n) == "" {
			t.Error("empty peer address accepted after removing brackets")
		}
		if _, ok := EncodeShareURI(n); ok {
			t.Error("empty peer encoded into share URI")
		}
	}
}

func TestWireGuardAddressNormalization(t *testing.T) {
	const peer = "fe80::1%en0"
	for _, tc := range []struct {
		name                         string
		input, prefixes, bare, share []string
	}{
		{"brackets", []string{" [fd00::2/64] ", "[ 10.0.0.2 ]/24", "[fd00::3]/80"},
			[]string{"fd00::2/64", "10.0.0.2/24", "fd00::3/80"}, []string{"10.0.0.2", "fd00::2"}, []string{"fd00::2/64", "10.0.0.2/24", "fd00::3/80"}},
		{"invalid", []string{"fd00::2/", "10.0.0.2/33", "1.2.3.4/24/8", "10.0.0.2/ 24", "fd00::2/129", "[ ]", "bad", "10.0.0.3"},
			[]string{"10.0.0.3/32"}, []string{"10.0.0.3"}, []string{"10.0.0.3"}},
		{"duplicates", []string{"10.0.0.2", "10.0.0.2/32", "[fd00::2]", "fd00:0::2/128"},
			[]string{"10.0.0.2/32", "fd00::2/128"}, []string{"10.0.0.2", "fd00::2"}, []string{"10.0.0.2", "fd00::2"}},
		{"zone", []string{"fe80::1%25en0", "[fe80::1%en0]/64"},
			[]string{"fe80::1/128", "fe80::1/64"}, []string{"fe80::1"}, []string{"fe80::1", "fe80::1/64"}},
	} {
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetMixed} {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				n := ir.ProxyNode{Name: "wg", Protocol: ir.ProtoWireGuard, PrivateKey: wgPrivate, PublicKey: wgPublic, Server: peer, Port: 51820, LocalAddresses: tc.input}
				data, _, err := Render(ir.CompiledPlan{Target: target, Nodes: []ir.ProxyNode{n}}, ir.ConversionOptions{NodeListOnly: true})
				if err != nil {
					t.Fatal(err)
				}
				want := tc.prefixes
				if target == ir.TargetMixed {
					want = tc.share
					raw, err := base64.StdEncoding.DecodeString(string(data))
					if err != nil {
						t.Fatal(err)
					}
					u, err := url.Parse(strings.TrimSpace(string(raw)))
					if err != nil || u.Hostname() != peer {
						t.Fatalf("invalid share host: %v", err)
					}
				} else if target == ir.TargetClash {
					want = tc.bare
				}
				p, err := parser.ParseSubscription(data, ir.SourceMeta{})
				if err != nil || len(p.Nodes) != 1 {
					t.Fatalf("read back %d nodes: %v", len(p.Nodes), err)
				}
				got := p.Nodes[0].LocalAddresses
				if !slices.Equal(got, want) {
					t.Errorf("addresses=%q, want %q", got, want)
				}
				for _, addr := range got {
					if target == ir.TargetSingBox || strings.Contains(addr, "/") {
						_, err = netip.ParsePrefix(addr)
					} else {
						_, err = netip.ParseAddr(addr)
					}
					if err != nil {
						t.Error(err)
					}
				}
			})
		}
	}
}

func TestSingBoxWireGuardLocalPrefixes(t *testing.T) {
	for _, src := range wireGuardAddressSources {
		t.Run(src.format, func(t *testing.T) {
			data := renderWireGuardSource(t, src.body, ir.TargetSingBox)
			var cfg struct {
				Endpoints []struct{ Address []string }
			}
			if err := json.Unmarshal(data, &cfg); err != nil || len(cfg.Endpoints) != 1 {
				t.Fatalf("decode endpoints: count=%d err=%v", len(cfg.Endpoints), err)
			}
			got := cfg.Endpoints[0].Address
			for _, prefix := range got {
				if _, err := netip.ParsePrefix(prefix); err != nil {
					t.Error(err)
				}
			}
			if !slices.Equal(got, src.prefixes) {
				t.Errorf("local addresses=%q, want %q", got, src.prefixes)
			}
		})
	}
}
