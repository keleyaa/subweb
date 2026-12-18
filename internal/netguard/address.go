// Package netguard enforces zero-trust outbound HTTP(S) fetching with single-shot
// DNS resolution, complete IANA special-purpose IP blocking, fixed-IP TLS dialing
// (eliminating DNS rebinding), User-Agent negotiation, and bounded body streaming.
package netguard

import (
	"net/netip"
)

var (
	blockedIPv4Prefixes = mustPrefixes(
		"0.0.0.0/8",          // RFC 1122 "this host on this network"
		"10.0.0.0/8",         // RFC 1918 private-use
		"100.64.0.0/10",      // RFC 6598 shared CGNAT
		"127.0.0.0/8",        // RFC 1122 loopback
		"168.63.129.16/32",   // Microsoft Azure platform virtual IP (WireServer/DNS)
		"169.254.0.0/16",     // RFC 3927 link-local / cloud metadata
		"172.16.0.0/12",      // RFC 1918 private-use
		"192.0.0.0/24",       // RFC 6890 IETF protocol assignments
		"192.0.2.0/24",       // RFC 5737 TEST-NET-1
		"192.88.99.0/24",     // RFC 7526 deprecated 6to4 relay anycast
		"192.168.0.0/16",     // RFC 1918 private-use
		"198.18.0.0/15",      // RFC 2544 benchmarking
		"198.51.100.0/24",    // RFC 5737 TEST-NET-2
		"203.0.113.0/24",     // RFC 5737 TEST-NET-3
		"224.0.0.0/4",        // RFC 5771 multicast
		"240.0.0.0/4",        // RFC 1112 reserved / future use
		"255.255.255.255/32", // RFC 919 limited broadcast
	)

	globalUnicastIPv6 = netip.MustParsePrefix("2000::/3")

	blockedGlobalIPv6Prefixes = mustPrefixes(
		"2001::/23",         // IETF protocol assignments (includes Teredo 2001::/32)
		"2001:db8::/32",     // RFC 3849 documentation
		"2002::/16",         // RFC 3056 6to4 (embeds IPv4 addresses)
		"2620:4f:8000::/48", // Direct Delegation AS112
		"3fff::/20",         // RFC 9637 documentation
	)
)

func mustPrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(cidrs))
	for i, c := range cidrs {
		out[i] = netip.MustParsePrefix(c)
	}
	return out
}

// IsPublicUnicast reports whether addr is a routable public unicast IP address
// safe for untrusted outbound fetches. IPv4-in-IPv6 and zone-scoped addresses are rejected.
func IsPublicUnicast(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" || addr.Is4In6() {
		return false
	}
	if !addr.IsGlobalUnicast() || addr.IsLoopback() || addr.IsMulticast() || addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return false
	}
	if addr.Is4() {
		for _, p := range blockedIPv4Prefixes {
			if p.Contains(addr) {
				return false
			}
		}
		return true
	}
	if !globalUnicastIPv6.Contains(addr) {
		return false
	}
	for _, p := range blockedGlobalIPv6Prefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}
