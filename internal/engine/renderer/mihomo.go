package renderer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

type kvPair struct {
	Key string
	Val any
}

func mihomoHostValues(raw string) []string {
	var values []string
	seen := make(map[string]bool)
	for part := range strings.SplitSeq(raw, ",") {
		value := strings.TrimSpace(part)
		if value != "" && !seen[value] {
			values = append(values, value)
			seen[value] = true
		}
	}
	return values
}

func mihomoDirect(g ir.ProxyGroup, target ir.Target) bool {
	return (target == ir.TargetClash || target == ir.TargetStash) && g.Type == "direct" &&
		g.SingBox != nil && g.SingBox.Invalid == "" && g.SingBox.MihomoLoss == "" && len(g.SingBox.MihomoDirect) > 0
}

func renderMihomoFamily(plan ir.CompiledPlan, opts ir.ConversionOptions, providers *yaml.Node, emitted map[string]bool) ([]byte, error) {
	return renderMihomoFamilyContext(context.Background(), plan, opts, providers, emitted)
}

func renderMihomoFamilyContext(ctx context.Context, plan ir.CompiledPlan, opts ir.ConversionOptions, providers *yaml.Node, emitted map[string]bool) ([]byte, error) {
	target := plan.Target

	proxiesSeq := &yaml.Node{Kind: yaml.SequenceNode}
	for _, node := range plan.Nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := serializeMihomoNode(node, target, opts)
		if err != nil {
			return nil, err
		}
		proxiesSeq.Content = append(proxiesSeq.Content, n)
	}

	root := &yaml.Node{Kind: yaml.MappingNode}

	if opts.NodeListOnly {
		appendYAMLNode(root, "proxies", proxiesSeq)
		return encodeYAMLDocumentContext(ctx, root)
	}

	// An option-bearing direct is a concrete proxy. Keep it out of the
	// subscription node count and default pools while retaining its bound tag.
	for _, g := range plan.Groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if mihomoDirect(g, target) {
			direct := maps.Clone(g.SingBox.MihomoDirect)
			direct["name"], direct["type"] = g.Name, "direct"
			if g.Mihomo.DirectDialer != "" {
				direct["dialer-proxy"] = g.Mihomo.DirectDialer
			}
			proxiesSeq.Content = append(proxiesSeq.Content, anyToYAMLNode(direct))
		}
	}

	// Top-level profile headers
	appendYAMLScalar(root, "mixed-port", 7890)
	appendYAMLScalar(root, "allow-lan", true)
	appendYAMLScalar(root, "mode", "rule")
	appendYAMLScalar(root, "log-level", "info")
	if target == ir.TargetClash {
		appendYAMLScalar(root, "unified-delay", true)
		appendYAMLScalar(root, "tcp-concurrent", true)
	}

	// Hosts preservation (emitted alongside preserved/synthesized source DNS)
	if opts.Preserve && plan.DNS.HasSourceDNS && len(plan.DNS.Hosts) > 0 {
		hosts := make(map[string]any, len(plan.DNS.Hosts))
		for name, raw := range plan.DNS.Hosts {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			values := mihomoHostValues(raw)
			if len(values) == 1 || (target == ir.TargetClashR && len(values) > 0) {
				hosts[name] = values[0]
			} else if len(values) > 1 {
				hosts[name] = values
			}
		}
		if len(hosts) > 0 {
			appendYAMLNode(root, "hosts", anyToYAMLNode(hosts))
		}
	}

	// DNS section
	dnsNode, err := buildMihomoDNSNodeContext(ctx, plan, target, opts)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDNSIncompatible, err)
	}
	appendYAMLNode(root, "dns", dnsNode)

	// Proxies & Proxy-Providers
	if !plan.ProviderMode || len(plan.Nodes) > 0 {
		appendYAMLNode(root, "proxies", proxiesSeq)
	}

	var providerNames []string
	if plan.ProviderMode && len(plan.ProviderURLs) > 0 && target != ir.TargetClashR {
		providersMap := &yaml.Node{Kind: yaml.MappingNode}
		for i, rawURL := range plan.ProviderURLs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			pName := providerName(i)
			providerNames = append(providerNames, pName)
			pNode := buildPairsMappingNode([]kvPair{
				{Key: "type", Val: "http"},
				{Key: "url", Val: rawURL},
				{Key: "interval", Val: 3600},
				{Key: "path", Val: "./providers/" + pName + ".yaml"},
				{Key: "health-check", Val: []kvPair{
					{Key: "enable", Val: true},
					{Key: "url", Val: defaultHealthCheckURL},
					{Key: "interval", Val: 300},
				}},
			})
			appendYAMLNode(providersMap, pName, pNode)
		}
		appendYAMLNode(root, "proxy-providers", providersMap)
	}

	// Proxy-Groups
	groupsSeq, err := buildMihomoGroupsNode(ctx, plan, target, providerNames)
	if err != nil {
		return nil, err
	}
	appendYAMLNode(root, "proxy-groups", groupsSeq)

	if providers != nil && len(providers.Content) > 0 {
		appendYAMLNode(root, "rule-providers", providers)
	}

	// Rules
	rulesSeq, err := buildMihomoRulesNode(ctx, plan, target, emitted)
	if err != nil {
		return nil, err
	}
	appendYAMLNode(root, "rules", rulesSeq)

	return encodeYAMLDocumentContext(ctx, root)
}

// Mihomo requires a proxy resolver pool alongside a nonempty proxy policy.
// Policies without usable entries are removed separately before rendering.
func proxyPolicyNeedsPool(raw map[string]any) bool {
	if hasNonEmptyYAMLList(raw["proxy-server-nameserver"]) {
		return false
	}
	policies, _ := raw["proxy-server-nameserver-policy"].(map[string]any)
	for _, value := range policies {
		if scalar, _ := value.(string); strings.TrimSpace(scalar) != "" || hasNonEmptyYAMLList(value) {
			return true
		}
	}
	return false
}

func hasMihomoDNS(d ir.SemanticDNS, opts ir.ConversionOptions) bool {
	return opts.Preserve && !opts.NodeListOnly && d.HasSourceDNS && (len(d.RawMihomoDNS) > 0 || d.EmptyNameserver)
}

// UsesNativeMihomoDNS is shared by rendering, the omission count and Inspect.
// A settings-only block can rely on the client's own resolver defaults.
func UsesNativeMihomoDNS(plan ir.CompiledPlan, opts ir.ConversionOptions) bool {
	switch effectiveTarget(plan, opts) {
	case ir.TargetClash, ir.TargetStash, ir.TargetClashR:
		return hasMihomoDNS(plan.DNS, opts)
	}
	return false
}

// UnrenderedDNSWarnings describes only the input when no profile was emitted.
func UnrenderedDNSWarnings(plan ir.CompiledPlan, opts ir.ConversionOptions) []string {
	if !plan.DNSPreserved || !hasMihomoDNS(plan.DNS, opts) ||
		(!UsesNativeMihomoDNS(plan, opts) && effectiveTarget(plan, opts) != ir.TargetSingBox) {
		return nil
	}
	var warnings []string
	if enabled, present := plan.DNS.RawMihomoDNS["enable"]; !present {
		warnings = append(warnings, "源未指定 dns.enable")
	} else if !isTruthyYAMLBool(enabled) {
		warnings = append(warnings, "源 dns.enable 为 false")
	}
	if plan.DNS.EmptyNameserver {
		warnings = append(warnings, "源 DNS 包含空的 nameserver 列表")
	}
	return warnings
}

