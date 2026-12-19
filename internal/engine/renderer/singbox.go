package renderer

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

type jm = map[string]any

const (
	sbBootstrapTag = "dns-bootstrap"
	sbDirectTag    = "direct"
	sbRemoteTag    = "dns-remote"
)

// renderSingBox emits a strict sing-box 1.14+ configuration (typed DNS servers,
// route actions, rule-sets, no legacy fields).
func renderSingBox(plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	return renderSingBoxContext(context.Background(), plan, opts)
}

func renderSingBoxContext(ctx context.Context, plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	cfg, err := buildSingBoxConfigContext(ctx, plan, opts)
	if err != nil {
		return nil, err
	}
	return marshalIndentContext(ctx, cfg)
}

// A reject action has no selectable outbound. Resolve references before
// filtering the groups, including forward references to reject-only groups.
func singBoxRejectGroups(plan ir.CompiledPlan) (map[string]bool, bool) {
	pure, mixed, _ := singBoxRejectGroupsContext(context.Background(), plan)
	return pure, mixed
}

func singBoxRejectGroupsContext(ctx context.Context, plan ir.CompiledPlan) (map[string]bool, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if !slices.ContainsFunc(plan.Groups, func(g ir.ProxyGroup) bool {
		return slices.ContainsFunc(g.Proxies, func(name string) bool {
			return ctx.Err() != nil || isRejectTarget(name)
		})
	}) {
		return nil, false, ctx.Err()
	}
	groups := make(map[string][]string, len(plan.Groups))
	for _, g := range plan.Groups {
		groups[g.Name] = g.Proxies
	}
	nodes := make(map[string]bool, len(plan.Nodes))
	for _, n := range plan.Nodes {
		nodes[n.Name] = true
	}
	pure := make(map[string]bool, len(groups))
	mixed := false
	var rejects func(string) bool
	rejects = func(tag string) bool {
		if ctx.Err() != nil || nodes[tag] {
			return false
		}
		members, group := groups[tag]
		if !group {
			return isRejectTarget(tag)
		}
		if result, seen := pure[tag]; seen {
			return result
		}
		// Compiled groups are acyclic. Guard direct Render calls as well.
		pure[tag] = false
		hasReject, hasOutbound := false, false
		for _, member := range members {
			if ctx.Err() != nil {
				return false
			}
			if rejects(member) {
				hasReject = true
			} else if _, ok := groups[member]; ok || nodes[member] || isDirectTarget(member) {
				hasOutbound = true
			}
		}
		mixed = mixed || hasReject && hasOutbound
		pure[tag] = hasReject && !hasOutbound
		return pure[tag]
	}
	for name := range groups {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		rejects(name)
	}
	return pure, mixed, ctx.Err()
}

// SingBoxDropsRejectChoice reports whether a selector loses a reject member.
func SingBoxDropsRejectChoice(plan ir.CompiledPlan) bool {
	_, mixed := singBoxRejectGroups(plan)
	return mixed
}

// A rejecting final has no DNS detour of its own. Only enable a fallback
// when a preceding rule actually routes traffic. Unused nodes alone must
// never enable DNS for an all-reject policy.
func singBoxRejectFallback(plan ir.CompiledPlan, primary string, valid map[string]bool, rules []jm) string {
	if !slices.ContainsFunc(rules, func(r jm) bool { return r["action"] == "route" }) {
		return ""
	}
	groups := make(map[string][]string, len(plan.Groups))
	for _, group := range plan.Groups {
		groups[group.Name] = group.Proxies
	}
	// Walk each selector at most once. Stop at the first path to a real
	// outbound, ignoring direct-only and reject-only selectors.
	seen := make(map[string]bool)
	var usable func(string) bool
	usable = func(tag string) bool {
		if tag == sbDirectTag || !valid[tag] || seen[tag] {
			return false
		}
		members, group := groups[tag]
		if !group {
			return true
		}
		seen[tag] = true
		return slices.ContainsFunc(members, usable)
	}
	if usable(primary) {
		return primary
	}
	for _, group := range plan.Groups {
		if usable(group.Name) {
			return group.Name
		}
	}
	for _, node := range plan.Nodes {
		if usable(node.Name) {
			return node.Name
		}
	}
	return ""
}

