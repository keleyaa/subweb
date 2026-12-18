package netguard

import (
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"testing"
)

func TestR47PlatformAddresses(t *testing.T) {
	azure := netip.MustParseAddr("168.63.129.16")
	public := netip.MustParseAddr("168.63.129.17")
	f := NewFetcher(Options{Resolver: staticResolver{
		"platform.example": {azure, netip.MustParseAddr("::ffff:168.63.129.16")},
		"mixed.example":    {azure, public},
	}})
	for _, host := range []string{"168.63.129.16", "169.254.169.254", "100.100.100.200", "192.0.0.192", "::ffff:168.63.129.16"} {
		if IsPublicUnicast(netip.MustParseAddr(host)) {
			t.Errorf("platform address allowed: %s", host)
		}
	}
	for host, code := range map[string]string{"168.63.129.16": "url_not_allowed", "platform.example": "dns_non_public"} {
		_, addresses, _, err := f.ValidateURL(t.Context(), "https://"+host+"/sub")
		var problem Error
		if !errors.As(err, &problem) || problem.Code != code || problem.Status != http.StatusForbidden || len(addresses) != 0 {
			t.Errorf("%s: got %v, %v, want %s", host, addresses, err, code)
		}
	}
	for _, host := range []string{"168.63.129.15", "168.63.129.17", "mixed.example"} {
		want := public
		if host == "168.63.129.15" {
			want = netip.MustParseAddr(host)
		}
		_, addresses, _, err := f.ValidateURL(t.Context(), "https://"+host+"/sub")
		if err != nil || !slices.Equal(addresses, []netip.Addr{want}) {
			t.Errorf("%s: unexpected allowed addresses %v, %v", host, addresses, err)
		}
	}
}
