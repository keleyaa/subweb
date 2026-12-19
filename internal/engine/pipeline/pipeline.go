// Package pipeline implements PCRE-compatible node filtering, target protocol
// capability pruning, option overrides, flag emoji injection, stable sorting,
// and unique outbound name disambiguation.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dlclark/regexp2"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/regexbudget"
)

const (
	// RegexMatchTimeout caps backtracking per regex evaluation to prevent ReDoS.
	RegexMatchTimeout = regexbudget.MatchTimeout
	maxRegexLength    = 4096
)

// Error represents a deterministic pipeline validation error (e.g., malformed or timed-out regex).
type Error struct {
	Code   string
	Detail string
}

type processedNode struct {
	node       ir.ProxyNode
	inputIndex int
	sortKey    string
}

type sourceNodeName struct {
	source int
	name   string
}

func (e Error) Error() string {
	if e.Detail != "" {
		return e.Code + ": " + e.Detail
	}
	return e.Code
}

// ProcessNodes filters, transforms, sorts, and disambiguates proxy nodes according to opts.
func ProcessNodes(ctx context.Context, nodes []ir.ProxyNode, opts ir.ConversionOptions) ([]ir.ProxyNode, []ir.FilteredNode, error) {
	return ProcessWithDialers(ctx, nodes, opts, &Dialers{})
}