func buildSingBoxConfig(plan ir.CompiledPlan, opts ir.ConversionOptions) (jm, error) {
	return buildSingBoxConfigContext(context.Background(), plan, opts)
}
func buildSingBoxConfigContext(ctx context.Context, plan ir.CompiledPlan, opts ir.ConversionOptions) (jm, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proxyPolicies := plan.DNS.ProxyPolicies
	proxyResolver := ""
	if opts.Preserve && !opts.NodeListOnly && plan.DNSPreserved && !MihomoDNSDisabled(plan.DNS) && len(plan.DNS.ProxyServers) > 0 && !singBoxUsesSystemProxyDNS(plan.DNS) {
		proxyResolver = "dns-proxy"
	}
	if opts.NodeListOnly || !opts.Preserve || !plan.DNSPreserved || MihomoDNSDisabled(plan.DNS) {
		proxyPolicies = nil
	}
	matcher, err := newProxyPolicyMatcher(ctx, proxyPolicies)
	if err != nil {
		return nil, err
	}
	outbounds := make([]jm, 0, len(plan.Nodes))
	var endpoints []jm
	var names []string
	for _, n := range plan.Nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if n.TLS.Enabled && !ir.SingBoxSupportsTLS(n.Protocol) {
			return nil, fmt.Errorf("%w: sing-box %s cannot use TLS", ErrNodeIncompatible, n.Protocol)
		}
		if (n.TLS.Enabled || n.Protocol.RequiresTLS()) && n.TLS.CertFingerprintSHA256 != "" {
			return nil, fmt.Errorf("%w: sing-box cannot preserve a certificate fingerprint", ErrNodeIncompatible)
		}
		if n.Protocol == ir.ProtoWireGuard {
			ep, ok := singboxWireGuardEndpoint(n)
			if !ok {
				return nil, fmt.Errorf("%w: invalid WireGuard endpoint", ErrNodeIncompatible)
			}
			if len(proxyPolicies) > 0 {
				peers, _ := ep["peers"].([]jm)
				var resolver string
				assigned := false
				for _, peer := range peers {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					host, _ := peer["address"].(string)
					if isIPLiteral(host) {
						continue
					}
					tag, err := matcher.resolver(ctx, host)
					if err != nil {
						return nil, err
					}
					if assigned && tag != resolver {
						return nil, ErrDNSIncompatible
					}
					resolver, assigned = tag, true
				}
				if resolver != "" {
					ep["domain_resolver"] = resolver
				}
			}
			if _, set := ep["domain_resolver"]; !set && proxyResolver != "" {
				ep["domain_resolver"] = proxyResolver
			}
			endpoints = append(endpoints, ep)
			names = append(names, n.Name)
			continue
		}
		ob, ok := singboxOutboundContext(ctx, n)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if !isIPLiteral(n.Server) {
			tag, err := matcher.resolver(ctx, n.Server)
			if err != nil {
				return nil, err
			}
			if tag != "" {
				ob["domain_resolver"] = tag
			} else if proxyResolver != "" {
				ob["domain_resolver"] = proxyResolver
			}
		}
		outbounds = append(outbounds, ob)
		names = append(names, n.Name)
	}

	if opts.NodeListOnly {
		res := jm{"outbounds": outbounds}
		if len(endpoints) > 0 {
			res["endpoints"] = endpoints
		}
		return res, nil
	}

	valid := map[string]bool{sbDirectTag: true}
	for _, n := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		valid[n] = true
	}
	pure, _, err := singBoxRejectGroupsContext(ctx, plan)
	if err != nil {
		return nil, err
	}
	for _, g := range plan.Groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !pure[g.Name] {
			valid[g.Name] = true
		}
	}

	var groups, dialerServers []jm
	dialerTags := make(map[ir.DNSServer]string)
	for _, g := range plan.Groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if pure[g.Name] {
			continue
		}
		if g.SingBox != nil {
			// Source-native dialer options have already been validated. Keep
			// the exact native durations and defaults, independent of policy defaults.
			gm := maps.Clone(g.SingBox.Options)
			gm["tag"] = g.Name
			gm["type"] = g.Type
			if raw := gm["domain_resolver"]; raw != nil {
				// A non-final source server may not be in the rendered pools.
				// Emit each referenced transport once, under a disjoint tag.
				srv := g.SingBox.Resolver
				if srv == nil || !opts.Preserve {
					return nil, ErrDNSIncompatible
				}
				tag := dialerTags[*srv]
				if tag == "" {
					tag = fmt.Sprintf("dns-dialer-%d", len(dialerServers))
					dialerTags[*srv] = tag
					dialerServers = append(dialerServers, singboxDNSServer(tag, *srv, sbDirectTag))
				}
				if obj, ok := raw.(jm); ok {
					resolver := maps.Clone(obj)
					resolver["server"] = tag
					gm["domain_resolver"] = resolver
				} else {
					gm["domain_resolver"] = tag
				}
			}
			if !g.SingBoxLeaf() {
				gm["outbounds"] = g.Proxies
				if g.Type == "url-test" {
					gm["type"] = "urltest"
				} else {
					gm["type"] = "selector"
					if g.Default != "" {
						gm["default"] = g.Default
					}
				}
			}
			groups = append(groups, gm)
			continue
		}
		var members []string
		for _, p := range g.Proxies {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			switch {
			case valid[p]:
				members = append(members, p)
			case !pure[p] && isDirectTarget(p):
				members = append(members, sbDirectTag)
			}
		}
		if len(members) == 0 {
			return nil, fmt.Errorf("%w: empty selector %q", ErrRuleIncompatible, g.Name)
		}
		gm := jm{"tag": g.Name, "outbounds": members}
		switch g.Type {
		case "url-test", "fallback", "load-balance":
			gm["type"] = "urltest"
			gm["url"] = firstStr(g.URL, defaultHealthCheckURL)
			if g.Interval > 0 {
				gm["interval"] = fmt.Sprintf("%ds", g.Interval)
				// sing-box rejects a test interval longer than its idle timeout.
				if g.Interval > 1800 {
					gm["idle_timeout"] = gm["interval"]
				}
			}
			if g.Tolerance > 0 {
				gm["tolerance"] = g.Tolerance
			}
		default:
			gm["type"] = "selector"
			if g.Default != "" && slices.Contains(members, g.Default) {
				gm["default"] = g.Default
			}
		}
		groups = append(groups, gm)
	}
	primary := resolvePrimaryGroupTag(plan, sbDirectTag)
	if !valid[primary] && !pure[primary] {
		primary = sbDirectTag
	}

	all := []jm{{"type": "direct", "tag": sbDirectTag}}
	all = append(all, groups...)
	all = append(all, outbounds...)

	route, dnsPrimary, err := singboxRouteContext(ctx, plan, primary, valid, pure)
	if err != nil {
		return nil, err
	}
	dns, err := singboxDNSContext(ctx, plan, opts, dnsPrimary, valid, route, matcher)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDNSIncompatible, err)
	}

	// The compiled default may have changed while resolving source DNS.
	// Migrate deprecated direct strategies only after its tag is final.
	for _, group := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strategy, ok := group["domain_strategy"].(string); ok && group["type"] == "direct" {
			delete(group, "domain_strategy")
			resolver, _ := group["domain_resolver"].(jm)
			if resolver == nil {
				tag, _ := group["domain_resolver"].(string)
				if tag == "" {
					fallback, _ := route["default_domain_resolver"].(jm)
					tag, _ = fallback["server"].(string)
					if tag == "" {
						return nil, ErrDNSIncompatible
					}
				}
				resolver = jm{"server": tag}
			}
			// sing-box applies a legacy strategy only if the explicit
			// resolver did not already choose a non-default strategy.
			switch resolver["strategy"] {
			case nil, "", "as_is":
				resolver["strategy"] = strategy
			}
			group["domain_resolver"] = resolver
		}
	}
	if len(dialerServers) > 0 {
		dns["servers"] = append(dns["servers"].([]jm), dialerServers...)
	}
	cfg := jm{
		"log": jm{"level": "info", "timestamp": true},
		"dns": dns,
		"inbounds": []jm{
			{"type": "mixed", "tag": "mixed-in", "listen": "127.0.0.1", "listen_port": 7890},
		},
		"outbounds": all,
		"route":     route,
		"experimental": jm{
			"cache_file": jm{"enabled": true},
		},
	}
	if len(endpoints) > 0 {
		cfg["endpoints"] = endpoints
	}
	return cfg, nil
}

