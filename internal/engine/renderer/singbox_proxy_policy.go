package renderer

import (
	"context"
	"strconv"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

type proxyPolicyKeyword struct {
	text  string
	index int
}

type proxyPolicyMatcher struct {
	exact, suffix map[string]int
	keywords      []proxyPolicyKeyword
	cache         map[string]string
}

func newProxyPolicyMatcher(ctx context.Context, policies []ir.DNSPolicyRule) (*proxyPolicyMatcher, error) {
	if len(policies) == 0 {
		return nil, ctx.Err()
	}
	m := &proxyPolicyMatcher{exact: make(map[string]int), suffix: make(map[string]int), cache: make(map[string]string)}
	for i, p := range policies {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !proxyPolicySupported(p) {
			continue
		}
		pattern := normalizeProxyPolicyHost(p.Pattern)
		switch p.MatchType {
		case "domain":
			if _, seen := m.exact[pattern]; !seen {
				m.exact[pattern] = i
			}
		case "domain_suffix":
			if _, seen := m.suffix[pattern]; !seen {
				m.suffix[pattern] = i
			}
		case "domain_keyword":
			m.keywords = append(m.keywords, proxyPolicyKeyword{pattern, i})
		}
	}
	return m, nil
}

func normalizeProxyPolicyHost(host string) string {
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func (m *proxyPolicyMatcher) resolver(ctx context.Context, host string) (string, error) {
	if err := ctx.Err(); err != nil || m == nil {
		return "", err
	}
	host = normalizeProxyPolicyHost(host)
	if tag, ok := m.cache[host]; ok {
		return tag, nil
	}
	best := -1
	if index, ok := m.exact[host]; ok {
		best = index
	}
	for suffix := host; ; {
		if index, ok := m.suffix[suffix]; ok && (best < 0 || index < best) {
			best = index
		}
		_, rest, found := strings.Cut(suffix, ".")
		if !found {
			break
		}
		suffix = rest
	}
	for i, keyword := range m.keywords {
		if best >= 0 && keyword.index >= best {
			break
		}
		if i%64 == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		if strings.Contains(host, keyword.text) {
			best = keyword.index
			break
		}
	}
	tag := ""
	if best >= 0 {
		tag = "dns-proxy-policy-" + strconv.Itoa(best)
	}
	m.cache[host] = tag
	return tag, nil
}
