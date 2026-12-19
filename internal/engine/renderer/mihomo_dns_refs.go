package renderer

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

type dnsSourceOutbound struct {
	name                         string
	ambiguous, missingSourceName bool
}

// Index source identity before resolving individual DNS detours. The
// missing-name flag is retained for Mihomo's conservative ambiguity check.
func indexDNSOutbounds(ctx context.Context, plan ir.CompiledPlan, valid map[string]bool) (map[string]dnsSourceOutbound, error) {
	out := make(map[string]dnsSourceOutbound, len(plan.Nodes))
	for i := range plan.Nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := &plan.Nodes[i]
		if (plan.DNS.SourceIndex != 0 && n.SourceIndex != plan.DNS.SourceIndex) ||
			(valid != nil && !valid[n.Name]) {
			continue
		}
		source := n.SourceName
		if source == "" {
			source = n.Name
		}
		entry := out[source]
		if n.SourceName == "" && plan.DNS.SourceIndex != 0 {
			entry.missingSourceName = true
		} else {
			entry.ambiguous = entry.ambiguous || entry.name != ""
			entry.name = n.Name
		}
		out[source] = entry
	}
	return out, nil
}

// Mihomo decodes a fragment before splitting its options on & and =.
func mihomoDetourEncodable(tag string) bool {
	return !strings.ContainsAny(tag, "&=")
}

// mihomoDNSOutbound resolves an original source node after filtering and renaming.
// Unknown raw Mihomo names may be interface names, which Mihomo also accepts.
func mihomoDNSOutbound(plan ir.CompiledPlan, name string, nodeRequired bool) (string, error) {
	index, err := indexDNSOutbounds(context.Background(), plan, nil)
	if err != nil {
		return "", err
	}
	return resolveMihomoDNSOutbound(plan, index, name, nodeRequired)
}

func resolveMihomoDNSOutbound(plan ir.CompiledPlan, index map[string]dnsSourceOutbound, name string, nodeRequired bool) (string, error) {
	if control, ok := plan.DNS.DNSDialers[name]; ok {
		if control.Name == "" {
			return "", ErrDNSDetour
		}
		return control.Name, nil
	}
	initialCount := plan.DNS.SourceNodeCounts[name]
	if initialCount == 0 && plan.DNS.SourceGroupNames[name] && !nodeRequired {
		return dnsGroupTag(plan, name, ir.DNSProxyTag)
	}
	if initialCount == 0 && !nodeRequired && plan.DNS.ProxySelector != "" && strings.EqualFold(name, ir.DNSProxyTag) {
		return plan.DNS.ProxySelector, nil
	}
	if initialCount > 1 || plan.DNS.SourceGroupNames[name] {
		return "", ErrDNSDetour
	}
	entry := index[name]
	if entry.ambiguous || entry.missingSourceName {
		return "", fmt.Errorf("DNS outbound %q is ambiguous in its source", name)
	}
	if entry.name != "" {
		return entry.name, nil
	}
	if nodeRequired || initialCount == 1 {
		return "", ErrDNSDetour
	}
	return name, nil
}

// rewriteMihomoDNSReferences preserves native DNS options while updating
// proxy references in DNS server values. Non-reference options stay untouched.
func rewriteMihomoDNSReferences(plan ir.CompiledPlan, dns map[string]any) error {
	index, err := indexDNSOutbounds(context.Background(), plan, nil)
	if err != nil {
		return err
	}
	return rewriteMihomoDNSReferencesContext(context.Background(), plan, dns, index)
}

