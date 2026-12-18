// Package parser implements universal, security-hardened subscription parsing across
// Mihomo/Clash YAML, sing-box JSON, Surge/Loon INI, and Base64/URI share-link lists.
package parser

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

var wellKnownForeignDNSIPs = map[string]struct{}{
	"1.1.1.1":              {},
	"1.0.0.1":              {},
	"2606:4700:4700::1111": {},
	"2606:4700:4700::1001": {},
	"8.8.8.8":              {},
	"8.8.4.4":              {},
	"2001:4860:4860::8888": {},
	"2001:4860:4860::8844": {},
	"9.9.9.9":              {},
	"149.112.112.112":      {},
	"2620:fe::fe":          {},
	"2620:fe::9":           {},
	"208.67.222.222":       {},
	"208.67.220.220":       {},
	"94.140.14.14":         {},
	"94.140.15.15":         {},
}

// ParseDNSServerString parses an upstream DNS server representation across Mihomo,
// sing-box, and Surge formats (e.g. "223.5.5.5", "tls://8.8.8.8:853",
// "https://dns.example.com/dns-query#h3=true", "quic://dns.adguard.com", "system").
func ParseDNSServerString(raw string) (ir.DNSServer, bool) {
	return parseDNSServerString(raw, nil, nil)
}

func parseDNSServerString(raw string, source *ir.SemanticDNS, directTags map[string]bool) (ir.DNSServer, bool) {
	trimmed := strings.TrimSpace(raw)
	base, encoded, _ := strings.Cut(trimmed, "#")
	if base == "" || strings.IndexFunc(base, unicode.IsSpace) >= 0 || strings.IndexFunc(base, unicode.IsControl) >= 0 {
		return ir.DNSServer{}, false
	}
	frag, err := url.PathUnescape(encoded)
	if err != nil || strings.IndexFunc(frag, unicode.IsControl) >= 0 {
		return ir.DNSServer{}, false
	}
	// A comma is data in a DoH path/query or a literal proxy name, never
	// a separator between two DNS addresses in a scalar policy value.
	if source != nil && source.SourceNodeCounts[frag] == 0 && !source.SourceGroupNames[frag] {
		if _, next, found := strings.Cut(trimmed, ","); found {
			address, _, _ := strings.Cut(next, "#")
			if strings.Contains(address, "://") || strings.Contains(encoded, "#") ||
				(strings.Contains(encoded, ",") && isValidIP(address)) {
				return ir.DNSServer{}, false
			}
		}
	}
	escaped := ir.NormalizeDNSAuthority(base)
	srv, ok := parseDNSAddress(escaped)
	if !ok {
		return ir.DNSServer{}, false
	}
	srv.Raw = escaped + trimmed[len(base):]
	literal, parts := source.SplitMihomoDNSFragment(frag)
	if literal != "" {
		srv.Detour, srv.DetourTag = "proxy", literal
	}
	var ecs, override string
	var hasECS, hasOverride bool
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if key, value, option := strings.Cut(part, "="); option {
			switch {
			case strings.EqualFold(strings.TrimSpace(key), "h3"):
				value = strings.TrimSpace(value)
				if value == "1" || strings.EqualFold(value, "true") {
					if srv.Type == "https" {
						srv.Type = "h3"
					} else if source != nil && srv.Type != "h3" {
						source.UnsupportedMihomoOptions = true
					}
				}
			case strings.EqualFold(strings.TrimSpace(key), "ecs"):
				ecs, hasECS = strings.TrimSpace(value), true
			case strings.EqualFold(strings.TrimSpace(key), "ecs-override"):
				override, hasOverride = strings.ToLower(strings.TrimSpace(value)), true
			case source != nil:
				source.UnsupportedMihomoOptions = true
			}
			continue
		}
		switch {
		case strings.EqualFold(part, "DIRECT"):
			srv.Detour, srv.DetourTag = "direct", ""
		case strings.EqualFold(part, "RULES"):
			srv.Detour, srv.DetourTag = "proxy", ""
		default:
			srv.Detour, srv.DetourTag = "proxy", part
		}
	}
	// A generated system://#name can be the sole reference to a named direct.
	if srv.Type == "local" && !directTags[srv.DetourTag] {
		srv.Detour, srv.DetourTag = "direct", ""
	}
	if source != nil && (hasECS || hasOverride) {
		srv.ClientSubnet = mihomoClientSubnet(ecs)
		srv.OverrideClientSubnet = override == "true"
		if srv.ClientSubnet == "" || srv.Type == "local" || (hasOverride && override != "true" && override != "false") {
			source.InvalidMihomoECS = true
			srv.ClientSubnet = ""
			srv.OverrideClientSubnet = false
		}
	}
	return srv, true
}

