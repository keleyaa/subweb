// Package engine orchestrates fetch → parse → filter → compile → render.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/keleyaa/subweb/internal/config"
	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/pipeline"
	"github.com/keleyaa/subweb/internal/engine/regexbudget"
	"github.com/keleyaa/subweb/internal/engine/renderer"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
	"github.com/keleyaa/subweb/internal/netguard"
)

// Error is a client-safe conversion error mapped to an HTTP status.
type Error struct {
	Status int
	Code   string
	Detail string
}

func (e Error) Error() string { return e.Code + ": " + e.Detail }

// Restrict public errors to short identifiers, never entire resolver URLs.
var publicDNSFragment = regexp.MustCompile(`^[[:alnum:]_.-]{1,48}$`)

// MaxSources bounds the number of subscription sources in one conversion.
const MaxSources = 10

// Limit all parsed sources before merge and pipeline copies are allocated.
const maxCombinedNodes = 10000

const DefaultConversionTimeout = 30 * time.Second

// Fetcher abstracts remote fetching.
type Fetcher interface {
	Fetch(ctx context.Context, rawURL, userAgent string) (netguard.FetchResult, error)
}

type ruleCompiler interface {
	CompileWithSources(context.Context, ir.ConversionOptions, []ir.ProxyNode, []ir.ProxyNode) (ruleset.Result, error)
}

// Engine is the top-level conversion coordinator.
type Engine struct {
	fetcher Fetcher
	rules   ruleCompiler
	timeout time.Duration
}

func New(f Fetcher, rc *ruleset.Compiler) *Engine {
	return NewWithTimeout(f, rc, DefaultConversionTimeout)
}

// NewWithTimeout limits the whole conversion, including rules and rendering.
func NewWithTimeout(f Fetcher, rc *ruleset.Compiler, timeout time.Duration) *Engine {
	return &Engine{fetcher: f, rules: rc, timeout: timeout}
}

// Output is a rendered subscription with forwardable upstream metadata.
type Output struct {
	DNSGroupApproximated bool
	DNSPoolApproximated  bool
	Body                 []byte
	ContentType          string
	Meta                 ir.SourceMeta
}

// UserAgentFor returns the User-Agent that makes airports emit the richest native config.
func UserAgentFor(t ir.Target) string {
	switch t {
	case ir.TargetSingBox:
		return netguard.UASingBox
	case ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard:
		return netguard.UASurge
	case ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetMixed, ir.TargetQuanX, ir.TargetQuan, ir.TargetLoon:
		return netguard.UAShadowrocket
	}
	return netguard.UAMihomo
}

// ValidateOptions checks structural constraints without fetching subscription sources.
func ValidateOptions(opts ir.ConversionOptions) error {
	if len(opts.SourceURLs) == 0 || len(opts.SourceURLs) > MaxSources {
		return Error{http.StatusBadRequest, "invalid_url", "1-10 sources required"}
	}
	if (!opts.NodeListOnly || ir.IsURIListTarget(opts.Target)) && strings.Contains(opts.ConfigURL, "#") {
		return Error{http.StatusBadRequest, "invalid_url", "remote configuration URL must not contain a fragment"}
	}
	if opts.ProviderMode {
		if opts.NodeListOnly {
			return Error{http.StatusBadRequest, "provider_unsupported", "provider mode requires a full configuration"}
		}
		switch opts.Target {
		case ir.TargetClash, ir.TargetStash, ir.TargetSurge6:
		default:
			return Error{http.StatusBadRequest, "provider_unsupported", "provider mode is only supported for Mihomo, Stash, and Surge 6"}
		}
		if opts.Target == ir.TargetSurge6 && len(opts.SourceURLs) > 1 {
			return Error{http.StatusBadRequest, "provider_unsupported", "Surge provider mode supports one subscription URL"}
		}
		for _, source := range opts.SourceURLs {
			if err := validateProviderURL(strings.TrimSpace(source)); err != nil {
				return err
			}
		}
	}
	return nil
}