func firstStr(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

func singboxDNSServer(tag string, srv ir.DNSServer, detour string) jm {
	// The built-in direct outbound has no dial options. sing-box 1.14+
	// rejects a detour to it at startup; typed DNS transports dial directly
	// when no detour is set.
	if detour == sbDirectTag {
		detour = ""
	}
	s := normalizeDNSServer(srv)
	m := jm{"tag": tag}
	if s.Type == "local" {
		m["type"] = "local"
		if detour != "" {
			m["detour"] = detour
		}
		return m
	}
	switch s.Type {
	case "https", "h3":
		m["type"] = s.Type
		m["path"] = s.Path
	case "tls", "quic":
		m["type"] = s.Type
	case "tcp":
		m["type"] = "tcp"
	default:
		m["type"] = "udp"
	}
	m["server"] = s.Host
	defaults := map[string]int{"https": 443, "h3": 443, "tls": 853, "quic": 853, "tcp": 53, "udp": 53}
	if s.Port != defaults[m["type"].(string)] {
		m["server_port"] = s.Port
	}
	if !s.IsIP {
		m["domain_resolver"] = sbBootstrapTag
	}
	if detour != "" {
		m["detour"] = detour
	}
	return m
}

func singBoxPolicyMatch(plan ir.CompiledPlan, p ir.DNSPolicyRule) (string, string) {
	if len(p.Servers) == 0 {
		return "", ""
	}
	tag := p.Pattern
	switch p.MatchType {
	case "domain", "domain_suffix", "domain_keyword":
		return p.MatchType, p.Pattern
	case "geosite":
		tag = "geosite-" + strings.ToLower(tag)
	case "rule_set":
	default:
		return "", ""
	}
	for _, set := range plan.RemoteRuleSets {
		if set.Tag == tag && set.SingBoxURL != "" && set.Behavior != "ipcidr" {
			return "rule_set", tag
		}
	}
	return "", ""
}

// DroppedSingBoxPolicies counts policies without a usable compiled match.
func DroppedSingBoxPolicies(plan ir.CompiledPlan, opts ir.ConversionOptions) int {
	if effectiveTarget(plan, opts) != ir.TargetSingBox || opts.NodeListOnly || !opts.Preserve || !plan.DNSPreserved {
		return 0
	}
	dropped := 0
	for _, p := range plan.DNS.Policies {
		if key, _ := singBoxPolicyMatch(plan, p); key == "" {
			dropped++
		}
	}
	return dropped
}

// Bootstrap and native-only pools bypass the synthesized DNS rules.
// A global client_subnet would disclose their subnet to unrelated resolvers.
func singBoxDropsECS(plan ir.CompiledPlan) bool {
	dns := plan.DNS
	hasECS := func(s ir.DNSServer) bool { return s.ClientSubnet != "" }
	if dns.HasUnmappedMihomoECS() || slices.ContainsFunc(dns.BootstrapServers, hasECS) || slices.ContainsFunc(dns.ProxyServers, hasECS) {
		return true
	}
	for _, p := range dns.ProxyPolicies {
		if slices.ContainsFunc(p.Servers, hasECS) {
			return true
		}
	}
	for _, p := range dns.Policies {
		if !slices.ContainsFunc(p.Servers, hasECS) {
			continue
		}
		if key, _ := singBoxPolicyMatch(plan, p); key == "" {
			return true
		}
	}
	return false
}

// Mihomo profiles generated from local DNS also use it for proxy lookups.
// Reuse the same local server without changing the bootstrap for other DNS transports.
func singBoxUsesSystemProxyDNS(dns ir.SemanticDNS) bool {
	return dns.FinalServer == nil && len(dns.ProxyPolicies) == 0 && len(dns.ProxyServers) == 1 && len(dns.DirectServers) == 1 &&
		dns.DirectServers[0].Type == "local" && dns.DirectServers[0].Host == "system" && dns.ProxyServers[0] == dns.DirectServers[0]
}

// A concrete direct/block detour has no proxy hostname to resolve. The
// transport itself still uses its bootstrap when the server is a hostname.
func concreteDNSDialer(src ir.SemanticDNS, server ir.DNSServer) bool {
	control, ok := src.DNSDialers[server.DetourTag]
	// The shared diagnostics run before collision-free output names are
	// assigned. detourFor checks the resolved name again when rendering.
	if server.DetourNode {
		return ok && control.Invalid == ""
	}
	if !server.DetourGroup {
		return false
	}
	// A mixed selector can still choose a proxy requiring this resolver.
	// Apply the same test to every reachable, filtered inner group. A
	// missing, cyclic or over-depth edge must never waive the cycle guard.
	// A short path cannot authorize a deeper traversal of the same
	// branch. Cache successes only for the depth at which they fit.
	var visited [ir.MaxDNSGroupDepth]map[string]bool
	var concrete func(ir.ProxyGroup, int) bool
	concrete = func(g ir.ProxyGroup, depth int) bool {
		if depth > ir.MaxDNSGroupDepth || len(g.Proxies) == 0 || g.CustomSelection {
			return false
		}
		if visited[depth-1][g.Name] {
			return true
		}
		for _, name := range g.Proxies {
			if len(src.RawMihomoDNS) != 0 {
				if name == "DIRECT" || name == "REJECT" || name == "REJECT-DROP" {
					continue
				}
				if child, ok := src.NestedDNSGroups[name]; ok && src.SourceNodeCounts[name] == 0 {
					if !concrete(child, depth+1) {
						return false
					}
					continue
				}
			}
			if c, ok := src.DNSDialers[name]; !ok || c.Invalid != "" {
				return false
			}
		}
		if visited[depth-1] == nil {
			visited[depth-1] = make(map[string]bool)
		}
		visited[depth-1][g.Name] = true
		return true
	}
	found := false
	for _, g := range src.SourceDNSGroups {
		if g.Name != server.DetourTag {
			continue
		}
		if found || !concrete(g, 1) {
			return false
		}
		found = true
	}
	return found
}

// A sing-box final is the selected resolver. Other entries in its catalog
// may be unrelated. For untagged remote pools use a direct copy of the same
// server, never an outbound that depends on the names it must resolve.
func singBoxMainResolver(src ir.SemanticDNS) (tag string, copyDirect *ir.DNSServer, dependent bool) {
	var main ir.DNSServer
	switch {
	case src.FinalServer != nil:
		main = *src.FinalServer
		if concreteDNSDialer(src, main) {
			return "dns-source-final", nil, false
		}
		if main.Detour == "direct" || main.Detour == "" && main.DetourTag == "" && (!isEncryptedDNSType(main.Type) || ir.IsDomesticDNS(normalizeDNSServer(main))) {
			return "dns-source-final", nil, false
		}
	case len(src.DirectServers) > 0:
		if len(src.DirectServers) > 1 {
			return "dns-direct-1", nil, false
		}
		return "dns-direct", nil, false
	case len(src.Nameservers) > 0:
		main = src.Nameservers[0]
	case len(src.RemoteServers) > 0 && len(src.RawMihomoDNS) == 0:
		main = src.RemoteServers[0]
	default:
		return sbBootstrapTag, nil, false
	}
	// With no direct pool, the first nameserver is also the first
	// remote transport. Use the same tag numbering as appendPool.
	if src.FinalServer == nil && len(src.RemoteServers) != 0 && concreteDNSDialer(src, main) {
		if len(src.RemoteServers) > 1 {
			return sbRemoteTag + "-1", nil, false
		}
		return sbRemoteTag, nil, false
	}
	if main.Detour != "" || main.DetourTag != "" {
		return sbBootstrapTag, nil, true
	}
	return "dns-source-main", &main, false
}

// DNSDialerError carries only a validated, field-specific diagnostic.
type DNSDialerError struct{ reason string }

func (e DNSDialerError) Error() string { return "DNS detour 无法保留，" + e.reason }
func (e DNSDialerError) Unwrap() error { return ErrDNSDetour }

func singboxDNS(plan ir.CompiledPlan, opts ir.ConversionOptions, primary string, valid map[string]bool, route jm) (jm, error) {
	matcher, err := newProxyPolicyMatcher(context.Background(), plan.DNS.ProxyPolicies)
	if err != nil {
		return nil, err
	}
	return singboxDNSContext(context.Background(), plan, opts, primary, valid, route, matcher)
}

func singboxDNSContext(ctx context.Context, plan ir.CompiledPlan, opts ir.ConversionOptions, primary string, valid map[string]bool, route jm, matcher *proxyPolicyMatcher) (jm, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	src := plan.DNS
	if err := src.CheckLimits(); err != nil {
		return nil, err
	}
	preserveHosts := opts.Preserve && plan.DNSPreserved && src.HasSourceDNS
	preserve := preserveHosts && !MihomoDNSDisabled(src)

	bootstrap := ir.DNSServer{Type: "udp", Host: defaultBootstrapDNSIPs[0]}
	for _, b := range src.BootstrapServers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if n := normalizeDNSServer(b); n.IsIP && preserve {
			bootstrap = n
			break
		}
	}
	servers := []jm{singboxDNSServer(sbBootstrapTag, bootstrap, sbDirectTag)}
	if primary == "" && !preserve {
		return jm{"servers": servers, "rules": singBoxRejectDNSRules(route), "final": sbBootstrapTag}, nil
	}
	var nodeIndex map[string]dnsSourceOutbound
	if preserve && src.SourceIndex != 0 {
		var err error
		nodeIndex, err = indexDNSOutbounds(ctx, plan, valid)
		if err != nil {
			return nil, err
		}
	}
	var rules []jm
	detourFor := func(s ir.DNSServer, fallback string) (string, error) {
		if s.DetourTag == "" {
			if s.Detour == "direct" || (s.Detour == "" && ir.IsDomesticDNS(s)) {
				return sbDirectTag, nil
			}
			if fallback == "" {
				return "", ErrDNSDetour
			}
			return fallback, nil
		}
		if s.DetourTag == "direct" && s.Detour == "direct" {
			return sbDirectTag, nil
		}
		if s.UnresolvedTag != "" {
			if valid[src.ProxySelector] {
				return src.ProxySelector, nil
			}
			return "", ErrDNSDetour
		}
		if s.DetourGroup && !s.DetourNode {
			tag, err := dnsGroupTag(plan, s.DetourTag, primary)
			if err != nil || !valid[tag] {
				return "", ErrDNSDetour
			}
			return tag, nil
		}
		if control, ok := src.DNSDialers[s.DetourTag]; ok && s.DetourNode {
			if control.Invalid != "" {
				return "", DNSDialerError{control.Invalid}
			}
			if control.Name == "" || !valid[control.Name] {
				return "", ErrDNSDetour
			}
			return control.Name, nil
		}
		if src.SourceIndex == 0 {
			if valid[s.DetourTag] {
				return s.DetourTag, nil
			}
			return "", ErrDNSDetour
		}
		if !s.DetourNode {
			return "", ErrDNSDetour
		}
		entry := nodeIndex[s.DetourTag]
		if entry.name == "" || entry.ambiguous {
			return "", ErrDNSDetour
		}
		return entry.name, nil
	}

	directServers := []ir.DNSServer{{Type: "https", Host: "dns.alidns.com", Path: "/dns-query"}}
	remoteServers := []ir.DNSServer{{Type: "https", Host: "1.1.1.1", Path: "/dns-query"}}
	if preserve {
		if len(src.DirectServers) > 0 {
			directServers = src.DirectServers
		}
		if len(src.RemoteServers) > 0 {
			remoteServers = src.RemoteServers
		}
	}
	explicitFinal := preserve && src.FinalServer != nil
	policyOnly := len(src.Policies) > 0 && len(src.DirectServers) == 0 && len(src.RemoteServers) == 0
	if preserve && !explicitFinal && policyOnly {
		// Reuse the bootstrap endpoint for unmatched domains without
		// extending its bootstrap-only subnet to ordinary queries.
		bootstrap.ClientSubnet = ""
		bootstrap.OverrideClientSubnet = false
		directServers = []ir.DNSServer{bootstrap}
	}
	useDirectForAll := preserve && !explicitFinal && len(src.RemoteServers) == 0 && (len(src.DirectServers) > 0 || policyOnly)
	if preserve && !explicitFinal && len(src.DirectServers) == 0 && len(src.RemoteServers) > 0 {
		directServers = nil
	}
	appendPool := func(pool []ir.DNSServer, baseTag, fallback string) ([]string, error) {
		if explicitFinal {
			// With an explicit final, the classified lists are a catalog.
			pool = pool[:1]
		}
		var tags []string
		for i, server := range pool {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			detour, err := detourFor(normalizeDNSServer(server), fallback)
			if err != nil {
				if explicitFinal {
					break // Unreferenced catalog entry.
				}
				return nil, err
			}
			tag := baseTag
			if len(pool) > 1 {
				tag = fmt.Sprintf("%s-%d", baseTag, i+1)
			}
			servers = append(servers, singboxDNSServer(tag, server, detour))
			tags = append(tags, tag)
		}
		return tags, nil
	}
	directTags, err := appendPool(directServers, "dns-direct", sbDirectTag)
	if err != nil {
		return nil, err
	}
	// Direct outbounds and rule-set downloads inherit this resolver.
	// A dedicated proxy pool below must not override the global default.
	proxyResolver := sbBootstrapTag
	if preserve {
		tag, auxiliary, _ := singBoxMainResolver(src)
		if auxiliary != nil {
			servers = append(servers, singboxDNSServer(tag, *auxiliary, sbDirectTag))
		}
		proxyResolver = tag
		if route != nil {
			route["default_domain_resolver"] = jm{"server": tag}
		}
	}
	// A proxy-host resolver must not depend on a proxy. A named
	// direct/block leaf, unlike a proxy, can use its resolved source tag.
	proxyServer := func(tag string, s ir.DNSServer) (jm, error) {
		if (s.Detour == "proxy" || s.DetourTag != "" && s.DetourTag != "direct") && !concreteDNSDialer(src, s) {
			return nil, ErrDNSIncompatible
		}
		name, err := detourFor(s, sbDirectTag)
		if err != nil {
			return nil, err
		}
		return singboxDNSServer(tag, s, name), nil
	}
	if preserve && len(src.ProxyServers) > 0 && !singBoxUsesSystemProxyDNS(src) {
		proxyResolver = "dns-proxy"
		server, err := proxyServer(proxyResolver, src.ProxyServers[0])
		if err != nil {
			return nil, err
		}
		servers = append(servers, server)
	}
	if preserve {
		for i, p := range src.ProxyPolicies {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !proxyPolicySupported(p) {
				continue
			}
			server, err := proxyServer(fmt.Sprintf("dns-proxy-policy-%d", i), p.Servers[0])
			if err != nil {
				return nil, err
			}
			servers = append(servers, server)
		}
	}
	var remoteTags []string
	if useDirectForAll {
		remoteTags = directTags
		remoteServers = directServers
	} else {
		remoteTags, err = appendPool(remoteServers, sbRemoteTag, primary)
		if err != nil {
			return nil, err
		}
	}
	var finalTag string
	if len(remoteTags) > 0 {
		finalTag = remoteTags[len(remoteTags)-1]
	}
	if preserve && src.FinalServer != nil {
		final := normalizeDNSServer(*src.FinalServer)
		fallback := sbDirectTag
		if final.Detour == "proxy" || (final.Detour == "" && isEncryptedDNSType(final.Type)) {
			fallback = primary
		}
		detour, err := detourFor(final, fallback)
		if err != nil {
			return nil, err
		}
		finalTag = "dns-source-final"
		servers = append(servers, singboxDNSServer(finalTag, final, detour))
	}

	if preserve {
		if server, rule, ok := singBoxFakeIP(src); ok && server != nil {
			servers = append(servers, server)
			rules = append(rules, rule)
		}
		for i, p := range src.Policies {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			key, pattern := singBoxPolicyMatch(plan, p)
			if key == "" {
				if opts.StrictDNS {
					return nil, fmt.Errorf("sing-box cannot map source DNS policy to a routing rule set")
				}
				continue
			}
			baseTag := fmt.Sprintf("dns-policy-%d", i)
			tags := make([]string, 0, len(p.Servers))
			for j, server := range p.Servers {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				s := normalizeDNSServer(server)
				fallback := sbDirectTag
				if s.Detour == "proxy" || (s.Detour == "" && isEncryptedDNSType(s.Type)) {
					fallback = primary
				}
				detour, err := detourFor(s, fallback)
				if err != nil {
					return nil, err
				}
				tag := baseTag
				if len(p.Servers) > 1 {
					tag = fmt.Sprintf("%s-%d", baseTag, j+1)
				}
				servers = append(servers, singboxDNSServer(tag, server, detour))
				tags = append(tags, tag)
			}
			match := jm{key: []string{pattern}}
			rules = appendSingBoxDNSPoolRules(rules, match, tags, p.Servers)
		}
	}
	// Proxy outbounds use their assigned domain resolver when present. These
	// rules cover client queries for the same proxy host names.
	if !preserve || src.FinalServer == nil {
		byResolver := make(map[string][]string)
		seen := map[string]bool{}
		addHost := func(host string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if host == "" || isIPLiteral(host) || seen[host] {
				return nil
			}
			seen[host] = true
			tag := proxyResolver
			if preserve {
				match, err := matcher.resolver(ctx, host)
				if err != nil {
					return err
				}
				if match != "" {
					tag = match
				}
			}
			byResolver[tag] = append(byResolver[tag], host)
			return nil
		}
		for _, n := range plan.Nodes {
			if n.Protocol == ir.ProtoWireGuard && len(n.Peers) > 0 {
				for _, p := range n.Peers {
					if err := addHost(ir.WireGuardHost(p.Server)); err != nil {
						return nil, err
					}
				}
			} else {
				if err := addHost(n.Server); err != nil {
					return nil, err
				}
			}
		}
		var hostRules []jm
		for _, tag := range slices.Sorted(maps.Keys(byResolver)) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			hosts := byResolver[tag]
			sort.Strings(hosts)
			hostRules = append(hostRules, jm{"domain": hosts, "action": "route", "server": tag})
		}
		rules = append(hostRules, rules...)
	}
	if preserveHosts && len(src.Hosts) > 0 {
		hostRules, _, err := singboxStaticHostRulesContext(ctx, src.Hosts)
		if err != nil {
			return nil, err
		}
		rules = append(hostRules, rules...)
	}
	hasGeositeCN := false
	routeSets, _ := route["rule_set"].([]jm)
	for _, rs := range routeSets {
		if rs["tag"] == "geosite-cn" {
			hasGeositeCN = true
			break
		}
	}
	if !explicitFinal {
		if !useDirectForAll && len(directTags) > 0 {
			match := jm{"domain_suffix": []string{"cn", "baidu.com", "qq.com", "taobao.com", "tmall.com", "alipay.com", "jd.com", "bilibili.com", "weibo.com", "zhihu.com", "163.com", "douyin.com", "aliyun.com", "alicdn.com"}}
			if hasGeositeCN {
				match = jm{"rule_set": []string{"geosite-cn"}}
			}
			rules = appendSingBoxDNSPoolRules(rules, match, directTags, directServers)
		}
		rules = appendSingBoxDNSPoolRules(rules, nil, remoteTags, remoteServers)
	}
	dns := jm{"servers": servers, "rules": rules, "final": finalTag}
	switch {
	case preserve && src.Strategy != "":
		dns["strategy"] = src.Strategy
	case preserve && src.IPv6Set && !src.IPv6:
		dns["strategy"] = "ipv4_only"
	case !preserve || src.FinalServer == nil && !src.IPv6Set:
		dns["strategy"] = "prefer_ipv4"
	}
	return dns, nil
}

