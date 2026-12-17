package ir

import (
	"strings"
	"testing"
)

func TestVisionOptionsR35(t *testing.T) {
	n := ProxyNode{Protocol: ProtoVLESS, Flow: " XTLS-RPRX-Vision-UDP443 ", TLS: TLSConfig{Enabled: true}}
	for _, network := range []string{"", "tcp", " TCP ", " WS ", "grpc"} {
		n.Transport.Network = network
		why := PreservationIncompatibility(TargetClash, n)
		if network == " WS " || network == "grpc" {
			if !strings.Contains(why, "flow") || !strings.Contains(why, "network") {
				t.Errorf("network %q not diagnosed: %s", network, why)
			}
		} else if why != "" {
			t.Errorf("unexpected TCP rejection: %s", why)
		}
	}
	n.Flow, n.Transport.Network, n.Mux.Enabled = "xtls-rprx-vision", "tcp", true
	if why := SingBoxOutboundIncompatibility(n); !strings.Contains(why, "smux") || !strings.Contains(why, "multiplex") {
		t.Errorf("mux not diagnosed: %s", why)
	}
}
