package ir

import "github.com/enfein/mieru/v3/apis/trafficpattern"

// Use the same traffic pattern decoder as Mihomo. Only report the field
// name, since the upstream validation error can contain the original data.
func (n ProxyNode) MieruOptionsError() string {
	switch n.MieruHandshakeMode {
	case "", "HANDSHAKE_DEFAULT", "HANDSHAKE_STANDARD", "HANDSHAKE_NO_WAIT":
	default:
		return "Mieru handshake-mode 无效"
	}
	if len(n.MieruTrafficPattern) > 4096 {
		return "Mieru traffic-pattern 超出长度限制"
	}
	if n.MieruTrafficPattern != "" {
		pattern, err := trafficpattern.Decode(n.MieruTrafficPattern)
		if err != nil || trafficpattern.Validate(pattern) != nil {
			return "Mieru traffic-pattern 无效"
		}
	}
	return ""
}