func mihomoClientSubnet(value string) string {
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return prefix.Masked().String()
	}
	if addr, err := netip.ParseAddr(value); err == nil && addr.Zone() == "" {
		return netip.PrefixFrom(addr, addr.BitLen()).String()
	}
	return ""
}

func parseDNSAddress(base string) (ir.DNSServer, bool) {
	lower := strings.ToLower(base)
	if strings.HasPrefix(lower, "rcode://") || lower == "fakeip" || lower == "fake-ip" || lower == "block" {
		return ir.DNSServer{}, false
	}
	if lower == "system://" {
		return ir.DNSServer{Type: "local", Host: "system"}, true
	}
	if lower == "dhcp" || strings.HasPrefix(lower, "dhcp://") {
		return ir.DNSServer{}, false
	}
	if lower == "system" || lower == "local" {
		return ir.DNSServer{Type: "local", Host: base}, true
	}

	if strings.Contains(base, "://") {
		u, err := url.Parse(base)
		if err != nil || u.Host == "" || u.User != nil {
			return ir.DNSServer{}, false
		}
		scheme := strings.ToLower(u.Scheme)
		var dnsType string
		switch scheme {
		case "https", "doh":
			dnsType = "https"
		case "h3", "http3", "doh3":
			dnsType = "h3"
		case "tls", "dot":
			dnsType = "tls"
		case "quic", "doq":
			dnsType = "quic"
		case "tcp":
			dnsType = "tcp"
		case "udp", "dns":
			dnsType = "udp"
		default:
			return ir.DNSServer{}, false
		}

		host, port, ok := splitDNSHostPort(u.Host)
		if !ok || !isValidIP(host) && !isValidDNSHostname(strings.TrimSuffix(host, ".")) {
			return ir.DNSServer{}, false
		}
		path := u.EscapedPath()
		if (dnsType == "https" || dnsType == "h3") && path == "" {
			path = "/dns-query"
		}
		return ir.DNSServer{
			Type:     dnsType,
			Host:     host,
			Port:     port,
			Path:     path,
			RawQuery: u.RawQuery,
			IsIP:     isValidIP(host),
		}, true
	}

	// Split before netip.ParseAddr: the latter treats everything after '%'
	// as the zone, including a closing bracket and a port. Unlike url.Parse,
	// net.SplitHostPort does not decode the separator.
	host, port, ok := splitDNSHostPort(base)
	if !ok || host == "" {
		return ir.DNSServer{}, false
	}
	// NormalizeDNSAuthority already escaped a bare IPv6 authority. URI
	// hosts were decoded by url.Parse above and must not pass this branch.
	if strings.Contains(host, ":") {
		host = strings.Replace(host, "%25", "%", 1)
	}
	isIP := isValidIP(host)
	dnsName := strings.TrimSuffix(host, ".")
	if !isIP && ((!strings.Contains(dnsName, ".") && !strings.EqualFold(dnsName, "localhost")) || !isValidDNSHostname(dnsName)) {
		return ir.DNSServer{}, false
	}
	return ir.DNSServer{
		Type: "udp",
		Host: host,
		Port: port,
		IsIP: isIP,
	}, true
}

