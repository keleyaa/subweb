// Package renderer serializes a compiled IR plan into target-native client configurations
// across all 14 supported proxy clients (Mihomo/Clash, Stash, ClashR, sing-box 1.14+,
// Surge 6, Surge 4, Surfboard, Loon, Quantumult X, Quantumult, Shadowrocket, v2rayN,
// v2rayNG, and Mixed share-URI subscriptions).
package renderer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

const (
	contentTypeYAML = "application/yaml; charset=utf-8"
	contentTypeJSON = "application/json; charset=utf-8"
	contentTypeText = "text/plain; charset=utf-8"

	defaultHealthCheckURL = "https://www.gstatic.com/generate_204"
)

var defaultBootstrapDNSIPs = []string{"223.5.5.5", "119.29.29.29"}

// ErrDNSIncompatible indicates that source DNS cannot be represented by the target.
var ErrDNSIncompatible = errors.New("source DNS is incompatible with the target")

// ErrRuleIncompatible indicates that a routing rule cannot be rendered.
var ErrRuleIncompatible = errors.New("source rule is incompatible with the target")

// EmptyGroupError reports a strict-mode group that cannot route traffic.
type EmptyGroupError struct{ Detail string }

func (e EmptyGroupError) Error() string { return e.Detail }

// ErrTextField indicates invalid field delimiters or characters in a text profile.
var ErrTextField = errors.New("invalid text field")

// ErrNodeIncompatible indicates that the target cannot represent a node setting.
var ErrNodeIncompatible = errors.New("node is incompatible with the target")

// Render serializes a CompiledPlan into the exact wire payload and HTTP Content-Type
// expected by the requested client target.
func Render(plan ir.CompiledPlan, opts ir.ConversionOptions) (body []byte, contentType string, err error) {
	return RenderWithDiagnostics(&plan, opts)
}

// RenderWithDiagnostics publishes warnings for groups that lost their last
// usable member during filtering. It also records the effective DNS map for inspection.
func RenderWithDiagnostics(source *ir.CompiledPlan, opts ir.ConversionOptions) (body []byte, contentType string, err error) {
	return RenderContext(context.Background(), source, opts)
}