// NativeDNSOverrides reports changes to a source Mihomo DNS block.
func NativeDNSOverrides(plan ir.CompiledPlan, opts ir.ConversionOptions) []string {
	target := effectiveTarget(plan, opts)
	if !plan.DNSPreserved || !hasMihomoDNS(plan.DNS, opts) {
		return nil
	}
	raw := plan.DNS.RawMihomoDNS
	// RawDNS.Enable defaults to false. Both renderers activate the block
	// when omitted. DNSModeWarnings handles explicit opt-out for sing-box.
	const missingEnable = "源未指定 dns.enable，目标配置已启用 DNS"
	enabled, present := raw["enable"]
	if target == ir.TargetSingBox && !present {
		return []string{missingEnable}
	}
	if !UsesNativeMihomoDNS(plan, opts) {
		return nil
	}
	var warnings []string
	if !present {
		warnings = append(warnings, missingEnable)
	} else if !isTruthyYAMLBool(enabled) {
		warnings = append(warnings, "目标配置需要启用 DNS，已将源 dns.enable 改为 true")
	}
	if plan.DNS.EmptyNameserver {
		warnings = append(warnings, "已省略空的 nameserver 列表，使用客户端默认的主解析器")
	}
	if target != ir.TargetClashR && proxyPolicyNeedsPool(raw) {
		warnings = append(warnings, "源 DNS 仅指定代理域名分流策略，目标配置已补充 proxy-server-nameserver 解析池")
	}
	if value, present := raw["prefer-h3"]; target == ir.TargetStash && present && !isExplicitlyFalseYAMLBool(value) {
		warnings = append(warnings, "Stash 配置已省略源 DNS 的 prefer-h3 设置")
	}
	return warnings
}

func buildMihomoDNSNode(plan ir.CompiledPlan, target ir.Target, opts ir.ConversionOptions) (*yaml.Node, error) {
	return buildMihomoDNSNodeContext(context.Background(), plan, target, opts)
}

func buildMihomoDNSNodeContext(ctx context.Context, plan ir.CompiledPlan, target ir.Target, opts ir.ConversionOptions) (*yaml.Node, error) {
	var index map[string]dnsSourceOutbound
	if opts.Preserve && plan.DNS.HasSourceDNS {
		var err error
		index, err = indexDNSOutbounds(ctx, plan, nil)
		if err != nil {
			return nil, err
		}
	}
	ruleKey := "respect-rules"
	if target == ir.TargetStash {
		ruleKey = "follow-rule"
	}
	// 1. Native RawMihomoDNS preservation + boot-deadlock auto-repair
	if UsesNativeMihomoDNS(plan, opts) {
		if target == ir.TargetClashR {
			settings, _ := clashRSettings(plan.DNS)
			for _, pool := range []struct {
				key     string
				servers []ir.DNSServer
			}{{"nameserver", plan.DNS.Nameservers}, {"fallback", plan.DNS.Fallback}, {"default-nameserver", plan.DNS.BootstrapServers}} {
				if len(pool.servers) == 0 {
					continue
				}
				entries, err := collectMihomoDNSListWithIndex(ctx, plan, target, pool.servers, index)
				if err != nil {
					return nil, err
				}
				settings[pool.key] = entries
			}
			return mapToOrderedDNSYAMLNode(settings)
		}
		cloned := deepCloneMap(plan.DNS.RawMihomoDNS)
		if cloned == nil {
			cloned = make(map[string]any)
		}
		processEmptyMihomoPolicies(cloned, true)
		if err := rewriteMihomoDNSReferencesContext(ctx, plan, cloned, index); err != nil {
			return nil, err
		}
		cloned["enable"] = true

		respectRules := isTruthyYAMLBool(cloned["respect-rules"]) || isTruthyYAMLBool(cloned["follow-rule"]) || plan.DNS.RespectRules
		if respectRules && !hasNonEmptyYAMLList(cloned["proxy-server-nameserver"]) {
			cloned["proxy-server-nameserver"] = defaultBootstrapDNSIPs
		} else if proxyPolicyNeedsPool(cloned) {
			// Prefer the existing main resolvers. Never bootstrap proxy names
			// through a pool that could depend on the same proxy.
			pool := cloned["nameserver"]
			if plan.DNS.HasMihomoOptions || !hasNonEmptyYAMLList(pool) {
				pool = defaultBootstrapDNSIPs
			}
			cloned["proxy-server-nameserver"] = pool
		}
		_, hadRespect := cloned["respect-rules"]
		_, hadFollow := cloned["follow-rule"]
		if hadRespect || hadFollow || respectRules {
			delete(cloned, "respect-rules")
			delete(cloned, "follow-rule")
			cloned[ruleKey] = respectRules
		}
		if target == ir.TargetStash {
			delete(cloned, "prefer-h3")
		}
		return mapToOrderedDNSYAMLNode(cloned)
	}

	// 2. Cross-kernel SemanticDNS synthesis (from Surge / sing-box)
	if opts.Preserve && plan.DNS.HasSourceDNS {
		bootstrap := collectMihomoDNSList(plan.DNS.BootstrapServers, target)
		if len(plan.DNS.BootstrapServers) == 0 {
			for _, s := range plan.DNS.DirectServers {
				ns := normalizeDNSServer(s)
				if ns.IsIP && (ns.Type == "udp" || ns.Type == "tcp") {
					bootstrap = append(bootstrap, formatCleanDNSURI(ns))
				}
			}
		}
		if len(bootstrap) == 0 {
			bootstrap = append([]string(nil), defaultBootstrapDNSIPs...)
		}

		directList, err := collectMihomoDNSListWithIndex(ctx, plan, target, plan.DNS.DirectServers, index)
		if err != nil {
			return nil, err
		}
		var remoteList []string
		if plan.DNS.FinalServer == nil {
			remoteList, err = collectMihomoDNSListWithIndex(ctx, plan, target, plan.DNS.RemoteServers, index)
			if err != nil {
				return nil, err
			}
		}

		enhancedMode := strings.TrimSpace(plan.DNS.EnhancedMode)
		if enhancedMode == "" {
			enhancedMode = "fake-ip"
		}

		ipv6 := plan.DNS.IPv6
		switch plan.DNS.Strategy {
		case "ipv4_only":
			ipv6 = false
		case "ipv6_only", "prefer_ipv6", "prefer_ipv4":
			ipv6 = true
		}
		pairs := []kvPair{
			{Key: "enable", Val: true},
			{Key: "ipv6", Val: ipv6},
			{Key: "enhanced-mode", Val: enhancedMode},
		}
		if strings.EqualFold(enhancedMode, "fake-ip") {
			fakeIPFilter := plan.DNS.FakeIPFilter
			if len(fakeIPFilter) == 0 && plan.DNS.RawMihomoDNS == nil {
				fakeIPFilter = []string{"*.lan", "*.local", "+.msftconnecttest.com", "+.msftncsi.com"}
			}
			pairs = append(pairs,
				kvPair{Key: "fake-ip-range", Val: firstStr(plan.DNS.FakeIPRange, "198.18.0.1/16")},
				kvPair{Key: "fake-ip-filter", Val: fakeIPFilter},
			)
		}
		pairs = append(pairs, kvPair{Key: "default-nameserver", Val: bootstrap})

		primaryNS := remoteList
		if plan.DNS.FinalServer != nil {
			primaryNS, err = collectMihomoDNSListWithIndex(ctx, plan, target, []ir.DNSServer{*plan.DNS.FinalServer}, index)
			if err != nil {
				return nil, err
			}
		}
		if len(primaryNS) == 0 {
			primaryNS = directList
		}
		if len(primaryNS) == 0 {
			primaryNS = []string{"https://doh.pub/dns-query", "https://dns.alidns.com/dns-query"}
		}

		if (target == ir.TargetClash || target == ir.TargetStash) && (len(remoteList) > 0 || plan.DNS.FinalServer != nil) {
			proxyServerNS := directList
			if len(proxyServerNS) == 0 {
				proxyServerNS = bootstrap
			}
			pairs = append(pairs,
				kvPair{Key: ruleKey, Val: true},
				kvPair{Key: "proxy-server-nameserver", Val: proxyServerNS},
			)
		}

		pairs = append(pairs, kvPair{Key: "nameserver", Val: primaryNS})

		if target != ir.TargetClashR {
			policyPairs, err := buildMihomoPolicyPairsContext(ctx, plan, target, directList, index)
			if err != nil {
				return nil, err
			}
			if len(policyPairs) > 0 {
				pairs = append(pairs, kvPair{Key: "nameserver-policy", Val: policyPairs})
			}
		}

		return buildPairsMappingNode(pairs), nil
	}

	// 3. Rock-solid anti-DNS-leak default template
	directDoH := []string{"https://doh.pub/dns-query", "https://dns.alidns.com/dns-query"}
	pairs := []kvPair{
		{Key: "enable", Val: true},
		{Key: "ipv6", Val: false},
		{Key: "enhanced-mode", Val: "fake-ip"},
		{Key: "fake-ip-range", Val: "198.18.0.1/16"},
		{Key: "fake-ip-filter", Val: []string{"*.lan", "*.local", "+.msftconnecttest.com", "+.msftncsi.com"}},
		{Key: "default-nameserver", Val: defaultBootstrapDNSIPs},
	}
	if target == ir.TargetClash || target == ir.TargetStash {
		pairs = append(pairs,
			kvPair{Key: ruleKey, Val: true},
			kvPair{Key: "proxy-server-nameserver", Val: defaultBootstrapDNSIPs},
			kvPair{Key: "nameserver", Val: directDoH},
			kvPair{Key: "nameserver-policy", Val: []kvPair{
				{Key: "+.cn", Val: directDoH},
				{Key: "+.local", Val: defaultBootstrapDNSIPs},
			}},
		)
	} else {
		pairs = append(pairs, kvPair{Key: "nameserver", Val: directDoH})
	}
	return buildPairsMappingNode(pairs), nil
}

