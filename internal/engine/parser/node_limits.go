package parser

import (
	"context"
	"errors"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
	"go.yaml.in/yaml/v3"
)

var errNodeFields = errors.New("node field collection limit exceeded")

func nodeFieldLimit(key string) int {
	switch strings.ToLower(key) {
	case "ports", "mport", "port-range", "server_ports":
		return ir.MaxNodePortRanges
	case "certificate_public_key_sha256":
		return ir.MaxNodeCertPins
	case "alpn", "header-values":
		return ir.MaxNodeALPN
	case "headers", "ws-headers", "http-headers", "http_headers", "plugin-opts", "plugin_opts":
		return ir.MaxNodeHeaders
	case "host", "http-paths", "path":
		return ir.MaxNodeHTTPPaths
	case "peers", "allowed-ips", "allowed_ips":
		return ir.MaxNodePeers
	case "local-address", "local_address", "local-addresses", "local_addresses", "address", "ip":
		return ir.MaxNodeAddresses
	}
	return 0
}

// Count scalar comma lists before constructing a potentially huge slice.
func commaListNodeField(key string) bool {
	switch strings.ToLower(key) {
	case "ports", "mport", "port-range", "server_ports", "certificate_public_key_sha256", "alpn",
		"host", "allowed-ips", "allowed_ips", "local-address", "local_address", "address", "ip":
		return true
	}
	return false
}

func checkNodeScalar(key, value string) error {
	if limit := nodeFieldLimit(key); limit > 0 && commaListNodeField(key) && strings.Count(value, ",") >= limit {
		return errNodeFields
	}
	return nil
}

type yamlExtraWork struct{ nodes, bytes, startDepth int }

type yamlFieldWork struct {
	steps, aliasSteps int
	stack             map[*yaml.Node]bool
}

func (w *yamlFieldWork) charge(ctx context.Context, throughAlias bool) error {
	w.steps++
	if throughAlias {
		w.aliasSteps++
	}
	if w.steps > maxYAMLNodes || w.aliasSteps > 16000 {
		return yamlcheck.ErrComplexity
	}
	return ctx.Err()
}

func checkYAMLProxyFields(ctx context.Context, node *yaml.Node, work *yamlFieldWork, throughAlias bool) error {
	var walk func(*yaml.Node, string, int, *yamlExtraWork, bool) error
	walk = func(n *yaml.Node, key string, depth int, extra *yamlExtraWork, throughAlias bool) error {
		if err := work.charge(ctx, throughAlias); err != nil {
			return err
		}
		if n == nil || depth > maxYAMLDepth || work.stack[n] {
			return yamlcheck.ErrComplexity
		}
		if n.Kind != yaml.ScalarNode {
			work.stack[n] = true
			defer delete(work.stack, n)
		}
		if n.Kind == yaml.AliasNode {
			return walk(n.Alias, key, depth+1, extra, true)
		}
		if extra != nil {
			extra.nodes++
			extra.bytes += len(n.Value)
			if extra.nodes > ir.MaxNodeExtraNodes || extra.bytes > ir.MaxNodeExtraBytes || depth-extra.startDepth > 16 {
				return errNodeFields
			}
		}
		limit := nodeFieldLimit(key)
		switch n.Kind {
		case yaml.ScalarNode:
			if key == "ech-config" && len(n.Value) > ir.MaxNodeECHConfigBytes {
				return errNodeFields
			}
			return checkNodeScalar(key, n.Value)
		case yaml.SequenceNode:
			if limit > 0 && len(n.Content) > limit {
				return errNodeFields
			}
			for _, c := range n.Content {
				if err := walk(c, "", depth+1, extra, throughAlias); err != nil {
					return err
				}
			}
		case yaml.MappingNode:
			if limit > 0 && len(n.Content)/2 > limit {
				return errNodeFields
			}
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, err := yamlcheck.ScalarKey(n.Content[i])
				if err != nil {
					return err
				}
				if extra != nil {
					extra.nodes++
					extra.bytes += len(k)
					if extra.nodes > ir.MaxNodeExtraNodes || extra.bytes > ir.MaxNodeExtraBytes || depth-extra.startDepth > 16 {
						return errNodeFields
					}
				}
				child := n.Content[i+1]
				if extra == nil && (k == "obfs-opts" || k == "extra" || k == "plugin-opts" || k == "plugin_opts") {
					limits := &yamlExtraWork{startDepth: depth + 1}
					if err := walk(child, k, depth+1, limits, throughAlias); err != nil {
						return err
					}
					continue
				}
				childKey := k
				if key == "headers" || key == "ws-headers" || key == "http_headers" || key == "http-headers" {
					childKey = "header-values"
				} // repeated header values share the 32-item limit
				if err := walk(child, childKey, depth+1, extra, throughAlias); err != nil {
					return err
				}
			}
		}
		return nil
	}

	return walk(node, "", 0, nil, throughAlias)
}

// Follow YAML merge precedence to find the effective proxies sequence.
// Explicit keys win. In a merge sequence the first map providing the key wins.
func yamlProxySequence(ctx context.Context, n *yaml.Node, work *yamlFieldWork, depth int, throughAlias, allowSequence bool) (*yaml.Node, bool, error) {
	if err := work.charge(ctx, throughAlias); err != nil {
		return nil, false, err
	}
	if n == nil || depth > maxYAMLDepth || work.stack[n] {
		return nil, false, yamlcheck.ErrComplexity
	}
	work.stack[n] = true
	defer delete(work.stack, n)
	switch n.Kind {
	case yaml.AliasNode:
		return yamlProxySequence(ctx, n.Alias, work, depth+1, true, allowSequence)
	case yaml.SequenceNode:
		if !allowSequence {
			return nil, false, yamlcheck.ErrValue
		}
		for _, child := range n.Content {
			seq, aliased, err := yamlProxySequence(ctx, child, work, depth+1, throughAlias, false)
			if err != nil || seq != nil {
				return seq, aliased, err
			}
		}
	case yaml.MappingNode:
		var merge *yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			if err := work.charge(ctx, throughAlias); err != nil {
				return nil, false, err
			}
			key, err := yamlcheck.ScalarKey(n.Content[i])
			if err != nil {
				return nil, false, err
			}
			value := n.Content[i+1]
			switch {
			case key == "proxies":
				if value.Kind == yaml.AliasNode {
					return value.Alias, true, nil
				}
				return value, throughAlias, nil
			case key == "<<" && n.Content[i].ShortTag() == "!!merge":
				merge = value
			}
		}
		if merge != nil {
			return yamlProxySequence(ctx, merge, work, depth+1, throughAlias, true)
		}
	}
	return nil, false, nil
}

// Record positions without modifying the AST, which can also be reached
// through other keys. The decoded map supplies names with merges resolved.
func filterYAMLNodeFields(ctx context.Context, root *yaml.Node) (map[int]bool, error) {
	var rejected map[int]bool
	work := &yamlFieldWork{stack: make(map[*yaml.Node]bool)}
	seq, throughAlias, err := yamlProxySequence(ctx, rootMap(root), work, 0, false, false)
	if err != nil || seq == nil || seq.Kind != yaml.SequenceNode {
		return nil, err
	}
	for i, node := range seq.Content {
		if err := checkYAMLProxyFields(ctx, node, work, throughAlias); err != nil {
			if !errors.Is(err, errNodeFields) {
				return nil, err
			}
			if rejected == nil {
				rejected = make(map[int]bool)
			}
			rejected[i] = true
		}
	}
	return rejected, nil
}
