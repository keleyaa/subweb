package httpapi

import (
	"strings"
	"testing"
)

func TestR39DNSQueryHTTP(t *testing.T) {
	const doh = "['https://1.1.1.1/dns-query?test=redacted']"
	for _, key := range []string{"nameserver", "default-nameserver", "proxy-server-nameserver"} {
		t.Run(key, func(t *testing.T) {
			dns := "  enable: true\n"
			if key != "nameserver" {
				dns += "  nameserver: [223.5.5.5]\n"
			}
			get := textDNSRequest(t, "singbox", dns+"  "+key+": "+doh+"\n")
			out := get("")
			if out.Code != 200 || out.Header().Get("Warning") != poolWarning || strings.Contains(out.Body.String(), "redacted") {
				t.Errorf("status=%d warning=%q", out.Code, out.Header().Get("Warning"))
			}
			checkStrictDNSLoss(t, get)
		})
	}
}
