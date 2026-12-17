package ir

import (
	"fmt"
	"strings"
)

// LoonTLSProfile returns only exact names supported by Loon's TLS clients.
// A generic Safari fingerprint does not identify a particular iOS version.
// https://nsloon.app/docs/Node/
func (n ProxyNode) LoonTLSProfile() string {
	if !n.TLS.Enabled && !n.TLS.Reality.Enabled {
		return ""
	}
	switch n.Protocol {
	case ProtoHTTP, ProtoSOCKS5, ProtoVMess, ProtoVLESS, ProtoTrojan, ProtoAnyTLS:
		profile := n.TLS.LoonProfile
		if profile == "" {
			profile = n.TLS.ClientFingerprint
		}
		switch profile {
		case "global", "default", "safari-ios18", "safari-ios-26", "chrome", "chrome147":
			return profile
		}
	}
	return ""
}

func shareCarriesFingerprint(n ProxyNode) bool {
	switch n.Protocol {
	case ProtoVMess:
		return n.TLS.Enabled
	case ProtoVLESS, ProtoTrojan, ProtoHysteria, ProtoHysteria2, ProtoTUIC, ProtoAnyTLS:
		return true // fp in the TLS query
	}
	return false
}

// Keep the literal options for older profiles in normal mode. Only Surge
// has this combination of restrictions. Surfboard has separate rules.
// https://manual.nssurge.com/policies/snell.html
func surgeSnellWarning(target Target, n ProxyNode) string {
	if n.Protocol != ProtoSnell || (target != TargetSurge4 && target != TargetSurge6) {
		return ""
	}
	v := n.SurgeSnellVersion()
	tlsUnsupported := n.Plugin == "tls" && v >= 4 && v <= 6
	httpUnsupported := n.Plugin == "http" && v == 6
	if tlsUnsupported || httpUnsupported {
		return fmt.Sprintf("Surge 不支持 Snell v%d 使用 obfs=%s，节点可能无法连接", v, n.Plugin)
	}
	return ""
}

func textOptionOmissions(target Target, n ProxyNode) string {
	uri := IsURIListTarget(target)
	text := IsTextTarget(target)
	if !uri && !text && target != TargetClashR {
		return ""
	}
	supported, _ := SupportsProtocol(target, n.Protocol)
	var fields []string
	if n.Protocol == ProtoTUIC {
		if !uri || !supported {
			if n.CongestionControl != "" {
				fields = append(fields, "congestion_control")
			}
			if n.UDPRelayMode != "" {
				fields = append(fields, "udp_relay_mode")
			}
		}
		if n.ZeroRTTHandshake || n.ZeroRTTSet {
			fields = append(fields, "zero_rtt_handshake")
		}
		if n.Heartbeat != "" {
			fields = append(fields, "heartbeat")
		}
	}
	// The legacy YAML target has its own common-option checks.
	if target != TargetClashR {
		if n.MPTCP || n.MPTCPSet {
			fields = append(fields, "mptcp")
		}
		if n.Mux.Enabled {
			fields = append(fields, "smux")
		}
		if (n.TFO || n.TFOSet) && !(text && supported) {
			fields = append(fields, "tfo")
		}
		if n.TLS.ClientFingerprint != "" && !(uri && supported && shareCarriesFingerprint(n) || target == TargetLoon && n.LoonTLSProfile() != "") {
			fields = append(fields, "client-fingerprint")
		}
	}
	if len(fields) == 0 {
		return ""
	}
	return string(target) + " 无法原样保留 " + strings.Join(fields, "、")
}
