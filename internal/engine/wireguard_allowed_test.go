package engine

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

const (
	wgPrivate = "AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA="
	wgPublic  = "AgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fICE="
	wgShared  = "AwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8gISI="
)

func TestWireGuardAllowedIPs(t *testing.T) {
	const mihomo = `proxies:
  - {name: ok, type: trojan, server: t.example, port: 443, password: test}
  - name: wg
    type: wireguard
    ip: 10.0.0.2
    private-key: ` + wgPrivate + `
    peers:
      - {server: wg.example, port: 51820, public-key: ` + wgPublic + `, allowed-ips: VALUE}
`
	const sing = `{"outbounds":[{"type":"trojan","tag":"ok","server":"t.example","server_port":443,"password":"test"}],"endpoints":[{"type":"wireguard","tag":"wg","private_key":"` + wgPrivate + `","address":["10.0.0.2"],"peers":[{"address":"wg.example","port":51820,"public_key":"` + wgPublic + `","allowed_ips":VALUE}]}]}`
	for _, src := range []string{mihomo, sing} {
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash} {
			opts := ir.ConversionOptions{SourceURLs: []string{"https://source.example/s"}, Target: target, NodeListOnly: true}
			var clean []byte
			for _, tc := range []struct {
				value      string
				warn, skip bool
			}{
				{`["10.1.0.1/32","::/0"]`, false, false},
				{`"10.1.0.1/32, ::/0"`, false, false},
				{`"10.1.0.1/32,,::/0,"`, false, false},
				{`"10.1.0.1/32 ,  ::/0"`, false, false},
				{`[" 10.1.0.1/32 ", "", " ::/0"]`, false, false},
				{`"a/32, ::/0"`, true, false},
				{`["10.0.0.1/33","::/129"]`, true, true},
				{`""`, true, true}, {`[]`, true, true}, {`null`, true, true},
			} {
				// Mihomo requires a YAML array. Keep the legacy sing-box
				// subscription reader's support for comma-separated strings.
				if src == mihomo && strings.HasPrefix(tc.value, `"`) {
					tc.warn, tc.skip = true, true
				}
				e := New(stubFetcher{strings.Replace(src, "VALUE", tc.value, 1)}, nil)
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatalf("%s %s: %v", target, tc.value, err)
				}
				diag, err := e.Inspect(t.Context(), opts)
				var r inspect.Report
				if err != nil || json.Unmarshal(diag.Body, &r) != nil || !slices.Equal(out.Meta.Warnings, r.Warnings) ||
					strings.Contains(strings.Join(r.Warnings, " "), "allowed-ips") != tc.warn || (r.OutputNodes == 1) != tc.skip {
					t.Errorf("%s %s: count=%d warnings=%v err=%v", target, tc.value, r.OutputNodes, r.Warnings, err)
				}
				if tc.skip {
					if bytes.Contains(out.Body, []byte("wg.example")) {
						t.Errorf("%s emitted peer with %s", target, tc.value)
					}
					continue
				}
				if !tc.warn {
					if clean == nil {
						clean = out.Body
					}
					if !bytes.Equal(clean, out.Body) {
						t.Errorf("%s %s: valid prefixes changed", target, tc.value)
					}
				}
				type peer struct {
					Allowed     []string `yaml:"allowed-ips"`
					SingAllowed []string `yaml:"allowed_ips"`
				}
				type endpoint struct {
					Peers []peer `yaml:"peers"`
				}
				var doc struct {
					Proxies   []endpoint `yaml:"proxies"`
					Endpoints []endpoint `yaml:"endpoints"`
				}
				if err := yaml.Unmarshal(out.Body, &doc); err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, node := range append(doc.Proxies, doc.Endpoints...) {
					for _, p := range node.Peers {
						got = append(got, p.Allowed...)
						got = append(got, p.SingAllowed...)
					}
				}
				for _, prefix := range got {
					if _, err := netip.ParsePrefix(prefix); err != nil {
						t.Error(err)
					}
				}
				want := []string{"10.1.0.1/32", "::/0"}
				if tc.warn {
					want = want[1:]
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s %s: got %q, want %q", target, tc.value, got, want)
				}
			}
		}
	}
}

