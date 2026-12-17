package ir

import (
	"fmt"
	"slices"
)

// SingBoxLeaf is a concrete source outbound, not a selector with no members.
func (g ProxyGroup) SingBoxLeaf() bool {
	return g.SingBox != nil && (g.Type == "direct" || g.Type == "block")
}

// RejectEmptyGroups keeps an empty selector from turning into a direct route.
// The caller supplies the members it can actually emit. Copy only on fallback
// so a renderer never changes the caller's rules or the compiled selector list.
func RejectEmptyGroups(groups []ProxyGroup, rules []Rule, usable func(ProxyGroup) bool) ([]ProxyGroup, []Rule, []string) {
	copied := false
	for i, g := range groups {
		if usable(g) {
			continue
		}
		if !copied {
			groups = slices.Clone(groups)
			copied = true
		}
		groups[i].Proxies = nil
		groups[i].UseProvider = false
	}
	if !copied {
		return groups, rules, nil
	}
	return ApplyGroupRejections(groups, rules, GroupRejections(groups))
}

// Rejection distinguishes an explicit deny policy from a group that became
// unusable after filtering (possibly through another group).
type Rejection struct {
	Only  bool
	Empty bool
}

// GroupRejections resolves forward references once. A mixed group with any
// selectable member, including a provider, is never a reject-only group.
func GroupRejections(groups []ProxyGroup) map[string]Rejection {
	byName := make(map[string]ProxyGroup, len(groups))
	for _, g := range groups {
		byName[g.Name] = g
	}
	result := make(map[string]Rejection, len(groups))
	var resolve func(string) Rejection
	resolve = func(name string) Rejection {
		if r, ok := result[name]; ok {
			return r
		}
		g, ok := byName[name]
		if !ok {
			switch name {
			case "REJECT", "REJECT-DROP", "REJECT-TINYGIF", "BLOCK":
				return Rejection{Only: true}
			}
			return Rejection{}
		}
		result[name] = Rejection{} // Guard uncompiled cycles.
		if g.SingBoxLeaf() {
			return Rejection{Only: g.Type == "block"}
		}
		if g.UseProvider {
			return Rejection{}
		}
		state := Rejection{Only: true, Empty: len(g.Proxies) == 0}
		for _, p := range g.Proxies {
			child := resolve(p)
			if !child.Only {
				return Rejection{}
			}
			state.Empty = state.Empty || child.Empty
		}
		result[name] = state
		return state
	}
	for _, g := range groups {
		resolve(g.Name)
	}
	return result
}

// ApplyGroupRejections rewrites only selectors affected by an empty group.
// An explicit deny is already meaningful and is not a conversion loss.
func ApplyGroupRejections(groups []ProxyGroup, rules []Rule, rejected map[string]Rejection) ([]ProxyGroup, []Rule, []string) {
	counts := map[string]int{}
	for i, g := range groups {
		if !rejected[g.Name].Empty {
			continue
		}
		if len(counts) == 0 {
			groups = slices.Clone(groups)
			rules = slices.Clone(rules)
		}
		counts[g.Name] = 0
		groups[i] = ProxyGroup{Name: g.Name, Type: "select", Proxies: []string{"REJECT"}}
	}
	if len(counts) == 0 {
		return groups, rules, nil
	}
	for i, r := range rules {
		if _, affected := counts[r.Target]; affected {
			counts[r.Target]++
			rules[i].Target = "REJECT"
		}
	}
	var warnings []string
	for _, g := range groups {
		if n, affected := counts[g.Name]; affected {
			msg := fmt.Sprintf("策略组 %.96q 没有可用成员，已改为拒绝", g.Name)
			if n > 0 {
				msg += fmt.Sprintf("，影响 %d 条规则", n)
			}
			warnings = append(warnings, msg)
		}
	}
	return groups, rules, warnings
}
