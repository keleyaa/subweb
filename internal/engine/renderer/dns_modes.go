package renderer

import (
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

// MihomoDNSDisabled distinguishes an explicit opt-out from a missing key.
func MihomoDNSDisabled(d ir.SemanticDNS) bool {
	return isExplicitlyFalseYAMLBool(d.RawMihomoDNS["enable"])
}

// DNSModeWarnings is shared by the conversion report, inspection and strict
// admission. List-only targets have no DNS section to preserve.
func DNSModeWarnings(plan ir.CompiledPlan, opts ir.ConversionOptions) []string {
	target := effectiveTarget(plan, opts)
	if !opts.Preserve || !plan.DNSPreserved || opts.NodeListOnly || ir.IsURIListTarget(target) {
		return nil
	}
	d := plan.DNS
	if target == ir.TargetSingBox && MihomoDNSDisabled(d) {
		return []string{"源 dns.enable 为 false，sing-box 需要启用 DNS，已使用目标默认解析器并跳过源 fake-ip 和 DNS 分流策略"}
	}
	var warnings []string
	switch {
	case d.UnknownStrategy:
		warnings = append(warnings, "无法识别源 DNS strategy，已使用目标默认解析策略")
	case ir.IsTextTarget(target) && (d.Strategy != "" || d.IPv6Set):
		warnings = append(warnings, "目标无法等价保留源 DNS strategy 或 IPv6 解析设置")
	case target != ir.TargetSingBox && strings.HasPrefix(d.Strategy, "prefer_"):
		warnings = append(warnings, "目标已启用双栈解析，无法保留 DNS strategy 的地址族优先顺序")
	}
	switch target {
	case ir.TargetClash, ir.TargetStash:
		if slices.ContainsFunc(d.DirectServers, func(s ir.DNSServer) bool { return refuseSystemDetour(d, s) }) {
			warnings = append(warnings, "目标系统解析器不支持 DNS detour，已使用 rcode://refused 拒绝查询")
		}
		// System-only transports already returned rcode://refused above.
		// Report REJECT once for each constraint lost on a regular pool.
		losses := make(map[string]bool)
		for _, control := range d.DNSDialers {
			if !control.SystemOnly && control.Invalid != "" && control.Name == "REJECT" {
				losses[control.Invalid] = true
			}
		}
		for _, reason := range slices.Sorted(maps.Keys(losses)) {
			warnings = append(warnings, "DNS detour "+reason+"，已改用 REJECT 阻止查询绕过出站限制")
		}
	case ir.TargetSingBox:
		if _, _, ok := singBoxFakeIP(d); !ok {
			warnings = append(warnings, "无法等价保留源 DNS 的 fake-ip 地址段、过滤条件或增强模式，已使用常规解析")
		}
	case ir.TargetClashR:
		if UsesNativeMihomoDNS(plan, opts) {
			_, losses := clashRSettings(d)
			warnings = append(warnings, losses...)
		} else if d.FinalServer == nil && len(d.DirectServers) > 0 && len(d.RemoteServers) > 0 {
			warnings = append(warnings, "ClashR 使用远程解析池，无法保留直连解析池原有的域名分流范围")
		}
		if d.FakeIPRange6 != "" || d.FakeIPFilterMode != "" && d.FakeIPFilterMode != "blacklist" {
			warnings = append(warnings, "ClashR 无法保留源 DNS 的 fake-ip IPv6 地址段或过滤模式")
		}
	default:
		if ir.IsTextTarget(target) && !plainDNSMode(d) {
			warnings = append(warnings, "目标无法保留源 DNS 的 enhanced-mode 或 fake-ip 设置")
		}
	}
	return warnings
}

// With redir-host (also the default), range and filter-mode are inert.
// Retain the original native settings, including blank list entries.
func plainDNSMode(d ir.SemanticDNS) bool {
	mode := strings.TrimSpace(d.EnhancedMode)
	return (mode == "" || strings.EqualFold(mode, "redir-host")) &&
		!slices.ContainsFunc(d.FakeIPFilter, func(s string) bool { return strings.TrimSpace(s) != "" })
}

// singBoxFakeIP builds a typed fakeip server and one address-query rule.
// If a filter cannot be expressed, never drop just the filter: doing so
// could hand a synthetic address to a domain explicitly excluded upstream.
func singBoxFakeIP(d ir.SemanticDNS) (server, rule jm, ok bool) {
	if !strings.EqualFold(strings.TrimSpace(d.EnhancedMode), "fake-ip") {
		return nil, nil, plainDNSMode(d)
	}
	range4 := d.FakeIPRange
	if range4 == "" {
		range4 = "198.18.0.0/16"
	}
	p, err := netip.ParsePrefix(range4)
	if err != nil || !p.Addr().Is4() || p.Bits() > 30 {
		return nil, nil, false
	}
	server = jm{"tag": "dns-fakeip", "type": "fakeip", "inet4_range": p.Masked().String()}
	query := []string{"A"}
	if d.FakeIPRange6 != "" {
		p, err = netip.ParsePrefix(d.FakeIPRange6)
		if err != nil || !p.Addr().Is6() || p.Addr().Is4In6() || p.Bits() > 126 {
			return nil, nil, false
		}
		server["inet6_range"] = p.Masked().String()
		if d.IPv6 {
			query = append(query, "AAAA")
		}
	}
	mode := strings.ToLower(d.FakeIPFilterMode)
	if mode != "" && mode != "blacklist" && mode != "whitelist" {
		return nil, nil, false
	}
	match := jm{"query_type": query}
	if len(d.FakeIPFilter) > 0 {
		exceptions := jm{"invert": mode != "whitelist"}
		for _, raw := range d.FakeIPFilter {
			pattern := strings.ToLower(strings.TrimSpace(raw))
			key := "domain"
			prefix, rest, hasSuffix := strings.Cut(pattern, ".")
			if hasSuffix && (prefix == "*" || prefix == "+" || prefix == "") {
				key = "domain_suffix"
				pattern = rest
			}
			if pattern == "" || strings.ContainsAny(pattern, "/:,*+ \t\r\n") || strings.HasPrefix(pattern, ".") || strings.Contains(pattern, "..") {
				return nil, nil, false
			}
			if key == "domain_suffix" && prefix != "+" {
				// *.example matches one label, .example matches any subdomain.
				key = "domain_regex"
				part := `[^.]+`
				if prefix == "" {
					part = `.+`
				}
				pattern = `(?i)^` + part + `\.` + regexp.QuoteMeta(pattern) + `$`
			}
			values, _ := exceptions[key].([]string)
			exceptions[key] = append(values, pattern)
		}
		match = jm{"type": "logical", "mode": "and", "rules": []jm{match, exceptions}}
	} else if mode == "whitelist" {
		// An empty allow-list synthesizes no answers.
		return nil, nil, true
	}
	match["action"] = "route"
	match["server"] = "dns-fakeip"
	return server, match, true
}

// Project only standard Clash DNS settings. Resolver pools and policy losses
// have separate handlers. Do not print arbitrary upstream keys or values.
func clashRSettings(d ir.SemanticDNS) (map[string]any, []string) {
	settings := map[string]any{"enable": true}
	var unknown, lostFilter, lostRouting, lostH3 bool
	for key, v := range d.RawMihomoDNS {
		switch key {
		case "enable", "nameserver", "default-nameserver", "fallback", "nameserver-policy",
			"direct-nameserver", "proxy-server-nameserver", "proxy-server-nameserver-policy",
			"fake-ip-range6", "fake-ip-filter-mode":
			continue
		case "listen", "ipv6", "use-hosts", "enhanced-mode":
			settings[key] = v
		case "fake-ip-range", "fake-ip-filter":
			if strings.EqualFold(strings.TrimSpace(d.EnhancedMode), "fake-ip") {
				settings[key] = v
			}
		case "fallback-filter":
			raw, ok := v.(map[string]any)
			if !ok {
				lostFilter = v != nil
				continue
			}
			filter := make(map[string]any)
			for option, value := range raw {
				switch option {
				case "domain", "geoip", "geoip-code", "ipcidr":
					filter[option] = value
				default:
					lostFilter = true
				}
			}
			if len(filter) > 0 {
				settings[key] = filter
			}
		case "prefer-h3":
			lostH3 = !isExplicitlyFalseYAMLBool(v)
		case "respect-rules", "follow-rule":
			lostRouting = lostRouting || !isExplicitlyFalseYAMLBool(v)
		default:
			unknown = true
		}
	}
	var warnings []string
	if lostH3 {
		warnings = append(warnings, "ClashR 无法保留源 DNS 的 prefer-h3 设置")
	}
	if lostRouting {
		warnings = append(warnings, "ClashR 无法保留源 DNS 的 respect-rules 设置")
	}
	if lostFilter {
		warnings = append(warnings, "ClashR 已省略不支持的 fallback-filter 条件")
	}
	if unknown {
		warnings = append(warnings, "ClashR 已省略不支持的 DNS 扩展设置")
	}
	return settings, warnings
}
