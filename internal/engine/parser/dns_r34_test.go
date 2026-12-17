package parser

import "testing"

func TestTypedDNSZoneR34(t *testing.T) {
	for _, zone := range []string{"en0", "25en0", "25", "2525en0"} {
		for _, kind := range []string{"udp", "tcp", "tls", "quic", "https", "h3"} {
			host := "fe80::1%" + zone
			raw := formatTypedDNSRaw(kind, host, 8853, "/dns-query")
			got, ok := ParseDNSServerString(raw)
			if !ok || got.Type != kind || got.Host != host || got.Port != 8853 {
				t.Errorf("%s %s via %s: %+v", kind, host, raw, got)
			}
		}
	}
}
