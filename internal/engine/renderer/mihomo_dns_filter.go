package renderer

import (
	"strings"

	"github.com/dlclark/regexp2/syntax"
)

// Mihomo's domain trie accepts a leading dot and whole-label wildcards.
// Spaces within a label and literal prefixes in mixed policy keys are not
// equivalent to leading or trailing whitespace.
func mihomoDomainIssue(domain string) string {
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

// Match Mihomo LoadGeoSiteMatcher without looking up the client's data:
// one leading negation and optional attributes are not the list name.
func emptyGeoSiteName(value string) bool {
	name, _, _ := strings.Cut(strings.TrimPrefix(value, "!"), "@")
	return strings.TrimSpace(name) == ""
}

// Return a rule-set dependency or a safe diagnostic. Follow ParseRulePayload:
// MATCH has no payload, regex payloads can include commas, and ordinary
// rules can carry parameters after the action. Never evaluate user regexes.
func fakeIPRule(entry string) (set, issue string) {
	kind, rest, _ := strings.Cut(entry, ",")
	kind = strings.ToUpper(strings.Trim(kind, " "))
	var payload, action string
	switch kind {
	case "MATCH":
		action, _, _ = strings.Cut(rest, ",")
	case "DOMAIN-REGEX":
		if i := strings.LastIndexByte(rest, ','); i >= 0 {
			payload, action = rest[:i], rest[i+1:]
		} else {
			action = rest
		}
	case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-WILDCARD", "GEOSITE", "RULE-SET":
		payload, rest, _ = strings.Cut(rest, ",")
		action, _, _ = strings.Cut(rest, ",")
	default:
		return "", "规则类型不受支持"
	}
	switch strings.ToLower(strings.Trim(action, " ")) {
	case "fake-ip", "real-ip":
	default:
		return "", "规则动作缺失或无效"
	}
	payload = strings.Trim(payload, " ")
	if kind == "GEOSITE" && emptyGeoSiteName(payload) {
		return "", "GEOSITE 名称为空"
	}
	if kind != "MATCH" && payload == "" {
		if kind == "RULE-SET" {
			return "", "规则集名称为空"
		}
		return "", kind + " 规则内容为空"
	}
	switch kind {
	case "RULE-SET":
		return payload, ""
	case "DOMAIN-REGEX":
		if strings.Contains(payload, ",") {
			// Mihomo trims ASCII spaces on each comma-delimited segment.
			parts := strings.Split(payload, ",")
			for i := range parts {
				parts[i] = strings.Trim(parts[i], " ")
			}
			payload = strings.Join(parts, ",")
		}
		if _, err := syntax.Parse(payload, syntax.IgnoreCase); err != nil {
			return "", "正则表达式无效"
		}
	}
	return "", ""
}

// Removing an invalid first domain can expose a special prefix to Mihomo's
// first pass on reload. Keep a literal domain first if possible. Without
// one, encode remaining rule sets and geosites as separate prefix lists.
func mixedPolicyKeys(parts []string) (keys []string, lostLiteral bool) {
	for i, part := range parts {
		prefix, _, has := strings.Cut(part, ":")
		if !has || !strings.EqualFold(prefix, "rule-set") && !strings.EqualFold(prefix, "geosite") {
			if i > 0 {
				copy(parts[1:i+1], parts[:i])
				parts[0] = part
			}
			return []string{strings.Join(parts, ",")}, false
		}
	}
	var sets, sites []string
	for _, part := range parts {
		prefix, name, _ := strings.Cut(part, ":")
		switch prefix {
		case "rule-set":
			sets = append(sets, name)
		case "geosite":
			sites = append(sites, name)
		default:
			// A mixed-case literal cannot stand alone without becoming a dependency.
			lostLiteral = true
		}
	}
	if len(sets) > 0 {
		keys = append(keys, "rule-set:"+strings.Join(sets, ","))
	}
	if len(sites) > 0 {
		keys = append(keys, "geosite:"+strings.Join(sites, ","))
	}
	return keys, lostLiteral
}
