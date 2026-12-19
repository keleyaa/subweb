package parser

import (
	"maps"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

// Null durations and routing marks fail decoding in sing-box. Leave those
// and unknown fields in place for ordinary option validation.
func omitEmptyDirectOptions(m map[string]any) {
	if resolver, ok := m["domain_resolver"].(map[string]any); ok {
		// sing-box ignores unknown resolver members. Drop nulls without
		// passing arbitrary keys through. A timeout must be a duration.
		for k, v := range resolver {
			if v == nil && k != "timeout" && k != "server" {
				delete(resolver, k)
			}
		}
	}
	for k, v := range m {
		switch k {
		case "bind_interface", "domain_resolver", "detour", "override_address":
			if v == nil || v == "" {
				delete(m, k)
			}
		case "override_port", "proxy_protocol":
			if v == nil || v == float64(0) && validDialUint32(v) {
				delete(m, k)
			}
		case "inet4_bind_address", "inet6_bind_address", "bind_address_no_port",
			"reuse_addr", "tcp_fast_open", "tcp_multi_path", "disable_tcp_keep_alive", "udp_fragment",
			"network_strategy", "network_type", "fallback_network_type", "domain_strategy", "protect_path", "netns":
			if v == nil {
				delete(m, k)
			}
		}
	}
}

// Never forward arbitrary fields, local socket paths or namespace references.
// Only print field names that belong to the supported schema.
func parseDirectOptions(sb *ir.SingBoxDialerOptions, m map[string]any) {
	var lost []string
	sb.MihomoDirect = make(map[string]any)
	for _, k := range slices.Sorted(maps.Keys(m)) {
		v := m[k]
		if k == "type" || k == "tag" {
			continue
		}
		valid := false
		var field string
		value := v
		switch k {
		case "bind_interface":
			field = "interface-name"
			s, ok := v.(string)
			valid = ok && s != "" && !strings.ContainsAny(s, "\r\n\x00")
		case "inet4_bind_address", "inet6_bind_address":
			s, ok := v.(string)
			_, err := netip.ParseAddr(s)
			valid = ok && err == nil
		case "detour", "override_address", "override_port", "proxy_protocol":
			// Only the zero values removed before plain-direct detection are allowed.
			valid = false
		case "bind_address_no_port", "reuse_addr", "tcp_fast_open", "tcp_multi_path", "disable_tcp_keep_alive", "udp_fragment":
			_, valid = v.(bool)
			switch k {
			case "tcp_fast_open":
				field = "tfo"
			case "tcp_multi_path":
				field = "mptcp"
			}
		case "connect_timeout", "tcp_keep_alive", "tcp_keep_alive_interval", "fallback_delay":
			valid = validDialDuration(v)
		case "routing_mark":
			field = "routing-mark"
			if s, ok := v.(string); ok {
				mark, err := strconv.ParseUint(s, 0, 32)
				value, valid = int64(mark), err == nil
			} else if validDialUint32(v) {
				value, valid = int64(v.(float64)), true
			}
		case "domain_strategy":
			field = "ip-version"
			switch v {
			case "", "as_is":
				value = "dual"
			case "prefer_ipv4":
				value = "ipv4-prefer"
			case "prefer_ipv6":
				value = "ipv6-prefer"
			case "ipv4_only":
				value = "ipv4"
			case "ipv6_only":
				value = "ipv6"
			default:
				sb.Invalid = "sing-box 直连出站的 domain_strategy 类型或值无效"
				return
			}
			valid = true
		case "network_strategy":
			valid = v == "default" || v == "hybrid" || v == "fallback"
		case "network_type", "fallback_network_type":
			valid = validInterfaceTypes(v)
		case "domain_resolver":
			valid = validDialResolver(v)
		default:
			sb.Invalid = "sing-box 直连出站包含暂不支持的选项"
			return
		}
		if !valid {
			sb.Invalid = "sing-box 直连出站的 " + k + " 类型或值无效"
			return
		}
		sb.Options[k] = v
		if field == "" {
			lost = append(lost, k)
		} else {
			sb.MihomoDirect[field] = value
		}
	}
	if len(lost) > 0 {
		sb.MihomoLoss = "目标不能保留 sing-box 直连出站的 " + strings.Join(lost, ", ")
	}
	// Mirrors the incompatible binding combinations in dialer.NewDefault.
	if sb.Options["bind_interface"] != nil || sb.Options["inet4_bind_address"] != nil || sb.Options["inet6_bind_address"] != nil || sb.Options["tcp_fast_open"] == true {
		delay, _ := ir.ParseSingBoxDuration(scalarText(sb.Options["fallback_delay"]))
		if sb.Options["network_strategy"] != nil || hasStrList(sb.Options["network_type"]) && !hasStrList(sb.Options["fallback_network_type"]) && delay == 0 {
			sb.Invalid = "sing-box 直连出站的网络选择与绑定或 TCP Fast Open 冲突"
		}
	}
}

func validDialDuration(v any) bool {
	s, ok := v.(string)
	// Direct dial and resolver durations are signed in sing-box. URL-test
	// scheduling has separate bounds and is validated in parseDialerURLTest.
	_, err := ir.ParseSingBoxDuration(s)
	return ok && err == nil
}

func validDialUint32(v any) bool {
	n, ok := v.(float64)
	// A negative zero compares equal to zero but serializes as -0, which
	// sing-box rejects for both routing marks and resolver TTLs.
	return ok && !math.Signbit(n) && n <= 1<<32-1 && n == float64(uint32(n))
}

func validInterfaceTypes(v any) bool {
	values, ok := v.([]any)
	if !ok {
		values = []any{v}
	}
	if len(values) > 16 {
		return false
	}
	for _, item := range values {
		switch item {
		case "wifi", "ethernet", "cellular", "other":
		default:
			return false
		}
	}
	return true
}

func dialResolverTag(v any) string {
	if m, ok := v.(map[string]any); ok {
		v = m["server"]
	}
	tag, _ := v.(string)
	return tag
}

func validDialResolver(v any) bool {
	if dialResolverTag(v) == "" {
		return false
	}
	m, _ := v.(map[string]any)
	for k, val := range m {
		switch k {
		case "server":
		case "strategy":
			switch val {
			case "", "as_is", "prefer_ipv4", "prefer_ipv6", "ipv4_only", "ipv6_only":
			default:
				return false
			}
		case "disable_cache", "disable_optimistic_cache":
			if _, ok := val.(bool); !ok {
				return false
			}
		case "rewrite_ttl":
			if !validDialUint32(val) {
				return false
			}
		case "timeout":
			if !validDialDuration(val) {
				return false
			}
		case "client_subnet":
			s, _ := val.(string)
			if _, err := netip.ParsePrefix(s); err != nil {
				if _, err := netip.ParseAddr(s); err != nil {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