func buildMihomoPolicyPairs(plan ir.CompiledPlan, target ir.Target, directList []string) ([]kvPair, error) {
	index, err := indexDNSOutbounds(context.Background(), plan, nil)
	if err != nil {
		return nil, err
	}
	return buildMihomoPolicyPairsContext(context.Background(), plan, target, directList, index)
}

func buildMihomoPolicyPairsContext(ctx context.Context, plan ir.CompiledPlan, target ir.Target, directList []string, index map[string]dnsSourceOutbound) ([]kvPair, error) {
	dns := plan.DNS
	var out []kvPair
	seen := make(map[string]bool)

	for _, p := range dns.Policies {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(p.Servers) == 0 {
			continue
		}
		pat := strings.TrimSpace(p.Pattern)
		if pat == "" {
			continue
		}
		var key string
		switch p.MatchType {
		case "domain":
			key = pat
		case "domain_suffix":
			key = "+." + strings.TrimPrefix(pat, ".")
		case "domain_keyword":
			// Counted by DroppedSourceDNSPolicies. Do not broaden to a wildcard.
			continue
		case "geosite":
			key = "geosite:" + pat
		default:
			return nil, fmt.Errorf("Mihomo DNS does not support source %q policy", p.MatchType)
		}
		if seen[key] {
			continue
		}
		srvs, err := collectMihomoDNSListWithIndex(ctx, plan, target, p.Servers, index)
		if err != nil {
			return nil, err
		}
		if len(srvs) == 0 {
			srvs = directList
		}
		if len(srvs) == 0 {
			continue
		}
		seen[key] = true
		out = append(out, kvPair{Key: key, Val: srvs})
	}
	// An explicit final server already defines the source's unmatched behavior.
	// Otherwise retain the default split without replacing source policies.
	if dns.FinalServer == nil && len(directList) > 0 && len(dns.RemoteServers) > 0 {
		for _, key := range []string{"+.cn", "+.local"} {
			if !seen[key] {
				out = append(out, kvPair{Key: key, Val: directList})
			}
		}
	}
	return out, nil
}

