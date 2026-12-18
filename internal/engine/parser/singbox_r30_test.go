package parser

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSingBoxHysteriaEmptyBandwidth(t *testing.T) {
	for _, v := range []string{"", "  ", "\t"} {
		m := map[string]any{"tag": "n", "type": "hysteria", "server": "edge.example", "server_port": 443, "tls": map[string]any{"enabled": true}, "up": v, "down": v, "up_mbps": 12, "down_mbps": 42}
		n, ok := singboxOutboundToNode(m)
		if !ok || n.UpMbps != 12 || n.DownMbps != 42 {
			t.Errorf("empty %q: ok=%t up=%d down=%d", v, ok, n.UpMbps, n.DownMbps)
		}
		m["up"] = "23 Mbps"
		n, ok = singboxOutboundToNode(m)
		if !ok || n.UpMbps != 23 || n.DownMbps != 42 {
			t.Errorf("bandwidth mismatch: ok=%t up=%d down=%d", ok, n.UpMbps, n.DownMbps)
		}
	}
}

func TestSingBoxHysteriaAuthPrecedence(t *testing.T) {
	// sing-box v1.14.9 protocol/hysteria/outbound.go chooses a nonempty
	// AuthString first. Mihomo instead prefers the decoded Auth bytes.
	for _, tc := range []struct {
		literal, encoded, want string
		ok                     bool
	}{
		{"literal", "Zml4dHVyZQ==", "literal", true},
		{"", "Zml4dHVyZQ==", "fixture", true},
		{"literal", "", "literal", true},
		{"", "bad!", "", false},
	} {
		n, ok := singboxOutboundToNode(map[string]any{"tag": "n", "type": "hysteria", "server": "edge.example", "server_port": 443, "tls": map[string]any{"enabled": true}, "auth_str": tc.literal, "auth": tc.encoded})
		if ok != tc.ok || n.AuthString != tc.want {
			t.Errorf("unexpected auth resolution, ok=%t", ok)
		}
	}
}

func TestSingBoxUniqueImplicitTags(t *testing.T) {
	const input = `{"outbounds":[{"type":"socks","server":"a.example","server_port":1080},{"type":"http","tag":"via","server":"b.example","server_port":80,"detour":"0"}],
 "endpoints":[{"type":"wireguard","private_key":"AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=","peers":[{"address":"wg.example","port":1234,"public_key":"IiMkJSYnKCkqKywtLi8wMTIzNDU2Nzg5Ojs8PT4/QEE="}]}],
 "dns":{"servers":[{"type":"udp","server":"192.0.2.53","detour":"0"}]}}`
	for _, explicit := range []bool{false, true} {
		src := input
		if explicit {
			src = strings.Replace(src, `"server_port":1080}`, `"server_port":1080},{"type":"socks","tag":"0","server":"explicit.example","server_port":1080}`, 1)
		}
		p, err := ParseSubscription([]byte(src), ir.SourceMeta{})
		want := 3
		if explicit {
			want++
		}
		if err != nil || len(p.Nodes) != want || strings.Contains(strings.Join(p.Meta.Warnings, "\n"), "ambiguous detour") {
			t.Errorf("explicit=%t nodes=%d, warnings=%v err=%v", explicit, len(p.Nodes), p.Meta.Warnings, err)
			continue
		}
		nodes := map[string]ir.ProxyNode{}
		for _, n := range p.Nodes {
			if _, used := nodes[n.Name]; used || n.Name == "" {
				t.Errorf("duplicate or empty tag %q", n.Name)
			}
			nodes[n.Name] = n
		}
		expected := "a.example"
		if explicit {
			expected = "explicit.example"
		}
		if nodes["0"].Server != expected || nodes["via"].DialerProxy != "0" || p.DNS.FinalServer == nil || p.DNS.FinalServer.DetourTag != "0" {
			t.Errorf("incorrect detour, explicit=%t", explicit)
		}
	}
	dup := strings.Replace(input, `"server_port":1080}`, `"server_port":1080,"tag":"0"},{"type":"socks","tag":"0","server":"explicit.example","server_port":1080}`, 1)
	p, err := ParseSubscription([]byte(dup), ir.SourceMeta{})
	if err != nil || !strings.Contains(strings.Join(p.Meta.Warnings, "\n"), "ambiguous detour") {
		t.Errorf("duplicate explicit names became resolvable: %v %v", err, p.Meta.Warnings)
	}
}

func TestSingBoxDNSOnlySources(t *testing.T) {
	const dns = `{"dns":{"servers":[{"type":"https","tag":"r","server":"resolver.example"}],"final":"r"}}`
	const rules = `{"dns":{"rules":[{"server":"missing","domain":"n.example"}]}}`
	node, err := ParseSubscription([]byte("trojan://fixture@n.example:443#n"), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	sources := []ir.Profile{node}
	for _, src := range []string{dns, rules} {
		p, err := ParseSubscription([]byte(src), ir.SourceMeta{})
		if err != nil || p.Meta.Format != "singbox" {
			t.Errorf("expected DNS-only sing-box, got %q %v", p.Meta.Format, err)
		}
		sources = append(sources, p)
	}
	merged := MergeProfiles(sources)
	if len(merged.Nodes) != 1 || merged.DNS.FinalServer == nil || merged.DNS.FinalServer.Host != "resolver.example" || merged.DNS.DroppedPolicies != 1 || len(merged.Meta.Warnings) == 0 {
		t.Errorf("lost merged DNS: %+v, warnings=%v", merged.DNS, merged.Meta.Warnings)
	}
	for _, src := range []string{`{"dns":{"nameserver":["192.0.2.1"]}}`, `{"dns":{"servers":"bad"}}`, `{"dns":[] }`, `{"proxies":[],"dns":{"servers":[]}}`, `{"proxy-groups":[],"dns":{"rules":[]}}`, `{"proxy-providers":{},"dns":{"final":"a"}}`} {
		if ok, err := isSingBoxJSON(t.Context(), []byte(src)); err != nil || ok {
			t.Errorf("misclassified: %s", src)
		}
	}
	if ok, err := isSingBoxJSON(t.Context(), []byte(`{"dns":{"final":"r"}}`)); err != nil || !ok {
		t.Error("final key not recognized")
	}
}