func TestWireGuardTargetRequirements(t *testing.T) {
	const (
		backup   = "proxies:\n  - {name: ok, type: ss, server: s.example, port: 443, cipher: aes-128-gcm, password: test}\n"
		wg       = "  - {name: wg, type: wireguard, private-key: " + wgPrivate + ", "
		endpoint = "server: wg.example, port: 51820, public-key: " + wgPublic
		address  = "ip: 192.0.2.2, "
		valid    = "{" + endpoint + ", allowed-ips: [192.0.2.0/24]}"
		sing     = `{"outbounds":[{"type":"trojan","tag":"ok","server":"s.example","server_port":443,"password":"test"}],"endpoints":[{"type":"wireguard","tag":"wg","private_key":"` + wgPrivate + `","address":["192.0.2.2"],"peers":[{"address":"wg.example","port":51820,"public_key":"` + wgPublic + `"}]}]}`
	)
	for _, tc := range []struct{ name, src, why string }{
		{"missing local", backup + wg + endpoint + "}", "本地地址"},
		{"invalid local", backup + wg + "ip: bad, " + endpoint + "}", "本地地址"},
		{"missing prefix", backup + wg + address + "peers: [{" + endpoint + "}]}", "allowed-ips"},
		{"second missing prefix", backup + wg + address + "peers: [" + valid + ", {" + endpoint + "}]}", "allowed-ips"},
		{"sing-box peer", sing, "allowed-ips"},
		{"complete", backup + wg + address + "peers: [" + valid + "]}", ""},
		{"flat", backup + wg + address + endpoint + "}", ""},
	} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				e := dnsFixtureEngine(tc.src)
				opt := dnsOptions(target)
				out, err := e.Convert(t.Context(), opt)
				if err != nil {
					t.Fatal(err)
				}
				diag, err := e.Inspect(t.Context(), opt)
				var report inspect.Report
				if err != nil || json.Unmarshal(diag.Body, &report) != nil || report.InputNodes != 2 || !bytes.Contains(out.Body, []byte("s.example")) {
					t.Fatalf("unexpected conversion %v, report=%+v", err, report)
				}
				defaults := target == ir.TargetSingBox && tc.why == "allowed-ips"
				if tc.why != "" && !defaults {
					if report.OutputNodes != 1 || len(report.FilteredNodes) != 1 || !strings.Contains(report.FilteredNodes[0].Reason, tc.why) || bytes.Contains(out.Body, []byte("wg.example")) {
						t.Errorf("incomplete WireGuard survived: %+v", report)
					}
				} else if report.OutputNodes != 2 || !bytes.Contains(out.Body, []byte("wg.example")) {
					t.Errorf("valid endpoint filtered: %+v", report)
				}
				if defaults && (!bytes.Contains(out.Body, []byte("0.0.0.0/0")) || !bytes.Contains(out.Body, []byte("::/0"))) {
					t.Error("sing-box defaults changed")
				}
			})
		}
	}
}

