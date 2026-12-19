package pipeline

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/regexbudget"
)

const (
	ambiguous = -1
	removed   = -2
)

// DialerSource keeps only source-local dependency metadata after merging.
type DialerSource struct {
	Rejected            []ir.FilteredNode
	RejectedDialerNames []string
	DialerGroups        []ir.ProxyGroup
	DialerAdapterTypes  map[string]string
}

// Dialers resolves local names before renamed nodes and compiled policies share
// a namespace. Only groups reachable from surviving dialers are exported.
type Dialers struct {
	Sources    []DialerSource
	DNS        *ir.SemanticDNS
	refs       map[sourceNodeName]int
	groups     []ir.ProxyGroup
	source     []int
	count      int
	names      []string
	used       []int
	original   map[int]int
	groupNodes map[int]int
	exclusions map[int][]string
}

func (d *Dialers) resolve(ctx context.Context, budget *regexbudget.Budget, nodes []ir.ProxyNode, processed []processedNode, opts ir.ConversionOptions) ([]processedNode, []ir.FilteredNode, error) {
	dnsDialers := (opts.Target == ir.TargetSingBox || opts.Target == ir.TargetClash || opts.Target == ir.TargetStash) &&
		opts.Preserve && !opts.NodeListOnly &&
		d.DNS != nil && len(d.DNS.DNSDialers) > 0
	if d.DNS != nil && opts.Preserve && !opts.NodeListOnly && len(d.DNS.RawMihomoDNS) != 0 &&
		(opts.Target == ir.TargetClash || opts.Target == ir.TargetStash || opts.Target == ir.TargetSingBox) {
		if err := d.prepareDNSGroups(ctx, budget); err != nil {
			return nil, nil, err
		}
	}
	if !dnsDialers && !slices.ContainsFunc(processed, func(n processedNode) bool { return n.node.DialerProxy != "" }) {
		return processed, nil, nil
	}
	d.count = len(processed)
	d.refs = make(map[sourceNodeName]int)
	add := func(source int, name string, id int) {
		key := sourceNodeName{source, name}
		if _, exists := d.refs[key]; exists {
			id = ambiguous
		}
		d.refs[key] = id
	}
	output := make(map[int]int, len(processed))
	for i, p := range processed {
		output[p.inputIndex] = i
	}
	d.original = output
	d.groupNodes = map[int]int{}
	for i, n := range nodes {
		id, ok := output[i]
		if !ok {
			id = removed
		}
		add(n.SourceIndex, n.Name, id)
	}
	for source, p := range d.Sources {
		for _, r := range p.Rejected {
			if r.Name != "" {
				add(source+1, r.Name, removed)
			}
		}
		for _, name := range p.RejectedDialerNames {
			add(source+1, name, removed)
		}
		for _, g := range p.DialerGroups {
			add(source+1, g.Name, d.count+len(d.groups))
			d.groups = append(d.groups, g)
			d.source = append(d.source, source+1)
		}
	}
	// Process dependencies from the leaves. Missing members never discharge
	// their edge, and cycles cannot enter the ready queue. No recursive walk.
	total := d.count + len(d.groups)
	incoming := make([][]int, total)
	pending := make([]int, total)
	blocked := make([]string, total)
	link := func(id, source int, ref string, tag bool, subject string) {
		if blocked[id] != "" {
			return
		}
		parent, ok := d.refs[sourceNodeName{source, ref}]
		builtin := !tag && isBuiltinDialer(ref)
		group := !builtin && ok && parent >= d.count
		switch {
		case !builtin && !ok:
			blocked[id] = subject + "不存在"
		case !builtin && parent == ambiguous:
			blocked[id] = subject + "重名"
		case !builtin && parent == removed:
			blocked[id] = subject + "被过滤"
		case id < d.count && opts.Target != "" && !ir.SupportsDialerProxy(opts.Target) && !(opts.Target == ir.TargetStash && group):
			blocked[id] = "目标不支持 dialer-proxy"
		case builtin:
			if opts.Target == ir.TargetSingBox && ref != "DIRECT" {
				blocked[id] = "目标不支持该 dialer-proxy 内置出站"
			}
		case group && (opts.NodeListOnly || opts.Target != ir.TargetClash && opts.Target != ir.TargetStash && !(opts.Target == ir.TargetSingBox && d.groups[parent-d.count].SingBox != nil)):
			blocked[id] = "目标不支持 dialer-proxy 组引用"
		default:
			incoming[parent] = append(incoming[parent], id)
			pending[id]++
		}
	}
	for i, p := range processed {
		if p.node.DialerProxy != "" {
			link(i, p.node.SourceIndex, p.node.DialerProxy, p.node.DialerProxyNode, "dialer-proxy 引用的节点或组")
		}
	}
	d.exclusions = make(map[int][]string)
	for i, g := range d.groups {
		id := d.count + i
		if sb := g.SingBox; sb != nil {
			switch {
			case sb.Invalid != "":
				blocked[id] = "dialer-proxy " + sb.Invalid
			case opts.Target == ir.TargetSingBox && sb.SingBoxLoss != "":
				blocked[id] = "dialer-proxy " + sb.SingBoxLoss
			case opts.Target != ir.TargetSingBox && sb.MihomoLoss != "":
				blocked[id] = "dialer-proxy " + sb.MihomoLoss
			case sb.Options["domain_resolver"] != nil && (!opts.Preserve || sb.Resolver == nil):
				blocked[id] = "dialer-proxy sing-box 直连出站无法重绑 DNS 解析器"
			}
			if ref := g.Mihomo.DirectDialer; ref != "" && blocked[id] == "" {
				if opts.Target != ir.TargetClash && opts.Target != ir.TargetStash {
					blocked[id] = "dialer-proxy 目标不支持 Mihomo 直连出站的 dialer-proxy"
				} else {
					link(id, d.source[i], ref, false, "dialer-proxy 直连出站的 dialer-proxy 引用")
				}
			}
			if blocked[id] != "" || g.SingBoxLeaf() {
				continue
			}
		}
		switch g.Type {
		case "select", "url-test", "fallback", "load-balance":
		default:
			blocked[id] = "dialer-proxy 组类型不受支持"
			continue
		}
		switch {
		case g.UseProvider:
			blocked[id] = "dialer-proxy 组使用动态成员，无法静态重建"
		case g.Mihomo.InvalidField != "":
			blocked[id] = "dialer-proxy 组选项 " + g.Mihomo.InvalidField + " 类型或值无效"
		case g.CustomSelection:
			blocked[id] = "dialer-proxy 组选项无效或不受支持"
		case len(g.Proxies) == 0:
			blocked[id] = "dialer-proxy 组缺少静态成员"
		}
		if blocked[id] != "" {
			continue
		}
		if g.Mihomo.ExcludeFilter != "" || g.Mihomo.ExcludeType != "" {
			if err := d.excludeMembers(ctx, budget, i); err != nil {
				if ctx.Err() != nil {
					return nil, nil, ctx.Err()
				}
				blocked[id] = "dialer-proxy 组的 exclude-filter 无效或超出匹配限制"
				continue
			}
			g = d.groups[i]
		}
		// Mihomo accepts only a proxy or a built-in as an empty fallback.
		if ref := g.Mihomo.EmptyFallback; ref != "" && !isBuiltinDialer(ref) {
			if dep := d.refs[sourceNodeName{d.source[i], ref}]; dep >= d.count && !d.groups[dep-d.count].SingBoxLeaf() {
				blocked[id] = "dialer-proxy 组的 empty-fallback 不能引用组"
			} else {
				link(id, d.source[i], ref, false, "dialer-proxy 组的 empty-fallback ")
			}
		}
		for _, member := range g.Proxies {
			if member != g.Mihomo.EmptyFallback {
				link(id, d.source[i], member, g.SingBox != nil, "dialer-proxy 组成员")
			}
		}
	}
	queue := make([]int, 0, total)
	for i, n := range pending {
		if n == 0 || blocked[i] != "" {
			queue = append(queue, i)
		}
	}
	for head := 0; head < len(queue); head++ {
		i := queue[head]
		for _, child := range incoming[i] {
			if blocked[child] != "" {
				continue
			}
			pending[child]--
			if blocked[i] != "" {
				// Propagate the original cause without growing it at each hop.
				blocked[child] = blocked[i]
			}
			if pending[child] == 0 || blocked[child] != "" {
				queue = append(queue, child)
			}
		}
	}
	// DNS-only controls may have their own dependencies. Resolve roots
	// after propagation, so a blocked or cyclic path cannot be emitted.
	if dnsDialers {
		for i, g := range d.groups {
			if !g.SingBoxLeaf() || d.source[i] != d.DNS.SourceIndex {
				continue
			}
			target, ok := d.DNS.DNSDialers[g.Name]
			if !ok || target.Invalid != "" {
				continue
			}
			id := d.count + i
			reason := blocked[id]
			if reason == "" && pending[id] > 0 {
				reason = "dialer-proxy 引用链成环"
			}
			if reason != "" {
				target.Invalid = strings.TrimPrefix(reason, "dialer-proxy ")
				if opts.Target != ir.TargetSingBox {
					target.Name = "REJECT"
				}
				d.DNS.DNSDialers[g.Name] = target
			} else if opts.Target == ir.TargetSingBox || !target.SystemOnly {
				d.used = append(d.used, id)
			}
		}
	}
	kept := make([]processedNode, 0, len(processed))
	var filtered []ir.FilteredNode
	d.names = make([]string, total)
	for i, p := range processed {
		reason := blocked[i]
		if reason == "" && pending[i] > 0 {
			reason = "dialer-proxy 引用链成环"
		}
		if reason == "" {
			kept = append(kept, p)
			continue
		}
		filtered = append(filtered, ir.FilteredNode{Name: nonEmptyName(nodes[p.inputIndex].Name), Protocol: p.node.Protocol, Reason: reason, StrictIncompatible: true, DialerLoss: true})
	}
	return kept, filtered, nil
}