func RenderContext(ctx context.Context, source *ir.CompiledPlan, opts ir.ConversionOptions) (body []byte, contentType string, err error) {
	if err := checkRenderBudget(ctx, source); err != nil {
		return nil, "", err
	}
	if err := ir.CheckNodesBudget(source.Nodes); err != nil {
		return nil, "", ErrRenderLimit
	}
	for _, n := range source.Nodes {
		if err := n.CheckFieldLimits(); err != nil {
			return nil, "", err
		}
	}
	defer func() {
		if err == nil {
			if ctx.Err() != nil {
				body, err = nil, ctx.Err()
			} else if len(body) > maxRenderBytes {
				body, err = nil, ErrRenderLimit
			}
		}
	}()
	plan := *source
	if err := plan.DNS.CheckLimits(); err != nil {
		return nil, "", err
	}
	target := effectiveTarget(plan, opts)
	plan.Target = target
	if !opts.NodeListOnly && !ir.IsURIListTarget(target) && len(plan.Groups) > 0 {
		mihomo := target == ir.TargetClash || target == ir.TargetStash || target == ir.TargetClashR
		valid := make(map[string]bool, len(plan.Groups)+len(plan.Nodes))
		for _, n := range plan.Nodes {
			valid[n.Name], _ = ir.SupportsNode(target, n)
		}
		for _, g := range plan.Groups {
			// Reject removed types before empty-group handling can replace
			// them with an otherwise valid select group.
			if mihomo && !mihomoDirect(g, target) {
				switch g.Type {
				case "", "select", "url-test", "fallback", "load-balance":
				default:
					return nil, "", fmt.Errorf("%w: unsupported Mihomo proxy group type %.64q", ErrRuleIncompatible, g.Type)
				}
			}
			valid[g.Name] = true
		}
		var warnings []string
		plan.Groups, plan.Rules, warnings = ir.RejectEmptyGroups(plan.Groups, plan.Rules, func(g ir.ProxyGroup) bool {
			if target == ir.TargetSingBox && g.SingBoxLeaf() || mihomoDirect(g, target) {
				return true
			}
			if g.UseProvider && plan.ProviderMode && len(plan.ProviderURLs) > 0 {
				return true
			}
			return slices.ContainsFunc(g.Proxies, func(name string) bool {
				if valid[name] || isDirectTarget(name) || isRejectTarget(name) {
					return true
				}
				return mihomo && isBuiltinMihomoPolicy(name)
			})
		})
		for _, warning := range warnings {
			if opts.StrictDNS {
				return nil, "", EmptyGroupError{warning}
			}
			source.Meta.AddEngineWarning(warning)
		}
	}
	for _, n := range plan.Nodes {
		if reason := ir.PreservationIncompatibility(target, n); reason != "" {
			return nil, "", fmt.Errorf("%w: %s", ErrNodeIncompatible, reason)
		}
		if reason := ir.RealityIncompatibility(target, n); reason != "" {
			return nil, "", fmt.Errorf("%w: %s", ErrNodeIncompatible, reason)
		}
		if reason := ir.TransportIncompatibility(target, n); reason != "" {
			return nil, "", fmt.Errorf("%w: %s", ErrNodeIncompatible, reason)
		}
		if reason := ir.WireGuardIncompatibility(target, n); reason != "" {
			return nil, "", fmt.Errorf("%w: %s", ErrNodeIncompatible, reason)
		}
	}
	// Validate references against the domain-capable providers actually
	// emitted, before generic DNS errors can obscure the missing name.
	var providers *yaml.Node
	var emitted, domains map[string]bool
	if !opts.NodeListOnly && (target == ir.TargetClash || target == ir.TargetStash) {
		providers, emitted, domains = buildMihomoRuleProvidersNode(plan.RemoteRuleSets, target)
	}
	// ClashR emits no rule providers, so its domain set is always empty.
	if !opts.NodeListOnly && UsesNativeMihomoDNS(plan, opts) {
		if err := filterDNSRuleSetsContext(ctx, &plan.DNS, domains, opts.StrictDNS, &source.Meta); err != nil {
			return nil, "", err
		}
		// Keep diagnostics and the response header in sync with the actual
		// policy keys. The original source map is never edited in place.
		source.DNS.RawMihomoDNS = plan.DNS.RawMihomoDNS
	}
	// A missing control inside a DNS group must not silently select the
	// remaining proxy, a namesake node or the global fallback instead.
	if plan.DNSPreserved && !opts.NodeListOnly && len(plan.DNS.DNSDialers) > 0 &&
		(target == ir.TargetClash || target == ir.TargetStash || target == ir.TargetSingBox) {
		var reason string
		for _, c := range plan.DNS.DNSDialers {
			if c.Name == "" && c.Invalid != "" && (target == ir.TargetSingBox || !c.SystemOnly) && (reason == "" || c.Invalid < reason) {
				reason = c.Invalid
			}
		}
		if reason != "" {
			return nil, "", DNSDialerError{reason}
		}
	}
	// Only the native map can preserve an explicit DNS response. Never treat
	// it as a UDP hostname or silently replace it with a default server.
	if opts.Preserve && plan.DNSPreserved && plan.DNS.NativeRCode && !opts.NodeListOnly &&
		target != ir.TargetClash && target != ir.TargetStash && !ir.IsURIListTarget(target) {
		return nil, "", fmt.Errorf("%w: target cannot preserve native rcode:// responses", ErrDNSIncompatible)
	}
	source.Meta.Warnings = append(source.Meta.Warnings, NativeDNSOverrides(plan, opts)...)
	if opts.StrictDNS && DropsProxyDNS(plan, opts) {
		return nil, "", fmt.Errorf("%w: target cannot preserve proxy-specific DNS", ErrDNSIncompatible)
	}
	if opts.StrictDNS && SourceDNSPoolApproximated(plan, opts) {
		return nil, "", fmt.Errorf("%w: target cannot preserve source DNS resolver pools", ErrDNSIncompatible)
	}
	if opts.StrictDNS && SingBoxSourceDNSGroupApproximated(plan, opts) {
		return nil, "", fmt.Errorf("%w: source DNS detour group cannot be preserved exactly", ErrDNSIncompatible)
	}
	if opts.StrictDNS && DroppedSourceDNSHosts(plan, opts) != 0 {
		return nil, "", fmt.Errorf("%w: target cannot preserve all source static DNS mappings", ErrDNSIncompatible)
	}
	if opts.StrictDNS && DroppedSourceDNSPolicies(plan, opts) > 0 {
		return nil, "", fmt.Errorf("%w: target cannot preserve source DNS routing rules", ErrDNSIncompatible)
	}
	if opts.StrictDNS && DroppedEmptyDNSPolicies(plan, opts) != 0 {
		return nil, "", fmt.Errorf("%w: target cannot preserve empty DNS policies", ErrDNSIncompatible)
	}
	if ir.IsTextTarget(target) {
		var err error
		plan, err = normalizeTextNamesContext(ctx, plan)
		if err != nil {
			return nil, "", err
		}
		if !opts.NodeListOnly {
			if err := checkTextPolicies(plan, &source.Meta, opts.StrictDNS); err != nil {
				return nil, contentTypeText, err
			}
		}
		if err := validateTextFields(plan, opts); err != nil {
			return nil, contentTypeText, err
		}
	}

	switch target {
	case ir.TargetClash, ir.TargetStash, ir.TargetClashR:
		b, err := renderMihomoFamilyContext(ctx, plan, opts, providers, emitted)
		return b, contentTypeYAML, err
	case ir.TargetSingBox:
		b, err := renderSingBoxContext(ctx, plan, opts)
		return b, contentTypeJSON, err
	case ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard:
		b, err := renderSurgeFamilyContext(ctx, plan, opts)
		return b, contentTypeText, err
	case ir.TargetLoon:
		b, err := renderLoonContext(ctx, plan, opts)
		return b, contentTypeText, err
	case ir.TargetQuanX:
		b, err := renderQuanXContext(ctx, plan, opts)
		return b, contentTypeText, err
	case ir.TargetQuan:
		b, err := renderQuanContext(ctx, plan, opts)
		return b, contentTypeText, err
	case ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetMixed:
		b, err := renderURIListContext(ctx, plan, opts)
		return b, contentTypeText, err
	default:
		return nil, "", fmt.Errorf("renderer: unsupported target %q", target)
	}
}

