package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"testing"
)

func TestR38MixedDNSRecords(t *testing.T) {
	public := netip.MustParseAddr("1.1.1.1")
	second := netip.MustParseAddr("2606:4700:4700::1111")
	f := NewFetcher(Options{Resolver: staticResolver{
		"mixed.example":   {netip.MustParseAddr("fc00::1"), public, netip.MustParseAddr("10.2.3.4"), second, public},
		"private.example": {netip.MustParseAddr("fc00::1"), netip.MustParseAddr("10.2.3.4")},
	}})
	_, addrs, port, err := f.ValidateURL(t.Context(), "https://mixed.example/sub")
	if err != nil || port != 443 || !slices.Equal(addrs, []netip.Addr{public, second}) {
		t.Errorf("mixed records: addresses=%v port=%d error=%v", addrs, port, err)
	}
	var attempts []string
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	dial := fixedIPDialer(addrs, port, func(_ context.Context, network, address string) (net.Conn, error) {
		attempts = append(attempts, address)
		if address == "1.1.1.1:443" {
			return nil, errors.New("first endpoint unavailable")
		}
		return client, nil
	})
	if conn, err := dial(t.Context(), "tcp", "mixed.example:443"); err != nil || conn != client || !slices.Equal(attempts, []string{"1.1.1.1:443", "[2606:4700:4700::1111]:443"}) {
		t.Errorf("unexpected dial attempts %v: %v", attempts, err)
	}
	_, addrs, _, err = f.ValidateURL(t.Context(), "https://private.example/sub")
	var classified Error
	if !errors.As(err, &classified) || classified.Code != "dns_non_public" || classified.Status != http.StatusForbidden || len(addrs) != 0 {
		t.Errorf("private-only records: addresses=%v error=%v", addrs, err)
	}
}
