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
func checkNodeScalar(key, value string) error {
	key = strings.ToLower(key)
	limit := nodeFieldLimit(key)
	if key == "ports" || key == "mport" || key == "port-range" || key == "server_ports" {
		if strings.Count(value, ",") >= limit {
			return errNodeFields
		}
		return nil
	}
	if key != "certificate_public_key_sha256" && key != "alpn" && key != "host" && key != "allowed-ips" && key != "allowed_ips" && key != "local-address" && key != "local_address" && key != "address" && key != "ip" {
		return nil
	}
	if limit > 0 && strings.Count(value, ",") >= limit {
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

func checkYAMLNodeFields(ctx context.Context, root *yaml.Node) error {
	return checkYAMLNodeFieldsWithWork(ctx, root, &yamlFieldWork{stack: make(map[*yaml.Node]bool)})
}

func checkYAMLNodeFieldsWithWork(ctx context.Context, root *yaml.Node, work *yamlFieldWork) error {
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
				k, err := yamlcheckKey(n.Content[i])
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

	var scanRoot func(*yaml.Node, int, bool) error
	scanRoot = func(m *yaml.Node, depth int, throughAlias bool) error {
		if depth > maxYAMLDepth || work.stack[m] {
			return yamlcheck.ErrComplexity
		}
		if err := work.charge(ctx, throughAlias); err != nil {
			return err
		}
		if m == nil {
			return nil
		}
		work.stack[m] = true
		defer delete(work.stack, m)
		if m.Kind == yaml.AliasNode {
			return scanRoot(m.Alias, depth+1, true)
		}
		if m.Kind == yaml.SequenceNode {
			for _, c := range m.Content {
				if err := scanRoot(c, depth+1, throughAlias); err != nil {
					return err
				}
			}
		}
		if m.Kind != yaml.MappingNode {
			return nil
		}
		for i := 0; i+1 < len(m.Content); i += 2 {
			key, err := yamlcheckKey(m.Content[i])
			if err != nil {
				return err
			}
			if key == "proxies" {
				if err := walk(m.Content[i+1], "", depth+1, nil, throughAlias); err != nil {
					return err
				}
			}
			if key == "<<" {
				if err := scanRoot(m.Content[i+1], depth+1, throughAlias); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return scanRoot(rootMap(root), 0, false)
}

func yamlcheckKey(n *yaml.Node) (string, error) {
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", errNodeFields
	}
	return n.Value, nil
}

func filterYAMLNodeFields(ctx context.Context, root *yaml.Node) ([]string, error) {
	var rejected []string
	work := &yamlFieldWork{stack: make(map[*yaml.Node]bool)}
	var walk func(*yaml.Node, int, bool) error
	walk = func(n *yaml.Node, depth int, throughAlias bool) error {
		if err := work.charge(ctx, throughAlias); err != nil {
			return err
		}
		if n == nil || depth > maxYAMLDepth || work.stack[n] {
			return yamlcheck.ErrComplexity
		}
		work.stack[n] = true
		defer delete(work.stack, n)
		if n.Kind == yaml.DocumentNode || n.Kind == yaml.SequenceNode {
			for _, c := range n.Content {
				if err := walk(c, depth+1, throughAlias); err != nil {
					return err
				}
			}
			return nil
		}
		if n.Kind == yaml.AliasNode {
			return walk(n.Alias, depth+1, true)
		}
		if n.Kind != yaml.MappingNode {
			return nil
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, err := yamlcheckKey(n.Content[i])
			if err != nil {
				return err
			}
			if key == "<<" {
				if err := walk(n.Content[i+1], depth+1, throughAlias); err != nil {
					return err
				}
			}
			if key != "proxies" {
				continue
			}
			seq := n.Content[i+1]
			if seq.Kind == yaml.AliasNode {
				seq = seq.Alias
			}
			if seq == nil || seq.Kind != yaml.SequenceNode {
				continue
			}
			for j, c := range seq.Content {
				wrapper := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
					{Kind: yaml.ScalarNode, Tag: "!!str", Value: "proxies"},
					{Kind: yaml.SequenceNode, Content: []*yaml.Node{c}},
				}}
				if err := checkYAMLNodeFieldsWithWork(ctx, wrapper, work); err != nil {
					if !errors.Is(err, errNodeFields) {
						return err
					}
					rejected = append(rejected, "")
					seq.Content[j] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
				}
			}
		}
		return nil
	}
	err := walk(root, 0, false)
	return rejected, err
}