// Mihomo compares exclude-type with AdapterType.String(), not the YAML
// protocol spelling. Unknown and ambiguous names must still pass through link.
func (d *Dialers) adapterType(key sourceNodeName) string {
	if isBuiltinDialer(key.name) {
		return strings.ToLower(strings.ReplaceAll(key.name, "-", ""))
	}
	id, ok := d.refs[key]
	if !ok || id == ambiguous {
		return ""
	}
	if id >= d.count {
		switch kind := d.groups[id-d.count].Type; kind {
		case "direct":
			return "direct"
		case "select":
			return "selector"
		case "url-test", "load-balance", "fallback":
			return strings.ReplaceAll(kind, "-", "")
		}
		return ""
	}
	return d.Sources[key.source-1].DialerAdapterTypes[key.name]
}

// Resolve only effective static members. The source profile is shared with DNS,
// so build a fresh slice and remember name exclusions for the later rename pass.
func (d *Dialers) excludeMembers(ctx context.Context, budget *regexbudget.Budget, i int) error {
	return filterStaticGroup(ctx, budget, &d.groups[i], func(name string) string {
		return d.adapterType(sourceNodeName{d.source[i], name})
	}, func(name string) { d.exclusions[i] = append(d.exclusions[i], name) })
}

func filterStaticGroup(ctx context.Context, budget *regexbudget.Budget, g *ir.ProxyGroup, adapter func(string) string, record func(string)) error {
	var excluded []bool
	if pattern := g.Mihomo.ExcludeFilter; pattern != "" {
		var err error
		excluded, err = staticMatches(ctx, budget, "exclude-filter", pattern, g.Proxies)
		if err != nil {
			return err
		}
	}
	types := make(map[string]bool)
	for typ := range strings.SplitSeq(g.Mihomo.ExcludeType, "|") {
		if typ != "" {
			types[strings.ToLower(typ)] = true
		}
	}
	members := make([]string, 0, len(g.Proxies))
	for j, name := range g.Proxies {
		if excluded != nil && excluded[j] {
			if record != nil {
				record(name)
			}
			continue
		}
		if len(types) != 0 && types[adapter(name)] {
			continue
		}
		members = append(members, name)
	}
	if len(members) == 0 {
		fallback := g.Mihomo.EmptyFallback
		if fallback == "" {
			fallback = "COMPATIBLE"
		}
		members = append(members, fallback)
	}
	g.Proxies = members
	if g.Default != "" && !slices.Contains(members, g.Default) {
		g.Default = ""
	}
	return nil
}