func effectiveTarget(plan ir.CompiledPlan, opts ir.ConversionOptions) ir.Target {
	if plan.Target != "" {
		return plan.Target
	}
	return opts.Target
}

// DroppedSourceDNSPolicies counts rules lost during parsing and policies
// omitted entirely by targets without support for source DNS routing.
func DroppedSourceDNSPolicies(plan ir.CompiledPlan, opts ir.ConversionOptions) int {
	target := effectiveTarget(plan, opts)
	if opts.NodeListOnly || !opts.Preserve || ir.IsURIListTarget(target) {
		return 0
	}
	dropped := plan.DNS.DroppedPolicies
	// Native clients validate the original keys in filterDNSRuleSets and
	// report field-specific losses there, including empty site names.
	if !UsesNativeMihomoDNS(plan, opts) {
		dropped += plan.DNS.InvalidPolicyNames
	}
	if !plan.DNSPreserved {
		// Parse-time losses still apply when rendering target defaults.
		return dropped
	}
	switch target {
	case ir.TargetClash, ir.TargetStash:
		if UsesNativeMihomoDNS(plan, opts) {
			return dropped
		}
		for _, p := range plan.DNS.Policies {
			if p.MatchType == "domain_keyword" {
				dropped++
			}
		}
	case ir.TargetClashR, ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX:
		dropped += len(plan.DNS.Policies)
	}
	return dropped
}

// DroppedEmptyDNSPolicies reports empty native DNS policy lists removed by Clash and Stash.
func DroppedEmptyDNSPolicies(plan ir.CompiledPlan, opts ir.ConversionOptions) int {
	target := effectiveTarget(plan, opts)
	if !opts.Preserve || opts.NodeListOnly || !plan.DNSPreserved || (target != ir.TargetClash && target != ir.TargetStash) {
		return 0
	}
	return processEmptyMihomoPolicies(plan.DNS.RawMihomoDNS, false)
}

// DroppedSourceDNSHosts counts static mappings omitted in whole or in part.
func DroppedSourceDNSHosts(plan ir.CompiledPlan, opts ir.ConversionOptions) int {
	if !opts.Preserve || opts.NodeListOnly || !plan.DNSPreserved || len(plan.DNS.Hosts) == 0 {
		return 0
	}
	switch effectiveTarget(plan, opts) {
	case ir.TargetClashR:
		dropped := 0
		for _, raw := range plan.DNS.Hosts {
			if len(mihomoHostValues(raw)) > 1 {
				dropped++
			}
		}
		return dropped
	case ir.TargetSingBox:
		_, dropped := singboxStaticHostRules(plan.DNS.Hosts)
		return dropped
	case ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX:
		return len(plan.DNS.Hosts)
	default:
		return 0
	}
}

// DropsProxyDNS reports targets without a separate proxy-host DNS policy.
func DropsProxyDNS(plan ir.CompiledPlan, opts ir.ConversionOptions) bool {
	target := effectiveTarget(plan, opts)
	if !opts.Preserve || !plan.DNSPreserved || opts.NodeListOnly || ir.IsURIListTarget(target) || target == ir.TargetClash || target == ir.TargetStash {
		return false
	}
	if target == ir.TargetSingBox {
		return slices.ContainsFunc(plan.DNS.ProxyPolicies, func(p ir.DNSPolicyRule) bool { return !proxyPolicySupported(p) })
	}
	return len(plan.DNS.ProxyServers) > 0 || len(plan.DNS.ProxyPolicies) > 0
}

// DropsNativeDirectDNS identifies full configuration targets that cannot
// retain Mihomo's dedicated direct-nameserver scope.
func DropsNativeDirectDNS(target ir.Target) bool {
	switch target {
	case ir.TargetClashR, ir.TargetSingBox, ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX:
		return true
	default:
		return false
	}
}

func DroppedNativeDirectResolvers(plan ir.CompiledPlan, opts ir.ConversionOptions) int {
	if !opts.Preserve || opts.NodeListOnly || !plan.DNSPreserved || !DropsNativeDirectDNS(effectiveTarget(plan, opts)) {
		return 0
	}
	return len(plan.DNS.NativeDirectServers)
}

// SourceDNSPoolApproximated is shared by inspection and subscription headers.
// Pool changes can coexist with a higher-priority DNS diagnostic.
func SourceDNSPoolApproximated(plan ir.CompiledPlan, opts ir.ConversionOptions) bool {
	if !opts.Preserve || !plan.DNSPreserved || opts.NodeListOnly || ir.IsURIListTarget(effectiveTarget(plan, opts)) {
		return false
	}
	if target := effectiveTarget(plan, opts); (target == ir.TargetClash || target == ir.TargetStash) && proxyPolicyNeedsPool(plan.DNS.RawMihomoDNS) {
		return true
	}
	return len(DNSModeWarnings(plan, opts)) != 0 || plan.DNS.LostFinalResolver || plan.DNS.DroppedResolvers || DroppedNativeDirectResolvers(plan, opts) > 0 ||
		SingBoxApproximatesDNSPool(plan, opts) || QuanXDoH3Change(plan, opts).Approximated() || TextDNSLoss(plan, opts).Count > 0
}

// ErrDNSDetour is safe to report without including source names or URLs.
var ErrDNSDetour = errors.New("source DNS detour is missing or ambiguous after conversion")