func rewriteMihomoDNSReferencesContext(ctx context.Context, plan ir.CompiledPlan, dns map[string]any, index map[string]dnsSourceOutbound) error {
	var rewrite func(any) (any, error)
	rewrite = func(value any) (any, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch v := value.(type) {
		case string:
			base, fragment, ok := strings.Cut(v, "#")
			if scheme, rest, hasScheme := strings.Cut(base, "://"); hasScheme {
				switch strings.ToLower(scheme) {
				case "h3", "http3", "doh3":
					// Mihomo represents DNS over HTTP/3 as a DoH option.
					base, ok = "https://"+rest, true
					fragment = strings.TrimSuffix("h3=true&"+fragment, "&")
				}
			}
			if !ok {
				return v, nil
			}
			if len(v) > ir.MaxDNSServerBytes {
				return nil, ErrDNSIncompatible
			}
			decoded, err := url.PathUnescape(fragment)
			if err != nil || !ir.ValidMihomoDNSFragment(decoded) {
				return nil, fmt.Errorf("%w: invalid DNS server fragment", ErrDNSIncompatible)
			}
			// A literal detour with option separators cannot be represented
			// by Mihomo. Preserve its sibling options in their original order.
			_, parts := plan.DNS.SplitMihomoDNSFragment(decoded)
			for i := len(parts) - 1; i >= 0; i-- {
				part := strings.TrimSpace(parts[i])
				if part == "" || strings.Contains(part, "=") {
					continue
				}
				if strings.EqualFold(part, "RULES") {
					parts[i] = "RULES"
					break
				}
				if strings.EqualFold(part, "DIRECT") {
					parts[i] = "DIRECT"
					break
				}
				name, err := resolveMihomoDNSOutbound(plan, index, part, false)
				if err != nil {
					return nil, err
				}
				if !mihomoDetourEncodable(name) {
					parts = append(parts[:i], parts[i+1:]...)
				} else {
					parts[i] = name
				}
				break
			}
			fragment = (&url.URL{Fragment: strings.Join(parts, "&")}).EscapedFragment()
			if fragment == "" {
				return base, nil
			}
			return base + "#" + fragment, nil
		case []any:
			for i := range v {
				var err error
				v[i], err = rewrite(v[i])
				if err != nil {
					return nil, err
				}
			}
		case []string:
			for i := range v {
				item, err := rewrite(v[i])
				if err != nil {
					return nil, err
				}
				v[i] = item.(string)
			}
		case map[string]any:
			for key := range v {
				var err error
				v[key], err = rewrite(v[key])
				if err != nil {
					return nil, err
				}
			}
		}
		return value, nil
	}
	for _, key := range []string{"default-nameserver", "nameserver", "fallback", "proxy-server-nameserver", "direct-nameserver", "nameserver-policy", "proxy-server-nameserver-policy"} {
		if value, ok := dns[key]; ok {
			updated, err := rewrite(value)
			if err != nil {
				return err
			}
			dns[key] = updated
		}
	}
	return nil
}

func mihomoDNSAddress(server ir.DNSServer, target ir.Target) (string, []string) {
	u := formatCleanDNSURI(server)
	if server.Type == "local" && (u == "local" || u == "") {
		u = "system"
	}
	var params []string
	if strings.HasPrefix(u, "h3://") {
		u = "https://" + strings.TrimPrefix(u, "h3://")
		if target != ir.TargetClashR {
			params = append(params, "h3=true")
		}
	}
	return u, params
}

// Mihomo's system resolver ignores ProxyName. A syntactically valid
// system://#REJECT would still allow a system query.
func refuseSystemDetour(d ir.SemanticDNS, s ir.DNSServer) bool {
	return len(d.RawMihomoDNS) == 0 && s.Type == "local" &&
		s.DetourTag != "" && s.Detour != "direct"
}

func collectMihomoDNSListWithDetours(plan ir.CompiledPlan, target ir.Target, servers []ir.DNSServer) ([]string, error) {
	index, err := indexDNSOutbounds(context.Background(), plan, nil)
	if err != nil {
		return nil, err
	}
	return collectMihomoDNSListWithIndex(context.Background(), plan, target, servers, index)
}