// Match include/exclude filters before any spelling or identity changes.
// Like Mihomo, keep explicit entries first and append sorted source names.
func (d *Dialers) prepareDNSGroups(ctx context.Context, budget *regexbudget.Budget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dns := d.DNS
	if len(dns.SourceDNSGroups) == 0 || dns.SourceIndex <= 0 || dns.SourceIndex > len(d.Sources) {
		return nil
	}
	src := &d.Sources[dns.SourceIndex-1]
	adapter := func(name string) string {
		if isBuiltinDialer(name) {
			return strings.ToLower(strings.ReplaceAll(name, "-", ""))
		}
		if _, ok := dns.DNSDialers[name]; ok {
			return "direct"
		}
		return src.DialerAdapterTypes[name]
	}
	var all []string
	// Bound the aggregate expansion, including groups with the same filter.
	remaining, bytesLeft := 500000, 32<<20
	prepare := func(g *ir.ProxyGroup) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if g.Mihomo.IncludeAllProxies {
			if all == nil {
				all = make([]string, 0, len(dns.SourceNodeCounts))
				for name := range dns.SourceNodeCounts {
					all = append(all, name)
				}
				slices.Sort(all)
			}
			var matches []bool
			if filter := g.Mihomo.Filter; filter != "" {
				var err error
				matches, err = staticMatches(ctx, budget, "filter", filter, all)
				if err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					g.CustomSelection = true
					// Do not bypass an independent exclusion on explicit members.
					matches = make([]bool, len(all))
				}
			}
			seen := make(map[string]bool, len(g.Proxies))
			for _, name := range g.Proxies {
				seen[name] = true
			}
			for j, name := range all {
				if err := ctx.Err(); err != nil {
					return err
				}
				if seen[name] || matches != nil && !matches[j] {
					continue
				}
				if remaining == 0 || len(name) > bytesLeft {
					g.CustomSelection = true
					break
				}
				g.Proxies = append(g.Proxies, name)
				remaining--
				bytesLeft -= len(name)
			}
			if len(g.Proxies) == 0 {
				fallback := g.Mihomo.EmptyFallback
				if fallback == "" {
					fallback = "COMPATIBLE"
				}
				g.Proxies = []string{fallback}
			}
		}
		if g.Mihomo.ExcludeFilter != "" || g.Mihomo.ExcludeType != "" {
			if err := filterStaticGroup(ctx, budget, g, adapter, nil); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				g.Mihomo.ExcludeFilter = ""
				g.CustomSelection = true
				g.Proxies = nil // Never re-admit a member we could not safely filter.
			}
		}
		if g.Default != "" && !slices.Contains(g.Proxies, g.Default) {
			g.Default = ""
		}
		return ctx.Err()
	}
	// A group may be reached both directly by a resolver and through a
	// parent. Apply filters and charge expansion budget just once.
	roots := make(map[string]bool, len(dns.SourceDNSGroups))
	for i := range dns.SourceDNSGroups {
		g := &dns.SourceDNSGroups[i]
		if err := prepare(g); err != nil {
			return err
		}
		roots[g.Name] = true
		if _, shared := dns.NestedDNSGroups[g.Name]; shared {
			dns.NestedDNSGroups[g.Name] = *g
		}
	}
	for _, name := range slices.Sorted(maps.Keys(dns.NestedDNSGroups)) {
		if !roots[name] {
			g := dns.NestedDNSGroups[name]
			if err := prepare(&g); err != nil {
				return err
			}
			dns.NestedDNSGroups[name] = g
		}
	}
	// Controls bound before filtering may no longer be reachable. Emitting
	// an orphan direct would make it a rejected proxy on the next import.
	if len(dns.DNSDialers) != 0 {
		live := make(map[string]bool)
		var queue []string
		visit := func(g ir.ProxyGroup) {
			live[g.Mihomo.EmptyFallback] = true
			for _, name := range g.Proxies {
				if !live[name] {
					live[name] = true
					if _, nested := dns.NestedDNSGroups[name]; nested {
						queue = append(queue, name)
					}
				}
			}
		}
		for _, g := range dns.SourceDNSGroups {
			visit(g)
		}
		for i := 0; i < len(queue); i++ {
			visit(dns.NestedDNSGroups[queue[i]])
		}
		for name, control := range dns.DNSDialers {
			if !live[name] && !control.Standalone {
				delete(dns.DNSDialers, name)
			}
		}
	}
	return ctx.Err()
}