// With no usable proxy and a rejecting route final, only domain rules that
// explicitly route direct may resolve. Unmatched queries fail closed. Domain
// rejects ahead of a direct rule remain ahead of it in the DNS rules as well.
func singBoxRejectDNSRules(route jm) []jm {
	compiled, _ := route["rules"].([]jm)
	var rules []jm
	for _, source := range compiled {
		for _, key := range []string{"domain", "domain_suffix", "domain_keyword"} {
			if pattern, ok := source[key]; ok {
				switch source["action"] {
				case "route": // no proxy available, including DIRECT-only selectors
					rules = append(rules, jm{key: pattern, "action": "route", "server": sbBootstrapTag})
				case "reject":
					rules = append(rules, jm{key: pattern, "action": "reject"})
				}
				break
			}
		}
	}
	return append(rules, jm{"action": "reject"})
}

// A typed sing-box transport can keep the path of a resolver URL, but
// must not copy or log its query, regardless of the source format.
func sourceDNSHasQuery(d ir.SemanticDNS) bool {
	hasQuery := func(s ir.DNSServer) bool { return s.RawQuery != "" }
	if d.FinalServer != nil && hasQuery(*d.FinalServer) {
		return true
	}
	for _, pool := range [][]ir.DNSServer{d.Nameservers, d.BootstrapServers, d.ProxyServers, d.Fallback, d.DirectServers, d.NativeDirectServers, d.RemoteServers} {
		if slices.ContainsFunc(pool, hasQuery) {
			return true
		}
	}
	hasPolicyQuery := func(p ir.DNSPolicyRule) bool { return slices.ContainsFunc(p.Servers, hasQuery) }
	return slices.ContainsFunc(d.Policies, hasPolicyQuery) || slices.ContainsFunc(d.ProxyPolicies, hasPolicyQuery)
}

