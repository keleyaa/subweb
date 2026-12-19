package ir

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"unicode"
)

// CanonicalCertificatePin normalizes the two accepted SHA-256 spellings.
// Keep invalid input present so capability checks cannot silently remove a pin.
func CanonicalCertificatePin(pin string) string {
	if pin == "" {
		return ""
	}
	raw := strings.ReplaceAll(pin, ":", "")
	if !validCertificatePin(raw) {
		return pin
	}
	return strings.ToLower(raw)
}

func validCertificatePin(pin string) bool {
	if len(pin) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(pin)
	return err == nil
}

// INICertificatePin returns a single pin field only when the target can
// enforce the entire pin set. Loon represents both kinds as hexadecimal.
func (n ProxyNode) INICertificatePin(target Target) string {
	if !n.TLS.Enabled || n.TLS.Reality.Enabled {
		return ""
	}
	if ok, _ := SupportsProtocol(target, n.Protocol); !ok {
		return ""
	}
	switch n.Protocol {
	case ProtoHTTP, ProtoSOCKS5, ProtoVMess, ProtoTrojan, ProtoHysteria2, ProtoAnyTLS, ProtoVLESS:
	case ProtoTUIC:
		if target != TargetSurge6 {
			return ""
		}
	default:
		return ""
	}
	cert := n.TLS.CertFingerprintSHA256
	if keys := n.TLS.CertPublicKeySHA256; len(keys) > 0 {
		if target != TargetLoon || len(keys) != 1 || cert != "" {
			return ""
		}
		key, err := base64.StdEncoding.DecodeString(keys[0])
		if err != nil || len(key) != sha256.Size {
			return ""
		}
		return "tls-pubkey-sha256=" + hex.EncodeToString(key)
	}
	if !validCertificatePin(cert) {
		return ""
	}
	switch target {
	case TargetLoon:
		return "tls-cert-sha256=" + cert
	case TargetSurge6, TargetSurfboard:
		return "server-cert-fingerprint-sha256=" + cert
	}
	return ""
}

// InvalidTextRune reports control characters that can alter line boundaries.
func InvalidTextRune(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

// ValidDNSHostname checks a DNS name without its final root dot.
func ValidDNSHostname(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
				continue
			}
			return false
		}
	}
	return true
}

// ShareServer validates the host and returns an unbracketed literal.
// A URL authority requires brackets for IPv6. Structured VMess/SSR
// fields can represent an IPv6 literal without brackets.
func ShareServer(host string, authority bool) (string, bool) {
	bracketed := strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]")
	if bracketed {
		host = host[1 : len(host)-1]
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if (a.Zone() != "" && !ValidDNSHostname(a.Zone())) || (bracketed && !a.Is6()) || (authority && !bracketed && a.Is6()) {
			return "", false
		}
		return host, true
	}
	if bracketed || !ValidDNSHostname(strings.TrimSuffix(host, ".")) {
		return "", false
	}
	return host, true
}

// ValidShareServer accepts the same structured hosts as the URI parser.
func ValidShareServer(server string) bool {
	_, valid := ShareServer(server, false)
	return valid
}

// A WS Host header may carry a port. Only a bracketed IPv6 literal
// or a host followed by a numeric port may contain colons.
func wsHeaderIncompatibility(target Target, n ProxyNode) string {
	if target != TargetSurge6 && target != TargetSurge4 && target != TargetSurfboard ||
		n.Protocol != ProtoTrojan && n.Protocol != ProtoVMess || n.Transport.Network != "ws" {
		return ""
	}
	host := n.Transport.Host
	if host == "" {
		return ""
	}
	if _, valid := ShareServer(host, true); valid {
		return ""
	}
	if i := strings.LastIndexByte(host, ':'); i > 0 {
		_, valid := ShareServer(host[:i], true)
		port, err := strconv.ParseUint(host[i+1:], 10, 16)
		if valid && err == nil && port > 0 {
			return ""
		}
	}
	return "ws-headers 的 Host 格式无效"
}

// InvalidRawTextField reports characters that cannot appear in an unquoted field.
func InvalidRawTextField(s string) bool {
	return strings.ContainsAny(s, `,";#`) || strings.ContainsFunc(s, InvalidTextRune)
}

// ReservedPolicyName covers built-ins that must not be shadowed by custom groups.
func ReservedPolicyName(name string) bool {
	switch strings.ToUpper(name) {
	case "DIRECT", "REJECT", "REJECT-DROP", "REJECT-TINYGIF", "BLOCK", "PASS", "PASS-RULE", "COMPATIBLE", "GLOBAL":
		return true
	}
	return false
}

// InvalidTextToken additionally rejects inline comments outside URL fields.
func InvalidTextToken(s string) bool {
	return InvalidRawTextField(s) || strings.Contains(s, "//")
}

// SurgeECHConfig validates the single, unquoted Base64 value written by Surge 6.
func (e ECHConfig) SurgeECHConfig() (string, bool) {
	if !e.Enabled {
		return "", true
	}
	cfg := e.ToBase64()
	enc := base64.RawStdEncoding
	if strings.HasSuffix(cfg, "=") {
		enc = base64.StdEncoding
	}
	if _, err := enc.Strict().DecodeString(cfg); cfg == "" || err != nil || InvalidRawTextField(cfg) {
		return "", false
	}
	return cfg, true
}