// Record only fixed option names. The number of diagnostics is bounded by
// the schema, regardless of the number of source groups or size of a URL.
func adaptSingBoxDNSOptions(g *ir.ProxyGroup, fields *[]string) bool {
	lost := false
	add := func(key string, active bool) {
		if active {
			lost = true
			if !slices.Contains(*fields, key) {
				*fields = append(*fields, key)
			}
		}
	}
	o := g.Mihomo
	add("disable-udp", o.DisableUDP != nil && *o.DisableUDP)
	add("hidden", o.Hidden != nil && *o.Hidden)
	add("icon", o.Icon != nil && *o.Icon != "")
	if g.Type == "select" {
		add("url", g.URL != "" && g.URL != defaultHealthCheckURL)
		add("interval", g.Interval != 0)
		// Static selectors have no periodic health check by default.
		if g.Interval == 0 {
			return lost
		}
	}
	add("lazy", g.LazySet && !g.Lazy)
	if g.Interval < 0 || int64(g.Interval) > math.MaxInt64/int64(time.Second) {
		// Signed seconds round-trip in YAML but not in a sing-box duration.
		add("interval", true)
		g.Interval = 0
	}
	add("timeout", g.Timeout != 0 && g.Timeout != 5000)
	add("max-failed-times", o.MaxFailedTimes != nil && *o.MaxFailedTimes != 0 && *o.MaxFailedTimes != 5)
	if o.ExpectedStatus != nil {
		status := strings.TrimSpace(*o.ExpectedStatus)
		add("expected-status", status != "" && status != "*")
	}
	if g.Type == "fallback" || g.Type == "load-balance" {
		// The selector fallback has no automatic probe or balancing policy.
		add(g.Type, true)
		add("url", g.URL != "")
		add("interval", g.Interval != 0)
		add("strategy", g.Strategy != "")
		add("hash-key", o.HashKey != "")
	}
	return lost
}

// Restore referenced selectors using only surviving nodes from the DNS source.
// A member removed by filtering must never bind to a namesake from another feed.
func RestoreDNSGroups(plan *ir.CompiledPlan, opts ir.ConversionOptions) {
	if !plan.DNSPreserved || opts.NodeListOnly || (len(plan.DNS.SourceDNSGroups) == 0 && plan.DNS.ProxySelector == "") {
		return
	}
	switch plan.Target {
	case ir.TargetClash, ir.TargetStash, ir.TargetSingBox:
	default:
		return
	}
	groups := make(map[string]bool)
	names := make(map[string]bool)
	leaves := make(map[string]string)
	for _, n := range plan.Nodes {
		names[n.Name] = true
		if n.SourceIndex == plan.DNS.SourceIndex && n.SourceName != "" {
			leaves[n.SourceName] = n.Name
		}
	}
	for name, control := range plan.DNS.DNSDialers {
		if control.Name != "" {
			leaves[name] = control.Name
		}
	}
	for _, g := range plan.Groups {
		groups[g.Name] = true
	}
	bindDNSBuiltins(plan, names, groups, leaves)
	if plan.DNS.DNSGroupTargets == nil {
		plan.DNS.DNSGroupTargets = make(map[string]string)
	}
	plan.DNS.GroupActions = ir.DNSGroupActions{}
	// Native Mihomo system fragments are inert input text. For translated
	// system resolvers, do not rebuild a selector used only by a refusal.
	var refused map[string]bool
	if plan.Target != ir.TargetSingBox && len(plan.DNS.RawMihomoDNS) == 0 {
		refused = make(map[string]bool)
		for _, pool := range [][]ir.DNSServer{plan.DNS.DirectServers, plan.DNS.RemoteServers} {
			for _, s := range pool {
				if s.DetourGroup {
					tag := s.DetourTag
					old, seen := refused[tag]
					refused[tag] = (!seen || old) && refuseSystemDetour(plan.DNS, s)
				}
			}
		}
	}
	seenGroups := make(map[string]bool)
	var lostOptions []string
	ordered, linked := dnsGroupOrder(&plan.DNS)
	for _, g := range ordered {
		if refused[g.Name] || !seenGroups[g.Name] && groups[plan.DNS.DNSGroupTargets[g.Name]] {
			continue
		}
		if plan.Target != ir.TargetSingBox && len(plan.DNS.RawMihomoDNS) > 0 && plan.DNS.IsMihomoLiteralDetour(g.Name) {
			continue
		}
		keep := linked[g.Name]
		members, changed, limited := dnsGroupMembers(&plan.DNS, g, leaves, keep)
		selector := g.Type == "selector" || g.SingBox != nil && g.Type == "select"
		// A genuine singleton still has probe behavior. Only collapse a
		// surviving singleton when the source had additional members.
		automatic := g.Type == "url-test" || plan.Target != ir.TargetSingBox && (g.Type == "fallback" || g.Type == "load-balance")
		auto := automatic && (len(members) > 1 || len(members) == len(g.Proxies))
		approximate := changed || seenGroups[g.Name] || (g.Type != "select" && !selector && !auto)
		if g.CustomSelection || (auto || selector) && len(members) != len(g.Proxies) ||
			g.SingBox != nil && plan.Target != ir.TargetSingBox && g.SingBox.MihomoLoss != "" {
			approximate = true
		}
		// Preserve the effective selector after exclusions, even when there
		// is just one choice. Never reuse a stale name from another source.
		hasOptions := g.HasSelectionOptions()
		if g.Default != "" {
			if keep && plan.DNS.SourceGroupNames[g.Default] {
				g.Default = plan.DNS.DNSGroupTargets[g.Default]
			} else {
				g.Default = leaves[g.Default]
			}
			if !slices.Contains(members, g.Default) {
				g.Default = ""
				approximate = true
			}
		}
		if ref := g.Mihomo.EmptyFallback; ref != "" && !isBuiltinMihomoPolicy(ref) {
			g.Mihomo.EmptyFallback = leaves[ref]
			if g.Mihomo.EmptyFallback == "" {
				approximate = true
			}
		}
		if g.Mihomo.ExcludeFilter != "" && !slices.Equal(members, g.Proxies) {
			// The filter was applied to original names. Do not let it
			// exclude surviving proxies after a user-requested rename.
			g.Mihomo.ExcludeFilter = "(?!)"
		}
		if plan.Target == ir.TargetSingBox && g.SingBox == nil {
			if adaptSingBoxDNSOptions(&g, &lostOptions) {
				approximate = true
			}
			// DNS-specific loss is already accounted for above. Do not
			// feed an inactive timeout into the generic policy warning.
			g.Timeout = 0
		}
		seenGroups[g.Name] = true
		switch {
		case len(members) == 1 && !keep && !auto && !(hasOptions && g.Type == "select" && !changed):
			plan.DNS.DNSGroupTargets[g.Name] = members[0]
			if approximate && (plan.Target == ir.TargetSingBox || mihomoDetourEncodable(members[0])) {
				plan.DNS.GroupActions.Single = true
			}
		case len(members) > 0:
			sourceName := g.Name
			if auto {
				if g.Interval == 0 {
					g.Interval = 300
				}
			} else {
				g.Type = "select"
			}
			for i := 1; names[g.Name] || groups[g.Name] || (g.Name != sourceName && plan.DNS.SourceGroupNames[g.Name]) || isBuiltinMihomoPolicy(g.Name) || strings.ContainsAny(g.Name, "&=\r\n"); i++ {
				g.Name = fmt.Sprintf("subweb-dns-group-%d", i)
			}
			g.Proxies = members
			plan.Groups = append(plan.Groups, g)
			groups[g.Name] = true
			plan.DNS.DNSGroupTargets[sourceName] = g.Name
			if approximate || g.Name != sourceName {
				plan.DNS.GroupActions.Rebuilt = true
			}
		case limited:
			plan.DNS.GroupActions.DepthFallback = true
		default:
			plan.DNS.GroupActions.Primary = true
		}
	}
	plan.DNS.GroupActions.LostOptions = strings.Join(lostOptions, "、")
	if plan.DNS.ProxySelector != "" {
		plan.DNS.ProxySelector = ensureDNSProxySelector(plan, groups, names)
	}
}