func collectMihomoDNSListWithIndex(ctx context.Context, plan ir.CompiledPlan, target ir.Target, servers []ir.DNSServer, index map[string]dnsSourceOutbound) ([]string, error) {
	var out []string
	seen := make(map[string]bool)
	for _, server := range servers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		u, params := mihomoDNSAddress(server, target)
		switch {
		case target == ir.TargetClashR:
			// ClashR accepts the resolver address without Mihomo fragment options.
			u, _, _ = strings.Cut(u, "#")
		case refuseSystemDetour(plan.DNS, server):
			u = "rcode://refused"
		case server.Type == "local" && server.Detour == "direct" && len(plan.DNS.RawMihomoDNS) == 0:
			// newSystemClient ignores ProxyName. Avoid emitting a synthetic
			// #DIRECT reference for a plain system lookup.
			u = "system"
		case server.DetourTag == "direct" && server.Detour == "direct":
			params = append(params, "DIRECT")
		case server.DetourGroup && !server.DetourNode:
			name, err := dnsGroupTag(plan, server.DetourTag, ir.DNSProxyTag)
			if err != nil {
				return nil, err
			}
			if mihomoDetourEncodable(name) {
				params = append(params, name)
			}
		case server.DetourTag != "":
			if !server.DetourNode && plan.DNS.SourceIndex != 0 {
				return nil, fmt.Errorf("DNS outbound %q has no source node identity", server.DetourTag)
			}
			name, err := resolveMihomoDNSOutbound(plan, index, server.DetourTag, true)
			if err != nil {
				return nil, err
			}
			if mihomoDetourEncodable(name) {
				params = append(params, name)
			}
		case server.Detour == "direct":
			// A standalone Surge dns-server pool already dials directly.
			// Keep its bare IPv6 notation unless rules or a source fragment
			// require an explicit detour.
			if plan.Meta.Format != "surge" || len(plan.DNS.RemoteServers) > 0 || strings.Contains(server.Raw, "#") {
				params = append(params, "DIRECT")
			}
		}
		if len(params) > 0 {
			if u == "system" {
				u = "system://"
			} else if strings.Count(u, ":") >= 2 && !strings.Contains(u, "://") && !strings.HasPrefix(u, "[") {
				// Only a bare IPv6 host needs brackets before a fragment.
				u = "[" + u + "]"
			}
			u += "#" + (&url.URL{Fragment: strings.Join(params, "&")}).EscapedFragment()
		}
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out, nil
}

// DNSRuleSetError names just the offending reference, never resolver URLs.
type DNSRuleSetError struct{ field, name, reason string }

func (e DNSRuleSetError) Error() string {
	if e.reason != "" {
		return "DNS " + e.field + " " + e.reason
	}
	return fmt.Sprintf("DNS %s 引用的域名规则集 %.80q 未输出或类型不兼容", e.field, e.name)
}

func (e DNSRuleSetError) Unwrap() error { return ErrDNSIncompatible }