// SurgeECH returns the static ECH parameter only on lines with TLS
// options. Disabled ECH needs no parameter and is always representable.
func (n ProxyNode) SurgeECH() (string, bool) {
	if !n.TLS.ECH.Enabled {
		return "", true
	}
	switch n.Protocol {
	case ProtoVMess, ProtoHTTP, ProtoSOCKS5:
		if !n.TLS.Enabled || n.TLS.ECH.ImpliedTLS {
			return "", false
		}
	case ProtoTrojan, ProtoHysteria2, ProtoTUIC, ProtoAnyTLS:
	default:
		return "", false
	}
	return n.TLS.ECH.SurgeECHConfig()
}

const surgeECHReason = "Surge 6 仅支持可输出 TLS 参数的协议和有效的非空静态 Base64 ECH 配置"

// ValidPortList accepts the comma-separated ports and inclusive ranges used by
// Hysteria and Mieru. Validate every endpoint before emitting client configs.
func ValidPortList(value string) bool {
	if strings.Count(value, ",") >= MaxNodePortRanges || strings.ContainsFunc(value, func(r rune) bool {
		return (r < '0' || r > '9') && r != ',' && r != '-' && r != ' '
	}) {
		return false
	}
	for item := range strings.SplitSeq(value, ",") {
		item = strings.TrimSpace(item)
		start, end, ranged := strings.Cut(item, "-")
		first, err := strconv.Atoi(strings.TrimSpace(start))
		if err != nil || first < 1 || first > 65535 {
			return false
		}
		if ranged {
			last, err := strconv.Atoi(strings.TrimSpace(end))
			if err != nil || last < first || last > 65535 {
				return false
			}
		}
	}
	return true
}

// SurgeALPN selects the protocols emitted by the shared Surge/Surfboard renderer.
func (n ProxyNode) SurgeALPN(target Target) []string {
	if n.Protocol != ProtoTUIC && n.Protocol != ProtoHysteria2 {
		return nil
	}
	if target != TargetSurge6 && len(n.TLS.ALPN) > 1 {
		return n.TLS.ALPN[:1]
	}
	return n.TLS.ALPN
}

// IsTextTarget identifies clients using INI-style text profiles.
func IsTextTarget(target Target) bool {
	switch target {
	case TargetSurge6, TargetSurge4, TargetSurfboard, TargetLoon, TargetQuanX:
		return true
	}
	return false
}

// TextFieldInvalidCode is stable across localized diagnostics and API errors.
const TextFieldInvalidCode = "text_field_invalid"

func invalidFieldReason(target Target, label, value string) string {
	client := string(target)
	switch target {
	case TargetQuanX:
		client = "Quantumult X"
	case TargetLoon:
		client = "Loon"
	case TargetSurge6:
		client = "Surge 6"
	case TargetSurge4:
		client = "Surge 4"
	case TargetSurfboard:
		client = "Surfboard"
	}
	token := "控制字符或换行符"
	switch {
	case strings.Contains(value, ","):
		token = "逗号"
	case strings.Contains(value, `"`):
		token = "双引号"
	case strings.Contains(value, ";"):
		token = "分号"
	case strings.Contains(value, "#"):
		token = "井号"
	case strings.Contains(value, "//"):
		token = "双斜杠"
	}
	return label + "包含 " + client + " 无法引用的" + token
}

