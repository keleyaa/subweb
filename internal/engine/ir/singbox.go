package ir

import (
	"encoding/base64"
	"encoding/pem"
	"regexp"
	"strings"
)

var tuicUUID = regexp.MustCompile(`(?i)^(?:[0-9a-f]{32}|[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12})$`)

func validTUICUUID(value string) bool {
	if strings.HasPrefix(value, "{") && strings.HasSuffix(value, "}") {
		value = value[1 : len(value)-1]
	} else {
		value = strings.TrimPrefix(value, "urn:uuid:")
	}
	return tuicUUID.MatchString(value)
}

// sing-box 1.14.9 matches these names case-sensitively. The named Chrome
// variants are still accepted even when uTLS maps them to the same profile.
func validSingBoxFingerprint(fp string) bool {
	switch fp {
	case "", "chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized",
		"chrome_psk", "chrome_psk_shuffle", "chrome_padding_psk_shuffle", "chrome_pq", "chrome_pq_psk":
		return true
	}
	return false
}

// SingBoxFingerprint retains exact profiles only. A browser family
// does not identify the uTLS version requested by a Loon profile.
func (t TLSConfig) SingBoxFingerprint() string {
	if t.LoonProfile != "" && t.LoonProfile != t.ClientFingerprint {
		return ""
	}
	return t.ClientFingerprint
}

// Mihomo 1.19.32 accepts these additional case-sensitive names. The two
// ChaCha variants use the same single 32-byte key format.
func validMihomoSS(method, password string) bool {
	switch method {
	case "chacha20", "chacha8-ietf-poly1305", "xchacha8-ietf-poly1305",
		"aes-128-ccm", "aes-192-ccm", "aes-256-ccm", "aes-128-gcm-siv", "aes-256-gcm-siv",
		"lea-128-gcm", "lea-192-gcm", "lea-256-gcm", "rabbit128-poly1305",
		"aegis-128l", "aegis-256", "aez-384", "deoxys-ii-256-128":
		return password != ""
	case "2022-blake3-chacha8-poly1305":
		return validEncodedKey(base64.StdEncoding, password, 32)
	}
	return validSingBoxSS(method, password)
}

func validSingBoxSS(method, password string) bool {
	size := 32
	switch method {
	case "none":
		return true
	case "aes-128-gcm", "aes-192-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305",
		"aes-128-ctr", "aes-192-ctr", "aes-256-ctr", "aes-128-cfb", "aes-192-cfb", "aes-256-cfb",
		"rc4-md5", "chacha20-ietf", "xchacha20":
		return password != ""
	case "2022-blake3-aes-128-gcm":
		size = 16
	case "2022-blake3-aes-256-gcm":
	case "2022-blake3-chacha20-poly1305":
		// Extensible identity headers are defined only for the AES variants.
		if strings.Contains(password, ":") {
			return false
		}
	default:
		return false
	}
	for part := range strings.SplitSeq(password, ":") {
		key, err := base64.StdEncoding.DecodeString(part)
		if err != nil || len(key) != size {
			return false
		}
	}
	return true
}

// SingBoxTLS is the top-level TLS block, independent of plugin TLS or obfs.
func (n ProxyNode) SingBoxTLS() bool {
	return SingBoxSupportsTLS(n.Protocol) && (n.TLS.Enabled || n.TLS.Reality.Enabled || n.Protocol.RequiresTLS())
}

// sing-box's QUIC dialer needs a standard TLS config. Both uTLS and
// REALITY fail at dial time even though the static config check succeeds.
func (n ProxyNode) SingBoxQUIC() bool {
	return n.Transport.Network == "quic" || n.Protocol == ProtoTUIC || n.Protocol == ProtoHysteria || n.Protocol == ProtoHysteria2
}

func (e ECHConfig) validSingBoxConfig() bool {
	if strings.TrimSpace(e.Config) == "" {
		return true // DNS discovery
	}
	block, rest := pem.Decode([]byte(strings.Join(e.ToPEMLines(), "\n")))
	return block != nil && block.Type == "ECH CONFIGS" && len(block.Bytes) != 0 && len(rest) == 0
}

// SingBoxOutboundIncompatibility checks effective values after option overrides.
// The renderer also calls it for plans assembled without the node pipeline.
func SingBoxOutboundIncompatibility(n ProxyNode) string {
	if why := nodeEnumIncompatibility(TargetSingBox, n); why != "" {
		return why
	}
	if n.TLS.Reality.Enabled && n.TLS.ECH.Enabled {
		return "sing-box 无法同时启用 REALITY 和 ECH"
	}
	if n.TLS.Reality.Enabled && n.SingBoxQUIC() {
		return "sing-box 的 QUIC 传输无法使用 REALITY"
	}
	if n.TLS.Reality.Enabled && n.TLS.LoonProfile != "" && n.TLS.SingBoxFingerprint() == "" {
		return "sing-box 的 REALITY 需要 uTLS，无法保留该 tls-profile（client-fingerprint）"
	}
	if n.TLS.ECH.Enabled && (!n.SingBoxTLS() || !n.TLS.ECH.validSingBoxConfig()) {
		return "sing-box 无法保留该节点的 ECH，请检查协议、TLS 和 ECH 配置"
	}
	if !validSingBoxFingerprint(n.TLS.ClientFingerprint) {
		return "sing-box 不支持此 client-fingerprint（uTLS 指纹）"
	}
	if n.Transport.Network == "quic" {
		if reason := TransportIncompatibility(TargetSingBox, n); reason != "" {
			return reason
		}
	}
	if why := n.SingBox.incompatible(n); why != "" {
		return why
	}
	switch n.Protocol {
	case ProtoSS:
		if !validSingBoxSS(n.Cipher, n.Password) {
			return "sing-box 的 Shadowsocks method 不受支持或密钥格式、长度不匹配"
		}
	case ProtoAnyTLS:
		if n.TFO {
			return "sing-box 的 AnyTLS 出站不支持 tcp_fast_open"
		}
	case ProtoTUIC:
		if n.Token != "" {
			return "singbox 不支持使用 token 的 TUIC v4 节点"
		}
		if !validTUICUUID(n.UUID) {
			return "sing-box 的 TUIC uuid 格式无效"
		}
		switch n.CongestionControl {
		case "", "cubic", "new_reno", "bbr":
		default:
			return "sing-box 的 TUIC congestion_control 无效"
		}
		switch n.UDPRelayMode {
		case "", "native", "quic":
		default:
			return "sing-box 的 TUIC udp_relay_mode 无效"
		}
	}
	return ""
}