func collectMihomoDNSList(servers []ir.DNSServer, target ir.Target) []string {
	var out []string
	seen := make(map[string]bool)
	for _, srv := range servers {
		srv = normalizeDNSServer(srv)
		if !srv.IsIP {
			continue
		}
		u, params := mihomoDNSAddress(srv, target)
		if len(params) > 0 {
			u += "#" + strings.Join(params, "&")
		}
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	return out
}

func serializeMihomoNode(node ir.ProxyNode, target ir.Target, opts ir.ConversionOptions) (*yaml.Node, error) {
	// Proxy labels remain text even when native DNS includes binary scalars.
	if !utf8.ValidString(node.Name) {
		return nil, ErrTextField
	}
	var pairs []kvPair
	added := make(map[string]bool)
	add := func(k string, v any) {
		added[k] = true
		pairs = append(pairs, kvPair{Key: k, Val: v})
	}

	add("name", node.Name)
	add("type", string(node.Protocol))
	if node.Protocol == ir.ProtoWireGuard {
		add("server", ir.WireGuardHost(node.Server))
	} else {
		add("server", stripIPv6Brackets(node.Server))
	}
	if node.Port > 0 {
		add("port", node.Port)
	}

	switch node.Protocol {
	case ir.ProtoSS:
		add("cipher", node.Cipher)
		if node.UDPOverTCPEnabled() {
			add("udp-over-tcp", true)
			add("udp-over-tcp-version", int(node.UDPOverTCPVersion))
		}
		add("password", node.Password)
		if node.Plugin != "" {
			add("plugin", node.Plugin)
			pluginOpts := node.PluginOpts
			for _, val := range pluginOpts {
				if val == nil {
					pluginOpts = maps.Clone(pluginOpts)
					maps.DeleteFunc(pluginOpts, func(_ string, value any) bool { return value == nil })
					break
				}
			}
			if (node.PluginFromSIP003 || node.PluginFromSingBox) && node.Plugin == "obfs" {
				pluginOpts = map[string]any{"mode": node.PluginOpts["mode"], "host": node.ObfsHost()}
			}
			if node.Plugin == "obfs" && node.ObfsHost() == "" {
				if _, exists := pluginOpts["host"]; exists {
					pluginOpts = maps.Clone(pluginOpts)
					delete(pluginOpts, "host")
				}
			}
			if node.PluginFromSIP003 && node.Plugin == "v2ray-plugin" && len(pluginOpts) > 0 {
				pluginOpts = maps.Clone(pluginOpts)
				if _, exists := pluginOpts["host"]; !exists {
					// Standalone v2ray-plugin and Mihomo have different Host defaults.
					pluginOpts["host"] = "cloudfront.com"
				}
				if _, exists := pluginOpts["path"]; !exists {
					pluginOpts["path"] = "/"
				}
				if _, exists := pluginOpts["tls"]; !exists {
					pluginOpts["tls"] = false
				}
				if _, exists := pluginOpts["mux"]; !exists && target == ir.TargetStash {
					pluginOpts["mux"] = true
				}
			}
			if len(pluginOpts) > 0 {
				add("plugin-opts", pluginOpts)
			}
		} else if node.TLS.Camouflage.Kind == "shadow-tls" && target != ir.TargetClashR {
			add("plugin", "shadow-tls")
			stOpts := []kvPair{}
			if node.TLS.Camouflage.Host != "" {
				stOpts = append(stOpts, kvPair{Key: "host", Val: node.TLS.Camouflage.Host})
			} else if node.TLS.SNI != "" {
				stOpts = append(stOpts, kvPair{Key: "host", Val: node.TLS.SNI})
			}
			if node.TLS.Camouflage.Password != "" {
				stOpts = append(stOpts, kvPair{Key: "password", Val: node.TLS.Camouflage.Password})
			}
			if node.TLS.Camouflage.Version > 0 {
				stOpts = append(stOpts, kvPair{Key: "version", Val: node.TLS.Camouflage.Version})
			}
			add("plugin-opts", stOpts)
		}

	case ir.ProtoSSR:
		node.NormalizeMihomoSSR()
		add("cipher", node.Cipher)
		add("password", node.Password)
		if node.SSRProtocol != "" {
			add("protocol", node.SSRProtocol)
		}
		if node.SSRProtocolParam != "" {
			add("protocol-param", node.SSRProtocolParam)
		}
		if node.SSRObfs != "" {
			add("obfs", node.SSRObfs)
		}
		if node.SSRObfsParam != "" {
			add("obfs-param", node.SSRObfsParam)
		}

	case ir.ProtoVMess:
		add("uuid", node.UUID)
		add("alterId", node.AlterID)
		add("cipher", node.VMessSecurity())
		if node.CanonicalPacketEncoding() != "" && target != ir.TargetClashR {
			add("packet-encoding", node.PacketEncoding)
		}
		if node.TLS.Enabled || node.TLS.Reality.Enabled || (opts.Preserve && node.TLS.ECH.Enabled) {
			add("tls", true)
			appendMihomoTLSFields(&pairs, added, node.TLS, "servername", target, target != ir.TargetClashR)
		}
		appendMihomoTransport(&pairs, added, node.Transport, target)

	case ir.ProtoVLESS:
		add("uuid", node.UUID)
		if node.Flow != "" {
			add("flow", ir.CanonicalVisionFlow(node.Flow))
		}
		if node.CanonicalPacketEncoding() != "" {
			add("packet-encoding", node.PacketEncoding)
		}
		tlsOn := node.TLS.Enabled || node.TLS.Reality.Enabled || (opts.Preserve && node.TLS.ECH.Enabled)
		add("tls", tlsOn)
		if tlsOn {
			appendMihomoTLSFields(&pairs, added, node.TLS, "servername", target, true)
		}
		appendMihomoTransport(&pairs, added, node.Transport, target)

	case ir.ProtoTrojan:
		add("password", node.Password)
		appendMihomoTLSFields(&pairs, added, node.TLS, "sni", target, target != ir.TargetClashR)
		appendMihomoTransport(&pairs, added, node.Transport, target)

	case ir.ProtoHysteria2:
		if interval := node.MihomoHopInterval(); interval != nil {
			add("hop-interval", interval)
		}
		if node.Ports != "" {
			add("ports", node.Ports)
		}
		add("password", node.Password)
		if node.UpBandwidth != "" {
			add("up", node.UpBandwidth)
		} else if node.UpMbps > 0 {
			add("up", fmt.Sprintf("%d Mbps", node.UpMbps))
		}
		if node.DownBandwidth != "" {
			add("down", node.DownBandwidth)
		} else if node.DownMbps > 0 {
			add("down", fmt.Sprintf("%d Mbps", node.DownMbps))
		}
		if node.Obfs != "" {
			add("obfs", node.Obfs)
		}
		if node.ObfsPassword != "" {
			add("obfs-password", node.ObfsPassword)
		}
		appendMihomoTLSFields(&pairs, added, node.TLS, "sni", target, false)

	case ir.ProtoHysteria:
		if interval := node.MihomoHopInterval(); interval != nil {
			add("hop-interval", interval)
		}
		if node.Ports != "" {
			add("ports", node.Ports)
		}
		if node.AuthBase64 != "" {
			add("auth", node.AuthBase64)
		} else if auth := firstStr(node.AuthString, node.Password); auth != "" {
			add("auth-str", auth)
		}
		if password := firstStr(node.ObfsPassword, node.Obfs); password != "" {
			add("obfs", password)
		}
		switch node.Transport.Network {
		case "wechat-video", "faketcp":
			add("protocol", node.Transport.Network)
		}
		up, down := hysteriaBandwidth(node)
		add("up", firstStr(node.UpBandwidth, strconv.Itoa(up)))
		add("down", firstStr(node.DownBandwidth, strconv.Itoa(down)))
		if node.ZeroRTTHandshake || node.TFO {
			add("fast-open", true)
		}
		appendMihomoTLSFields(&pairs, added, node.TLS, "sni", target, false)

	case ir.ProtoTUIC:
		if target == ir.TargetStash {
			version := 5
			if node.Token != "" {
				version = 4
			}
			add("version", version)
		}
		if node.UUID != "" {
			add("uuid", node.UUID)
		}
		if node.Password != "" {
			add("password", node.Password)
		}
		if node.Token != "" {
			add("token", node.Token)
		}
		if node.CongestionControl != "" {
			add("congestion-controller", node.CongestionControl)
		}
		if node.UDPRelayMode != "" {
			add("udp-relay-mode", node.UDPRelayMode)
		}
		if node.ZeroRTTHandshake || node.ZeroRTTSet {
			add("reduce-rtt", node.ZeroRTTHandshake)
		}
		if node.Heartbeat != "" {
			heartbeat, ok := ir.TUICHeartbeatMillis(node.Heartbeat)
			if !ok {
				return nil, fmt.Errorf("%w: TUIC heartbeat must be a positive whole number of milliseconds", ErrNodeIncompatible)
			}
			add("heartbeat-interval", heartbeat)
		}
		appendMihomoTLSFields(&pairs, added, node.TLS, "sni", target, false)

	case ir.ProtoAnyTLS:
		add("password", node.Password)
		node.AnyTLSIdle.Emit(target, add)
		// CRITICAL: NEVER emit reality-opts on anytls!
		appendMihomoTLSFields(&pairs, added, node.TLS, "sni", target, false)
		if node.TLS.Camouflage.Kind == "shadow-tls" {
			var stPairs []kvPair
			if node.TLS.Camouflage.Host != "" {
				stPairs = append(stPairs, kvPair{Key: "host", Val: node.TLS.Camouflage.Host})
			}
			if node.TLS.Camouflage.Password != "" {
				stPairs = append(stPairs, kvPair{Key: "password", Val: node.TLS.Camouflage.Password})
			}
			if node.TLS.Camouflage.Version > 0 {
				stPairs = append(stPairs, kvPair{Key: "version", Val: node.TLS.Camouflage.Version})
			}
			if len(stPairs) > 0 {
				add("shadow-tls-opts", stPairs)
			}
		}

	case ir.ProtoWireGuard:
		if node.PrivateKey != "" {
			add("private-key", node.PrivateKey)
		}
		if node.PublicKey != "" {
			add("public-key", node.PublicKey)
		}
		if node.PreSharedKey != "" {
			add("pre-shared-key", node.PreSharedKey)
		}
		var v4, v6 string
		for _, addr := range ir.WireGuardLocalAddresses(node.LocalAddresses, target).Values {
			if strings.Contains(addr, ":") {
				v6 = addr
			} else {
				v4 = addr
			}
		}
		if v4 != "" {
			add("ip", v4)
		}
		if v6 != "" {
			add("ipv6", v6)
		}
		if len(node.Reserved) > 0 {
			res := make([]int, len(node.Reserved))
			for i, b := range node.Reserved {
				res[i] = int(b)
			}
			add("reserved", res)
		}
		if node.MTU > 0 {
			add("mtu", node.MTU)
		}
		if len(node.Peers) == 0 && len(node.FlatAllowedIPs) > 0 {
			add("allowed-ips", node.FlatAllowedIPs)
		}
		if peers := node.MihomoWireGuardPeers(); len(peers) > 0 {
			var peersList [][]kvPair
			for _, p := range peers {
				var pp []kvPair
				if host := ir.WireGuardHost(p.Server); host != "" {
					pp = append(pp, kvPair{Key: "server", Val: host})
				}
				if p.Port > 0 {
					pp = append(pp, kvPair{Key: "port", Val: p.Port})
				}
				if p.PublicKey != "" {
					pp = append(pp, kvPair{Key: "public-key", Val: p.PublicKey})
				}
				if p.PreSharedKey != "" {
					pp = append(pp, kvPair{Key: "pre-shared-key", Val: p.PreSharedKey})
				}
				if len(p.AllowedIPs) > 0 {
					pp = append(pp, kvPair{Key: "allowed-ips", Val: p.AllowedIPs})
				}
				if len(p.Reserved) > 0 {
					r := make([]int, len(p.Reserved))
					for i, b := range p.Reserved {
						r[i] = int(b)
					}
					pp = append(pp, kvPair{Key: "reserved", Val: r})
				}
				peersList = append(peersList, pp)
			}
			add("peers", peersList)
		}

	case ir.ProtoSOCKS5:
		if node.Username != "" {
			add("username", node.Username)
		}
		if node.Password != "" {
			add("password", node.Password)
		}
		if node.TLS.Enabled || (opts.Preserve && node.TLS.ECH.Enabled) {
			add("tls", true)
			appendMihomoTLSFields(&pairs, added, node.TLS, "sni", target, false)
		}

	case ir.ProtoHTTP:
		if node.Username != "" {
			add("username", node.Username)
		}
		if node.Password != "" {
			add("password", node.Password)
		}
		if node.TLS.Enabled || (opts.Preserve && node.TLS.ECH.Enabled) {
			add("tls", true)
			appendMihomoTLSFields(&pairs, added, node.TLS, "sni", target, false)
		}
		if len(node.Transport.Headers) > 0 {
			add("headers", node.Transport.Headers)
		}

	case ir.ProtoSnell:
		// Mihomo defaults to v1. Its v1/v2 protocols reject the generic
		// parser's implicit UDP default. Explicit UDP was checked earlier.
		if node.SnellVersion < 3 && !node.UDPSet {
			node.UDP = false
			node.MihomoUDPDefault = false
		}
		add("psk", node.Password)
		if node.SnellVersion > 0 && !node.SnellDefaultV1 {
			add("version", node.SnellVersion)
		}
		if len(node.PluginOpts) > 0 {
			add("obfs-opts", node.PluginOpts)
		} else if node.Obfs != "" && node.Obfs != "none" {
			obfsPairs := []kvPair{{Key: "mode", Val: node.Obfs}}
			if node.Transport.Host != "" {
				obfsPairs = append(obfsPairs, kvPair{Key: "host", Val: node.Transport.Host})
			}
			add("obfs-opts", obfsPairs)
		}

	case ir.ProtoMieru:
		if node.Ports != "" {
			add("port-range", node.Ports)
		}
		tr := node.MieruTransport
		if tr == "" {
			tr = "TCP"
		}
		add("transport", strings.ToUpper(tr))
		if node.MieruTrafficPattern != "" {
			add("traffic-pattern", node.MieruTrafficPattern)
		}
		if node.MieruHandshakeMode != "" {
			add("handshake-mode", node.MieruHandshakeMode)
		}
		if node.Username != "" {
			add("username", node.Username)
		}
		if node.Password != "" {
			add("password", node.Password)
		}
		if node.Multiplexing != "" {
			add("multiplexing", node.Multiplexing)
		}
	}

	// Common flags & ECH
	omitUDP := node.MihomoUDPDefault && !node.UDPSet && (target == ir.TargetClash || target == ir.TargetStash)
	if !omitUDP && (node.UDP || nativeTCPOnly(&node)) {
		add("udp", node.UDP)
	}
	if node.TFO || node.TFOSet {
		add("tfo", node.TFO)
	}
	if (node.MPTCP || node.MPTCPSet) && ir.MihomoOptionSupported(target, node.Protocol, "mptcp") {
		add("mptcp", node.MPTCP)
	}
	if node.IPVersion != "" && ir.MihomoOptionSupported(target, node.Protocol, "ip-version") {
		add("ip-version", node.IPVersion)
	}
	if node.DialerProxy != "" && (ir.SupportsDialerProxy(target) || target == ir.TargetStash) {
		add("dialer-proxy", node.DialerProxy)
	}

	if opts.Preserve && node.TLS.ECH.Enabled && target != ir.TargetClashR {
		echPairs := []kvPair{{Key: "enable", Val: true}}
		if cfg := node.TLS.ECH.ToBase64(); cfg != "" {
			echPairs = append(echPairs, kvPair{Key: "config", Val: cfg})
		}
		if qsn := strings.TrimSpace(node.TLS.ECH.QueryServerName); qsn != "" {
			echPairs = append(echPairs, kvPair{Key: "query-server-name", Val: qsn})
		}
		add("ech-opts", echPairs)
	}

	if node.Mux.Enabled && ir.MihomoOptionSupported(target, node.Protocol, "smux") {
		muxPairs := []kvPair{{Key: "enabled", Val: true}}
		if node.Mux.Protocol != "" {
			muxPairs = append(muxPairs, kvPair{Key: "protocol", Val: node.Mux.Protocol})
		}
		if node.Mux.MaxConnections > 0 {
			muxPairs = append(muxPairs, kvPair{Key: "max-connections", Val: node.Mux.MaxConnections})
		}
		if node.Mux.MinStreams > 0 {
			muxPairs = append(muxPairs, kvPair{Key: "min-streams", Val: node.Mux.MinStreams})
		}
		if node.Mux.MaxStreams > 0 {
			muxPairs = append(muxPairs, kvPair{Key: "max-streams", Val: node.Mux.MaxStreams})
		}
		// A full smux wrapper advertises UDP even on TCP-only adapters.
		if node.Mux.OnlyTCP || opts.UDP != nil && !*opts.UDP {
			muxPairs = append(muxPairs, kvPair{Key: "only-tcp", Val: true})
		}
		if node.Mux.Padding {
			muxPairs = append(muxPairs, kvPair{Key: "padding", Val: true})
		}
		add("smux", muxPairs)
	}

	// Preserve non-conflicting ExtraMihomo keys on Mihomo/Stash round-trips
	if len(node.ExtraMihomo) > 0 && target != ir.TargetClashR {
		extraKeys := make([]string, 0, len(node.ExtraMihomo))
		for k := range node.ExtraMihomo {
			if added[k] {
				continue
			}
			if !opts.Preserve && k == "ech-opts" {
				continue
			}
			if !ir.MihomoOptionSupported(target, node.Protocol, k) {
				continue
			}
			extraKeys = append(extraKeys, k)
		}
		sort.Strings(extraKeys)
		for _, k := range extraKeys {
			add(k, node.ExtraMihomo[k])
		}
	}

	// Final safety filter enforcing Stash & AnyTLS invariants
	filtered := make([]kvPair, 0, len(pairs))
	for _, p := range pairs {
		if target != ir.TargetClashR && !ir.MihomoOptionSupported(target, node.Protocol, p.Key) {
			continue
		}
		filtered = append(filtered, p)
	}

	return buildPairsMappingNode(filtered), nil
}

func appendMihomoTLSFields(pairs *[]kvPair, added map[string]bool, tlsCfg ir.TLSConfig, sniKey string, target ir.Target, allowReality bool) {
	add := func(k string, v any) {
		added[k] = true
		*pairs = append(*pairs, kvPair{Key: k, Val: v})
	}

	if tlsCfg.SNI != "" {
		add(sniKey, tlsCfg.SNI)
	}
	if len(tlsCfg.ALPN) > 0 {
		add("alpn", tlsCfg.ALPN)
	}
	if tlsCfg.SkipCertVerifySet {
		add("skip-cert-verify", tlsCfg.SkipCertVerify)
	} else if tlsCfg.SkipCertVerify {
		add("skip-cert-verify", true)
	}
	if target != ir.TargetClashR {
		if allowReality && tlsCfg.Reality.Enabled {
			tlsCfg.ClientFingerprint = firstStr(tlsCfg.ClientFingerprint, "chrome")
		}
		if tlsCfg.ClientFingerprint != "" {
			add("client-fingerprint", tlsCfg.ClientFingerprint)
		}
		if tlsCfg.CertFingerprintSHA256 != "" {
			key := "fingerprint"
			if target == ir.TargetStash {
				key = "server-cert-fingerprint"
			}
			add(key, tlsCfg.CertFingerprintSHA256)
		}
	}
	if allowReality && tlsCfg.Reality.Enabled && target != ir.TargetClashR {
		rPairs := []kvPair{}
		if tlsCfg.Reality.PublicKey != "" {
			rPairs = append(rPairs, kvPair{Key: "public-key", Val: tlsCfg.Reality.PublicKey})
		}
		if tlsCfg.Reality.ShortID != "" {
			rPairs = append(rPairs, kvPair{Key: "short-id", Val: tlsCfg.Reality.ShortID})
		}
		if tlsCfg.Reality.SpiderX != "" && target == ir.TargetClash {
			rPairs = append(rPairs, kvPair{Key: "spider-x", Val: tlsCfg.Reality.SpiderX})
		}
		if len(rPairs) > 0 {
			add("reality-opts", rPairs)
		}
	}
}

func appendMihomoTransport(pairs *[]kvPair, added map[string]bool, tr ir.TransportConfig, target ir.Target) {
	netType := strings.ToLower(strings.TrimSpace(tr.Network))
	if netType == "" || netType == "tcp" {
		return
	}
	add := func(k string, v any) {
		added[k] = true
		*pairs = append(*pairs, kvPair{Key: k, Val: v})
	}

	switch netType {
	case "ws", "httpupgrade":
		add("network", "ws")
		var wsPairs []kvPair
		if path := tr.URLPath(); path != "" {
			wsPairs = append(wsPairs, kvPair{Key: "path", Val: path})
		}
		if headers := transportHeaders(tr.Headers, tr.Host); len(headers) > 0 {
			wsPairs = append(wsPairs, kvPair{Key: "headers", Val: headers})
		}
		if tr.MaxEarlyData > 0 {
			wsPairs = append(wsPairs, kvPair{Key: "max-early-data", Val: int64(tr.MaxEarlyData)})
		}
		if tr.EarlyDataHeaderName != "" {
			wsPairs = append(wsPairs, kvPair{Key: "early-data-header-name", Val: tr.EarlyDataHeaderName})
		}
		if netType == "httpupgrade" && target != ir.TargetClashR {
			wsPairs = append(wsPairs, kvPair{Key: "v2ray-http-upgrade", Val: true})
		}
		if tr.V2RayHTTPUpgradeFastOpen && target == ir.TargetClash {
			wsPairs = append(wsPairs, kvPair{Key: "v2ray-http-upgrade-fast-open", Val: true})
		}
		if len(wsPairs) > 0 {
			add("ws-opts", wsPairs)
		}

	case "grpc":
		if target == ir.TargetClashR {
			return
		}
		add("network", "grpc")
		if tr.ServiceName != "" {
			add("grpc-opts", []kvPair{{Key: "grpc-service-name", Val: tr.ServiceName}})
		} else if tr.Path != "" {
			add("grpc-opts", []kvPair{{Key: "grpc-service-name", Val: strings.TrimPrefix(tr.Path, "/")}})
		}

	case "h2":
		add("network", "h2")
		var h2Pairs []kvPair
		if hosts := transportHosts(tr.Host); len(hosts) > 0 {
			h2Pairs = append(h2Pairs, kvPair{Key: "host", Val: hosts})
		}
		if tr.Path != "" {
			h2Pairs = append(h2Pairs, kvPair{Key: "path", Val: tr.Path})
		}
		if len(h2Pairs) > 0 {
			add("h2-opts", h2Pairs)
		}

	case "http":
		add("network", "http")
		var httpPairs []kvPair
		if tr.HTTPMethod != "" {
			httpPairs = append(httpPairs, kvPair{Key: "method", Val: tr.HTTPMethod})
		}
		paths := tr.HTTPPaths
		if len(paths) == 0 && tr.Path != "" {
			paths = []string{tr.Path}
		}
		if len(paths) > 0 {
			httpPairs = append(httpPairs, kvPair{Key: "path", Val: paths})
		}
		headers := make(map[string][]string, len(tr.Headers)+1)
		for k, v := range tr.Headers {
			headers[k] = []string{v}
		}
		maps.Copy(headers, tr.HTTPHeaders)
		for key, values := range headers {
			if key != "Host" && strings.EqualFold(key, "Host") {
				if len(headers["Host"]) == 0 {
					headers["Host"] = values
				}
				delete(headers, key)
			}
		}
		if hosts := transportHosts(tr.Host); len(hosts) > 0 && len(headers["Host"]) == 0 {
			headers["Host"] = hosts
		}
		if len(headers) > 0 {
			httpPairs = append(httpPairs, kvPair{Key: "headers", Val: headers})
		}
		if len(httpPairs) > 0 {
			add("http-opts", httpPairs)
		}

	case "xhttp":
		if target != ir.TargetClash {
			// Strip Mihomo-only experimental xhttp-opts on Stash / ClashR
			return
		}
		add("network", "xhttp")
		var xPairs []kvPair
		if tr.Path != "" {
			xPairs = append(xPairs, kvPair{Key: "path", Val: tr.Path})
		}
		if tr.Host != "" {
			xPairs = append(xPairs, kvPair{Key: "host", Val: tr.Host})
		}
		if tr.XHTTPMode != "" {
			xPairs = append(xPairs, kvPair{Key: "mode", Val: tr.XHTTPMode})
		}
		if len(tr.Headers) > 0 {
			xPairs = append(xPairs, kvPair{Key: "headers", Val: tr.Headers})
		}
		if len(tr.XHTTPExtra) > 0 {
			xPairs = append(xPairs, kvPair{Key: "extra", Val: tr.XHTTPExtra})
		}
		if len(xPairs) > 0 {
			add("xhttp-opts", xPairs)
		}
	}
}

func buildMihomoGroupsNode(ctx context.Context, plan ir.CompiledPlan, target ir.Target, providerNames []string) (*yaml.Node, error) {
	groups := plan.Groups
	if len(groups) == 0 {
		var names []string
		for _, n := range plan.Nodes {
			names = append(names, n.Name)
		}
		names = append(names, "DIRECT")
		groups = []ir.ProxyGroup{{
			Name:        resolvePrimaryGroupTag(plan, "PROXY"),
			Type:        "select",
			Proxies:     names,
			UseProvider: plan.ProviderMode,
		}}
	}

	groupNames := make(map[string]bool, len(groups))
	for _, g := range groups {
		groupNames[g.Name] = true
	}
	nodeNames := make(map[string]bool, len(plan.Nodes))
	for _, n := range plan.Nodes {
		nodeNames[n.Name] = true
	}

	// Membership can list the same 10,000 names across hundreds of
	// groups. A scalar is immutable during encoding, so share known names.
	memberScalars := make(map[string]*yaml.Node, len(nodeNames)+len(groupNames))
	seq := &yaml.Node{Kind: yaml.SequenceNode}
	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if mihomoDirect(g, target) {
			continue
		}
		gType := g.Type
		if gType == "" {
			gType = "select"
		}
		pairs := []kvPair{
			{Key: "name", Val: g.Name},
			{Key: "type", Val: gType},
		}

		proxies := &yaml.Node{Kind: yaml.SequenceNode, Content: make([]*yaml.Node, 0, len(g.Proxies))}
		for _, p := range g.Proxies {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			p = normalizeMihomoPolicy(p, target)
			known := groupNames[p] || isBuiltinMihomoPolicy(p) || nodeNames[p]
			if len(providerNames) > 0 && len(plan.Nodes) == 0 && !known {
				continue
			}
			scalar := memberScalars[p]
			if scalar == nil {
				scalar = stringYAMLNode(p)
				if known {
					memberScalars[p] = scalar
				}
			}
			proxies.Content = append(proxies.Content, scalar)
		}

		o := g.Mihomo
		if g.Default != "" {
			pairs = append(pairs, kvPair{Key: "default-selected", Val: g.Default})
		}
		if o.HashKey != "" {
			pairs = append(pairs, kvPair{Key: "hash-key", Val: o.HashKey})
		}
		if o.ExcludeFilter != "" {
			pairs = append(pairs, kvPair{Key: "exclude-filter", Val: o.ExcludeFilter})
		}
		if o.ExcludeType != "" {
			pairs = append(pairs, kvPair{Key: "exclude-type", Val: o.ExcludeType})
		}
		if o.EmptyFallback != "" {
			pairs = append(pairs, kvPair{Key: "empty-fallback", Val: o.EmptyFallback})
		}
		if o.DisableUDP != nil {
			pairs = append(pairs, kvPair{Key: "disable-udp", Val: *o.DisableUDP})
		}
		if o.ExpectedStatus != nil {
			pairs = append(pairs, kvPair{Key: "expected-status", Val: *o.ExpectedStatus})
		}
		if o.MaxFailedTimes != nil {
			pairs = append(pairs, kvPair{Key: "max-failed-times", Val: *o.MaxFailedTimes})
		}
		if o.TFO != nil {
			pairs = append(pairs, kvPair{Key: "tfo", Val: *o.TFO})
		}
		if o.MPTCP != nil {
			pairs = append(pairs, kvPair{Key: "mptcp", Val: *o.MPTCP})
		}
		if o.Interface != nil {
			pairs = append(pairs, kvPair{Key: "interface-name", Val: *o.Interface})
		}
		if o.RoutingMark != nil {
			pairs = append(pairs, kvPair{Key: "routing-mark", Val: *o.RoutingMark})
		}
		if o.Hidden != nil {
			pairs = append(pairs, kvPair{Key: "hidden", Val: *o.Hidden})
		}
		if o.Icon != nil {
			pairs = append(pairs, kvPair{Key: "icon", Val: *o.Icon})
		}
		wireProviders := len(providerNames) > 0 && g.UseProvider
		if len(proxies.Content) == 0 && !wireProviders {
			proxies.Content = append(proxies.Content, stringYAMLNode("REJECT"))
		}
		if len(proxies.Content) > 0 {
			pairs = append(pairs, kvPair{Key: "proxies", Val: proxies})
		}
		if wireProviders {
			pairs = append(pairs, kvPair{Key: "use", Val: providerNames})
		}

		if gType == "select" {
			if g.URL != "" {
				pairs = append(pairs, kvPair{Key: "url", Val: g.URL})
			}
			if g.Interval != 0 {
				pairs = append(pairs, kvPair{Key: "interval", Val: g.Interval})
			}
		}
		if gType == "url-test" || gType == "fallback" || gType == "load-balance" {
			u := g.URL
			if u == "" {
				u = defaultHealthCheckURL
			}
			interval := g.Interval
			if interval == 0 {
				interval = 300
			}
			pairs = append(pairs,
				kvPair{Key: "url", Val: u},
				kvPair{Key: "interval", Val: interval},
			)
			if g.Tolerance > 0 && gType == "url-test" {
				pairs = append(pairs, kvPair{Key: "tolerance", Val: g.Tolerance})
			}
			if g.Strategy != "" && gType == "load-balance" {
				pairs = append(pairs, kvPair{Key: "strategy", Val: g.Strategy})
			}
		}
		if g.Timeout != 0 && target != ir.TargetClashR {
			pairs = append(pairs, kvPair{Key: "timeout", Val: g.Timeout})
		}
		if (g.LazySet || g.Lazy) && target != ir.TargetClashR {
			pairs = append(pairs, kvPair{Key: "lazy", Val: g.Lazy})
		}

		seq.Content = append(seq.Content, buildPairsMappingNode(pairs))
	}
	return seq, nil
}