// SingBoxApproximatesDNSPool is shared by strict validation and Inspect.
func SingBoxApproximatesDNSPool(plan ir.CompiledPlan, opts ir.ConversionOptions) bool {
	return len(SingBoxDNSPoolWarnings(plan, opts)) > 0
}

// SingBoxDNSPoolWarnings distinguishes ordered queries from the loss of
// response-based fallback. GeoIP of a DNS answer is not a domain suffix.
func SingBoxDNSPoolWarnings(plan ir.CompiledPlan, opts ir.ConversionOptions) []string {
	dns := plan.DNS
	if effectiveTarget(plan, opts) != ir.TargetSingBox || !opts.Preserve || opts.NodeListOnly ||
		!plan.DNSPreserved || !dns.HasSourceDNS {
		return nil
	}
	var warnings []string
	native := len(dns.RawMihomoDNS) > 0 && !MihomoDNSDisabled(dns)
	if !MihomoDNSDisabled(dns) && sourceDNSHasQuery(dns) {
		warnings = append(warnings, "sing-box 无法保留源 DNS 地址的查询串，已省略查询串")
	}
	if _, _, dependent := singBoxMainResolver(dns); dependent && !MihomoDNSDisabled(dns) {
		warnings = append(warnings, "sing-box 源主解析器依赖代理，为避免循环，全局默认解析（直连出站、规则集下载和未指定专用解析器的代理域名）改用引导解析器")
	}
	if native && len(dns.Nameservers) > 1 && len(dns.ProxyServers) == 0 && len(dns.DirectServers) <= 1 && len(dns.RemoteServers) <= 1 {
		warnings = append(warnings, "sing-box 仅使用一个主解析器解析代理域名，无法完整保留源 nameserver 混合池的选择策略")
	}
	if native && len(dns.Policies) > 0 {
		warnings = append(warnings, "sing-box 直连出站和规则集下载的解析无法完整应用源 nameserver-policy，使用主解析器")
	}
	if dns.FinalServer == nil && (len(dns.DirectServers) > 1 || len(dns.RemoteServers) > 1) ||
		slices.ContainsFunc(dns.Policies, func(p ir.DNSPolicyRule) bool { return len(p.Servers) > 1 }) {
		warnings = append(warnings, "sing-box 按顺序查询源 DNS 解析器，使用首个成功或域名不存在的响应。源解析器池的并发和选择策略未完整保留")
	}
	if len(dns.ProxyServers) > 1 || slices.ContainsFunc(dns.ProxyPolicies, func(p ir.DNSPolicyRule) bool { return len(p.Servers) > 1 }) {
		warnings = append(warnings, "sing-box 每个代理域名只能指定一个解析器，proxy-server-nameserver 及其策略池仅采用首个解析器")
	}
	if native && len(dns.Fallback) > 0 {
		raw, ok := dns.RawMihomoDNS["fallback-filter"]
		if !ok {
			raw = map[string]any{"geoip": true, "geoip-code": "CN"}
		}
		filter, _ := raw.(map[string]any)
		var fields []string
		for _, key := range []string{"geoip", "geoip-code", "ipcidr", "domain", "geosite"} {
			if value, present := filter[key]; present {
				if code, ok := value.(string); ok && key == "geoip-code" && len(code) == 2 {
					key += fmt.Sprintf("=%q", code)
				}
				fields = append(fields, key)
			}
		}
		label := "fallback-filter"
		if len(fields) > 0 {
			label += "（" + strings.Join(fields, "、") + "）"
		}
		warnings = append(warnings, "sing-box 未保留源 DNS 的 "+label+" 条件，改用域名分流，解析器选择可能改变")
	}
	return warnings
}

func appendSingBoxDNSPoolRules(rules []jm, match jm, tags []string, pool []ir.DNSServer) []jm {
	for i, tag := range tags {
		last := i == len(tags)-1
		server := pool[i]
		// The default pool already has dns.final for queries without options.
		if last && match == nil && server.ClientSubnet == "" {
			break
		}
		rule := jm{"server": tag}
		maps.Copy(rule, match)
		if server.ClientSubnet != "" && !server.OverrideClientSubnet {
			// Mihomo adds ECS only to queries without a subnet. sing-box
			// replaces it, so keep existing IPv4 and IPv6 subnets on a
			// mutually exclusive path to the same resolver.
			anySubnet := []string{"0.0.0.0/0", "::/0"}
			if !last || match != nil {
				existing := maps.Clone(rule)
				existing["query_client_subnet"] = anySubnet
				rules = appendSingBoxDNSAction(rules, existing, tag+"-existing-ecs", last)
			}
			missing := jm{"query_client_subnet": anySubnet, "invert": true}
			if match == nil {
				maps.Copy(rule, missing)
			} else {
				rule = jm{"server": tag, "type": "logical", "mode": "and", "rules": []jm{match, missing}}
			}
		}
		if server.ClientSubnet != "" {
			rule["client_subnet"] = server.ClientSubnet
		}
		rules = appendSingBoxDNSAction(rules, rule, tag, last)
	}
	return rules
}

func appendSingBoxDNSAction(rules []jm, rule jm, tag string, last bool) []jm {
	if last {
		rule["action"] = "route"
		return append(rules, rule)
	}
	rule["action"] = "evaluate"
	rule["tag"] = tag
	rules = append(rules, rule)
	// Treat valid negative answers as terminal. Do not send an NXDOMAIN
	// to other resolvers and risk leaking a private domain.
	for _, code := range []string{"NOERROR", "NXDOMAIN"} {
		rules = append(rules, jm{"action": "respond", "match_response": tag, "response_rcode": code})
	}
	return rules
}

var dnsHostLabel = regexp.MustCompile(`^[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?$`)

func singboxStaticHostRules(hosts map[string]string) (rules []jm, dropped int) {
	rules, dropped, _ = singboxStaticHostRulesContext(context.Background(), hosts)
	return rules, dropped
}