func ProcessWithDialers(ctx context.Context, nodes []ir.ProxyNode, opts ir.ConversionOptions, d *Dialers) ([]ir.ProxyNode, []ir.FilteredNode, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	budget := regexbudget.For(ctx)
	var includeRe, excludeRe *regexp2.Regexp
	var err error

	if opts.Include != "" {
		includeRe, err = compilePCRE(ctx, budget, "include", opts.Include)
		if err != nil {
			return nil, nil, err
		}
	}
	if opts.Exclude != "" {
		excludeRe, err = compilePCRE(ctx, budget, "exclude", opts.Exclude)
		if err != nil {
			return nil, nil, err
		}
	}

	processed := make([]processedNode, 0, len(nodes))
	var filtered []ir.FilteredNode

	for i, node := range nodes {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		rawName := strings.TrimSpace(node.Name)

		if includeRe != nil {
			matched, matchErr := budget.Match(ctx, includeRe, rawName)
			if matchErr != nil {
				return nil, nil, classifyMatchError("include", matchErr)
			}
			if !matched {
				filtered = append(filtered, ir.FilteredNode{Name: nonEmptyName(rawName), Protocol: node.Protocol, Reason: "未匹配包含表达式"})
				continue
			}
		}

		if excludeRe != nil {
			matched, matchErr := budget.Match(ctx, excludeRe, rawName)
			if matchErr != nil {
				return nil, nil, classifyMatchError("exclude", matchErr)
			}
			if matched {
				filtered = append(filtered, ir.FilteredNode{Name: nonEmptyName(rawName), Protocol: node.Protocol, Reason: "匹配排除表达式"})
				continue
			}
		}

		if opts.SkipCertVerify != nil {
			node.TLS.SkipCertVerify = *opts.SkipCertVerify
			node.TLS.SkipCertVerifySet = true
		}
		if !opts.Preserve {
			node.TLS.ECH = ir.ECHConfig{}
		}
		// Validate the options we will actually emit.
		if opts.TFO != nil {
			node.TFO = *opts.TFO
			// A caller override supersedes the original spelling. Forcing
			// TFO off retains the historical omission of the native key.
			node.TFOSet = false
		}
		if opts.UDP != nil {
			node.UDP = *opts.UDP
			node.UDPSet = true
		}
		// Protocol capability check when a target client is specified.
		if opts.Target != "" {
			if ok, reason := ir.SupportsNode(opts.Target, node); !ok {
				// User filters have already run. Every capability rejection
				// here loses a node, including protocol-specific options.
				if omitted := ir.NodeOptionOmissions(opts.Target, node); omitted != "" {
					reason += "，" + omitted
				}
				var code string
				if opts.Target == ir.TargetSurge6 && node.TLS.ECH.Enabled && node.TLS.ECH.Config != "" {
					// Preserve the field error for malformed static values when
					// no nodes survive. Strict mode reports the ECH incompatibility.
					if _, ok := node.TLS.ECH.SurgeECHConfig(); !ok {
						code = ir.TextFieldInvalidCode
					}
				}
				filtered = append(filtered, ir.FilteredNode{
					Code:               code,
					Name:               nonEmptyName(rawName),
					Protocol:           node.Protocol,
					Reason:             reason,
					StrictIncompatible: true,
				})
				continue
			}
		}

		if reason := ir.TextNodeFieldIncompatibility(opts.Target, node); reason != "" {
			filtered = append(filtered, ir.FilteredNode{
				Name: nonEmptyName(rawName), Protocol: node.Protocol, Reason: reason, Code: ir.TextFieldInvalidCode, StrictIncompatible: true,
			})
			continue
		}

		node = cloneNode(node)

		name := nonEmptyName(rawName)
		if opts.Emoji {
			name = addFlagEmoji(name)
		}
		if opts.AppendType {
			name = prependProtocolLabel(name, node.Protocol)
		}
		node.Name = name
		item := processedNode{node: node, inputIndex: i}
		if opts.Sort {
			item.sortKey = strings.ToLower(name)
		}
		processed = append(processed, item)
	}

	if opts.Sort {
		slices.SortStableFunc(processed, func(a, b processedNode) int {
			if a.sortKey != b.sortKey {
				return strings.Compare(a.sortKey, b.sortKey)
			}
			return strings.Compare(a.node.Name, b.node.Name)
		})
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	processed, dependencyFiltered, err := d.resolve(ctx, budget, nodes, processed, opts)
	if err != nil {
		return nil, nil, err
	}
	filtered = append(filtered, dependencyFiltered...)
	out := make([]ir.ProxyNode, len(processed))
	for i := range processed {
		out[i] = processed[i].node
	}
	reserved := []string{"DIRECT", "REJECT", "REJECT-DROP", "REJECT-TINYGIF", "PASS", "PASS-RULE", "COMPATIBLE", "GLOBAL", "BLOCK"}
	if opts.ConfigURL == "" && !opts.NodeListOnly {
		reserved = append(reserved, "🚀 节点选择", "♻️ 自动选择", "🤖 AI 服务", "🎵 TikTok", "🎬 国外媒体", "🎯 全球直连", "🐟 漏网之鱼")
	}
	disambiguateNames(out, reserved)
	d.bind(processed, out)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return out, filtered, nil
}

func isBuiltinDialer(name string) bool {
	switch name {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE":
		return true
	default:
		return false
	}
}

func compilePCRE(ctx context.Context, budget *regexbudget.Budget, field, pattern string) (*regexp2.Regexp, error) {
	if len(pattern) > maxRegexLength {
		return nil, Error{
			Code:   "invalid_regex",
			Detail: fmt.Sprintf("%s regex exceeds %d bytes", field, maxRegexLength),
		}
	}
	re, err := budget.Compile(ctx, pattern)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, regexbudget.ErrLimit) {
		return nil, classifyMatchError(field, err)
	}
	if err != nil {
		return nil, Error{
			Code:   "invalid_regex",
			Detail: fmt.Sprintf("invalid %s regex: %v", field, err),
		}
	}
	return re, nil
}

func classifyMatchError(field string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, regexbudget.ErrLimit) || strings.Contains(err.Error(), "match timeout") {
		return Error{
			Code:   "regex_timeout",
			Detail: fmt.Sprintf("%s regex evaluation timed out", field),
		}
	}
	return Error{
		Code:   "invalid_regex",
		Detail: fmt.Sprintf("%s regex match failed: %v", field, err),
	}
}

func nonEmptyName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "Node"
	}
	return s
}

