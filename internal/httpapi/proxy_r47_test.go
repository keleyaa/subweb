package httpapi

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestR47TrustedProxyExactPeer(t *testing.T) {
	for _, tc := range []struct{ cidr, peer, sibling string }{
		{"10.0.0.1/32", "::ffff:10.0.0.1", "10.0.0.2"},
		{"::ffff:10.0.0.1/128", "10.0.0.1", "10.0.0.2"},
		{"2001:db8::1/128", "2001:db8::1", "2001:db8::2"},
	} {
		s := newTestServer(t, map[string]string{"TRUSTED_PROXY_CIDR": tc.cidr})
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Forwarded-For", "192.0.2.10")
		req.Header.Set("X-Real-IP", "192.0.2.20")
		req.RemoteAddr = net.JoinHostPort(tc.peer, "1234")
		if ip := s.clientIP(req); ip != "192.0.2.10" {
			t.Errorf("%s: trusted client IP %s", tc.cidr, ip)
		}
		req.Header.Set("X-Forwarded-For", "192.0.2.10, "+tc.sibling)
		if ip := s.clientIP(req); ip != tc.sibling {
			t.Errorf("%s: skipped untrusted hop %s", tc.cidr, ip)
		}
		req.RemoteAddr = net.JoinHostPort(tc.sibling, "1234")
		req.Header.Set("X-Forwarded-For", "192.0.2.10")
		if ip := s.clientIP(req); ip != tc.sibling {
			t.Errorf("%s: trusted another sender %s", tc.cidr, ip)
		}
	}
}