func splitDNSHostPort(hostport string) (string, int, bool) {
	if strings.HasPrefix(hostport, "[") {
		if strings.HasSuffix(hostport, "]") {
			inner := hostport[1 : len(hostport)-1]
			if strings.ContainsAny(inner, "[]") || !isValidIP(inner) {
				return "", 0, false
			}
			return inner, 0, true
		}
		h, pStr, err := net.SplitHostPort(hostport)
		if err != nil {
			return "", 0, false
		}
		p, err := strconv.Atoi(pStr)
		if err != nil || p < 1 || p > 65535 {
			return "", 0, false
		}
		return h, p, true
	}

	if strings.Count(hostport, ":") == 1 {
		h, pStr, err := net.SplitHostPort(hostport)
		if err != nil {
			return "", 0, false
		}
		p, err := strconv.Atoi(pStr)
		if err != nil || p < 1 || p > 65535 {
			return "", 0, false
		}
		return h, p, true
	}

	if strings.Contains(hostport, ":") {
		// Unbracketed IPv6 without port
		if isValidIP(hostport) {
			return hostport, 0, true
		}
		return "", 0, false
	}

	return hostport, 0, true
}

func isValidIP(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && (ip.Zone() == "" || isValidDNSHostname(ip.Zone()))
}

func isValidDNSHostname(s string) bool { return ir.ValidDNSHostname(s) }

func isEncryptedDNSType(t string) bool {
	switch t {
	case "https", "h3", "tls", "quic":
		return true
	default:
		return false
	}
}

func isForeignPublicDNSIP(srv ir.DNSServer) bool {
	if !srv.IsIP {
		return false
	}
	addr, err := netip.ParseAddr(srv.Host)
	if err != nil {
		return false
	}
	_, ok := wellKnownForeignDNSIPs[addr.WithZone("").String()]
	return ok
}

// classifyDNSServer decides whether a parsed DNS server belongs to RemoteServers (true)
// or DirectServers (false).
func classifyDNSServer(srv ir.DNSServer, fromFallback bool) (isRemote bool) {
	if srv.Detour == "direct" || srv.Type == "local" {
		return false
	}
	if srv.Detour == "proxy" {
		return true
	}
	if ir.IsDomesticDNS(srv) {
		return false
	}
	if isEncryptedDNSType(srv.Type) {
		return true
	}
	if fromFallback || isForeignPublicDNSIP(srv) {
		return true
	}
	return false
}

const maxDNSServers = 256

var errTooManyDNSServers = fmt.Errorf("subscription contains more than %d DNS servers", maxDNSServers)

// Retain reachable groups in breadth-first order so a shared descendant
// is first reached by its shortest path from any DNS root.
func retainDNSGroups(dns *ir.SemanticDNS, groups []ir.ProxyGroup, referenced, controls map[string]bool, counts map[string]int) {
	if len(referenced) == 0 {
		return
	}
	children := make(map[string]*ir.ProxyGroup, len(groups))
	single := make(map[string]string)
	var pending []string
	for i := range groups {
		g := &groups[i]
		if referenced[g.Name] {
			dns.SourceDNSGroups = append(dns.SourceDNSGroups, *g)
			pending = append(pending, g.Proxies...)
		}
		if _, duplicate := children[g.Name]; duplicate {
			// An ambiguous group cannot supply another group's members.
			children[g.Name] = nil
			delete(single, g.Name)
		} else {
			children[g.Name] = g
			if !g.CustomSelection && !g.HasSelectionOptions() && (g.Type == "select" || g.Type == "selector") && len(g.Proxies) == 1 && dns.SourceNodeCounts[g.Name] == 0 {
				single[g.Name] = g.Proxies[0]
			}
		}
	}
	dns.NestedDNSGroups = make(map[string]ir.ProxyGroup)
	for depth := 1; depth < ir.MaxDNSGroupDepth && len(pending) > 0; depth++ {
		var next []string
		for _, name := range pending {
			child := children[name]
			if child == nil {
				continue
			}
			delete(children, name)
			dns.NestedDNSGroups[name] = *child
			next = append(next, child.Proxies...)
		}
		pending = next
	}
	bindDNSGroupControls(dns, controls, counts)
	// A chain of plain, single-choice selectors ending at a concrete
	// control has no selection to lose. Keep all other nesting visible to
	// the renderer's approximation and depth diagnostics.
	for i, g := range dns.SourceDNSGroups {
		// A configured Mihomo parent can select or exclude a child by
		// name or type. Replacing the child first changes that decision.
		if len(dns.RawMihomoDNS) != 0 && (g.HasSelectionOptions() || g.CustomSelection) {
			continue
		}
		cloned := false
		for j, name := range g.Proxies {
			for depth := 1; depth < ir.MaxDNSGroupDepth && single[name] != ""; depth++ {
				name = single[name]
				if c, ok := dns.DNSDialers[name]; ok && c.Invalid == "" {
					if !cloned {
						g.Proxies = slices.Clone(g.Proxies)
						cloned = true
					}
					g.Proxies[j] = name
					break
				}
			}
		}
		dns.SourceDNSGroups[i] = g
	}
}