func normalizeMihomoPolicy(name string, target ir.Target) string {
	switch name {
	case "REJECT-TINYGIF", "BLOCK":
		return "REJECT"
	case "REJECT-DROP":
		if target == ir.TargetClashR {
			return "REJECT"
		}
	case "PASS", "PASS-RULE", "COMPATIBLE":
		if target == ir.TargetClashR {
			return "DIRECT"
		}
	}
	return name
}

func isBuiltinMihomoPolicy(name string) bool {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE":
		return true
	default:
		return false
	}
}

func buildMihomoRuleProvidersNode(sets []ir.RemoteRuleSet, target ir.Target) (*yaml.Node, map[string]bool, map[string]bool) {
	domains := make(map[string]bool)
	rpMap := &yaml.Node{Kind: yaml.MappingNode}
	emitted := make(map[string]bool, len(sets))
	for _, rs := range sets {
		if rs.Tag == "" || emitted[rs.Tag] {
			continue
		}
		providerURL := firstStr(rs.MihomoURL, rs.SurgeURL)
		if target == ir.TargetStash && rs.SurgeURL != "" {
			providerURL = rs.SurgeURL
		}
		if providerURL == "" {
			continue
		}
		behavior := firstStr(rs.Behavior, "classical")
		// A query or fragment belongs to the download URL, not its file extension.
		base := providerURL
		if i := strings.IndexAny(base, "?#"); i >= 0 {
			base = base[:i]
		}
		suffix := strings.ToLower(path.Ext(base))
		if target == ir.TargetStash && rs.SurgeURL != "" && suffix != ".yaml" && suffix != ".yml" {
			behavior = "classical"
		}
		format, ext := "yaml", ".yaml"
		switch suffix {
		case ".list", ".txt":
			format, ext = "text", suffix
		case ".mrs":
			if target == ir.TargetClash {
				format, ext = "mrs", ".mrs"
			} else {
				// Stash uses the equivalent YAML rules instead of Mihomo binaries.
				providerURL = base[:len(base)-len(suffix)] + ".yaml" + providerURL[len(base):]
			}
		}

		entry := buildPairsMappingNode([]kvPair{
			{Key: "type", Val: "http"},
			{Key: "behavior", Val: behavior},
			{Key: "format", Val: format},
			{Key: "url", Val: providerURL},
			{Key: "path", Val: "./ruleset/" + rs.Tag + ext},
			{Key: "interval", Val: 86400},
		})
		appendYAMLNode(rpMap, rs.Tag, entry)
		emitted[rs.Tag] = true
		domains[rs.Tag] = behavior == "domain" || behavior == "classical"
	}
	return rpMap, emitted, domains
}