func TestWireGuardFlatAllowedIPs(t *testing.T) {
	const src = "proxies:\n  - {name: ok, type: trojan, server: t.example, port: 443, password: test}\n  - {name: wg, type: wireguard, private-key: " + wgPrivate + ", ip: 10.0.0.2, server: wg.example, port: 51820, public-key: " + wgPublic + ", pre-shared-key: " + wgShared + ", reserved: [1, 2, 3]"
	const cidr = "10.0.0.0/8"
	type peer struct {
		Allowed  []string `yaml:"allowed-ips"`
		Server   string
		Port     int
		Public   string `yaml:"public-key"`
		PSK      string `yaml:"pre-shared-key"`
		Reserved []int
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetMixed} {
		opts := dnsOptions(target)
		opts.NodeListOnly = true
		var baseline []byte
		for _, tc := range []struct {
			extra      string
			want       []string
			warn, skip bool
		}{
			{"", nil, false, false},
			{", allowed-ips: [10.0.0.0/8]", []string{cidr}, false, false},
			{", allowed-ips: [' 10.0.0.0/8', '2001:db8::/32 ']", []string{cidr, "2001:db8::/32"}, false, false},
			{", allowed-ips: ' 10.0.0.0/8, 2001:db8::/32 '", nil, true, true},
			{", allowed-ips: [bad, 10.0.0.0/8]", []string{cidr}, true, false},
			{", allowed-ips: [10.0.0.0/33]", nil, true, true},
			{", allowed-ips: []", nil, true, true},
			{", allowed-ips: null", nil, true, true},
			{", allowed-ips: ''", nil, true, true},
		} {
			t.Run(string(target)+tc.extra, func(t *testing.T) {
				input := src + tc.extra + "}"
				if target == ir.TargetMixed {
					input = strings.Replace(input, ", reserved: [1, 2, 3]", "", 1)
				}
				e := dnsFixtureEngine(input)
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				diag, err := e.Inspect(t.Context(), opts)
				var r inspect.Report
				if err != nil || json.Unmarshal(diag.Body, &r) != nil || !slices.Equal(r.Warnings, out.Meta.Warnings) {
					t.Fatalf("inspect: %v %s", err, diag.Body)
				}
				warn := tc.warn || (target == ir.TargetSingBox || target == ir.TargetMixed) && tc.extra != ""
				if strings.Contains(strings.Join(r.Warnings, " "), "allowed-ips") != warn {
					t.Errorf("warnings=%v", r.Warnings)
				}
				if target == ir.TargetSingBox && !strings.Contains(tc.extra, "allowed-ips: '") {
					if tc.extra == "" {
						baseline = out.Body
					}
					if !bytes.Equal(baseline, out.Body) || r.OutputNodes != 2 {
						t.Fatal("sing-box output changed")
					}
					return
				}
				if tc.skip || target == ir.TargetMixed && tc.extra != "" {
					if r.OutputNodes != 1 || len(r.FilteredNodes) != 1 || !strings.Contains(r.FilteredNodes[0].Reason, "allowed-ips") {
						t.Errorf("expected filtered restriction: %+v", r)
					}
					return
				}
				if r.OutputNodes != 2 {
					t.Fatalf("expected two nodes: %+v", r)
				}
				if target == ir.TargetMixed {
					return
				}
				var cfg struct {
					Proxies []struct {
						Allowed []string `yaml:"allowed-ips"`
						Peers   []peer
					}
				}
				if err := yaml.Unmarshal(out.Body, &cfg); err != nil || len(cfg.Proxies) != 2 {
					t.Fatalf("invalid yaml: %s", out.Body)
				}
				p := cfg.Proxies[1]
				if !slices.Equal(p.Allowed, tc.want) || (tc.want == nil && len(p.Peers) != 0) {
					t.Errorf("flat: %+v", p)
				}
				if tc.want != nil {
					if len(p.Peers) != 1 {
						t.Fatalf("missing explicit peer: %+v", p)
					}
					got := p.Peers[0]
					if !slices.Equal(got.Allowed, tc.want) || got.Server != "wg.example" || got.Port != 51820 || got.PSK != wgShared || got.Public != wgPublic || !slices.Equal(got.Reserved, []int{1, 2, 3}) {
						t.Errorf("peer changed: %+v", got)
					}
				}
			})
		}
	}
}

func TestWireGuardExplicitPeersTakePrecedence(t *testing.T) {
	const src = "proxies:\n  - {name: wg, type: wireguard, private-key: " + wgPrivate + ", ip: 10.0.0.2, peers: [{server: wg.example, port: 51820, public-key: " + wgPublic + ", allowed-ips: [192.0.2.0/24]}]"
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
		opts := dnsOptions(target)
		a, err := dnsFixtureEngine(src+"}").Convert(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		b, err := dnsFixtureEngine(src+", allowed-ips: [10.0.0.0/8]}").Convert(t.Context(), opts)
		if err != nil || !bytes.Equal(a.Body, b.Body) || !bytes.Contains(a.Body, []byte("192.0.2.0/24")) {
			t.Errorf("%s explicit peer changed: %v", target, err)
		}
	}
}
