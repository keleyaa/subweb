package ir

import (
	"slices"
	"strings"
)

// MihomoOptionSupported governs optional fields in both rendering and
// diagnostics. ClashR's legacy schema has no generic extra option channel.
func MihomoOptionSupported(target Target, proto Protocol, key string) bool {
	if proto == ProtoAnyTLS && key == "reality-opts" {
		return false
	}
	switch target {
	case TargetClashR:
		return false
	case TargetStash:
		switch key {
		case "smux", "xhttp-opts", "reality-opts.spider-x":
			return false
		}
	}
	return true
}

func mihomoOmissions(target Target, n ProxyNode) string {
	if target != TargetStash && target != TargetClashR && target != TargetClash {
		return ""
	}
	var fields []string
	check := func(key string) {
		if !MihomoOptionSupported(target, n.Protocol, key) {
			fields = append(fields, key)
		}
	}
	if n.MPTCP || n.MPTCPSet {
		check("mptcp")
	}
	if n.Mux.Enabled {
		check("smux")
	}
	if n.IPVersion != "" {
		check("ip-version")
	}
	if n.TLS.ClientFingerprint != "" {
		check("client-fingerprint")
	}
	if n.Transport.Network == "xhttp" {
		check("xhttp-opts")
	}
	for k := range n.ExtraMihomo {
		check(k)
	}
	if len(fields) == 0 {
		return ""
	}
	slices.Sort(fields)
	return string(target) + " 无法原样保留 " + strings.Join(slices.Compact(fields), "、")
}

// NormalizeMihomoSSR applies the same spelling to local copies used for
// validation and YAML emission. The protocol and obfs parameters are opaque.
func (n *ProxyNode) NormalizeMihomoSSR() {
	n.SSRProtocol = strings.ToLower(n.SSRProtocol)
	n.SSRObfs = strings.ToLower(n.SSRObfs)
	n.Cipher = strings.ToLower(n.Cipher)
}

func ssPluginModeIncompatibility(target Target, n ProxyNode) string {
	mode, _ := n.PluginOpts["mode"].(string)
	switch n.Plugin {
	case "obfs":
		if mode != "http" && mode != "tls" {
			return string(target) + " 的混淆模式（obfs plugin-opts.mode）仅支持 http 或 tls"
		}
	case "v2ray-plugin":
		// Native sing-box options have their own defaults and flag semantics.
		if n.PluginFromSingBox {
			return ""
		}
		if target == TargetSingBox && mode == "quic" {
			if !n.PluginFromSIP003 {
				return "转换到 sing-box 时，仅 SIP003 写法可转换 v2ray-plugin 的 mode=quic"
			}
			if n.PluginOpts["tls"] != true {
				return "v2ray-plugin 的 QUIC mode 需要 tls"
			}
			return ""
		}
		if mode != "websocket" {
			return string(target) + " 无法识别 v2ray-plugin 的 mode"
		}
	}
	return ""
}

func singBoxPluginIncompatibility(target Target, n ProxyNode) string {
	if n.Protocol != ProtoSS || !n.PluginFromSingBox || n.Plugin != "v2ray-plugin" {
		return ""
	}
	if n.PluginOpts == nil {
		return "sing-box 的 v2ray-plugin plugin_opts 无效"
	}
	mode := n.PluginOpts["mode"]
	if mode == "quic" {
		if n.PluginOpts["tls"] != true {
			return "v2ray-plugin 的 QUIC mode 需要 tls"
		}
		if target == TargetSingBox || IsURIListTarget(target) {
			return ""
		}
	}
	if mode != "websocket" {
		return string(target) + " 无法等价保留 v2ray-plugin 的 mode"
	}
	if _, ok := n.PluginOpts["mux"].(bool); !ok {
		return "v2ray-plugin 的 mux 需要整数开关"
	}
	if target == TargetSingBox || IsURIListTarget(target) {
		return ""
	}
	if target != TargetClash && target != TargetStash {
		return string(target) + " 无法等价保留 v2ray-plugin 插件"
	}
	if host, ok := n.PluginOpts["host"].(string); !ok || !ValidShareServer(host) || strings.Contains(host, ";") {
		return "v2ray-plugin 的 host 无效"
	}
	if path, ok := n.PluginOpts["path"].(string); !ok || !strings.HasPrefix(path, "/") || strings.ContainsFunc(path, InvalidTextRune) {
		return "v2ray-plugin 的 path 无效"
	}
	for key := range n.PluginOpts {
		switch key {
		case "mode", "host", "path", "tls", "mux":
		default:
			return string(target) + " 无法等价保留 v2ray-plugin 插件选项"
		}
	}
	return ""
}

// NodeOptionOmissions is shared by the retained-node and filtered-node paths.
// Conversion and inspection must apply identical strict-mode rules.
func NodeOptionOmissions(target Target, n ProxyNode) string {
	var warnings []string
	if n.Transport.V2RayHTTPUpgradeFastOpen && target != TargetClash {
		warnings = append(warnings, string(target)+" 无法保留 ws-opts.v2ray-http-upgrade-fast-open")
	}
	fp := n.TLS.ClientFingerprint
	if target == TargetSingBox {
		fp = n.TLS.SingBoxFingerprint()
	}
	if n.TLS.LoonProfile != "" && fp == "" && !(target == TargetSingBox && n.TLS.Reality.Enabled) {
		warnings = append(warnings, "无法映射 Loon 的 tls-profile，已省略 client-fingerprint")
	}
	for _, warning := range []string{
		Hysteria2Omissions(target, n), singBoxOmissions(target, n),
		mihomoOmissions(target, n), textOptionOmissions(target, n),
		surgeSnellWarning(target, n),
	} {
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	return strings.Join(warnings, "，")
}
