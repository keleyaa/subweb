// Package inspect builds the X-ray diagnostics report for a compiled plan.
// JSON field names match web/src/types.ts InspectionReport.
package inspect

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/renderer"
)

type Traffic struct {
	Used   int64 `json:"usedBytes"`
	Total  int64 `json:"totalBytes"`
	Expire int64 `json:"expireUnix,omitempty"`
}

type Report struct {
	Inspection     int               `json:"inspection"`
	Target         string            `json:"target"`
	SourceFormat   string            `json:"sourceFormat"`
	InputNodes     int               `json:"inputNodes"`
	OutputNodes    int               `json:"outputNodes"`
	ProtocolCounts map[string]int    `json:"protocolCounts"`
	Traffic        *Traffic          `json:"traffic,omitempty"`
	DNSStatus      string            `json:"dnsStatus"`
	ECHInputNodes  int               `json:"echInputNodes"`
	ECHOutputNodes int               `json:"echOutputNodes"`
	FilteredNodes  []ir.FilteredNode `json:"filteredNodes,omitempty"`
	ProviderMode   bool              `json:"providerMode"`
	Warnings       []string          `json:"warnings,omitempty"`
}

// MaxFilteredNodes caps the detail list, not the count used for conversion.
const MaxFilteredNodes = ir.MaxNodeDiagnostics

// The 384-byte budget includes the ellipsis and JSON escaping, excluding
// the two surrounding quotes. A single '&' can expand to six bytes.
func filterDetail(s string) string {
	const limit = 384
	const ellipsis = "…"
	if len(s) <= limit/6 {
		return s
	}
	if len(s) <= limit {
		if encoded, _ := json.Marshal(s); len(encoded) <= limit+2 {
			return s
		}
	}
	for end := min(len(s), limit-len(ellipsis)); end > 0; end /= 2 {
		for end > 0 && end < len(s) && !utf8.RuneStart(s[end]) {
			end--
		}
		encoded, _ := json.Marshal(s[:end])
		if len(encoded)+len(ellipsis) <= limit+2 {
			return s[:end] + ellipsis
		}
	}
	return ellipsis
}

// BuildReport summarizes a plan. parsed/echIn are pre-filter counts. Secrets are never included.
func BuildReport(plan ir.CompiledPlan, parsed, echIn int, opts ir.ConversionOptions) Report {
	r := Report{
		Inspection: 1, Target: string(plan.Target), SourceFormat: plan.Meta.Format, InputNodes: parsed,
		OutputNodes: len(plan.Nodes), ProtocolCounts: map[string]int{}, ECHInputNodes: echIn,
		ProviderMode: plan.ProviderMode,
		Warnings:     plan.Meta.Warnings,
	}
	for _, node := range plan.FilteredOut[:min(len(plan.FilteredOut), MaxFilteredNodes)] {
		node.Name = filterDetail(node.Name)
		node.Reason = filterDetail(node.Reason)
		r.FilteredNodes = append(r.FilteredNodes, node)
	}
	r.DNSStatus = dnsStatus(plan, opts)
	for _, n := range plan.Nodes {
		r.ProtocolCounts[string(n.Protocol)]++
		if renderer.NodeRendersECH(n, plan.Target, opts.Preserve) {
			r.ECHOutputNodes++
		}
	}
	if plan.Meta.HasTrafficInfo {
		r.Traffic = &Traffic{Used: plan.Meta.UsedBytes, Total: plan.Meta.TotalBytes, Expire: plan.Meta.ExpireUnix}
	}
	return r
}

func dnsStatus(plan ir.CompiledPlan, opts ir.ConversionOptions) string {
	if opts.NodeListOnly || ir.IsURIListTarget(plan.Target) {
		return "not_applicable"
	}
	if !opts.Preserve {
		return "default"
	}
	if plan.Meta.DNSRuleSetDropped || renderer.DropsProxyDNS(plan, opts) || renderer.DroppedSourceDNSPolicies(plan, opts) > 0 || renderer.DroppedEmptyDNSPolicies(plan, opts) > 0 || renderer.DroppedSingBoxPolicies(plan, opts) > 0 {
		return "dns_policy_dropped"
	}
	if !plan.DNS.HasSourceDNS {
		return "default"
	}
	if renderer.DroppedSourceDNSHosts(plan, opts) != 0 {
		return "dns_hosts_dropped"
	}
	if plan.DNS.LostFinalResolver || renderer.TextDNSLoss(plan, opts).Replaced ||
		plan.Target == ir.TargetSingBox && renderer.MihomoDNSDisabled(plan.DNS) {
		return "dns_resolver_replaced"
	}
	if renderer.SingBoxSourceDNSGroupApproximated(plan, opts) {
		return "dns_group_approximated"
	}
	if renderer.SourceDNSPoolApproximated(plan, opts) {
		return "dns_pool_approximated"
	}
	switch plan.Target {
	case ir.TargetClash, ir.TargetStash:
		if renderer.UsesNativeMihomoDNS(plan, opts) && !plan.DNS.ReplacedDirectOnly && len(renderer.NativeDNSOverrides(plan, opts)) == 0 {
			return "preserved"
		}
		return "translated"
	case ir.TargetClashR, ir.TargetSingBox:
		if plan.Target == ir.TargetSingBox && !plan.DNSPreserved {
			return "default"
		}
		return "translated"
	default:
		if !plan.DNSPreserved {
			return "default"
		}
		plain, _ := renderer.TextPlainSourceDNS(plan.DNS, plan.Target)
		if len(plain) > 0 || len(renderer.TextSourceDNS(plan.DNS, plan.Target)) > 0 {
			return "translated"
		}
		return "default"
	}
}