func protocolDisplayName(proto ir.Protocol) string {
	switch proto {
	case ir.ProtoSS:
		return "SS"
	case ir.ProtoSSR:
		return "SSR"
	case ir.ProtoVMess:
		return "VMess"
	case ir.ProtoVLESS:
		return "VLESS"
	case ir.ProtoTrojan:
		return "Trojan"
	case ir.ProtoHysteria2:
		return "Hysteria2"
	case ir.ProtoHysteria:
		return "Hysteria"
	case ir.ProtoTUIC:
		return "TUIC"
	case ir.ProtoAnyTLS:
		return "AnyTLS"
	case ir.ProtoWireGuard:
		return "WireGuard"
	case ir.ProtoSOCKS5:
		return "SOCKS5"
	case ir.ProtoHTTP:
		return "HTTP"
	case ir.ProtoSnell:
		return "Snell"
	case ir.ProtoMieru:
		return "Mieru"
	default:
		if proto == "" {
			return "UNKNOWN"
		}
		return strings.ToUpper(string(proto))
	}
}

func prependProtocolLabel(name string, proto ir.Protocol) string {
	label := protocolDisplayName(proto)
	prefix := "[" + label + "] "
	if len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
		return name
	}
	return prefix + name
}

func disambiguateNames(nodes []ir.ProxyNode, reserved []string) {
	used := make(map[string]struct{}, len(nodes)+len(reserved))
	for _, name := range reserved {
		used[strings.ToUpper(name)] = struct{}{}
	}
	nextIdx := make(map[string]int, len(nodes))

	for i := range nodes {
		base := nonEmptyName(nodes[i].Name)
		key := strings.ToUpper(base)
		if _, exists := used[key]; !exists {
			used[key] = struct{}{}
			nodes[i].Name = base
			continue
		}
		idx := nextIdx[key]
		if idx < 2 {
			idx = 2
		}
		for {
			suffix := fmt.Sprintf(" %d", idx)
			candidateKey := key + suffix
			idx++
			if _, exists := used[candidateKey]; !exists {
				used[candidateKey] = struct{}{}
				nextIdx[key] = idx
				nodes[i].Name = base + suffix
				break
			}
		}
	}
}

func cloneNode(n ir.ProxyNode) ir.ProxyNode {
	c := n
	if n.TLS.ALPN != nil {
		c.TLS.ALPN = slices.Clone(n.TLS.ALPN)
	}
	if n.TLS.CertPublicKeySHA256 != nil {
		c.TLS.CertPublicKeySHA256 = slices.Clone(n.TLS.CertPublicKeySHA256)
	}
	if n.Transport.Headers != nil {
		c.Transport.Headers = maps.Clone(n.Transport.Headers)
	}
	c.Transport.HTTPPaths = slices.Clone(n.Transport.HTTPPaths)
	if n.Transport.HTTPHeaders != nil {
		c.Transport.HTTPHeaders = make(map[string][]string, len(n.Transport.HTTPHeaders))
		for key, values := range n.Transport.HTTPHeaders {
			c.Transport.HTTPHeaders[key] = slices.Clone(values)
		}
	}
	if n.Transport.XHTTPExtra != nil {
		c.Transport.XHTTPExtra = maps.Clone(n.Transport.XHTTPExtra)
	}
	if n.PluginOpts != nil {
		c.PluginOpts = maps.Clone(n.PluginOpts)
	}
	if n.LocalAddresses != nil {
		c.LocalAddresses = slices.Clone(n.LocalAddresses)
	}
	c.FlatAllowedIPs = slices.Clone(n.FlatAllowedIPs)
	if n.Reserved != nil {
		c.Reserved = slices.Clone(n.Reserved)
	}
	if n.Peers != nil {
		c.Peers = make([]ir.WireGuardPeer, len(n.Peers))
		for i, p := range n.Peers {
			cp := p
			if p.AllowedIPs != nil {
				cp.AllowedIPs = slices.Clone(p.AllowedIPs)
			}
			if p.Reserved != nil {
				cp.Reserved = slices.Clone(p.Reserved)
			}
			c.Peers[i] = cp
		}
	}
	if n.ExtraMihomo != nil {
		c.ExtraMihomo = maps.Clone(n.ExtraMihomo)
	}
	return c
}