func staticMatches(ctx context.Context, budget *regexbudget.Budget, field, pattern string, members []string) ([]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.Count(pattern, "`") >= 128 {
		return nil, regexbudget.ErrLimit
	}
	matched := make([]bool, len(members))
	for part := range strings.SplitSeq(pattern, "`") {
		re, err := compilePCRE(ctx, budget, field, part)
		if err != nil {
			return nil, err
		}
		for i, name := range members {
			if matched[i] {
				continue
			}
			matched[i], err = budget.Match(ctx, re, name)
			if err != nil {
				return nil, err
			}
		}
	}
	return matched, nil
}

func (d *Dialers) reboundExclusions(i int, renamed bool) string {
	var exact []string
	for _, name := range d.exclusions[i] {
		if !isBuiltinDialer(name) {
			id, ok := d.refs[sourceNodeName{d.source[i], name}]
			if !ok || id < 0 || d.names[id] == "" {
				continue
			}
			renamed = renamed || name != d.names[id]
			name = d.names[id]
		}
		// A literal backtick would start another Mihomo expression.
		exact = append(exact, strings.ReplaceAll(regexp.QuoteMeta(name), "`", `\x60`))
	}
	if !renamed {
		return d.groups[i].Mihomo.ExcludeFilter
	}
	if len(exact) == 0 {
		return "(?!)"
	}
	return `\A(?:` + strings.Join(exact, "|") + `)\z`
}