func buildMihomoRulesNode(ctx context.Context, plan ir.CompiledPlan, target ir.Target, emitted map[string]bool) (*yaml.Node, error) {
	seq := &yaml.Node{Kind: yaml.SequenceNode}
	primary := normalizeMihomoPolicy(resolvePrimaryGroupTag(plan, "PROXY"), target)
	validTarget := func(name string) bool {
		return !strings.Contains(name, ",") && !strings.ContainsFunc(name, ir.InvalidTextRune)
	}

	existingRuleSets := make(map[string]bool)
	for _, r := range plan.Rules {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.EqualFold(strings.TrimSpace(r.Type), "RULE-SET") {
			existingRuleSets[r.Payload] = true
		}
	}

	if target != ir.TargetClashR {
		for _, rs := range plan.RemoteRuleSets {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !emitted[rs.Tag] || existingRuleSets[rs.Tag] {
				continue
			}
			rsTarget := normalizeMihomoPolicy(rs.Target, target)
			if rsTarget == "" {
				rsTarget = primary
			}
			if !validTarget(rsTarget) {
				return nil, fmt.Errorf("%w: Mihomo rule-set target contains a field separator", ErrRuleIncompatible)
			}
			line := fmt.Sprintf("RULE-SET,%s,%s", rs.Tag, rsTarget)
			if rs.Behavior == "ipcidr" {
				line += ",no-resolve"
			}
			seq.Content = append(seq.Content, stringYAMLNode(line))
		}
	}

	hasMatch := false
	for _, r := range plan.Rules {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rType := strings.ToUpper(strings.TrimSpace(r.Type))
		if rType == "" {
			continue
		}
		if (rType == "RULE-SET" && !emitted[r.Payload]) || (target == ir.TargetClashR && rType == "PROCESS-NAME") {
			continue
		}
		rTarget := normalizeMihomoPolicy(r.Target, target)
		if rTarget == "" {
			rTarget = primary
		}
		if !validTarget(rTarget) {
			return nil, fmt.Errorf("%w: Mihomo rule target contains a field separator", ErrRuleIncompatible)
		}
		var line string
		switch rType {
		case "MATCH", "FINAL":
			hasMatch = true
			line = "MATCH," + rTarget
		case "IP-CIDR", "IP-CIDR6", "GEOIP", "RULE-SET":
			if r.NoResolve {
				line = fmt.Sprintf("%s,%s,%s,no-resolve", rType, r.Payload, rTarget)
			} else {
				line = fmt.Sprintf("%s,%s,%s", rType, r.Payload, rTarget)
			}
		default:
			line = fmt.Sprintf("%s,%s,%s", rType, r.Payload, rTarget)
		}
		seq.Content = append(seq.Content, stringYAMLNode(line))
	}

	if !hasMatch {
		if !validTarget(primary) {
			return nil, fmt.Errorf("%w: Mihomo default rule target contains a field separator", ErrRuleIncompatible)
		}
		seq.Content = append(seq.Content, stringYAMLNode("MATCH,"+primary))
	}
	return seq, nil
}

