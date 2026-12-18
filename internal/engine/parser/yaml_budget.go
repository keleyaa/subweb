package parser

import (
	"context"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
)

const (
	maxYAMLFlowCollections = 100_000
	maxYAMLFlowCommas      = 150_000
	maxYAMLBlockEntries    = 150_000
	maxYAMLLines           = 300_000
)

func yamlLineBreak(r rune) bool {
	return r == '\n' || r == '\r' || r == '\u0085' || r == '\u2028' || r == '\u2029'
}
func precheckYAML(ctx context.Context, data []byte) error {
	return yamlcheck.Precheck(ctx, data, yamlcheck.PrecheckLimits{Collections: maxYAMLFlowCollections, Commas: maxYAMLFlowCommas, Entries: maxYAMLBlockEntries, Mappings: 200_000, Lines: maxYAMLLines, Depth: maxYAMLDepth, NodeFieldLimits: map[string]int{
		"alpn": ir.MaxNodeALPN, "extra": ir.MaxNodeExtraNodes,
		"headers": ir.MaxNodeHeaders, "http-headers": ir.MaxNodeHeaders,
		"plugin-opts": ir.MaxNodeHeaders, "path": ir.MaxNodeHTTPPaths,
		"host": ir.MaxNodeHTTPPaths, "peers": ir.MaxNodePeers,
		"allowed-ips": ir.MaxNodePeers, "local-address": ir.MaxNodeAddresses,
	}})
}
