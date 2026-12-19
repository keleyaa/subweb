package parser

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

// Match structure.Decoder.decodeString for proxy names and references.
// Other scalar fields (e.g. passwords) keep their existing spelling rules.
func mihomoString(v any) (string, bool) {
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'E', -1, 64), true
	}
	return asStr(v)
}

func mihomoReference(v any) string {
	s, _ := mihomoString(v)
	return s
}

func mihomoMembers(v any) []string {
	items, ok := v.([]any)
	if !ok {
		// checkMihomoGroups has already admitted the group against its
		// aggregate member budget. Reuse the same streaming tokenization.
		return slices.Collect(strList(v))
	}
	var out []string
	for _, item := range items {
		if s := strings.TrimSpace(mihomoReference(item)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// AdapterType.String() may differ from the source spelling. Record it before
// filtering and independently of the bounded rejected-node diagnostics.
func mihomoAdapterType(proto ir.Protocol, m map[string]any) string {
	if proto == "" {
		// Port, address and common-option checks can fail before Protocol
		// is set. Match only adapter types that the Mihomo parser knows,
		// never arbitrary strings or the additional URI-only aliases.
		typ := strings.ToLower(scalarText(m["type"]))
		if unsupportedMihomoAdapter(typ) {
			return strings.ReplaceAll(typ, "-", "")
		}
		proto = diagnosticProtocol(typ)
		if string(proto) != typ && typ != "hy2" {
			return ""
		}
	}
	switch proto {
	case ir.ProtoSS:
		return "shadowsocks"
	case ir.ProtoSSR:
		return "shadowsocksr"
	default:
		return string(proto)
	}
}

// Mihomo uses structure.Decoder in weak mode for proxy groups. String
// numbers use base 0 and the destination width. Numeric values are cast
// after decoding, so a numeric tolerance can wrap while a string cannot.
func groupInt(v any) (int, bool) {
	switch n := v.(type) {
	case string:
		x, err := strconv.ParseInt(n, 0, strconv.IntSize)
		return int(x), err == nil
	case int, int64, uint64, float64:
		return asInt(n), true
	}
	return 0, false
}

func groupTolerance(v any) (int, bool) {
	switch n := v.(type) {
	case string:
		x, err := strconv.ParseUint(n, 0, 16)
		return int(x), err == nil
	case float64:
		return int(uint16(uint64(n))), true
	default:
		x, ok := groupInt(v)
		return int(uint16(x)), ok
	}
}

// Unknown options may change how a chain routes traffic. Do not copy arbitrary
// YAML or silently admit a partial reconstruction.
func parseDialerOptions(group map[string]any, g *ir.ProxyGroup) bool {
	o := &g.Mihomo
	invalid := func(key string) bool {
		o.InvalidField = key
		return false
	}
	for _, key := range slices.Sorted(maps.Keys(group)) {
		v := group[key]
		// Only known optional fields can be absent. Unknown keys must still
		// be diagnosed, even if the input value is null.
		if v == nil {
			switch key {
			case "exclude-filter", "exclude-type", "default-selected", "url", "interval", "timeout",
				"lazy", "hash-key", "tolerance", "strategy", "empty-fallback", "disable-udp",
				"hidden", "icon", "expected-status", "max-failed-times", "include-all",
				"include-all-proxies", "include-all-providers":
				continue
			}
		}
		switch key {
		case "name", "type":
		case "filter":
			// A filter affects providers and include-all-proxies only.
			o.Filter = scalarText(v)
		case "proxies":
			if members, ok := v.([]any); ok && len(members) != len(g.Proxies) {
				return invalid(key)
			}
		case "use":
			switch use := v.(type) {
			case []any:
				g.UseProvider = g.UseProvider || len(use) > 0
			case string:
				g.UseProvider = g.UseProvider || use != ""
			case nil:
			default:
				return invalid(key)
			}
		case "include-all", "include-all-proxies", "include-all-providers":
			enabled, ok := mihomoBool(v)
			if !ok {
				return invalid(key)
			}
			if enabled && key != "include-all-providers" {
				o.IncludeAllProxies = true
			}
			g.UseProvider = g.UseProvider || enabled
		case "exclude-filter", "exclude-type":
			s, ok := v.(string)
			if !ok {
				return invalid(key)
			}
			if key == "exclude-filter" {
				o.ExcludeFilter = s
			} else {
				o.ExcludeType = s
			}
		case "default-selected":
			if g.Type != "select" {
				continue
			}
			name, ok := mihomoString(v)
			if !ok {
				return invalid(key)
			}
			// Selector.selectedProxy falls back to the first effective member.
			all, _ := mihomoBool(group["include-all"])
			proxies, _ := mihomoBool(group["include-all-proxies"])
			if slices.Contains(g.Proxies, name) || all || proxies {
				g.Default = name
			}
		case "url":
			u, ok := v.(string)
			if !ok {
				return invalid(key)
			}
			g.URL = u
		case "interval", "timeout", "max-failed-times":
			n, ok := groupInt(v)
			if !ok {
				return invalid(key)
			}
			switch key {
			case "interval":
				g.Interval = n
			case "timeout":
				g.Timeout = n
			case "max-failed-times":
				o.MaxFailedTimes = &n
			}
		case "lazy":
			g.Lazy, g.LazySet = mihomoBool(v)
			if !g.LazySet {
				return invalid(key)
			}
		case "hash-key":
			if g.Type != "load-balance" {
				continue
			}
			if v != "in-user" || group["strategy"] == "round-robin" {
				return invalid(key)
			}
			o.HashKey = "in-user"
		case "tolerance":
			// Decoded only by URLTestOption in mihomoSourceGroups.
		case "strategy":
			if g.Type != "load-balance" {
				continue
			}
			g.Strategy = scalarText(v)
			switch v {
			case "", "consistent-hashing", "round-robin", "sticky-sessions":
			default:
				return invalid(key)
			}
		case "empty-fallback":
			name, ok := mihomoString(v)
			if !ok {
				return invalid(key)
			}
			o.EmptyFallback = name
		case "interface-name":
			name, ok := v.(string)
			if !ok || strings.ContainsAny(name, "\r\n\x00") {
				return invalid(key)
			}
			o.Interface = &name
		case "routing-mark":
			mark, ok := groupInt(v)
			if !ok {
				return invalid(key)
			}
			o.RoutingMark = &mark
		case "disable-udp", "hidden", "tfo", "mptcp":
			b, ok := mihomoBool(v)
			if !ok {
				return invalid(key)
			}
			switch key {
			case "hidden":
				o.Hidden = &b
			case "disable-udp":
				o.DisableUDP = &b
			case "tfo":
				o.TFO = &b
			case "mptcp":
				o.MPTCP = &b
			}
		case "icon":
			s, ok := v.(string)
			if !ok {
				return invalid(key)
			}
			o.Icon = &s
		case "expected-status":
			s, ok := asStr(v)
			// Weak float-to-string decoding uses scientific notation,
			// which is never a valid HTTP status range.
			_, floating := v.(float64)
			if !ok || floating || !validExpectedStatus(s) {
				return invalid(key)
			}
			o.ExpectedStatus = &s
		default:
			return false
		}
	}
	return true
}

// Mihomo accepts a wildcard or up to 28 comma/slash-separated status ranges.
func validExpectedStatus(value string) bool {
	s := strings.TrimSpace(value)
	if s == "*" || s == "" {
		return true
	}
	if strings.Count(s, ",")+strings.Count(s, "/") >= 28 {
		return false
	}
	parts := strings.Split(strings.ReplaceAll(s, ",", "/"), "/")
	if len(parts) > 28 {
		return false
	}
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			continue
		}
		bounds := strings.SplitN(strings.TrimSpace(part), "-", 3)
		if len(bounds) > 2 {
			return false
		}
		for _, bound := range bounds {
			// Mihomo parses uint64 before casting each endpoint to uint16.
			// Keep the source spelling so the same cast applies on reload.
			if _, err := strconv.ParseUint(strings.Trim(bound, "[] "), 10, 64); err != nil {
				return false
			}
		}
	}
	return true
}

// A named, option-bearing direct can be the concrete end of a dialer
// chain. Decode only the options shared with sing-box. A partial mapping
// could silently change which interface the surviving proxy uses.
func mihomoDirectControl(m map[string]any) ir.ProxyGroup {
	sb := &ir.SingBoxDialerOptions{Options: make(map[string]any)}
	g := ir.ProxyGroup{Name: mihomoReference(m["name"]), Type: "direct", SingBox: sb}
	fields := make(map[string]any)
	var nativeMark any
	for _, key := range slices.Sorted(maps.Keys(m)) {
		v := m[key]
		switch key {
		case "interface-name", "ip-version", "dialer-proxy":
			if v == nil || v == "" {
				continue
			}
		case "tfo", "mptcp", "routing-mark":
			if v == nil {
				continue
			}
		}
		valid := true
		switch key {
		case "name", "type", "udp":
			// NewDirectWithOption always sets UDP=true.
			continue
		case "dialer-proxy":
			ref, ok := mihomoString(v)
			valid = ok && strings.TrimSpace(ref) != "" && !strings.ContainsAny(ref, "\r\n\x00")
			g.Mihomo.DirectDialer = ref
		case "interface-name":
			name, ok := mihomoString(v)
			valid = ok && name != "" && !strings.ContainsAny(name, "\r\n\x00")
			fields["bind_interface"] = name
		case "tfo", "mptcp":
			option := "tcp_fast_open"
			if key == "mptcp" {
				option = "tcp_multi_path"
			}
			fields[option], valid = mihomoBool(v)
		case "routing-mark":
			// Non-finite float-to-int conversions depend on the host. Preserve
			// the YAML scalar for Mihomo, never serialize it as a JSON mark.
			if f, numeric := v.(float64); numeric && (math.IsNaN(f) || math.IsInf(f, 0)) {
				nativeMark = f
				continue
			}
			mark, ok := groupInt(v)
			valid = ok
			if f, numeric := v.(float64); numeric {
				// Mihomo truncates numeric (not quoted) floats to a signed int.
				limit := math.Ldexp(1, strconv.IntSize-1)
				valid = f >= -limit && f < limit
			}
			if mark < 0 || uint64(mark) > math.MaxUint32 {
				nativeMark = mark
			} else {
				fields["routing_mark"] = float64(mark)
			}
		case "ip-version":
			strategy := map[string]string{"dual": "as_is", "ipv4": "ipv4_only", "ipv6": "ipv6_only", "ipv4-prefer": "prefer_ipv4", "ipv6-prefer": "prefer_ipv6"}
			text, ok := asStr(v)
			valid = ok
			// DNSPrefer.UnmarshalText maps unknown scalar spellings to dual.
			pref, known := strategy[strings.ToLower(text)]
			if !known {
				pref = "as_is"
			}
			fields["domain_strategy"] = pref
		default:
			sb.Invalid = "Mihomo 直连出站包含暂不支持的选项"
			return g
		}
		if !valid {
			sb.Invalid = "Mihomo 直连出站的 " + key + " 类型或值无效"
			return g
		}
	}
	parseDirectOptions(sb, fields)
	if nativeMark != nil {
		sb.SingBoxLoss = "sing-box 无法保留 Mihomo 直连出站的 routing-mark"
		sb.MihomoDirect["routing-mark"] = nativeMark
	}
	// Keep an explicitly named native adapter after null/default fields
	// have been omitted. Its default preference is dual-stack.
	if len(sb.MihomoDirect) == 0 && sb.Invalid == "" {
		sb.MihomoDirect["ip-version"] = "dual"
	}
	return g
}

// Leave unrelated top-level adapters on the ordinary rejection path. Only
// dependencies of a node (including nested static groups) or DNS are controls.
func retainMihomoDirects(prof *ir.Profile, directs []map[string]any) {
	if len(directs) == 0 {
		return
	}
	groups := make(map[string]*ir.ProxyGroup, len(prof.DialerGroups))
	for i := range prof.DialerGroups {
		g := &prof.DialerGroups[i]
		groups[g.Name] = g
	}
	upstream := make(map[string]string, len(directs))
	for _, m := range directs {
		if ref := mihomoReference(m["dialer-proxy"]); ref != "" {
			upstream[mihomoReference(m["name"])] = ref
		}
	}
	refs := make(map[string]bool)
	var queue []string
	add := func(name string) {
		if name != "" && !refs[name] {
			refs[name] = true
			queue = append(queue, name)
		}
	}
	for _, n := range prof.Nodes {
		add(n.DialerProxy)
	}
	for name := range prof.DNS.DNSDialers {
		add(name)
	}
	for i := 0; i < len(queue); i++ {
		add(upstream[queue[i]])
		if g := groups[queue[i]]; g != nil {
			for _, member := range g.Proxies {
				add(member)
			}
			add(g.Mihomo.EmptyFallback)
		}
	}
	for _, m := range directs {
		name := mihomoReference(m["name"])
		if !refs[name] {
			prof.RejectNode(name, "", "暂不支持 Mihomo 节点类型 direct")
			continue
		}
		prof.DialerGroups = append(prof.DialerGroups, mihomoDirectControl(m))
	}
}