func (d *Dialers) bind(processed []processedNode, out []ir.ProxyNode) {
	if d.refs == nil {
		return
	}
	for i, p := range processed {
		d.names[d.original[p.inputIndex]] = out[i].Name
	}
	for i, p := range processed {
		n := p.node
		if n.DialerProxy == "" || !n.DialerProxyNode && isBuiltinDialer(n.DialerProxy) {
			continue
		}
		id := d.refs[sourceNodeName{n.SourceIndex, n.DialerProxy}]
		if id < d.count {
			out[i].DialerProxy = d.names[id]
		} else {
			d.used = append(d.used, id)
			d.groupNodes[i] = id
		}
	}
}

func dialerBuiltin(g ir.ProxyGroup, target ir.Target) string {
	if !g.SingBoxLeaf() || len(g.SingBox.Options) != 0 ||
		(target == ir.TargetClash || target == ir.TargetStash) && len(g.SingBox.MihomoDirect) > 0 {
		return ""
	}
	if g.Type == "block" {
		if target == ir.TargetSingBox {
			return "" // A native block outbound keeps its own tag.
		}
		return "REJECT"
	}
	if target == ir.TargetSingBox {
		return "direct"
	}
	return "DIRECT"
}

// AppendGroups assigns collision-free names after the custom rules have been
// compiled. Never bind a source reference to a same-named generated group.
func (d *Dialers) AppendGroups(plan *ir.CompiledPlan) {
	if len(d.used) == 0 {
		return
	}
	taken := map[string]bool{"GLOBAL": true, "BLOCK": true, "REJECT-TINYGIF": true}
	for _, n := range plan.Nodes {
		taken[n.Name] = true
	}
	for _, g := range plan.Groups {
		taken[g.Name] = true
	}
	next := 0
	for i := 0; i < len(d.used); i++ {
		id := d.used[i]
		if d.names[id] != "" {
			continue
		}
		ix := id - d.count
		g := d.groups[ix]
		if builtin := dialerBuiltin(g, plan.Target); builtin != "" {
			d.names[id] = builtin
			continue
		}
		name := g.Name
		if _, bound := plan.DNS.DNSDialers[name]; bound && d.source[ix] == plan.DNS.SourceIndex &&
			(plan.Target == ir.TargetClash || plan.Target == ir.TargetStash) &&
			(strings.ContainsAny(name, "&=\r\n\x00") || strings.TrimSpace(name) != name || strings.EqualFold(name, "RULES")) {
			name = "" // Never reinterpret a concrete DNS detour as a fragment option.
		}
		for name == "" || taken[name] || ir.ReservedPolicyName(name) {
			next++
			name = fmt.Sprintf("subweb-dialer-%d", next)
		}
		taken[name] = true
		d.names[id] = name
		// A concrete direct used only as a standby is not necessarily a
		// current member. Keep it even when the selector is non-empty.
		for _, ref := range []string{g.Mihomo.EmptyFallback, g.Mihomo.DirectDialer} {
			if ref != "" && !isBuiltinDialer(ref) {
				if dep := d.refs[sourceNodeName{d.source[ix], ref}]; dep >= d.count {
					d.used = append(d.used, dep)
				}
			}
		}
		for _, m := range g.Proxies {
			if dep := d.refs[sourceNodeName{d.source[ix], m}]; (g.SingBox != nil || !isBuiltinDialer(m)) && dep >= d.count {
				d.used = append(d.used, dep)
			}
		}
	}
	for i, id := range d.groupNodes {
		plan.Nodes[i].DialerProxy = d.names[id]
	}
	for i, g := range d.groups {
		if name := d.names[i+d.count]; name != "" {
			// If both a node and DNS refer to the same source selector, its
			// selected member must not diverge between two copies.
			if plan.DNSPreserved && !g.SingBoxLeaf() && d.source[i] == plan.DNS.SourceIndex &&
				plan.DNS.SourceGroupNames[g.Name] && (plan.Target == ir.TargetSingBox || !strings.ContainsAny(name, "&=")) {
				if plan.DNS.DNSGroupTargets == nil {
					plan.DNS.DNSGroupTargets = make(map[string]string)
				}
				plan.DNS.DNSGroupTargets[g.Name] = name
			}
			if plan.DNSPreserved && g.SingBoxLeaf() && d.source[i] == plan.DNS.SourceIndex {
				if target, ok := plan.DNS.DNSDialers[g.Name]; ok && target.Invalid == "" {
					target.Name = name
					plan.DNS.DNSDialers[g.Name] = target
				}
			}
			if dialerBuiltin(g, plan.Target) != "" {
				continue
			}
			g.Name = name
			g.Proxies = slices.Clone(g.Proxies)
			for j, m := range g.Proxies {
				if g.SingBox != nil || !isBuiltinDialer(m) {
					g.Proxies[j] = d.names[d.refs[sourceNodeName{d.source[i], m}]]
					if d.groups[i].Default == m {
						g.Default = g.Proxies[j]
					}
				}
			}
			// Different source tags can resolve to the same built-in. Rebind
			// default first so a later alias still selects the retained member.
			if g.SingBox != nil && len(g.Proxies) > 1 {
				seen := make(map[string]bool, len(g.Proxies))
				g.Proxies = slices.DeleteFunc(g.Proxies, func(name string) bool {
					if seen[name] {
						return true
					}
					seen[name] = true
					return false
				})
			}
			if g.Mihomo.ExcludeFilter != "" {
				g.Mihomo.ExcludeFilter = d.reboundExclusions(i, !slices.Equal(g.Proxies, d.groups[i].Proxies))
			}
			if ref := g.Mihomo.DirectDialer; ref != "" && !isBuiltinDialer(ref) {
				g.Mihomo.DirectDialer = d.names[d.refs[sourceNodeName{d.source[i], ref}]]
			}
			if ref := g.Mihomo.EmptyFallback; ref != "" && !isBuiltinDialer(ref) {
				g.Mihomo.EmptyFallback = d.names[d.refs[sourceNodeName{d.source[i], ref}]]
			}
			plan.Groups = append(plan.Groups, g)
		}
	}
}