func singboxStaticHostRulesContext(ctx context.Context, hosts map[string]string) (rules []jm, dropped int, err error) {
	names := make([]string, 0, len(hosts))
	for name := range hosts {
		names = append(names, name)
	}
	sort.Strings(names)
	seen := make(map[string]bool, len(hosts))
	rules = make([]jm, 0, 2*len(hosts))
	// A predefined answer has a fixed record owner, so it cannot represent
	// wildcard hosts whose answer owner must match the queried domain.
hostsLoop:
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		domain := strings.ToLower(strings.TrimSuffix(name, "."))
		if len(domain) > 253 || seen[domain] {
			dropped++
			continue
		}
		for label := range strings.SplitSeq(domain, ".") {
			if !dnsHostLabel.MatchString(label) {
				dropped++
				continue hostsLoop
			}
		}
		answers := make(map[string][]string, 2)
		for raw := range strings.SplitSeq(hosts[name], ",") {
			if err := ctx.Err(); err != nil {
				return nil, 0, err
			}
			ip, err := netip.ParseAddr(strings.TrimSpace(raw))
			if err != nil || ip.Zone() != "" {
				dropped++
				continue hostsLoop
			}
			recordType := "A"
			if ip.Is6() {
				recordType = "AAAA"
			}
			answers[recordType] = append(answers[recordType], fmt.Sprintf("%s. IN %s %s", domain, recordType, ip))
		}
		seen[domain] = true
		for _, recordType := range []string{"A", "AAAA"} {
			rule := jm{"domain": []string{domain}, "query_type": []string{recordType}, "action": "predefined"}
			if len(answers[recordType]) > 0 {
				rule["answer"] = answers[recordType]
			}
			rules = append(rules, rule)
		}
	}
	return rules, dropped, ctx.Err()
}

func singboxRoute(plan ir.CompiledPlan, primary string, valid, pure map[string]bool) (jm, string, error) {
	return singboxRouteContext(context.Background(), plan, primary, valid, pure)
}

func singboxRouteContext(ctx context.Context, plan ir.CompiledPlan, primary string, valid, pure map[string]bool) (jm, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	rules := []jm{
		{"action": "sniff"},
		{"protocol": "dns", "action": "hijack-dns"},
	}
	ruleSets := map[string]jm{}
	addSet := func(tag, url string) string {
		base := tag
		for suffix := 2; ; suffix++ {
			if existing, ok := ruleSets[tag]; !ok {
				ruleSets[tag] = jm{"type": "remote", "tag": tag, "format": "binary", "url": url, "download_detour": sbDirectTag}
				return tag
			} else if existing["url"] == url {
				return tag
			}
			tag = fmt.Sprintf("%s-%d", base, suffix)
		}
	}
	final := primary
	rejectFinal := pure[primary]
	target := func(t string) (jm, bool) {
		switch {
		case valid[t]:
			return jm{"action": "route", "outbound": t}, true
		case pure[t] || isRejectTarget(t):
			return jm{"action": "reject"}, true
		case isDirectTarget(t):
			return jm{"action": "route", "outbound": sbDirectTag}, true
		}
		return nil, false
	}
	namedRuleSets := make(map[string]bool, len(plan.RemoteRuleSets))
	for _, rs := range plan.RemoteRuleSets {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if rs.SingBoxURL != "" {
			if existing := ruleSets[rs.Tag]; existing != nil && existing["url"] != rs.SingBoxURL {
				return nil, "", fmt.Errorf("%w: conflicting sing-box rule-set declarations for tag %q", ErrRuleIncompatible, rs.Tag)
			}
			addSet(rs.Tag, rs.SingBoxURL)
			namedRuleSets[rs.Tag] = true
		}
	}
	for _, r := range plan.Rules {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		act, ok := target(r.Target)
		if !ok {
			return nil, "", fmt.Errorf("%w: sing-box rule references unavailable outbound %q", ErrRuleIncompatible, r.Target)
		}
		rule := jm{}
		for k, v := range act {
			rule[k] = v
		}
		switch strings.ToUpper(r.Type) {
		case "MATCH", "FINAL":
			// A catch-all ends the rule list. Only a reject needs a rule.
			rejectFinal = rule["action"] == "reject"
			if !rejectFinal {
				final = rule["outbound"].(string)
			}
			goto rulesComplete
		case "DOMAIN":
			rule["domain"] = []string{r.Payload}
		case "DOMAIN-SUFFIX":
			rule["domain_suffix"] = []string{r.Payload}
		case "DOMAIN-KEYWORD":
			rule["domain_keyword"] = []string{r.Payload}
		case "IP-CIDR", "IP-CIDR6":
			rule["ip_cidr"] = []string{r.Payload}
		case "DST-PORT":
			if p, err := strconv.Atoi(strings.TrimSpace(r.Payload)); err == nil && p >= 1 && p <= 65535 {
				rule["port"] = []int{p}
			} else if a, b, ok := strings.Cut(strings.TrimSpace(r.Payload), "-"); ok {
				if p1, e1 := strconv.Atoi(a); e1 == nil && p1 >= 1 && p1 <= 65535 {
					if p2, e2 := strconv.Atoi(b); e2 == nil && p2 >= p1 && p2 <= 65535 {
						rule["port_range"] = []string{fmt.Sprintf("%d:%d", p1, p2)}
					} else {
						continue
					}
				} else {
					continue
				}
			} else {
				continue
			}
		case "PROCESS-NAME":
			rule["process_name"] = []string{r.Payload}
		case "GEOIP":
			if !ir.ValidGEOIPIdentifier(r.Payload) {
				return nil, "", fmt.Errorf("%w: invalid GEOIP identifier", ErrRuleIncompatible)
			}
			cc := strings.ToLower(strings.TrimSpace(r.Payload))
			if cc == "lan" || cc == "private" {
				rule["ip_is_private"] = true
			} else {
				tag := addSet("geoip-"+cc, "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-"+cc+".srs")
				rule["rule_set"] = []string{tag}
			}
		case "RULE-SET":
			if !namedRuleSets[r.Payload] {
				continue
			}
			rule["rule_set"] = []string{r.Payload}
		default:
			continue
		}
		rules = append(rules, rule)
	}
rulesComplete:
	if rejectFinal {
		rules = append(rules, jm{"action": "reject"})
	}
	route := jm{
		"rules":                   rules,
		"auto_detect_interface":   true,
		"default_domain_resolver": jm{"server": sbBootstrapTag},
	}
	if valid[final] {
		route["final"] = final
	}
	if len(ruleSets) > 0 {
		tags := make([]string, 0, len(ruleSets))
		for t := range ruleSets {
			tags = append(tags, t)
		}
		sort.Strings(tags)
		var list []jm
		for _, t := range tags {
			if err := ctx.Err(); err != nil {
				return nil, "", err
			}
			list = append(list, ruleSets[t])
		}
		route["rule_set"] = list
	}
	dnsFallback := final
	if rejectFinal {
		dnsFallback = singBoxRejectFallback(plan, primary, valid, rules)
	}
	return route, dnsFallback, nil
}

func applySingBoxDialer(ob jm, n ir.ProxyNode) {
	if n.DialerProxy != "" && (n.DialerProxyNode || n.DialerProxy != "DIRECT") {
		ob["detour"] = n.DialerProxy
	}
	if n.MPTCP || n.MPTCPSet {
		ob["tcp_multi_path"] = n.MPTCP
	}
	if n.TFO || n.TFOSet {
		ob["tcp_fast_open"] = n.TFO
	}
	if iface, ok := n.ExtraMihomo["interface-name"].(string); ok {
		ob["bind_interface"] = iface
	}
}

func singboxOutbound(n ir.ProxyNode) (jm, bool) {
	return singboxOutboundContext(context.Background(), n)
}