// filterDNSRuleSets keeps the raw input immutable. A filter may name several
// providers; retain any valid siblings even if another name is unavailable.
func filterDNSRuleSets(d *ir.SemanticDNS, domains map[string]bool, strict bool, meta *ir.SourceMeta) error {
	return filterDNSRuleSetsContext(context.Background(), d, domains, strict, meta)
}
func filterDNSRuleSetsContext(ctx context.Context, d *ir.SemanticDNS, domains map[string]bool, strict bool, meta *ir.SourceMeta) error {
	var first *DNSRuleSetError
	changed := false
	drop := func(issue DNSRuleSetError) {
		if first == nil {
			first = &issue
		}
		if !strict {
			suffix := "，已省略该引用"
			if issue.reason != "" {
				suffix = "，已省略该项"
			}
			meta.AddEngineWarning(issue.Error() + suffix)
			meta.DNSRuleSetDropped = true
		}
	}
	check := func(field, name string) bool {
		if name != "" && domains[name] {
			return true
		}
		if name == "" {
			drop(DNSRuleSetError{field: field, reason: "规则集名称为空"})
		} else {
			drop(DNSRuleSetError{field: field, name: name})
		}
		return false
	}
	domain := func(field, value string) string {
		var issue string
		if field == "fake-ip-filter" {
			issue = ir.MihomoDomainIssue(value)
		} else {
			_, _, issue = ir.MihomoPolicyDomain(value)
		}
		if issue != "" {
			drop(DNSRuleSetError{field: field, reason: issue})
			return ""
		}
		return value
	}
	filter := func(field, value string) string {
		kind, names := ir.MihomoDNSReference(value, true)
		if kind == "" {
			return domain(field, value)
		}
		// Fake-IP's parseDomain also truncates a single name.
		if field == "fake-ip-filter" {
			names, _, _ = strings.Cut(names, ":")
		}
		var kept []string
		dropped := false
		for name := range strings.SplitSeq(names, ",") {
			var issue string
			if field != "fake-ip-filter" {
				issue = ir.MihomoPolicyReferenceIssue(kind, name)
			} else if kind == "geosite" && ir.EmptyGeoSiteName(name) {
				issue = "GEOSITE 名称为空"
			}
			if issue != "" {
				if kind == "rule_set" && name != "" {
					issue = fmt.Sprintf("规则集 %.80q %s", name, issue)
				}
				drop(DNSRuleSetError{field: field, reason: issue})
				dropped = true
				continue
			}
			if kind == "rule_set" && !check(field, name) {
				dropped = true
				continue
			}
			kept = append(kept, name)
		}
		if !dropped {
			return value
		}
		if len(kept) == 0 {
			return ""
		}
		prefix, _, _ := strings.Cut(value, ":")
		return prefix + ":" + strings.Join(kept, ",")
	}
	// parseNameServerPolicy splits mixed keys into individual patterns.
	// A leading rule-set: or geosite: instead owns the entire comma list.
	// Fake-IP's parseDomain only supports the latter form.
	filterPolicy := func(field, pattern string) []string {
		kind, _ := ir.MihomoDNSReference(pattern, true)
		if !strings.Contains(pattern, ",") || kind != "" {
			return []string{filter(field, pattern)}
		}
		var kept []string
		for part := range strings.SplitSeq(pattern, ",") {
			// Only the first pass normalizes a leading prefix. Domain-first
			// lists reach Mihomo's second, case-sensitive pass verbatim.
			if kind, _ := ir.MihomoDNSReference(part, false); kind != "" {
				part = filter(field, part)
			} else {
				part = domain(field, part)
			}
			if part != "" {
				kept = append(kept, part)
			}
		}
		keys, lostLiteral := mixedPolicyKeys(kept)
		if lostLiteral {
			drop(DNSRuleSetError{field: field, reason: "混合键失去首个域名后无法单独保留带特殊前缀的字面域名"})
		}
		return keys
	}
	raw := maps.Clone(d.RawMihomoDNS)
	// In redir-host mode Mihomo ignores the filter. Do not turn dormant
	// references into losses or rewrite the user's inactive list.
	if strings.EqualFold(strings.TrimSpace(d.EnhancedMode), "fake-ip") {
		const field = "fake-ip-filter"
		entries := make([]string, 0, len(d.FakeIPFilter))
		regexes := 0
		for _, entry := range d.FakeIPFilter {
			if err := ctx.Err(); err != nil {
				return err
			}
			if strings.EqualFold(d.FakeIPFilterMode, "rule") {
				kind, _, _ := strings.Cut(entry, ",")
				if strings.EqualFold(strings.Trim(kind, " "), "DOMAIN-REGEX") {
					regexes++
					if regexes > 2048 {
						drop(DNSRuleSetError{field: field, reason: "正则表达式数量超过上限"})
						continue
					}
				}
				name, issue := fakeIPRule(entry)
				if issue != "" {
					drop(DNSRuleSetError{field: field, reason: issue})
					continue
				}
				if name != "" && !check(field, name) {
					continue
				}
			} else if entry = filter(field, entry); entry == "" {
				continue
			}
			entries = append(entries, entry)
		}
		if !slices.Equal(entries, d.FakeIPFilter) {
			changed = true
			raw[field] = entries
		}
	}
	for _, key := range []string{"nameserver-policy", "proxy-server-nameserver-policy"} {
		policies, _ := raw[key].(map[string]any)
		if len(policies) == 0 {
			continue
		}
		kept := maps.Clone(policies)
		for _, pattern := range slices.Sorted(maps.Keys(policies)) {
			if err := ctx.Err(); err != nil {
				return err
			}
			clean := filterPolicy(key, pattern)
			if len(clean) == 1 && clean[0] == pattern && pattern != "" {
				continue
			}
			changed = true
			delete(kept, pattern)
			// A specific source key takes precedence over a shortened list.
			for _, name := range clean {
				if _, exists := kept[name]; !exists && name != "" {
					kept[name] = policies[pattern]
				}
			}
		}
		if len(kept) > 0 {
			raw[key] = kept
		} else {
			delete(raw, key)
		}
	}
	if first != nil && strict {
		return *first
	}
	if changed {
		d.RawMihomoDNS = raw
	}
	return nil
}
