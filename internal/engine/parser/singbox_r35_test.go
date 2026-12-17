package parser

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSingboxR35RejectedSupportedNode(t *testing.T) {
	for _, field := range []string{`"port":"bad"`, `"server_port":-2`, `"reserved":[0,0,256]`} {
		source := `{"endpoints":[{"type":"wireguard","tag":"bad","private_key":"key","peers":[{"address":"n.example",` + field + `}]}]}`
		p, err := ParseSubscription([]byte(source), ir.SourceMeta{})
		if err != nil || p.RejectedCount != 1 || len(p.Rejected) != 1 || !strings.Contains(p.Rejected[0].Reason, strings.Split(strings.Trim(field, `"`), `"`)[0]) {
			t.Errorf("%s: profile=%+v err=%v", field, p, err)
		}
	}
	p, err := ParseSubscription([]byte(`{"outbounds":[{"type":"unsupported","tag":"bad"}]}`), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 0 || p.RejectedCount != 1 || len(p.Rejected) != 1 || p.Rejected[0].Name != "bad" || !strings.Contains(p.Rejected[0].Reason, "类型或值无效") {
		t.Errorf("unknown outbound must be counted and explained: %+v %v", p, err)
	}
	if _, err := ParseSubscription([]byte(`{"outbounds":[{"type":"direct","tag":"local"}]}`), ir.SourceMeta{}); err != ErrUnrecognizedFormat {
		t.Errorf("control-only document changed classification: %v", err)
	}
}

func TestSingboxR35WireguardPeerAliases(t *testing.T) {
	var peers map[string]any
	const mixed = `{"type":"wireguard","tag":"W","server":"top.example","server_port":51820,"pre_shared_key":"psk","peers":[{"public_key":"p1"},{"public_key":"p2","address":"two.example","port":51821}]}`
	if err := json.Unmarshal([]byte(mixed), &peers); err != nil {
		t.Fatal(err)
	}
	n, ok := singboxOutboundToNode(peers)
	if !ok || len(n.Peers) != 2 || n.Peers[0].PreSharedKey != "psk" || n.Peers[1].PreSharedKey != "" || n.Peers[1].Server != "two.example" {
		t.Fatal("only the first peer may inherit top-level settings")
	}
	const root = `{"type":"wireguard","tag":"W","server":"top.example","server_port":51820,"private_key":"private","peer_public_key":"public","pre_shared_key":"psk","reserved":[1,2,3]`
	for _, tc := range []struct {
		raw, server, public string
		port                int
		reserved            []uint8
	}{
		{root + `,"peers":[{"allowed_ips":["10.0.0.0/8"]}]}`, "top.example", "public", 51820, []uint8{1, 2, 3}},
		{root + `,"peers":[{"server":"peer.example","server_port":51821,"public_key":"peer","reserved":[4,5,6]}]}`, "peer.example", "peer", 51821, []uint8{4, 5, 6}},
		{root + `,"peers":[{"address":"new.example","server":"old.example","port":51822,"server_port":51823,"public_key":"peer"}]}`, "new.example", "peer", 51822, []uint8{1, 2, 3}},
	} {
		var raw map[string]any
		if err := json.Unmarshal([]byte(tc.raw), &raw); err != nil {
			t.Fatal(err)
		}
		n, ok := singboxOutboundToNode(raw)
		if !ok || n.Server != tc.server || n.Port != tc.port || n.PublicKey != tc.public || n.PreSharedKey != "psk" || len(n.Reserved) != 3 || n.Reserved[0] != tc.reserved[0] {
			t.Errorf("got %+v, ok=%v", n, ok)
		}
		if tc.public == "peer" && n.Peers[0].PreSharedKey != "" {
			t.Errorf("top-level PSK was paired with a different peer public key: %+v", n.Peers[0])
		}
	}
}
