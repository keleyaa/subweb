package renderer

import "github.com/keleyaa/subweb/internal/engine/ir"

// Keep the hierarchy when flattening would discard the effective selection
// or an option on a nested Mihomo group. Plain graphs keep their historical
// leaf expansion. For cycles and over-depth paths the same bounded fallback
// traverses the already filtered members and diagnoses any approximation.
func dnsGroupOrder(dns *ir.SemanticDNS) ([]ir.ProxyGroup, map[string]bool) {
	if len(dns.RawMihomoDNS) == 0 || len(dns.NestedDNSGroups) == 0 {
		return dns.SourceDNSGroups, nil
	}
	type summary struct{ valid, configured bool }
	// Memoize per remaining depth: a shared child may also have a shorter path.
	var memo [ir.MaxDNSGroupDepth]map[string]summary
	var check func(ir.ProxyGroup, int) summary
	check = func(g ir.ProxyGroup, depth int) summary {
		if depth == ir.MaxDNSGroupDepth || dns.SourceNodeCounts[g.Name] != 0 || len(g.Proxies) == 0 {
			return summary{}
		}
		if s, ok := memo[depth][g.Name]; ok {
			return s
		}
		// Automatic groups probe even when all options are implicit.
		s := summary{valid: true, configured: g.Type != "select" || g.HasSelectionOptions() || g.CustomSelection}
		for _, member := range g.Proxies {
			if !dns.SourceGroupNames[member] {
				continue
			}
			child, ok := dns.NestedDNSGroups[member]
			if !ok {
				s.valid = false
				break
			}
			sub := check(child, depth+1)
			if !sub.valid {
				s.valid = false
				break
			}
			s.configured = s.configured || sub.configured
		}
		if memo[depth] == nil {
			memo[depth] = make(map[string]summary)
		}
		memo[depth][g.Name] = s
		return s
	}
	// Child-first order lets parents bind to each final collision-free name,
	// including a child referenced by two parents or as a DNS root itself.
	linked := make(map[string]bool)
	var ordered []ir.ProxyGroup
	var emit func(ir.ProxyGroup)
	emit = func(g ir.ProxyGroup) {
		if linked[g.Name] {
			return
		}
		linked[g.Name] = true
		for _, member := range g.Proxies {
			if child, ok := dns.NestedDNSGroups[member]; ok {
				emit(child)
			}
		}
		ordered = append(ordered, g)
	}
	for _, g := range dns.SourceDNSGroups {
		if s := check(g, 0); s.valid && s.configured {
			for _, member := range g.Proxies {
				if dns.SourceGroupNames[member] {
					emit(g)
					break
				}
			}
		}
	}
	for _, g := range dns.SourceDNSGroups {
		if !linked[g.Name] {
			ordered = append(ordered, g)
		}
	}
	return ordered, linked
}