func singboxOutboundContext(ctx context.Context, n ir.ProxyNode) (jm, bool) {
	if ctx.Err() != nil || strings.Count(n.Ports, ",") >= ir.MaxNodePortRanges {
		return nil, false
	}
	if ir.SingBoxOutboundIncompatibility(n) != "" {
		return nil, false
	}
	if n.UDPOverTCPEnabled() && n.Mux.Enabled {
		return nil, false
	}
	if n.TLS.Enabled && !ir.SingBoxSupportsTLS(n.Protocol) {
		return nil, false
	}
	ob := jm{"tag": n.Name, "server": stripIPv6Brackets(n.Server), "server_port": n.Port}
	applySingBoxDialer(ob, n)
	switch n.Protocol {
	case ir.ProtoSS:
		ob["type"], ob["method"], ob["password"] = "shadowsocks", n.Cipher, n.Password
		if n.Plugin != "" {
			ob["plugin"], ob["plugin_opts"] = sip003Plugin(n)
		}
	case ir.ProtoVMess:
		ob["type"], ob["uuid"], ob["security"], ob["alter_id"] = "vmess", n.UUID, n.VMessSecurity(), n.AlterID
	case ir.ProtoVLESS:
		ob["type"], ob["uuid"] = "vless", n.UUID
		if n.Flow != "" {
			ob["flow"] = n.Flow
		}
	case ir.ProtoTrojan:
		ob["type"], ob["password"] = "trojan", n.Password
	case ir.ProtoHysteria2:
		ob["type"], ob["password"] = "hysteria2", n.Password
		if err := applySingBoxHopping(ctx, ob, n); err != nil {
			return nil, false
		}
		if n.HopIntervalMax != "" {
			ob["hop_interval_max"] = n.HopIntervalMax
		}
		if n.Obfs != "" {
			o := jm{"type": n.Obfs, "password": n.ObfsPassword}
			if n.GeckoMinPacketSize != 0 {
				o["min_packet_size"] = n.GeckoMinPacketSize
			}
			if n.GeckoMaxPacketSize != 0 {
				o["max_packet_size"] = n.GeckoMaxPacketSize
			}
			ob["obfs"] = o
		}
		if n.UpMbps > 0 {
			ob["up_mbps"] = n.UpMbps
		}
		if n.DownMbps > 0 {
			ob["down_mbps"] = n.DownMbps
		}
	case ir.ProtoHysteria:
		ob["type"] = "hysteria"
		if err := applySingBoxHopping(ctx, ob, n); err != nil {
			return nil, false
		}
		if n.AuthBase64 != "" {
			ob["auth"] = n.AuthBase64
		} else {
			ob["auth_str"] = firstStr(n.AuthString, n.Password)
		}
		upMbps, downMbps := hysteriaBandwidth(n)
		if n.UpBandwidth != "" {
			ob["up"] = n.UpBandwidth
		} else {
			ob["up_mbps"] = upMbps
		}
		if n.DownBandwidth != "" {
			ob["down"] = n.DownBandwidth
		} else {
			ob["down_mbps"] = downMbps
		}
		if password := firstStr(n.ObfsPassword, n.Obfs); password != "" {
			ob["obfs"] = password
		}
	case ir.ProtoTUIC:
		ob["type"], ob["uuid"], ob["password"] = "tuic", n.UUID, n.Password
		if n.CongestionControl != "" {
			ob["congestion_control"] = n.CongestionControl
		}
		if n.UDPRelayMode != "" {
			ob["udp_relay_mode"] = n.UDPRelayMode
		}
		if n.ZeroRTTHandshake || n.ZeroRTTSet {
			ob["zero_rtt_handshake"] = n.ZeroRTTHandshake
		}
		if n.Heartbeat != "" {
			heartbeat, ok := ir.SingBoxTUICHeartbeat(n.Heartbeat)
			if !ok {
				return nil, false
			}
			ob["heartbeat"] = heartbeat
		}
	case ir.ProtoSnell:
		version := n.SnellVersion
		// sing-box uses the v4 wire format for v5 without QUIC proxy mode.
		if version == 5 {
			version = 4
		}
		ob["type"], ob["version"], ob["psk"] = "snell", version, n.Password
		if n.Plugin == "http" || n.Plugin == "tls" {
			ob["obfs_mode"] = n.Plugin
			ob["obfs_host"] = firstStr(n.ObfsHost(), n.Server)
		}
		if n.SnellUserKey != "" {
			ob["userkey"] = n.SnellUserKey
		}
		if n.SnellReuse {
			ob["reuse"] = true
		}
		if n.SnellMode != "" {
			ob["mode"] = n.SnellMode
		}
	case ir.ProtoAnyTLS:
		ob["type"], ob["password"] = "anytls", n.Password
		n.AnyTLSIdle.Emit(ir.TargetSingBox, func(key string, value any) { ob[key] = value })
	case ir.ProtoSOCKS4, ir.ProtoSOCKS4A, ir.ProtoSOCKS5:
		ob["type"], ob["version"] = "socks", strings.TrimPrefix(string(n.Protocol), "socks")
		if n.Username != "" || n.Password != "" {
			ob["username"], ob["password"] = n.Username, n.Password
		}
	case ir.ProtoHTTP:
		ob["type"] = "http"
		if n.Transport.Path != "" {
			ob["path"] = n.Transport.Path
		}
		setSingBoxHeaders(ob, n.Transport, false)
		if n.Username != "" || n.Password != "" {
			ob["username"], ob["password"] = n.Username, n.Password
		}
	default:
		return nil, false
	}
	if n.Protocol == ir.ProtoVMess || n.Protocol == ir.ProtoVLESS {
		if encoding := n.CanonicalPacketEncoding(); encoding != "" || n.PacketEncodingDisabled() {
			ob["packet_encoding"] = encoding
		}
	}
	if n.UDPOverTCPEnabled() {
		ob["udp_over_tcp"] = jm{"enabled": true, "version": n.UDPOverTCPVersion}
	}
	if nativeTCPOnly(&n) {
		switch n.Protocol {
		case ir.ProtoSS, ir.ProtoVMess, ir.ProtoVLESS, ir.ProtoTrojan,
			ir.ProtoHysteria, ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoSOCKS4, ir.ProtoSOCKS4A, ir.ProtoSOCKS5, ir.ProtoSnell:
			ob["network"] = "tcp"
		}
	}

	if n.SingBoxTLS() {
		tls := jm{"enabled": true}
		if disable, ok := n.ExtraMihomo["disable-sni"].(bool); ok {
			tls["disable_sni"] = disable
		}
		sni := n.TLS.SNI
		if sni != "" {
			tls["server_name"] = sni
		}
		if len(n.TLS.ALPN) > 0 {
			tls["alpn"] = n.TLS.ALPN
		}
		if len(n.TLS.CertPublicKeySHA256) > 0 {
			tls["certificate_public_key_sha256"] = n.TLS.CertPublicKeySHA256
		}
		if n.TLS.SkipCertVerify {
			tls["insecure"] = true
		}
		fp := n.TLS.SingBoxFingerprint()
		if n.TLS.Reality.Enabled {
			tls["reality"] = jm{"enabled": true, "public_key": n.TLS.Reality.PublicKey, "short_id": n.TLS.Reality.ShortID}
			fp = firstStr(fp, "chrome")
		}
		if fp != "" && !n.SingBoxQUIC() {
			tls["utls"] = jm{"enabled": true, "fingerprint": fp}
		}
		if n.TLS.ECH.Enabled {
			ech := jm{"enabled": true}
			if lines := n.TLS.ECH.ToPEMLines(); len(lines) > 0 {
				ech["config"] = lines
			}
			if n.TLS.ECH.QueryServerName != "" {
				ech["query_server_name"] = n.TLS.ECH.QueryServerName
			}
			tls["ech"] = ech
			tls["min_version"] = "1.3"
		}
		ob["tls"] = tls
	}
	if tr := singboxTransport(n.Transport); tr != nil {
		ob["transport"] = tr
	}
	n.SingBox.ApplyTo(ob)
	if n.Mux.Enabled {
		mux := jm{"enabled": true}
		if n.Mux.Protocol != "" {
			mux["protocol"] = n.Mux.Protocol
		}
		if n.Mux.MaxConnections > 0 {
			mux["max_connections"] = n.Mux.MaxConnections
		}
		if n.Mux.MinStreams > 0 {
			mux["min_streams"] = n.Mux.MinStreams
		}
		if n.Mux.MaxStreams > 0 {
			mux["max_streams"] = n.Mux.MaxStreams
		}
		if n.Mux.Padding {
			mux["padding"] = true
		}
		ob["multiplex"] = mux
	}
	return ob, true
}

