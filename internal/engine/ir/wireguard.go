package ir

import (
	"net/netip"
	"strconv"
	"strings"
)

const MissingWireGuardAddress = "WireGuard 没有可用的本地地址，已跳过该节点"
const MissingWireGuardAllowedIPs = "WireGuard 对端列表缺少 allowed-ips，已跳过该节点"

// MihomoWireGuardPeers makes flat restrictions effective in clients that
// only apply allowed-ips on explicit peers. Leave an unrestricted endpoint flat.
func (n ProxyNode) MihomoWireGuardPeers() []WireGuardPeer {
	if len(n.Peers) != 0 || n.FlatAllowedIPs == nil {
		return n.Peers
	}
	return []WireGuardPeer{{
		Server: n.Server, Port: n.Port, PublicKey: n.PublicKey,
		PreSharedKey: n.PreSharedKey, Reserved: n.Reserved, AllowedIPs: n.FlatAllowedIPs,
	}}
}

// WireGuardIncompatibility is shared by filtering and direct rendering.
func WireGuardIncompatibility(target Target, n ProxyNode) string {
	if n.Protocol != ProtoWireGuard {
		return ""
	}
	native := target == TargetClash || target == TargetStash
	if native {
		n.Peers = n.MihomoWireGuardPeers()
	}
	if reason := WireGuardEndpointIncompatibility(n); reason != "" {
		return reason
	}
	if (native || target == TargetSingBox) && len(WireGuardLocalAddresses(n.LocalAddresses, target).Values) == 0 {
		return MissingWireGuardAddress
	}
	// A flat endpoint has a default route. Explicit peers must each specify theirs.
	if native {
		for _, peer := range n.Peers {
			if peer.AllowedIPs == nil {
				return MissingWireGuardAllowedIPs
			}
		}
	}
	return ""
}

func WireGuardHost(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

type WireGuardAddresses struct {
	Values                        []string
	Invalid, RemovedZone, Omitted bool
}

// WireGuardLocalAddresses uses the same prefix identity for bare addresses
// and explicit host prefixes. Keep the first spelling's prefix style in URIs.
func WireGuardLocalAddresses(raw []string, target Target) WireGuardAddresses {
	var result WireGuardAddresses
	seen := make(map[netip.Prefix]bool)
	var have4, have6 bool
	for _, value := range raw {
		// Both [address]/bits and [address/bits] occur in subscriptions.
		host, suffix, explicit := strings.Cut(WireGuardHost(value), "/")
		addr, err := netip.ParseAddr(WireGuardHost(host))
		if err != nil {
			result.Invalid = true
			continue
		}
		bits := addr.BitLen()
		if explicit {
			n, err := strconv.ParseUint(suffix, 10, 8)
			if err != nil || int(n) > bits {
				result.Invalid = true
				continue
			}
			bits = int(n)
		}
		if addr.Zone() != "" {
			result.RemovedZone = true
			addr = addr.WithZone("")
		}
		prefix := netip.PrefixFrom(addr, bits)
		if seen[prefix] {
			continue
		}
		seen[prefix] = true
		s := addr.String()
		switch target {
		case TargetClash, TargetStash, TargetClashR:
			if addr.Is4() && have4 || addr.Is6() && have6 {
				result.Omitted = true
				continue
			}
			have4 = have4 || addr.Is4()
			have6 = have6 || addr.Is6()
		default:
			if target == TargetSingBox || explicit {
				s = prefix.String()
			}
		}
		result.Values = append(result.Values, s)
	}
	return result
}