func appendUniqueDNSServer(list []ir.DNSServer, seen map[ir.DNSServer]struct{}, srv ir.DNSServer) []ir.DNSServer {
	key := canonicalDNSKey(srv)
	if _, ok := seen[key]; ok {
		return list
	}
	seen[key] = struct{}{}
	return append(list, srv)
}

func canonicalDNSKey(s ir.DNSServer) ir.DNSServer {
	if !s.IsIP {
		s.Host = strings.ToLower(s.Host)
	}
	switch s.Type {
	case "udp", "tcp":
		if s.Port == 53 {
			s.Port = 0
		}
	case "https", "h3":
		if s.Port == 443 {
			s.Port = 0
		}
	case "tls", "quic":
		if s.Port == 853 {
			s.Port = 0
		}
	}
	s.Raw = ""
	return s
}

func formatTypedDNSRaw(dnsType, host string, port int, path string) string {
	// A typed sing-box server is a literal host. Escape the zone separator
	// even if the interface name itself starts with the digits "25".
	host = strings.Replace(host, "%", "%25", 1)
	hostFmt := host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		hostFmt = "[" + host + "]"
	}
	switch dnsType {
	case "local":
		return "local"
	case "udp":
		if port > 0 && port != 53 {
			return hostFmt + ":" + strconv.Itoa(port)
		}
		return hostFmt
	case "tcp", "tls", "quic":
		defaultPort := 53
		if dnsType == "tls" || dnsType == "quic" {
			defaultPort = 853
		}
		if port > 0 && port != defaultPort {
			return dnsType + "://" + hostFmt + ":" + strconv.Itoa(port)
		}
		return dnsType + "://" + hostFmt
	case "https", "h3":
		// The typed server's path is a path component, including any literal
		// question marks or number signs.
		p := strings.NewReplacer("?", "%3F", "#", "%23").Replace(path)
		if p == "" {
			p = "/dns-query"
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		if port > 0 && port != 443 {
			return dnsType + "://" + hostFmt + ":" + strconv.Itoa(port) + p
		}
		return dnsType + "://" + hostFmt + p
	default:
		// A server address alone does not make an unknown type UDP.
		return ""
	}
}