// YAML construction helpers

func encodeYAMLDocument(root *yaml.Node) ([]byte, error) {
	return encodeYAMLDocumentContext(context.Background(), root)
}
func encodeYAMLDocumentContext(ctx context.Context, root *yaml.Node) ([]byte, error) {
	if largeYAML(root) {
		return encodeLargeYAML(ctx, root)
	}
	buf := renderWriter{ctx: ctx}
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		if buf.err != nil {
			return nil, buf.err
		}
		return nil, fmt.Errorf("%w: encode yaml: %w", ErrTextField, err)
	}
	if err := enc.Close(); err != nil {
		if buf.err != nil {
			return nil, buf.err
		}
		return nil, fmt.Errorf("%w: close yaml encoder: %w", ErrTextField, err)
	}
	return buf.result()
}

func appendYAMLNode(mapping *yaml.Node, key string, val *yaml.Node) {
	mapping.Content = append(mapping.Content,
		stringYAMLNode(key),
		val,
	)
}

func stringYAMLNode(value string) *yaml.Node {
	if !utf8.ValidString(value) {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!binary", Value: base64.StdEncoding.EncodeToString([]byte(value))}
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func appendYAMLScalar(mapping *yaml.Node, key string, val any) {
	appendYAMLNode(mapping, key, anyToYAMLNode(val))
}

func buildPairsMappingNode(pairs []kvPair) *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode}
	for _, p := range pairs {
		appendYAMLNode(m, p.Key, anyToYAMLNode(p.Val))
	}
	return m
}