// sing-box accepts either a string or a list for each header. HTTP and
// HTTPUpgrade use a dedicated host field, WS and HTTP proxies use headers.
func setSingBoxHeaders(m jm, t ir.TransportConfig, separateHost bool) {
	headers := transportHeaders(t.Headers, t.Host)
	if separateHost {
		maps.DeleteFunc(headers, func(key, _ string) bool { return strings.EqualFold(key, "host") })
	}
	var repeated jm
	for key, values := range t.HTTPHeaders {
		if len(values) < 2 || separateHost && strings.EqualFold(key, "host") {
			continue
		}
		if repeated == nil {
			repeated = make(jm, len(headers))
			for k, v := range headers {
				repeated[k] = v
			}
		}
		repeated[key] = values
	}
	if repeated != nil {
		m["headers"] = repeated
	} else if len(headers) > 0 {
		m["headers"] = headers
	}
}

func singboxTransport(t ir.TransportConfig) jm {
	switch t.Network {
	case "quic":
		return jm{"type": "quic"}
	case "ws":
		m := jm{"type": "ws"}
		if t.Path != "" {
			m["path"] = t.Path
		}
		if t.MaxEarlyData > 0 {
			m["max_early_data"] = t.MaxEarlyData
		}
		if t.EarlyDataHeaderName != "" {
			m["early_data_header_name"] = t.EarlyDataHeaderName
		}
		setSingBoxHeaders(m, t, false)
		return m
	case "grpc":
		return jm{"type": "grpc", "service_name": firstStr(t.ServiceName, strings.TrimPrefix(t.Path, "/"))}
	case "h2", "http":
		m := jm{"type": "http"}
		host := t.Host
		if values := t.HTTPHeaders["Host"]; len(values) > 0 {
			host = strings.Join(values, ",")
		}
		if hosts := transportHosts(host); len(hosts) > 0 {
			m["host"] = hosts
		}
		if t.HTTPMethod != "" {
			m["method"] = t.HTTPMethod
		}
		if t.Path != "" {
			m["path"] = t.Path
		}
		setSingBoxHeaders(m, t, true)
		return m
	case "httpupgrade":
		m := jm{"type": "httpupgrade", "path": t.Path}
		if t.Host != "" {
			m["host"] = t.Host
		}
		setSingBoxHeaders(m, t, true)
		return m
	}
	return nil
}

func singboxWireGuardEndpoint(n ir.ProxyNode) (jm, bool) {
	if n.PrivateKey == "" {
		return nil, false
	}
	addrs := ir.WireGuardLocalAddresses(n.LocalAddresses, ir.TargetSingBox).Values
	if len(addrs) == 0 {
		return nil, false
	}
	sourcePeers := n.Peers
	if len(sourcePeers) == 0 {
		sourcePeers = []ir.WireGuardPeer{{Server: n.Server, Port: n.Port, PublicKey: n.PublicKey, PreSharedKey: n.PreSharedKey, Reserved: n.Reserved}}
	}
	peers := make([]jm, 0, len(sourcePeers))
	for _, source := range sourcePeers {
		host := ir.WireGuardHost(source.Server)
		if host == "" || source.Port < 1 || source.Port > 65535 || source.PublicKey == "" {
			return nil, false
		}
		allowedIPs := source.AllowedIPs
		if len(allowedIPs) == 0 {
			allowedIPs = []string{"0.0.0.0/0", "::/0"}
		}
		peer := jm{
			"address": host, "port": source.Port, "public_key": source.PublicKey,
			"allowed_ips": allowedIPs,
		}
		if source.PreSharedKey != "" {
			peer["pre_shared_key"] = source.PreSharedKey
		}
		if len(source.Reserved) == 3 {
			peer["reserved"] = []int{int(source.Reserved[0]), int(source.Reserved[1]), int(source.Reserved[2])}
		}
		peers = append(peers, peer)
	}
	ep := jm{
		"type":        "wireguard",
		"tag":         n.Name,
		"address":     addrs,
		"private_key": n.PrivateKey,
		"peers":       peers,
	}
	applySingBoxDialer(ep, n)
	if n.MTU > 0 {
		ep["mtu"] = n.MTU
	}
	return ep, true
}

func applySingBoxHopping(ctx context.Context, ob jm, n ir.ProxyNode) error {
	if n.HopInterval != "" {
		ob["hop_interval"] = n.HopInterval
	} else if n.HopIntervalSeconds > 0 {
		ob["hop_interval"] = strconv.Itoa(n.HopIntervalSeconds) + "s"
	}
	if n.Ports != "" {
		var ranges []string
		for tok := range strings.SplitSeq(n.Ports, ",") {
			if err := ctx.Err(); err != nil {
				return err
			}
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			if strings.Contains(tok, "-") {
				ranges = append(ranges, strings.ReplaceAll(tok, "-", ":"))
			} else if strings.Contains(tok, ":") {
				ranges = append(ranges, tok)
			} else {
				ranges = append(ranges, tok+":"+tok)
			}
		}
		if len(ranges) > 0 {
			delete(ob, "server_port")
			ob["server_ports"] = ranges
		}
	}
	return nil
}

// A dialer resolver bypasses ordinary DNS routing. Match only actual proxy
// hosts, both for the dialer and for DNS queries for the same host. Never
// promote a proxy-only suffix or keyword to a global DNS policy.
func proxyPolicySupported(p ir.DNSPolicyRule) bool {
	return len(p.Servers) > 0 && p.Pattern != "" && (p.MatchType == "domain" || p.MatchType == "domain_suffix" || p.MatchType == "domain_keyword")
}

// A large scalar-heavy config is measured before retaining any encoded bytes.
// Oversized results fail without filling a 64 MiB buffer in every conversion.
func marshalIndentContext(ctx context.Context, v any) ([]byte, error) {
	w := renderWriter{ctx: ctx}
	large, err := hasLargeJSONStrings(ctx, reflect.ValueOf(v))
	if err != nil {
		return nil, err
	}
	if large {
		m := renderMeasurement{ctx: ctx}
		if err := writeIndentedJSON(&m, v); err != nil {
			if m.err != nil {
				return nil, m.err
			}
			return nil, err
		}
		if m.size >= maxRenderBytes {
			return nil, ErrRenderLimit
		}
		w.data = make([]byte, 0, m.size+1)
	}
	err = writeIndentedJSON(&w, v)
	if w.err != nil {
		return nil, w.err
	}
	if err != nil {
		return nil, err
	}
	w.WriteByte('\n')
	return w.result()
}

func writeIndentedJSON(dst io.Writer, v any) error {
	return jsonv2.MarshalWrite(dst, v, jsonv2.Deterministic(true), jsontext.WithIndent("  "), jsontext.EscapeForHTML(false), jsontext.AllowInvalidUTF8(true))
}

// Inspect only long strings. Ordinary profile structure already has a
// separate budget and can use a single encoding pass.
func hasLargeJSONStrings(ctx context.Context, v reflect.Value) (bool, error) {
	longBytes, steps := 0, 0
	var walk func(reflect.Value, int) bool
	walk = func(v reflect.Value, depth int) bool {
		steps++
		if steps%256 == 1 && ctx.Err() != nil || depth > 64 || !v.IsValid() {
			return false
		}
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			if !v.IsNil() {
				return walk(v.Elem(), depth+1)
			}
		case reflect.String:
			if v.Len() >= 4096 {
				longBytes += v.Len()
			}
			return longBytes >= 8<<20
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				if walk(v.Index(i), depth+1) || ctx.Err() != nil {
					return longBytes >= 8<<20
				}
			}
		case reflect.Map:
			it := v.MapRange()
			for it.Next() {
				if walk(it.Key(), depth+1) || walk(it.Value(), depth+1) || ctx.Err() != nil {
					return longBytes >= 8<<20
				}
			}
		}
		return false
	}
	return walk(v, 0), ctx.Err()
}
