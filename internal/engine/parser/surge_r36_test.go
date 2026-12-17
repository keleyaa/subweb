package parser

import (
	"strings"
	"testing"
)

func TestALPNContinuationR36(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"h2,h3,abc+def/ghi==", "h2,h3"},
		{"h2,h3,YWJjZA==,h4", "h2,h3"},
		{"h2,h3,abc+def/ghi,h4", "h2,h3"},
		{"h2,h3,http/1.1", "h2,h3,http/1.1"},
		{"h2,h3-29", "h2,h3-29"},
		{"h2", "h2"},
	} {
		n, _, err := parseSurgeProxyLine("AL1 = trojan, 1.2.3.4, 443, password=pw, alpn=" + tc.raw)
		if err != nil || strings.Join(n.TLS.ALPN, ",") != tc.want || n.Password != "pw" {
			t.Errorf("%s: got ALPN %q, error %v", tc.raw, n.TLS.ALPN, err)
		}
	}
}