func buildSortedStringMapNode(m map[string]string) *yaml.Node {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	node := &yaml.Node{Kind: yaml.MappingNode}
	for _, k := range keys {
		appendYAMLScalar(node, k, m[k])
	}
	return node
}

func anyToYAMLNode(v any) *yaml.Node {
	switch val := v.(type) {
	case *yaml.Node:
		return val
	case []kvPair:
		return buildPairsMappingNode(val)
	case [][]kvPair:
		seq := &yaml.Node{Kind: yaml.SequenceNode}
		for _, item := range val {
			seq.Content = append(seq.Content, buildPairsMappingNode(item))
		}
		return seq
	case nil:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	case float64:
		return floatYAMLNode(val, 64)
	case float32:
		return floatYAMLNode(float64(val), 32)
	case uint64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatUint(val, 10)}
	case uint:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatUint(uint64(val), 10)}
	case uint32:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatUint(uint64(val), 10)}
	case int32:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(int64(val), 10)}
	case json.Number:
		if _, err := strconv.ParseInt(string(val), 10, 64); err == nil {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: string(val)}
		}
		if _, err := strconv.ParseUint(string(val), 10, 64); err == nil {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: string(val)}
		}
		if f, err := val.Float64(); err == nil {
			return floatYAMLNode(f, 64)
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: string(val)}
	case time.Time:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!timestamp", Value: val.Format(time.RFC3339Nano)}
	case string:
		return stringYAMLNode(val)
	case bool:
		if val {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"}
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"}
	case int:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(val)}
	case int64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(val, 10)}
	case []string:
		seq := &yaml.Node{Kind: yaml.SequenceNode}
		for _, s := range val {
			seq.Content = append(seq.Content, stringYAMLNode(s))
		}
		return seq
	case []int:
		seq := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, n := range val {
			seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(n)})
		}
		return seq
	case map[string]string:
		return buildSortedStringMapNode(val)
	case map[string][]string:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		node := &yaml.Node{Kind: yaml.MappingNode}
		for _, k := range keys {
			appendYAMLNode(node, k, anyToYAMLNode(val[k]))
		}
		return node
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		node := &yaml.Node{Kind: yaml.MappingNode, Content: make([]*yaml.Node, 0, 2*len(val))}
		for _, k := range keys {
			appendYAMLNode(node, k, anyToYAMLNode(val[k]))
		}
		return node
	case []any:
		seq := &yaml.Node{Kind: yaml.SequenceNode, Content: make([]*yaml.Node, 0, len(val))}
		for _, elem := range val {
			seq.Content = append(seq.Content, anyToYAMLNode(elem))
		}
		return seq
	default:
		var n yaml.Node
		if err := n.Encode(v); err == nil {
			return &n
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: fmt.Sprint(v)}
	}
}

func mapToOrderedDNSYAMLNode(m map[string]any) (*yaml.Node, error) {
	preferredOrder := []string{
		"enable",
		"listen",
		"ipv6",
		"prefer-h3",
		"respect-rules",
		"follow-rule",
		"use-hosts",
		"use-system-hosts",
		"enhanced-mode",
		"fake-ip-range",
		"fake-ip-filter-mode",
		"fake-ip-filter",
		"default-nameserver",
		"proxy-server-nameserver",
		"direct-nameserver",
		"nameserver",
		"fallback",
		"fallback-filter",
		"nameserver-policy",
	}

	seen := make(map[string]bool, len(m))
	node := &yaml.Node{Kind: yaml.MappingNode}
	for _, k := range preferredOrder {
		if v, ok := m[k]; ok {
			seen[k] = true
			appendYAMLNode(node, k, anyToYAMLNode(v))
		}
	}
	var rest []string
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		appendYAMLNode(node, k, anyToYAMLNode(m[k]))
	}
	return node, nil
}

func deepCloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = deepCloneAny(v)
	}
	return dst
}

func deepCloneAny(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return deepCloneMap(val)
	case []any:
		cp := make([]any, len(val))
		for i, elem := range val {
			cp[i] = deepCloneAny(elem)
		}
		return cp
	case []string:
		cp := make([]string, len(val))
		copy(cp, val)
		return cp
	default:
		return val
	}
}

func cloneStringMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func transportHosts(raw string) []string {
	if strings.Count(raw, ",") >= ir.MaxNodeHTTPPaths {
		return nil
	}
	var hosts []string
	for host := range strings.SplitSeq(raw, ",") {
		if host = strings.TrimSpace(host); host != "" {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func transportHeaders(src map[string]string, host string) map[string]string {
	headers := cloneStringMap(src)
	if host != "" {
		for key := range headers {
			if strings.EqualFold(key, "host") {
				delete(headers, key)
			}
		}
		headers["Host"] = host
	}
	return headers
}

func isTruthyYAMLBool(v any) bool {
	switch val := v.(type) {
	case bool:
		return val
	case string:
		// Untyped YAML maps retain YAML 1.1 boolean aliases as strings.
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "true", "yes", "y", "on":
			return true
		}
	}
	return false
}

// Only a known disabled value can be dropped without reporting an override.
func isExplicitlyFalseYAMLBool(v any) bool {
	switch val := v.(type) {
	case bool:
		return !val
	case int:
		return val == 0
	case string:
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "false", "no", "n", "off", "0":
			return true
		}
	}
	return false
}

// processEmptyMihomoPolicies counts empty policy values and optionally removes
// them from a cloned native DNS map, leaving all other native values intact.
func processEmptyMihomoPolicies(d map[string]any, remove bool) int {
	count := 0
	for _, key := range []string{"nameserver-policy", "proxy-server-nameserver-policy"} {
		pol, ok := d[key].(map[string]any)
		if !ok {
			continue
		}
		for pattern, value := range pol {
			empty := false
			switch v := value.(type) {
			case string:
				empty = strings.TrimSpace(v) == ""
			case []any, []string:
				empty = !hasNonEmptyYAMLList(v)
			}
			if empty {
				count++
				if remove {
					delete(pol, pattern)
				}
			}
		}
		if remove && len(pol) == 0 {
			delete(d, key)
		}
	}
	return count
}

func hasNonEmptyYAMLList(v any) bool {
	if v == nil {
		return false
	}
	switch val := v.(type) {
	case []string:
		for _, s := range val {
			if strings.TrimSpace(s) != "" {
				return true
			}
		}
		return false
	case []any:
		for _, elem := range val {
			if strings.TrimSpace(fmt.Sprint(elem)) != "" {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func floatYAMLNode(v float64, bits int) *yaml.Node {
	value := strconv.FormatFloat(v, 'g', -1, bits)
	switch {
	case math.IsNaN(v):
		value = ".nan"
	case math.IsInf(v, 1):
		value = ".inf"
	case math.IsInf(v, -1):
		value = "-.inf"
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: value}
}