// Mihomo built-ins are policies, not source nodes. Only bind their exact
// native spellings. In particular, a sing-box tag named DIRECT is literal.
func bindDNSBuiltins(plan *ir.CompiledPlan, nodes, groups map[string]bool, leaves map[string]string) {
	if len(plan.DNS.RawMihomoDNS) == 0 || len(plan.DNS.SourceDNSGroups) == 0 {
		return
	}
	if plan.Target != ir.TargetSingBox {
		for _, name := range []string{"DIRECT", "REJECT", "REJECT-DROP", "COMPATIBLE", "PASS", "PASS-RULE"} {
			leaves[name] = name
		}
		return
	}
	leaves["DIRECT"] = sbDirectTag
	// Route reject actions cannot be selected. Provide a concrete block
	// only for DNS selectors, leaving ordinary routing groups unchanged.
	hasReject := func(members []string) bool {
		return slices.Contains(members, "REJECT") || slices.Contains(members, "REJECT-DROP")
	}
	needed := slices.ContainsFunc(plan.DNS.SourceDNSGroups, func(g ir.ProxyGroup) bool { return hasReject(g.Proxies) })
	if !needed {
		for _, child := range plan.DNS.NestedDNSGroups {
			if hasReject(child.Proxies) {
				needed = true
				break
			}
		}
	}
	if !needed {
		return
	}
	tag := "subweb-dns-block"
	for i := 1; nodes[tag] || groups[tag] || plan.DNS.SourceGroupNames[tag]; i++ {
		tag = fmt.Sprintf("subweb-dns-block-%d", i)
	}
	plan.Groups = append(plan.Groups, ir.ProxyGroup{Name: tag, Type: "block", SingBox: &ir.SingBoxDialerOptions{Options: map[string]any{}}})
	groups[tag] = true
	leaves["REJECT"], leaves["REJECT-DROP"] = tag, tag
}