// parseMihomoPolicyPattern converts a Mihomo nameserver-policy key (which may contain
// comma-separated patterns like "geosite:cn,private" or "+.example.com") into canonical
// (matchType, pattern) pairs.
func parseMihomoPolicyPatterns(rawKey string, remaining int) ([][2]string, error) {
	var out [][2]string
	inheritedPrefix := ""
	for part := range strings.SplitSeq(rawKey, ",") {
		if remaining <= 0 {
			return nil, ir.ErrTooManyDNSPolicies
		}
		remaining--
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		lower := strings.ToLower(p)
		switch {
		case strings.HasPrefix(lower, "geosite:"):
			inheritedPrefix = "geosite:"
			val := strings.TrimSpace(p[len("geosite:"):])
			if val != "" {
				out = append(out, [2]string{"geosite", val})
			}
		case strings.HasPrefix(lower, "rule-set:"):
			inheritedPrefix = "rule-set:"
			val := strings.TrimSpace(p[len("rule-set:"):])
			if val != "" {
				out = append(out, [2]string{"rule_set", val})
			}
		case strings.HasPrefix(p, "+."):
			inheritedPrefix = ""
			val := strings.TrimPrefix(p, "+.")
			if val != "" {
				out = append(out, [2]string{"domain_suffix", val})
			}
		case strings.HasPrefix(p, "*."):
			inheritedPrefix = ""
			val := strings.TrimPrefix(p, "*.")
			if val != "" {
				out = append(out, [2]string{"domain_suffix", val})
			}
		case strings.HasPrefix(p, "."):
			inheritedPrefix = ""
			val := strings.TrimPrefix(p, ".")
			if val != "" {
				out = append(out, [2]string{"domain_suffix", val})
			}
		case strings.HasPrefix(lower, "domain:"):
			inheritedPrefix = ""
			val := strings.TrimSpace(p[len("domain:"):])
			if val != "" {
				out = append(out, [2]string{"domain_suffix", val})
			}
		case strings.HasPrefix(lower, "full:"):
			inheritedPrefix = ""
			val := strings.TrimSpace(p[len("full:"):])
			if val != "" {
				out = append(out, [2]string{"domain", val})
			}
		case strings.HasPrefix(lower, "keyword:"):
			inheritedPrefix = ""
			val := strings.TrimSpace(p[len("keyword:"):])
			if val != "" {
				out = append(out, [2]string{"domain_keyword", val})
			}
		case strings.HasPrefix(p, "*") && strings.HasSuffix(p, "*") && len(p) > 2:
			inheritedPrefix = ""
			out = append(out, [2]string{"domain_keyword", p[1 : len(p)-1]})
		default:
			if inheritedPrefix == "rule-set:" {
				out = append(out, [2]string{"rule_set", p})
			} else if inheritedPrefix == "geosite:" && !strings.Contains(p, ".") {
				out = append(out, [2]string{"geosite", p})
			} else {
				out = append(out, [2]string{"domain", p})
			}
		}
	}
	return out, nil
}

// Mark each concrete DNS dependency once per source. A non-system
// reference still needs its outbound when a system resolver is refused.
func bindDNSControl(d *ir.SemanticDNS, name string, count int, systemOnly bool) {
	if d.DNSDialers == nil {
		d.DNSDialers = make(map[string]ir.DNSDialerTarget)
	}
	target, seen := d.DNSDialers[name]
	target.SystemOnly = systemOnly && (!seen || target.SystemOnly)
	if count != 1 || d.SourceGroupNames[name] {
		target.Invalid = "出站标签重名"
	}
	d.DNSDialers[name] = target
}

// A retained DNS graph already excludes unrelated groups and members
// beyond MaxDNSGroupDepth. Visit a group at most twice, even with cycles.
func bindDNSGroupControls(d *ir.SemanticDNS, leaves map[string]bool, counts map[string]int) {
	if len(leaves) == 0 || len(d.SourceDNSGroups) == 0 {
		return
	}
	children := make(map[string][]string, len(d.SourceDNSGroups)+len(d.NestedDNSGroups))
	allDirectsBound := false
	register := func(g ir.ProxyGroup) {
		children[g.Name] = g.Proxies
		if g.Mihomo.IncludeAllProxies && !allDirectsBound {
			allDirectsBound = true
			for name := range leaves {
				bindDNSControl(d, name, counts[name], false)
			}
		}
		if name := g.Mihomo.EmptyFallback; leaves[name] {
			bindDNSControl(d, name, counts[name], false)
		}
	}
	for _, g := range d.NestedDNSGroups {
		register(g)
	}
	for _, g := range d.SourceDNSGroups {
		register(g)
	}
	system := make(map[string]bool)
	if len(d.RawMihomoDNS) == 0 {
		for _, pool := range [][]ir.DNSServer{d.DirectServers, d.RemoteServers} {
			for _, s := range pool {
				if s.DetourGroup {
					old, seen := system[s.DetourTag]
					system[s.DetourTag] = s.Type == "local" && (!seen || old)
				}
			}
		}
	}
	var queue []string
	visited := make(map[string]bool)
	add := func(name string, local bool) {
		old, seen := visited[name]
		if !seen || old && !local {
			visited[name] = local
			queue = append(queue, name)
		}
	}
	for _, g := range d.SourceDNSGroups {
		add(g.Name, system[g.Name])
	}
	for i := 0; i < len(queue); i++ {
		name := queue[i]
		for _, member := range children[name] {
			if leaves[member] {
				bindDNSControl(d, member, counts[member], visited[name])
			}
			if _, ok := children[member]; ok {
				add(member, visited[name])
			}
		}
	}
}