func isHTTPProxyShare(source string) bool {
	u, err := url.Parse(source)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		(u.Path != "" && u.Path != "/") || u.User == nil {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port > 0 && port <= 65535
}

// Preserve the original rejection as well as the first broken dependency.
// A filtered protocol can otherwise hide the reason its entire chain failed.
func nodeLossDetail(rejected, filtered []ir.FilteredNode) string {
	var first ir.FilteredNode
	if len(rejected) > 0 {
		first = rejected[0]
	}
	for _, n := range filtered {
		if !n.StrictIncompatible {
			continue
		}
		if first.Reason == "" {
			first = n
		}
		if n.DialerLoss {
			if !first.DialerLoss {
				return ir.NodeLossWarning(first.Name, first.Reason) + "。" + ir.NodeLossWarning(n.Name, n.Reason)
			}
			break
		}
	}
	if first.Reason == "" {
		return ""
	}
	return ir.NodeLossWarning(first.Name, first.Reason)
}

func (e *Engine) plan(ctx context.Context, opts ir.ConversionOptions) (ir.CompiledPlan, int, int, error) {
	if err := ctx.Err(); err != nil {
		return ir.CompiledPlan{}, 0, 0, err
	}
	if err := ValidateOptions(opts); err != nil {
		return ir.CompiledPlan{}, 0, 0, err
	}
	opts.NodeListOnly = opts.NodeListOnly || ir.IsURIListTarget(opts.Target)
	profiles := make([]ir.Profile, len(opts.SourceURLs))
	var combinedNodes, combinedPolicies, combinedDialerMembers, combinedDialerBytes, combinedNodeBytes, combinedNodeItems atomic.Int64
	var combinedHostBytes, combinedHostEntries atomic.Int64
	accept := func(i int, p ir.Profile) error {
		sizeNodes, nodeItems := 0, 0
		for _, n := range p.Nodes {
			sizeNodes += ir.NodeScalarBytes(n)
			nodeItems += ir.NodeCollectionItems(n)
			if sizeNodes > ir.MaxConversionNodeBytes {
				return Error{422, "config_invalid", "node scalar budget exceeded"}
			}
		}
		if combinedNodeBytes.Add(int64(sizeNodes)) > ir.MaxConversionNodeBytes || combinedNodeItems.Add(int64(nodeItems)) > ir.MaxConversionNodeItems {
			return Error{422, "config_invalid", "node scalar budget exceeded"}
		}
		if err := ir.CheckNodesBudget(p.Nodes); err != nil {
			return Error{422, "config_invalid", "node collection budget exceeded"}
		}
		members, size := 0, 0
		for _, g := range p.DialerGroups {
			groupItems, groupBytes := ir.DialerGroupCost(g)
			members += groupItems
			size += groupBytes
		}
		if combinedDialerMembers.Add(int64(members)) > 50000 || combinedDialerBytes.Add(int64(size)) > 4<<20 {
			return Error{422, "config_invalid", "dialer groups exceed size or complexity limit"}
		}
		if combinedNodes.Add(int64(len(p.Nodes))) > maxCombinedNodes {
			return Error{http.StatusUnprocessableEntity, "too_many_nodes", fmt.Sprintf("合并后的节点数超过上限 %d", maxCombinedNodes)}
		}
		// MergeProfiles selects one resolver topology. Count all parsed
		// sources first, including policies that selection will omit.
		if combinedPolicies.Add(int64(len(p.DNS.Policies)+len(p.DNS.ProxyPolicies))) > ir.MaxDNSPolicies {
			return dnsLimitError(ir.ErrTooManyDNSPolicies)
		}
		hosts, hostBytes := ir.DNSHostCost(p.DNS.Hosts)
		if combinedHostEntries.Add(int64(hosts)) > ir.MaxDNSHostEntries || combinedHostBytes.Add(int64(hostBytes)) > ir.MaxDNSHostBytes {
			return dnsLimitError(ir.ErrTooManyDNSHosts)
		}
		if !opts.Preserve || opts.NodeListOnly {
			p.DNS.RawMihomoDNS = nil
		}
		profiles[i] = p
		return nil
	}
	var remoteURLs []string
	ua := UserAgentFor(opts.Target)
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for i, src := range opts.SourceURLs {
		i, src := i, strings.TrimSpace(src)
		if opts.ProviderMode {
			remoteURLs = append(remoteURLs, src)
			continue
		}
		lower := strings.ToLower(src)
		httpsSource := strings.HasPrefix(lower, "https://")
		if (httpsSource || strings.HasPrefix(lower, "http://")) && !isHTTPProxyShare(src) {
			// Fragments label subscription URLs locally and are not sent upstream.
			if address, _, hasLabel := strings.Cut(src, "#"); hasLabel {
				if parsed, err := url.Parse(address); err == nil && parsed.User == nil {
					src = address
				}
			}
			g.Go(func() error {
				if err := gctx.Err(); err != nil {
					return err
				}
				res, err := e.fetcher.Fetch(gctx, src, ua)
				if err != nil {
					return err
				}
				if err := gctx.Err(); err != nil {
					return err
				}
				p, err := parser.ParseSubscriptionContext(gctx, res.Body, ir.SourceMeta{
					SubscriptionUserinfo: res.SubscriptionUserinfo, ProfileUpdateInterval: res.ProfileUpdateInterval,
					ProfileTitle: res.ProfileTitle, ContentDisposition: res.ContentDisposition, SourceCount: 1,
				})
				if ctxErr := gctx.Err(); ctxErr != nil {
					return ctxErr
				}
				if errors.Is(err, yamlcheck.ErrLineBOMStructure) {
					return Error{http.StatusUnprocessableEntity, "config_invalid", "YAML configuration exceeds structure limit"}
				}
				var limit ir.DNSLimitError
				if errors.As(err, &limit) {
					return dnsLimitError(limit)
				}
				if errors.Is(err, parser.ErrInputTooLarge) {
					return Error{http.StatusBadGateway, "response_too_large", "upstream subscription exceeds the parser size limit"}
				}
				if err != nil {
					return Error{http.StatusBadGateway, "parse_failed", "upstream subscription could not be parsed"}
				}
				return accept(i, p)
			})
			continue
		}
		g.Go(func() error {
			if err := gctx.Err(); err != nil {
				return err
			}
			p, err := parser.ParseSubscriptionContext(gctx, []byte(src), ir.SourceMeta{SourceCount: 1})
			if ctxErr := gctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if errors.Is(err, yamlcheck.ErrLineBOMStructure) {
				return Error{http.StatusUnprocessableEntity, "config_invalid", "YAML configuration exceeds structure limit"}
			}
			var limit ir.DNSLimitError
			if errors.As(err, &limit) {
				return dnsLimitError(limit)
			}
			if err != nil {
				return Error{http.StatusBadRequest, "parse_failed", "inline node could not be parsed"}
			}
			// HTTPS sources only reach this branch when classified as proxy shares.
			if httpsSource {
				p.Meta.AddEngineWarning("带认证的 HTTPS 根路径地址已作为 HTTPS 代理节点处理。订阅地址请使用无需内嵌账号密码的公网 HTTPS 链接")
			}
			return accept(i, p)
		})
	}
	if err := g.Wait(); err != nil {
		return ir.CompiledPlan{}, 0, 0, err
	}
	if err := ctx.Err(); err != nil {
		return ir.CompiledPlan{}, 0, 0, err
	}

	var prof ir.Profile
	if !opts.ProviderMode {
		prof = parser.MergeProfiles(profiles)
		if err := ir.CheckNodesBudget(prof.Nodes); err != nil {
			return ir.CompiledPlan{}, 0, 0, renderError(renderer.ErrRenderLimit)
		}
		if err := prof.DNS.CheckLimits(); err != nil {
			return ir.CompiledPlan{}, 0, 0, dnsLimitError(err)
		}
	}
	if opts.Preserve && !opts.NodeListOnly && opts.Target == ir.TargetSingBox && renderer.MihomoDNSDisabled(prof.DNS) {
		// Do not restore groups or policies from an inactive resolver topology.
		// Top-level hosts are independent and may come from other sources.
		prof.DNS = ir.SemanticDNS{
			HasSourceDNS: true, SourceIndex: prof.DNS.SourceIndex, Hosts: prof.DNS.Hosts,
			EmptyNameserver: prof.DNS.EmptyNameserver,
			RawMihomoDNS:    map[string]any{"enable": prof.DNS.RawMihomoDNS["enable"]},
		}
	}
	directOnly := prof.DNS.NativeDirectOnly
	if directOnly && opts.Target != ir.TargetClash && opts.Target != ir.TargetStash {
		// Discard only the dedicated resolver topology, keeping static answers
		// and losses that may have come from other sources.
		prof.DNS = ir.SemanticDNS{
			HasSourceDNS:      len(prof.DNS.Hosts) > 0 || prof.DNS.LostFinalResolver || prof.DNS.DroppedResolvers,
			DroppedResolvers:  prof.DNS.DroppedResolvers,
			LostNameservers:   prof.DNS.LostNameservers,
			LostFinalResolver: prof.DNS.LostFinalResolver,
			Hosts:             prof.DNS.Hosts,
			DroppedPolicies:   prof.DNS.DroppedPolicies,
		}
	}
	// Without a selected DNS topology, collect only diagnostics for omitted
	// direct-only pools. A later source may also carry ECS or DoH3 options.
	if opts.Preserve && !opts.NodeListOnly && (directOnly || !prof.DNS.HasSourceDNS) && renderer.DropsNativeDirectDNS(opts.Target) {
		for i := range profiles {
			src := &profiles[i].DNS
			if len(src.NativeDirectServers) == 0 {
				continue
			}
			prof.DNS.HasSourceDNS = true
			prof.DNS.NativeDirectServers = append(prof.DNS.NativeDirectServers, src.NativeDirectServers...)
			prof.DNS.InvalidMihomoECS = prof.DNS.InvalidMihomoECS || src.InvalidMihomoECS
			prof.DNS.HasMihomoOptions = prof.DNS.HasMihomoOptions || src.HasMihomoOptions
			prof.DNS.UnsupportedMihomoOptions = prof.DNS.UnsupportedMihomoOptions || src.UnsupportedMihomoOptions
		}
	}
	parsed := len(prof.Nodes) + prof.RejectedCount
	echIn := 0
	for _, n := range prof.Nodes {
		if n.TLS.ECH.Enabled {
			echIn++
		}
	}
	ctx = regexbudget.WithBudget(ctx)
	var nodes []ir.ProxyNode
	var filtered []ir.FilteredNode
	sources := make([]pipeline.DialerSource, len(profiles))
	for i := range profiles {
		p := &profiles[i]
		sources[i] = pipeline.DialerSource{
			Rejected: p.Rejected, RejectedDialerNames: p.RejectedDialerNames,
			DialerGroups: p.DialerGroups, DialerAdapterTypes: p.DialerAdapterTypes,
		}
		*p = ir.Profile{}
	}
	profiles = nil
	dialers := pipeline.Dialers{Sources: sources, DNS: &prof.DNS}
	var err error
	if !opts.ProviderMode {
		nodes, filtered, err = pipeline.ProcessWithDialers(ctx, prof.Nodes, opts, &dialers)
		if err != nil {
			var pe pipeline.Error
			if errors.As(err, &pe) {
				return ir.CompiledPlan{}, 0, 0, Error{http.StatusBadRequest, pe.Code, pe.Detail}
			}
			return ir.CompiledPlan{}, 0, 0, err
		}
	}
	if opts.ProviderMode && len(remoteURLs) == 0 {
		return ir.CompiledPlan{}, 0, 0, Error{http.StatusBadRequest, "invalid_url", "provider mode requires at least one HTTPS subscription URL"}
	}
	plan := ir.CompiledPlan{
		Target: opts.Target, Meta: prof.Meta, Nodes: nodes, FilteredOut: append(filtered, prof.Rejected...), DNS: prof.DNS,
		DNSPreserved: opts.Preserve && prof.DNS.HasSourceDNS, ProviderMode: opts.ProviderMode,
	}
	if opts.StrictDNS {
		if detail := nodeLossDetail(prof.Rejected, filtered); detail != "" {
			return plan, parsed, echIn, Error{http.StatusUnprocessableEntity, "node_incompatible", detail}
		}
	}
	for _, n := range filtered {
		if !n.StrictIncompatible {
			continue
		}
		plan.Meta.AddEngineWarning(ir.NodeLossWarning(n.Name, n.Reason))
	}
	for _, n := range nodes {
		if n.MihomoIgnoresFlow(opts.Target) {
			if opts.Target == ir.TargetStash {
				plan.Meta.AddEngineWarning("Stash 按 Clash 语法校验不足 16 字节的 VLESS flow，Mihomo 会忽略该值，未在 Stash 验证")
			} else {
				plan.Meta.AddEngineWarning("Mihomo 会忽略不足 16 字节的 VLESS flow，不会启用 Vision")
			}
		}
		if opts.Target == ir.TargetSingBox && n.Transport.Network == "http" && len(n.Transport.HTTPPaths) > 1 {
			plan.Meta.AddEngineWarning("sing-box 的 HTTP 传输只支持单个路径，已保留首个路径")
		}
		if omitted := n.AnyTLSIdle.Emit(opts.Target, nil); len(omitted) > 0 {
			message := string(opts.Target) + " 无法等价保留 AnyTLS 空闲会话设置 " + strings.Join(omitted, "、")
			if opts.StrictDNS {
				return plan, parsed, echIn, Error{http.StatusUnprocessableEntity, "node_incompatible", message}
			}
			plan.Meta.AddEngineWarning(message + "，已省略这些字段")
		}
		if warning := ir.NodeOptionOmissions(opts.Target, n); warning != "" {
			if opts.StrictDNS {
				return plan, parsed, echIn, Error{http.StatusUnprocessableEntity, "node_incompatible", warning}
			}
			plan.Meta.AddEngineWarning(warning)
		}
		if n.PacketEncodingDisabled() && opts.Target != ir.TargetSingBox {
			plan.Meta.AddEngineWarning("目标格式无法保留 VLESS 显式禁用 packetEncoding 的设置，将沿用客户端默认值")
		}
		if warning := renderer.UDPWarning(n, opts.Target); warning != "" {
			warning = fmt.Sprintf("节点 %.64q，%s", n.Name, warning)
			if opts.StrictDNS {
				return plan, parsed, echIn, Error{http.StatusUnprocessableEntity, "node_incompatible", warning}
			}
			plan.Meta.AddEngineWarning(warning)
		}
		if n.Protocol != ir.ProtoWireGuard {
			continue
		}
		if opts.Target == ir.TargetSingBox && n.FlatAllowedIPs != nil {
			plan.Meta.AddEngineWarning("sing-box 输出未采用 WireGuard 顶层 allowed-ips，仍使用默认全网前缀。请在源配置中使用 peers 列表指定范围")
		}
		addrs := ir.WireGuardLocalAddresses(n.LocalAddresses, opts.Target)
		if len(addrs.Values) == 0 {
			plan.Meta.AddEngineWarning("WireGuard 没有可用的本地地址，请检查源配置")
		} else if addrs.Invalid {
			plan.Meta.AddEngineWarning("已省略无效的 WireGuard 本地地址或前缀")
		}
		if addrs.RemovedZone {
			plan.Meta.AddEngineWarning("WireGuard 本地 IPv6 地址已移除接口标识（zone）")
		}
		if addrs.Omitted {
			plan.Meta.AddEngineWarning("目标仅保留 WireGuard 每种地址族的首个本地地址")
		}
	}
	plan, err = planDNS(plan, opts, directOnly)
	if err != nil {
		return ir.CompiledPlan{}, 0, 0, err
	}
	checkSharePolicy := ir.IsURIListTarget(opts.Target) && opts.ConfigURL != ""
	if checkSharePolicy {
		plan.Meta.Warnings = append(plan.Meta.Warnings, "已检查自定义分流配置，分享链接不包含分流规则")
	} else if opts.NodeListOnly && (opts.ConfigURL != "" || opts.RuleSetMode) {
		plan.Meta.Warnings = append(plan.Meta.Warnings, "节点列表不包含分流规则，已忽略所选规则配置")
	}
	if plan.Target == ir.TargetSurfboard {
		if slices.ContainsFunc(nodes, func(n ir.ProxyNode) bool {
			selected := n.SurgeALPN(plan.Target)
			return len(selected) > 0 && len(selected) < len(n.TLS.ALPN)
		}) {
			plan.Meta.Warnings = append(plan.Meta.Warnings, "目标配置仅保留每个节点的首个 ALPN 值，已省略其余值")
		}
	}
	if opts.Target != ir.TargetSingBox && !ir.IsURIListTarget(opts.Target) && slices.ContainsFunc(nodes, func(n ir.ProxyNode) bool {
		if (!n.PluginFromSIP003 && !n.PluginFromSingBox) || n.Plugin != "obfs" {
			return false
		}
		_, logging := n.PluginOpts["sip003:v"]
		_, fastOpen := n.PluginOpts["sip003:fast-open"]
		_, multipath := n.PluginOpts["sip003:mptcp"]
		return logging || fastOpen || multipath
	}) {
		plan.Meta.Warnings = append(plan.Meta.Warnings, "目标客户端未应用 SIP003 混淆插件的本地运行选项")
	}
	invalidTextFields := slices.ContainsFunc(filtered, func(n ir.FilteredNode) bool { return n.Code == ir.TextFieldInvalidCode })
	noNodes := !opts.ProviderMode && len(nodes) == 0
	// Share links validate an explicitly selected INI against the filtered
	// nodes for diagnostics, but must never emit its groups or rules.
	var pol ruleset.Result
	if (!opts.NodeListOnly || checkSharePolicy) && (!noNodes || opts.ConfigURL != "") {
		pol, err = e.rules.CompileWithSources(ctx, opts, nodes, prof.Nodes)
		if err != nil {
			var re ruleset.Error
			if errors.As(err, &re) {
				return ir.CompiledPlan{}, 0, 0, Error{re.Status, re.Code, re.Detail}
			}
			return ir.CompiledPlan{}, 0, 0, err
		}
	}
	if noNodes {
		// Keep the zero-output inspection and the existing error codes. Name
		// empty groups even when the last node was removed before rendering.
		plan.Meta.Warnings = append(plan.Meta.Warnings, pol.Warnings...)
		failure := Error{http.StatusBadRequest, "no_nodes", "no usable nodes for target client"}
		if invalidTextFields {
			failure = renderError(renderer.ErrTextField)
		}
		if detail := nodeLossDetail(prof.Rejected, filtered); detail != "" {
			failure.Detail += " (" + detail + ")"
		}
		if pol.EmptyGroupDetail != "" {
			failure.Detail += " (" + pol.EmptyGroupDetail + ")"
		}
		return plan, parsed, echIn, failure
	}
	if !opts.NodeListOnly {
		plan.Groups, plan.Rules = pol.Groups, pol.Rules
		plan.RemoteRuleSets, plan.PrimaryGroup = pol.RuleSets, pol.Primary
	}
	dialers.AppendGroups(&plan)
	renderer.RestoreDNSGroups(&plan, opts)
	if opts.Target == ir.TargetSingBox && !opts.NodeListOnly && renderer.SingBoxDropsRejectChoice(plan) {
		plan.Meta.AddEngineWarning("sing-box 输出使用路由拒绝动作，混合策略组中的 REJECT 选项已省略，默认选项可能改变")
	}
	if warning := dnsGroupWarning(plan.Target, renderer.SourceDNSGroupChange(plan, opts)); warning != "" {
		plan.Meta.Warnings = append(plan.Meta.Warnings, warning)
	}
	plan.Meta.Warnings = append(plan.Meta.Warnings, pol.Warnings...)
	if count := renderer.DroppedEmptyDNSPolicies(plan, opts); count > 0 {
		plan.Meta.Warnings = append(plan.Meta.Warnings, fmt.Sprintf("已省略 %d 条没有解析器的 DNS 策略，相关域名将使用其余 DNS 规则", count))
	}
	if count := renderer.DroppedSingBoxPolicies(plan, opts); count > 0 {
		plan.Meta.Warnings = append(plan.Meta.Warnings, fmt.Sprintf("sing-box 已省略 %d 条缺少解析器或对应规则集的 DNS 策略，相关域名将使用其余 DNS 规则", count))
	}
	if opts.ProviderMode {
		plan.ProviderURLs = remoteURLs
		plan.Meta.Warnings = append(plan.Meta.Warnings, "客户端直连模式由客户端获取节点，无法在服务端统计节点数量")
		if opts.Include != "" || opts.Exclude != "" || opts.Emoji || opts.AppendType || opts.Sort ||
			opts.UDP != nil || opts.TFO != nil || opts.SkipCertVerify != nil {
			plan.Meta.Warnings = append(plan.Meta.Warnings, "节点筛选、排序、名称和连接参数覆盖对客户端直连获取的节点不生效")
		}
		if opts.ConfigURL != "" {
			plan.Meta.Warnings = append(plan.Meta.Warnings, "客户端直连模式将订阅节点接入使用节点选择器的策略组，无法逐个应用自定义分组选择器")
		}
	}
	if opts.Target == ir.TargetQuanX || opts.Target == ir.TargetClashR {
		client := "Quantumult X"
		kinds := []string{"PROCESS-NAME", "DST-PORT"}
		if opts.Target == ir.TargetClashR {
			client, kinds = "ClashR", []string{"PROCESS-NAME"}
		}
		for _, kind := range kinds {
			if slices.ContainsFunc(plan.Rules, func(r ir.Rule) bool { return strings.EqualFold(strings.TrimSpace(r.Type), kind) }) {
				plan.Meta.AddEngineWarning(client + " 转换已跳过无法等价输出的 " + kind + " 规则")
			}
		}
	}
	if opts.Target != ir.TargetClash && opts.Target != ir.TargetStash && slices.ContainsFunc(plan.Groups, func(g ir.ProxyGroup) bool {
		return g.Timeout > 0
	}) {
		plan.Meta.Warnings = append(plan.Meta.Warnings, "目标客户端无法等价保留策略组的单次测速超时，采用客户端设置")
	}
	if opts.Target == ir.TargetSingBox && slices.ContainsFunc(plan.Groups, func(g ir.ProxyGroup) bool {
		return g.Type == "fallback" || g.Type == "load-balance"
	}) {
		plan.Meta.Warnings = append(plan.Meta.Warnings, "sing-box 将 fallback 和 load-balance 策略组转换为自动测速组")
	}
	if (opts.Target == ir.TargetLoon || opts.Target == ir.TargetQuanX) && slices.ContainsFunc(plan.Groups, func(g ir.ProxyGroup) bool {
		return g.Type == "load-balance"
	}) {
		warning := "Loon 将 load-balance 策略组转换为手动选择组"
		if opts.Target == ir.TargetQuanX {
			warning = "Quantumult X 将 load-balance 策略组转换为自动测速组"
		}
		plan.Meta.Warnings = append(plan.Meta.Warnings, warning)
	}
	for i := range nodes {
		if nodes[i].TLS.ECH.Enabled {
			plan.ECHNodeCount++
		}
	}
	return plan, parsed, echIn, ctx.Err()
}

func planDNS(plan ir.CompiledPlan, opts ir.ConversionOptions, directOnly bool) (ir.CompiledPlan, error) {
	if plan.DNSPreserved && plan.DNS.DroppedResolvers && !opts.NodeListOnly && !ir.IsURIListTarget(plan.Target) {
		hasDirectPool := (plan.Target == ir.TargetClash || plan.Target == ir.TargetStash) && len(plan.DNS.NativeDirectServers) > 0
		dns := &plan.DNS
		usable := hasDirectPool || dns.LostFinalResolver || len(dns.Hosts)+len(dns.Policies)+len(dns.ProxyPolicies)+
			len(dns.DirectServers)+len(dns.RemoteServers)+len(dns.BootstrapServers)+len(dns.ProxyServers) > 0
		if opts.StrictDNS || dns.LostNameservers || !usable {
			return ir.CompiledPlan{}, renderError(renderer.ErrDNSIncompatible)
		}
		if len(plan.Nodes) > 0 || plan.ProviderMode {
			plan.Meta.Warnings = append(plan.Meta.Warnings, "已省略无法解析或无法保留的源 DNS 服务器")
		}
	}
	fragment := renderer.SourceDNSGroupChange(plan, opts).Fragment
	if fragment != "" && opts.StrictDNS && publicDNSFragment.MatchString(fragment) {
		return ir.CompiledPlan{}, Error{http.StatusUnprocessableEntity, "dns_incompatible", "cannot preserve DNS fragment #" + fragment}
	}
	if len(plan.Nodes) == 0 && !plan.ProviderMode {
		// Keep validation above, but report only the source DNS state in Inspect.
		return plan, nil
	}
	if plan.DNSPreserved && plan.DNS.LostFinalResolver && !opts.NodeListOnly && !ir.IsURIListTarget(plan.Target) {
		plan.Meta.AddEngineWarning("无法保留 sing-box DNS 的全局解析器，已改用其余可用解析器或目标默认设置")
	}
	if plan.DNSPreserved && !opts.NodeListOnly && plan.DNS.ReplacedDirectOnly {
		plan.Meta.Warnings = append(plan.Meta.Warnings, "已优先采用完整 DNS 配置，省略其他来源的直连专用解析池 direct-nameserver")
	}
	if plan.DNSPreserved && !opts.NodeListOnly && !ir.IsURIListTarget(plan.Target) && plan.DNS.RetainedAuxiliaryOnly {
		plan.Meta.AddEngineWarning("首份 DNS 仅含引导或代理解析池，已按来源顺序保留，未采用后续完整 DNS 配置")
	}
	// MergeProfiles assigns a one-based DNS source only when it selects
	// settings or resolvers. Static hosts alone use the target defaults.
	// This notice is informational and must not trigger strict DNS loss.
	if d := plan.DNS; plan.DNSPreserved && !opts.NodeListOnly && len(d.Hosts) > 0 && d.SourceIndex == 0 &&
		!directOnly && !d.DroppedResolvers && !d.LostFinalResolver && d.DroppedPolicies == 0 {
		switch plan.Target {
		case ir.TargetClash, ir.TargetStash, ir.TargetClashR:
			plan.Meta.AddEngineWarning("源 DNS 仅含静态 hosts，解析器已使用目标默认设置（fake-ip）")
		}
	}
	plan.Meta.Warnings = append(plan.Meta.Warnings, renderer.DNSModeWarnings(plan, opts)...)
	if dropped := renderer.DroppedNativeDirectResolvers(plan, opts); dropped > 0 {
		plan.Meta.Warnings = append(plan.Meta.Warnings, fmt.Sprintf("已省略 %d 个直连专用解析器，直连域名将沿用目标配置的 DNS 设置", dropped))
	}
	plan.Meta.Warnings = append(plan.Meta.Warnings, renderer.SingBoxDNSPoolWarnings(plan, opts)...)
	if plan.DNSPreserved && !opts.NodeListOnly && plan.DNS.FinalServer != nil && len(plan.DNS.DirectServers)+len(plan.DNS.RemoteServers) > 1 {
		plain, err := renderer.TextPlainSourceDNS(plan.DNS, plan.Target)
		if err == nil && (len(plain) > 0 || len(renderer.TextSourceDNS(plan.DNS, plan.Target)) > 0) {
			plan.Meta.Warnings = append(plan.Meta.Warnings, "已按 sing-box 的默认解析器选择生成全局 DNS，其他解析器未加入全局列表")
		}
	}
	loss := renderer.TextDNSLoss(plan, opts)
	if change := renderer.QuanXDoH3Change(plan, opts); change.Approximated() {
		var actions []string
		if change.Preferred > 0 {
			actions = append(actions, fmt.Sprintf("对 %d 个 DoH3 解析器优先使用 HTTP/3，连接失败时可能回退到 HTTP/2", change.Preferred))
		}
		if change.Omitted > 0 {
			actions = append(actions, fmt.Sprintf("无法按原作用范围强制使用 HTTP/3，已省略 %d 个 DoH3 解析器", change.Omitted))
		}
		if change.OtherOmitted > 0 {
			reason := ""
			if loss.Count > 0 {
				reason = "（" + strings.Join(loss.Reasons, "、") + "）"
			}
			actions = append(actions, fmt.Sprintf("另省略 %d 个其他源 DNS 解析器%s", change.OtherOmitted, reason))
		}
		if change.OverridesUDP {
			actions = append(actions, "DoH 会覆盖普通 UDP 解析器")
		}
		plan.Meta.Warnings = append(plan.Meta.Warnings, "Quantumult X "+strings.Join(actions, "。"))
	} else if loss.Count > 0 {
		warning := fmt.Sprintf("已省略 %d 个源 DNS 解析器（%s）", loss.Count, strings.Join(loss.Reasons, "、"))
		if loss.Replaced {
			warning += "，已改用目标默认 DNS"
		}
		plan.Meta.Warnings = append(plan.Meta.Warnings, warning)
	}
	if fragment != "" {
		plan.DNS.ProxySelector = ir.DNSProxyTag
		plan.Meta.Warnings = append(plan.Meta.Warnings, "源 DNS 出站标记无法直接映射，已改用目标代理组")
	}
	if renderer.DropsProxyDNS(plan, opts) {
		plan.Meta.Warnings = append(plan.Meta.Warnings, "目标客户端已省略无法映射的代理服务器域名专用 DNS 解析器或分流策略，相关域名将沿用目标配置的解析设置")
	}
	if count := renderer.DroppedSourceDNSPolicies(plan, opts); count > 0 {
		plan.Meta.Warnings = append(plan.Meta.Warnings,
			fmt.Sprintf("目标客户端的配置已省略 %d 条无法等价保留的源 DNS 分流策略。相关域名将使用目标配置的 DNS 设置", count))
	}
	if dropped := renderer.DroppedSourceDNSHosts(plan, opts); dropped > 0 {
		message := "目标客户端的配置已省略 %d 条无法等价保留的源 DNS hosts 映射"
		if plan.Target == ir.TargetClashR {
			message = "ClashR 仅保留了 %d 条多地址 DNS hosts 映射的首个地址"
		}
		plan.Meta.Warnings = append(plan.Meta.Warnings, fmt.Sprintf(message, dropped))
	}
	return plan, nil
}

// Convert performs a full conversion.
func (e *Engine) Convert(ctx context.Context, opts ir.ConversionOptions) (Output, error) {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	plan, _, _, err := e.plan(ctx, opts)
	if err != nil {
		return Output{}, err
	}
	body, ct, err := renderPlan(ctx, &plan, opts)
	if err != nil {
		return Output{}, err
	}
	plan.Meta.FinalizeWarnings()
	return Output{
		Body: body, ContentType: ct, Meta: plan.Meta,
		DNSGroupApproximated: renderer.SingBoxSourceDNSGroupApproximated(plan, opts),
		DNSPoolApproximated:  renderer.SourceDNSPoolApproximated(plan, opts),
	}, nil
}

// Inspect returns the X-ray report as JSON.
func (e *Engine) Inspect(ctx context.Context, opts ir.ConversionOptions) (Output, error) {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	plan, parsed, echIn, err := e.plan(ctx, opts)
	if err != nil {
		var conversionErr Error
		if !errors.As(err, &conversionErr) || (conversionErr.Code != "no_nodes" && (conversionErr.Code != ir.TextFieldInvalidCode || len(plan.FilteredOut) == 0)) {
			return Output{}, err
		}
		plan.Meta.Warnings = append(plan.Meta.Warnings, renderer.UnrenderedDNSWarnings(plan, opts)...)
		plan.Meta.Warnings = append(plan.Meta.Warnings, "没有可用于目标客户端的节点，无法生成订阅配置")
	} else if _, _, err := renderPlan(ctx, &plan, opts); err != nil {
		return Output{}, err
	}
	if omitted := parsed - len(plan.Nodes) - inspect.MaxFilteredNodes; omitted > 0 {
		plan.Meta.AddEngineWarning(fmt.Sprintf("另有 %d 个节点被过滤", omitted))
	}
	plan.Meta.FinalizeWarnings()
	report := inspect.BuildReport(plan, parsed, echIn, opts)
	if len(plan.Nodes) == 0 && !plan.ProviderMode {
		report.DNSStatus = "not_applicable"
	}
	b, _ := json.MarshalIndent(report, "", "  ")
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	return Output{Body: b, ContentType: "application/json; charset=utf-8", Meta: plan.Meta}, nil
}

func dnsGroupWarning(target ir.Target, change renderer.DNSGroupChange) string {
	if !change.Approximated {
		return ""
	}
	var actions []string
	if change.Actions.Rebuilt {
		actions = append(actions, "已用可用成员重建 DNS 出站选择组")
	}
	if change.Actions.LostOptions != "" {
		actions = append(actions, "sing-box 无法保留 DNS 出站组的 "+change.Actions.LostOptions)
	}
	if change.Actions.Single {
		actions = append(actions, "DNS 出站组已改用唯一可用成员")
	}
	if change.Actions.Direct {
		actions = append(actions, "DNS 出站组已改用默认直连，原组选择行为或自定义直连参数无法保留")
	}
	if change.Actions.Primary {
		actions = append(actions, "DNS 出站组没有可用成员，已改用主组")
	}
	if change.Actions.DepthFallback {
		actions = append(actions, "DNS 出站组达到展开深度上限，已改用主组")
	}
	if change.DroppedDetour {
		actions = append(actions, "已省略目标客户端无法表示的 DNS 出站标记或地址参数")
	}
	if change.DroppedH3 {
		actions = append(actions, "ClashR 无法保留 HTTP/3，已改用普通 HTTPS 解析")
	}
	if change.DroppedECS {
		if target == ir.TargetSingBox {
			actions = append(actions, "sing-box 已省略无效或无法按源解析范围保留的 DNS 客户端子网（ECS）参数")
		} else {
			actions = append(actions, "目标配置已省略源 DNS 解析器的客户端子网（ECS）参数")
		}
	}
	if len(actions) == 0 && change.Fragment == "" {
		return "目标客户端无法保留源 DNS 出站组的选择状态"
	}
	return strings.Join(actions, "。")
}

func dnsLimitError(err error) Error {
	return Error{http.StatusBadRequest, "config_invalid", err.Error()}
}

func renderError(err error) Error {
	if errors.Is(err, renderer.ErrRenderLimit) || errors.Is(err, ir.ErrNodeFieldLimit) {
		return Error{http.StatusUnprocessableEntity, "config_invalid", "rendered configuration exceeds size or complexity limit"}
	}
	var limit ir.DNSLimitError
	if errors.As(err, &limit) {
		return dnsLimitError(limit)
	}
	var empty renderer.EmptyGroupError
	if errors.As(err, &empty) {
		return Error{http.StatusUnprocessableEntity, "config_invalid", empty.Detail}
	}
	if errors.Is(err, renderer.ErrTextField) {
		return Error{http.StatusUnprocessableEntity, ir.TextFieldInvalidCode, "source fields cannot be represented by the target text format"}
	}
	if errors.Is(err, renderer.ErrNodeIncompatible) {
		return Error{http.StatusUnprocessableEntity, "node_incompatible", "a source node cannot be represented by the target client"}
	}
	var invalid renderer.DNSDialerError
	if errors.As(err, &invalid) {
		return Error{http.StatusUnprocessableEntity, "dns_incompatible", invalid.Error()}
	}
	if errors.Is(err, renderer.ErrDNSDetour) {
		return Error{http.StatusUnprocessableEntity, "dns_incompatible", renderer.ErrDNSDetour.Error()}
	}
	var missing renderer.DNSRuleSetError
	if errors.As(err, &missing) {
		return Error{http.StatusUnprocessableEntity, "dns_incompatible", missing.Error()}
	}
	if errors.Is(err, renderer.ErrDNSIncompatible) {
		return Error{http.StatusUnprocessableEntity, "dns_incompatible", "source DNS settings cannot be preserved for the target client"}
	}
	var rejected renderer.RejectPolicyError
	if errors.As(err, &rejected) {
		return Error{http.StatusUnprocessableEntity, "rule_incompatible", rejected.Error()}
	}
	if errors.Is(err, renderer.ErrRuleIncompatible) {
		return Error{http.StatusUnprocessableEntity, "rule_incompatible", "source routing rule cannot be represented by the target client"}
	}
	return Error{http.StatusInternalServerError, "render_failed", "failed to render configuration"}
}

func validateProviderURL(raw string) error {
	if len(raw) == 0 || len(raw) > 4096 {
		return Error{http.StatusBadRequest, "invalid_url", "invalid provider URL length"}
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f {
			return Error{http.StatusBadRequest, "invalid_url", "control character in provider URL"}
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.Contains(raw, "#") || !config.ValidHostname(u.Hostname()) {
		return Error{http.StatusBadRequest, "invalid_url", "provider mode requires a clean public HTTPS URL"}
	}
	if u.Port() != "" || strings.HasSuffix(u.Host, ":") {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return Error{http.StatusBadRequest, "invalid_url", "invalid provider URL port"}
		}
	}
	return nil
}

// renderPlan is shared by Convert and Inspect so cancellation and writer
// failures have the same public classification in both workflows.
func renderPlan(ctx context.Context, plan *ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, string, error) {
	body, ct, err := renderer.RenderContext(ctx, plan, opts)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, "", ctxErr
	}
	if err != nil {
		return nil, "", renderError(err)
	}
	return body, ct, nil
}
