package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSingboxR35InvalidWireguardDiagnostic(t *testing.T) {
	for _, bad := range []struct{ field, value string }{
		{"port", `"port":"bad"`},
		{"server_port", `"server_port":99999`},
		{"reserved", `"reserved":[0,1,256]`},
	} {
		src := `{"outbounds":[{"type":"trojan","tag":"ok","server":"ok.example","server_port":443,"password":"sample","tls":{"enabled":true}}],"endpoints":[{"type":"wireguard","tag":"bad","private_key":"` + r32Key + `=","peers":[{"address":"n.example",` + bad.value + `}]}]}`
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
			checkStrictFilter(t, fidelityEngine(src), target, bad.field)
		}
	}
}

func TestSingboxR35WireguardMixedPeerRoundTrip(t *testing.T) {
	key := r32Key + "="
	for _, peer := range []string{`{"allowed_ips":["10.0.0.0/8"]}`, `{"server":"node.example","server_port":51820,"public_key":"` + key + `","allowed_ips":["10.0.0.0/8"]}`} {
		src := fmt.Sprintf(`{"endpoints":[{"type":"wireguard","tag":"W","address":["192.0.2.2/32"],"server":"node.example","server_port":51820,"private_key":%q,"peer_public_key":%q,"peers":[%s]}]}`, key, key, peer)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
			opts := dnsOptions(target)
			opts.StrictDNS = true
			out, err := fidelityEngine(src).Convert(t.Context(), opts)
			if err != nil || len(out.Meta.Warnings) != 0 || !strings.Contains(string(out.Body), "node.example") || !strings.Contains(string(out.Body), "51820") || !strings.Contains(string(out.Body), "10.0.0.0/8") {
				t.Errorf("%s: %v, warnings %v, body %s", target, err, out.Meta.Warnings, out.Body)
			}
		}
	}
}