// TextNodeFieldIncompatibility checks fields that are emitted without escaping.
func TextNodeFieldIncompatibility(target Target, n ProxyNode) string {
	if !IsTextTarget(target) {
		return ""
	}
	if why := wsHeaderIncompatibility(target, n); why != "" {
		return why
	}
	if strings.Contains(n.Server, "=") {
		return "服务器地址包含等号"
	}
	if n.Protocol == ProtoSnell && (target == TargetSurge6 || target == TargetSurge4 || target == TargetSurfboard) {
		if why := snellIncompatibility(target, n); why != "" {
			return why
		}
	}
	if target == TargetSurge6 {
		if _, valid := n.SurgeECH(); !valid {
			return surgeECHReason
		}
	}
	// Record only the field name and error, never the source value.
	var reason string
	raw := func(label, value string) {
		if reason == "" && InvalidTextToken(value) {
			reason = invalidFieldReason(target, label, value)
		}
	}
	quoted := func(label, value string) {
		if reason == "" && strings.ContainsFunc(value, InvalidTextRune) {
			reason = label + "包含控制字符或换行符"
		}
	}
	raw("服务器地址", n.Server)
	if n.Protocol == ProtoSS {
		raw("加密方法", n.Cipher)
		if n.Plugin == "obfs" {
			raw("混淆模式", fmt.Sprint(n.PluginOpts["mode"]))
			raw("混淆主机名", n.ObfsHost())
		}
	}
	if n.Protocol == ProtoSSR && (target == TargetLoon || target == TargetQuanX) {
		raw("加密方法", n.Cipher)
		raw("SSR 协议", n.SSRProtocol)
		raw("SSR 协议参数", n.SSRProtocolParam)
		raw("SSR 混淆类型", n.SSRObfs)
		raw("SSR 混淆参数", n.SSRObfsParam)
	}
	if n.Protocol == ProtoHTTP || n.Protocol == ProtoSOCKS5 {
		if target == TargetQuanX {
			raw("用户名", n.Username)
			raw("密码", n.Password)
		} else {
			quoted("用户名", n.Username)
			quoted("密码", n.Password)
		}
		if n.TLS.Enabled {
			raw("TLS 服务器名称", n.TLS.SNI)
		}
	}
	path, host := n.Transport.Path, n.Transport.Host
	switch target {
	case TargetLoon:
		switch n.Protocol {
		case ProtoVMess, ProtoVLESS, ProtoTrojan:
			if n.Transport.Network == "ws" || n.Transport.Network == "http" {
				raw("传输路径", path)
				raw("传输主机名", host)
			}
			if n.TLS.Enabled || n.Protocol.RequiresTLS() {
				raw("TLS 服务器名称", n.TLS.SNI)
			}
		case ProtoHysteria2, ProtoAnyTLS:
			raw("TLS 服务器名称", n.TLS.SNI)
		}
		switch n.Protocol {
		case ProtoVMess:
			raw("加密方法", n.Cipher)
			quoted("UUID", n.UUID)
		case ProtoVLESS:
			raw("VLESS 流控参数", n.Flow)
			quoted("UUID", n.UUID)
			if n.TLS.Reality.Enabled {
				raw("REALITY 短标识", n.TLS.Reality.ShortID)
				quoted("REALITY 公钥", n.TLS.Reality.PublicKey)
			}
		case ProtoTUIC:
			raw("UUID", n.UUID)
			raw("TLS 服务器名称", n.TLS.SNI)
			for _, alpn := range n.TLS.ALPN {
				raw("ALPN", alpn)
			}
		case ProtoHysteria2:
			quoted("跳端口列表", n.Ports)
			for _, alpn := range n.TLS.ALPN {
				raw("ALPN", alpn)
			}
		case ProtoSnell:
			quoted("密码", n.Password)
			if n.Plugin == "http" {
				raw("混淆主机名", n.ObfsHost())
				raw("Snell 混淆路径", n.SnellObfsURI)
			}
		case ProtoMieru:
			quoted("用户名", n.Username)
			quoted("密码", n.Password)
			raw("Mieru 握手模式", n.MieruHandshakeMode)
			raw("Mieru 流量模式", n.MieruTrafficPattern)
		}
		switch n.Protocol {
		case ProtoSS, ProtoSSR, ProtoTrojan, ProtoHysteria2, ProtoTUIC, ProtoAnyTLS:
			quoted("密码", n.Password)
		}
	case TargetQuanX:
		switch n.Protocol {
		case ProtoSS, ProtoSSR:
			raw("密码", n.Password)
		case ProtoTrojan:
			raw("密码", n.Password)
			raw("TLS 服务器名称", n.TLS.SNI)
		case ProtoVMess, ProtoVLESS:
			raw("UUID", n.UUID)
			raw("VLESS 流控参数", n.Flow)
			if n.Protocol == ProtoVMess {
				raw("加密方法", n.Cipher)
			}
			if n.Transport.Network == "ws" {
				raw("传输路径", path)
				raw("传输主机名", host)
			}
			if n.TLS.Enabled && (n.Transport.Network != "ws" || host == "") {
				raw("TLS 服务器名称", n.TLS.SNI)
			}
			if n.TLS.Reality.Enabled {
				raw("REALITY 公钥", n.TLS.Reality.PublicKey)
				raw("REALITY 短标识", n.TLS.Reality.ShortID)
			}
		}
	default:
		switch n.Protocol {
		case ProtoVMess, ProtoTrojan:
			if n.Transport.Network == "ws" {
				raw("传输路径", path)
				raw("传输主机名", host)
			}
			if n.TLS.Enabled || n.Protocol.RequiresTLS() {
				raw("TLS 服务器名称", n.TLS.SNI)
			}
		case ProtoTUIC, ProtoHysteria2, ProtoAnyTLS:
			raw("TLS 服务器名称", n.TLS.SNI)
			for _, alpn := range n.SurgeALPN(target) {
				raw("ALPN", alpn)
			}
		case ProtoSnell:
			raw("插件名称", n.Plugin)
			raw("混淆主机名", n.ObfsHost())
		}
		switch n.Protocol {
		case ProtoVMess, ProtoTUIC:
			raw("UUID", n.UUID)
		}
		if n.Protocol == ProtoVMess {
			raw("加密方法", n.Cipher)
		}
		switch n.Protocol {
		case ProtoSS, ProtoTrojan, ProtoHysteria2, ProtoTUIC, ProtoAnyTLS, ProtoSnell:
			quoted("密码", n.Password)
		}
		if n.Protocol == ProtoHysteria2 && n.Ports != "" && !ValidPortList(n.Ports) {
			return "跳端口列表格式无效或端口超出范围"
		}
	}
	return reason
}