// Walk in source order. Revisit a group only through a shorter path,
// which can make leaves beyond the first path's depth limit reachable.
func dnsGroupMembers(dns *ir.SemanticDNS, root ir.ProxyGroup, leaves map[string]string, keep bool) (members []string, changed, limited bool) {
	stack := [][]string{root.Proxies}
	expanded := map[string]int{root.Name: 1}
	seen := make(map[string]bool)
	for len(stack) > 0 {
		i := len(stack) - 1
		if len(stack[i]) == 0 {
			stack = stack[:i]
			continue
		}
		member := stack[i][0]
		stack[i] = stack[i][1:]
		if dns.SourceGroupNames[member] {
			if keep {
				name := dns.DNSGroupTargets[member]
				if name == "" {
					changed = true
				} else if !seen[name] {
					members = append(members, name)
					seen[name] = true
				}
				continue
			}
			changed = true
			depth := len(stack) + 1
			if previous := expanded[member]; previous != 0 && previous <= depth {
				continue
			}
			if depth > ir.MaxDNSGroupDepth {
				limited = true
				continue
			}
			expanded[member] = depth
			if dns.SourceNodeCounts[member] == 0 {
				stack = append(stack, dns.NestedDNSGroups[member].Proxies)
			}
			continue
		}
		if c, bound := dns.DNSDialers[member]; bound {
			changed = changed || c.Name == ""
		} else if len(dns.RawMihomoDNS) > 0 && isBuiltinMihomoPolicy(member) && dns.SourceNodeCounts[member] == 0 {
			// A sing-box block refuses rather than silently dropping traffic.
			changed = changed || leaves[member] == "" || member == "REJECT-DROP" && leaves[member] != member
		} else if dns.SourceNodeCounts[member] != 1 || keep && leaves[member] == "" {
			changed = true
		}
		if name := leaves[member]; name != "" && !seen[name] {
			members = append(members, name)
			seen[name] = true
		}
	}
	return members, changed, limited
}

// Both targets need a real outbound. Never bind a keyword to an unrelated
// node with the same name, or include DIRECT in a generated proxy selector.
func ensureDNSProxySelector(plan *ir.CompiledPlan, groups, nodes map[string]bool) string {
	tag := ir.DNSProxyTag
	if plan.Target == ir.TargetSingBox && !groups[tag] {
		tag = strings.ToLower(tag)
	}
	if groups[tag] && !nodes[tag] {
		return tag
	}
	for i := 1; nodes[tag] || groups[tag]; i++ {
		tag = fmt.Sprintf("subweb-dns-proxy-%d", i)
	}
	members := make([]string, 0, len(plan.Nodes))
	for _, node := range plan.Nodes {
		members = append(members, node.Name)
	}
	plan.Groups = append(plan.Groups, ir.ProxyGroup{Name: tag, Type: "select", Proxies: members})
	return tag
}

func dnsGroupTag(plan ir.CompiledPlan, name, fallback string) (string, error) {
	tag := plan.DNS.DNSGroupTargets[name]
	if tag == "" && !plan.DNS.SourceGroupNames[name] {
		for _, group := range plan.Groups {
			if group.Name == name {
				tag = name
				break
			}
		}
	}
	if tag == "" {
		tag = resolvePrimaryGroupTag(plan, fallback)
	}
	if tag == "" {
		return "", ErrDNSDetour
	}
	return tag, nil
}

type DNSGroupChange struct {
	Fragment      string
	Approximated  bool
	DroppedDetour bool
	DroppedH3     bool
	DroppedECS    bool
	Actions       ir.DNSGroupActions
}

// SourceDNSGroupChange describes how rendering affects source DNS references.
func SourceDNSGroupChange(plan ir.CompiledPlan, opts ir.ConversionOptions) DNSGroupChange {
	target := effectiveTarget(plan, opts)
	if !opts.Preserve || opts.NodeListOnly || !plan.DNS.HasSourceDNS || ir.IsURIListTarget(target) {
		return DNSGroupChange{}
	}
	dns := plan.DNS
	change := DNSGroupChange{
		Actions:       dns.GroupActions,
		DroppedDetour: target == ir.TargetClashR && dns.HasMihomoOptions,
	}
	textDropsECS := TextDropsECS(target)
	change.DroppedECS = textDropsECS && dns.HasUnmappedMihomoECS()
	text := ir.IsTextTarget(target)
	if text {
		change.DroppedDetour = dns.UnsupportedMihomoOptions
	}
	if target == ir.TargetSingBox {
		change.DroppedDetour = dns.UnsupportedMihomoOptions
		change.DroppedECS = singBoxDropsECS(plan)
	}
	check := func(server ir.DNSServer) {
		if (target == ir.TargetClash || target == ir.TargetStash) && refuseSystemDetour(dns, server) {
			return // DNSModeWarnings already reports the refusal.
		}
		if target == ir.TargetClashR && server.Type == "h3" {
			change.DroppedH3 = true
		}
		if text && textDropsDNSDetour(server) {
			change.DroppedDetour = true
		}
		if textDropsECS && server.ClientSubnet != "" {
			change.DroppedECS = true
		}
		if server.DetourGroup && server.Detour == "direct" {
			change.Actions.Direct = true
			return
		}
		if (target == ir.TargetClash || target == ir.TargetStash) && len(dns.RawMihomoDNS) > 0 && dns.IsMihomoLiteralDetour(server.DetourTag) {
			change.DroppedDetour = true
			return
		}
		if target == ir.TargetSingBox && server.UnresolvedTag != ir.DNSProxyTag && change.Fragment == "" {
			change.Fragment = server.UnresolvedTag
		}
		tag := dns.DNSGroupTargets[server.DetourTag]
		if server.DetourGroup && tag == "" {
			change.Approximated = true
			if server.DetourNode && (target == ir.TargetSingBox || ((target == ir.TargetClash || target == ir.TargetStash) && mihomoDetourEncodable(server.DetourTag))) {
				change.Actions.Single = true
			}
		}
		if target == ir.TargetClashR && !change.DroppedDetour {
			// ClashR already dials resolvers directly.
			named := server.DetourTag != "" && server.Detour != "direct"
			change.DroppedDetour = named || server.HasNonDirectFragment()
		}
		if target == ir.TargetClash || target == ir.TargetStash {
			if server.DetourNode {
				tag = server.DetourTag
				if control, ok := dns.DNSDialers[tag]; ok {
					tag = control.Name
				}
			}
			if !mihomoDetourEncodable(tag) {
				change.DroppedDetour = true
			}
		}
	}
	if dns.FinalServer != nil {
		check(*dns.FinalServer)
	}
	if text || target == ir.TargetClash || target == ir.TargetStash {
		for _, server := range dns.NativeDirectServers {
			check(server)
		}
	}
	for _, pool := range [][]ir.DNSServer{dns.DirectServers, dns.RemoteServers, dns.BootstrapServers, dns.ProxyServers} {
		for _, s := range pool {
			check(s)
		}
	}
	for _, policies := range [][]ir.DNSPolicyRule{dns.Policies, dns.ProxyPolicies} {
		for _, policy := range policies {
			for _, s := range policy.Servers {
				check(s)
			}
		}
	}
	change.Approximated = change.Approximated || change.Actions != (ir.DNSGroupActions{}) || change.Fragment != "" || change.DroppedDetour || change.DroppedH3 || change.DroppedECS
	return change
}

