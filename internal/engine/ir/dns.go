package ir

import (
	"net/netip"
	"strings"
)

var domesticDNSHosts = map[string]struct{}{
	// Alibaba Public DNS
	"223.5.5.5":         {},
	"223.6.6.6":         {},
	"2400:3200::1":      {},
	"2400:3200:baba::1": {},
	// DNSPod / Tencent Public DNS
	"119.29.29.29":    {},
	"119.28.28.28":    {},
	"182.254.116.116": {},
	"182.254.118.118": {},
	"2402:4e00::":     {},
	"2402:4e00:1::":   {},
	// 114 DNS
	"114.114.114.114": {},
	"114.114.115.115": {},
	"114.114.114.119": {},
	"114.114.115.119": {},
	"114.114.114.110": {},
	"114.114.115.110": {},
	// Baidu DNS
	"180.76.76.76":    {},
	"2400:da00::6666": {},
	// ByteDance / Volcengine TrafficRoute DNS
	"180.184.1.1": {},
	"180.184.2.2": {},
	// CNNIC SDNS
	"1.2.4.8":   {},
	"210.2.4.8": {},
	// 360 Public DNS
	"101.226.4.6":   {},
	"218.30.118.6":  {},
	"123.125.81.6":  {},
	"140.207.198.6": {},
	// OneDNS
	"117.50.10.10": {},
	"117.50.20.20": {},
	"52.80.52.52":  {},
	"52.80.66.66":  {},
}

var domesticDNSDomainSuffixes = []string{
	"localhost", "local", "lan", "home.arpa",
	"alidns.com",
	"doh.pub",
	"dot.pub",
	"dns.pub",
	"dnspod.cn",
	"360.cn",
	"onedns.net",
	"qq.com",
	"baidu.com",
	"volcengine.com",
	"bytedance.com",
}

// CanonicalDNSHost removes a single DNS root dot only for IP literals.
// An absolute domain name retains its dot. A zone is an interface identifier.
func CanonicalDNSHost(host string) string {
	if !strings.HasSuffix(host, ".") || strings.Contains(host, "%") {
		return host
	}
	if addr, err := netip.ParseAddr(strings.TrimSuffix(host, ".")); err == nil {
		return addr.String()
	}
	return host
}

// NormalizeDNSAuthority keeps the native and typed DNS representations in
// sync. Do not re-encode the path, query, fragment, port, or a zone twice.
func NormalizeDNSAuthority(raw string) string {
	start := 0
	if i := strings.Index(raw, "://"); i >= 0 {
		start = i + 3
	}
	authority := raw[start:]
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	host := authority
	if strings.HasPrefix(host, "[") {
		if end := strings.IndexByte(host, ']'); end > 0 {
			host = host[1:end]
			start++
		}
	} else if strings.Count(host, ":") == 1 {
		host, _, _ = strings.Cut(host, ":")
	}
	normalized := CanonicalDNSHost(host)
	if before, after, ok := strings.Cut(host, "%"); ok && strings.Count(before, ":") >= 2 && !strings.HasPrefix(after, "25") {
		normalized = before + "%25" + after
	}
	if normalized == host {
		return raw
	}
	return raw[:start] + normalized + raw[start+len(host):]
}

// IsDomesticDNS identifies local and domestic resolvers whose default
// connection must remain direct across pools, policies and final selection.
func IsDomesticDNS(srv DNSServer) bool {
	if srv.Type == "local" {
		return true
	}
	host := CanonicalDNSHost(strings.ToLower(strings.TrimSpace(srv.Host)))
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		norm := addr.WithZone("").String()
		if _, ok := domesticDNSHosts[norm]; ok {
			return true
		}
		if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
			return true
		}
		return false
	}
	host = strings.TrimSuffix(host, ".")
	for _, suffix := range domesticDNSDomainSuffixes {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

// MihomoDNSReference mirrors both passes of parseNameServerPolicy. A leading
// prefix owns the whole list and is matched case-insensitively. A domain-first
// list recognizes only lower-case references, independently for each part.
func MihomoDNSReference(value string, leading bool) (kind, names string) {
	prefix, names, found := strings.Cut(value, ":")
	if found {
		switch {
		case prefix == "rule-set" || leading && strings.EqualFold(prefix, "rule-set"):
			kind = "rule_set"
		case prefix == "geosite" || leading && strings.EqualFold(prefix, "geosite"):
			kind = "geosite"
		}
	}
	if kind == "" {
		return "", value
	}
	if leading && strings.Contains(names, ",") {
		names, _, _ = strings.Cut(names, ":")
	}
	return kind, names
}

// EmptyGeoSiteName checks the name before any attributes, excluding one
// leading negation. No client GeoSite database is needed.
func EmptyGeoSiteName(value string) bool {
	name, _, _ := strings.Cut(strings.TrimPrefix(value, "!"), "@")
	return strings.TrimSpace(name) == ""
}

// MihomoDomainIssue validates literal domain patterns for policy keys and
// fake-ip filters. The trie accepts a leading dot and whole-label wildcards.
// Spaces within a label and literal prefixes in mixed policy keys are not
// equivalent to leading or trailing whitespace.
func MihomoDomainIssue(domain string) string {
	switch {
	case domain == "":
		return "包含空域名"
	case strings.TrimSpace(domain) != domain:
		return "域名首尾包含空白"
	case strings.HasSuffix(domain, ".") || strings.Contains(domain, ".."):
		return "域名含空标签"
	}
	first := true
	for label := range strings.SplitSeq(domain, ".") {
		if strings.Contains(label, "+") && (!first || label != "+" || domain == "+") ||
			strings.Contains(label, "*") && label != "*" {
			return "域名通配符位置无效"
		}
		first = false
	}
	return ""
}

// MihomoPolicyDomain converts only a non-reference part of a policy key.
// Validate before stripping a prefix so a malformed wildcard or whitespace
// cannot become a valid match during conversion.
func MihomoPolicyDomain(part string) (kind, value, issue string) {
	if issue := MihomoDomainIssue(part); issue != "" {
		return "", "", issue
	}
	kind, value = "domain", part
	switch {
	case strings.HasPrefix(part, "+."), strings.HasPrefix(part, "*."):
		kind, value = "domain_suffix", part[2:]
	case strings.HasPrefix(part, "."):
		kind, value = "domain_suffix", part[1:]
	default:
		if prefix, rest, ok := strings.Cut(part, ":"); ok {
			switch strings.ToLower(prefix) {
			case "domain":
				kind, value = "domain_suffix", rest
			case "full":
				value = rest
			case "keyword":
				kind, value = "domain_keyword", rest
			}
		}
	}
	if value == "" {
		return "", "", "包含空域名"
	}
	if strings.TrimSpace(value) != value {
		return "", "", "域名首尾包含空白"
	}
	return kind, value, ""
}

// MihomoPolicyReferenceIssue checks a single untrimmed policy reference.
// Whether a valid rule set is available depends on the output target.
func MihomoPolicyReferenceIssue(kind, name string) string {
	switch {
	case kind == "geosite" && EmptyGeoSiteName(name):
		return "GEOSITE 名称为空"
	case name == "":
		return "规则集名称为空"
	case strings.TrimSpace(name) != name:
		return "名称首尾包含空白"
	}
	return ""
}