func SingBoxSourceDNSGroupApproximated(plan ir.CompiledPlan, opts ir.ConversionOptions) bool {
	return SourceDNSGroupChange(plan, opts).Approximated
}

// Hysteria v1 needs both rates even when the source URI omits bandwidth.
func hysteriaBandwidth(n ir.ProxyNode) (up, down int) {
	up, down = n.UpMbps, n.DownMbps
	if up <= 0 {
		up = 10
	}
	if down <= 0 {
		down = 50
	}
	return up, down
}

// NodeRendersECH reports whether the target's node serialization emits ECH.
func NodeRendersECH(n ir.ProxyNode, target ir.Target, preserve bool) bool {
	if !preserve || !n.TLS.ECH.Enabled {
		return false
	}
	switch target {
	case ir.TargetClash, ir.TargetStash:
		return true
	case ir.TargetSingBox:
		ob, ok := singboxOutbound(n)
		tls, _ := ob["tls"].(jm)
		return ok && tls["ech"] != nil
	case ir.TargetSurge6:
		cfg, ok := n.SurgeECH()
		return ok && cfg != ""
	case ir.TargetQuan, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetMixed:
		return ir.ShareCarriesECH(n)
	}
	return false
}

// isIPLiteral reports whether host is a valid IPv4 or IPv6 literal (with or without brackets).
func isIPLiteral(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if idx := strings.IndexByte(h, '%'); idx != -1 {
		h = h[:idx]
	}
	addr, err := netip.ParseAddr(h)
	return err == nil && addr.IsValid()
}

// stripIPv6Brackets returns host without enclosing '[' and ']'.
func stripIPv6Brackets(host string) string {
	h := strings.TrimSpace(host)
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		return h[1 : len(h)-1]
	}
	return h
}

// formatHostPort joins host and port, adding brackets around bare IPv6 literals.
func formatHostPort(host string, port int) string {
	return net.JoinHostPort(stripIPv6Brackets(host), strconv.Itoa(port))
}

// formatHostForURL receives an unescaped IR host. Encode the IPv6 zone
// separator once for a URL authority, leaving non-URL endpoints unchanged.
func formatHostForURL(host string) string {
	clean := strings.ReplaceAll(stripIPv6Brackets(host), "%", "%25")
	if strings.Contains(clean, ":") {
		return "[" + clean + "]"
	}
	return clean
}

func formatHostPortForURL(host string, port int) string {
	return formatHostForURL(host) + ":" + strconv.Itoa(port)
}

func isRejectTarget(target string) bool {
	switch strings.ToUpper(strings.TrimSpace(target)) {
	case "REJECT", "REJECT-DROP", "REJECT-TINYGIF", "BLOCK":
		return true
	default:
		return false
	}
}

func isDirectTarget(target string) bool {
	switch strings.ToUpper(strings.TrimSpace(target)) {
	case "DIRECT":
		return true
	default:
		return false
	}
}

func resolvePrimaryGroupTag(plan ir.CompiledPlan, fallback string) string {
	if strings.TrimSpace(plan.PrimaryGroup) != "" {
		return plan.PrimaryGroup
	}
	if len(plan.Groups) > 0 && strings.TrimSpace(plan.Groups[0].Name) != "" {
		return plan.Groups[0].Name
	}
	return fallback
}

func providerName(idx int) string {
	return fmt.Sprintf("provider-%d", idx+1)
}

// normalizeDNSServer ensures Type, Host, Port, Path, and IsIP are populated even when
// a caller only supplied Raw or omitted default scheme ports/paths.
func normalizeDNSServer(srv ir.DNSServer) ir.DNSServer {
	out := srv
	out.Type = strings.ToLower(strings.TrimSpace(out.Type))
	out.Host = stripIPv6Brackets(out.Host)

	if out.Host == "" && strings.TrimSpace(out.Raw) != "" {
		raw := ir.NormalizeDNSAuthority(strings.TrimSpace(out.Raw))
		if hashIdx := strings.IndexByte(raw, '#'); hashIdx != -1 {
			frag := strings.ToLower(raw[hashIdx+1:])
			raw = raw[:hashIdx]
			if strings.Contains(frag, "h3=true") && out.Type == "" {
				out.Type = "h3"
			}
		}
		if strings.Contains(raw, "://") {
			if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
				if out.Type == "" {
					switch strings.ToLower(u.Scheme) {
					case "doh", "https":
						out.Type = "https"
					case "h3":
						out.Type = "h3"
					case "tls", "dot":
						out.Type = "tls"
					case "quic", "doq":
						out.Type = "quic"
					case "tcp":
						out.Type = "tcp"
					case "udp":
						out.Type = "udp"
					default:
						out.Type = strings.ToLower(u.Scheme)
					}
				}
				out.Host = stripIPv6Brackets(u.Hostname())
				if p := u.Port(); p != "" && out.Port == 0 {
					if pn, err := strconv.Atoi(p); err == nil {
						out.Port = pn
					}
				}
				if out.Path == "" && u.Path != "" {
					out.Path = u.EscapedPath()
				}
				if out.RawQuery == "" {
					out.RawQuery = u.RawQuery
				}
			}
		} else {
			if h, p, err := net.SplitHostPort(raw); err == nil {
				out.Host = strings.Replace(stripIPv6Brackets(h), "%25", "%", 1)
				if pn, err := strconv.Atoi(p); err == nil && out.Port == 0 {
					out.Port = pn
				}
			} else {
				out.Host = strings.Replace(stripIPv6Brackets(raw), "%25", "%", 1)
			}
			if out.Type == "" {
				out.Type = "udp"
			}
		}
	}

	if out.Type == "" {
		out.Type = "udp"
	}
	if out.Port <= 0 {
		switch out.Type {
		case "https", "h3":
			out.Port = 443
		case "tls", "quic":
			out.Port = 853
		default:
			out.Port = 53
		}
	}
	if (out.Type == "https" || out.Type == "h3") && out.Path == "" {
		out.Path = "/dns-query"
	}
	if out.Path != "" && !strings.HasPrefix(out.Path, "/") {
		out.Path = "/" + out.Path
	}
	out.Host = ir.CanonicalDNSHost(out.Host)
	out.IsIP = isIPLiteral(out.Host)
	return out
}

func isEncryptedDNSType(t string) bool {
	switch strings.ToLower(t) {
	case "https", "h3", "tls", "quic":
		return true
	default:
		return false
	}
}

// formatCleanDNSURI formats a normalized DNSServer into a portable URI/address without client-specific tags.
func formatCleanDNSURI(srv ir.DNSServer) string {
	s := normalizeDNSServer(srv)
	if s.Host == "" {
		return strings.TrimSpace(srv.Raw)
	}
	switch s.Type {
	case "udp":
		if s.Port != 53 {
			return formatHostPortForURL(s.Host, s.Port)
		}
		if strings.Contains(s.Host, "%") {
			return formatHostForURL(s.Host)
		}
		return s.Host
	case "tcp", "tls", "quic":
		if s.Type == "tcp" && s.Port != 53 || s.Type != "tcp" && s.Port != 853 {
			return s.Type + "://" + formatHostPortForURL(s.Host, s.Port)
		}
		return s.Type + "://" + formatHostForURL(s.Host)
	case "https", "h3":
		host := formatHostForURL(s.Host)
		if s.Port != 443 {
			host = formatHostPortForURL(s.Host, s.Port)
		}
		address := s.Type + "://" + host + s.Path
		if s.RawQuery != "" {
			address += "?" + s.RawQuery
		}
		return address
	default:
		if strings.TrimSpace(s.Raw) != "" {
			return strings.TrimSpace(s.Raw)
		}
		return s.Host
	}
}

// UDPWarning reports lost protocol switches shared by Convert and Inspect.
func UDPWarning(n ir.ProxyNode, target ir.Target) string {
	if _, warning := SurgeUDPOption(n, target); warning != "" {
		return warning
	}
	if target == ir.TargetSingBox && n.UDP && n.Mux.Enabled && n.Mux.OnlyTCP {
		return "sing-box 的 multiplex 无法保留 smux.only-tcp，UDP 转发也会使用复用连接"
	}
	if !n.UDP && (n.UDPSet || n.MihomoUDPDefault) {
		switch {
		case target == ir.TargetSingBox && (n.Protocol == ir.ProtoAnyTLS || n.Protocol == ir.ProtoWireGuard):
			return "sing-box 的 " + string(n.Protocol) + " 无法关闭 UDP 转发"
		case ir.IsURIListTarget(target) && n.Protocol != ir.ProtoHTTP:
			return string(target) + " 分享链接无法保留关闭 UDP 转发的设置"
		}
	}
	return ""
}

// Preserve native TCP-only defaults, including INI Snell and Mieru.
func nativeTCPOnly(n *ir.ProxyNode) bool {
	return !n.UDP && (n.UDPSet || n.MihomoUDPDefault || n.Protocol == ir.ProtoSnell || n.Protocol == ir.ProtoMieru)
}
