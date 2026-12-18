package parser

import (
	"context"
	"errors"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

var errNodeFields = errors.New("node field collection limit exceeded")

func nodeFieldLimit(key string) int {
	switch strings.ToLower(key) {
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
	limit := nodeFieldLimit(key)
	if key != "certificate_public_key_sha256" && key != "alpn" && key != "host" && key != "allowed-ips" && key != "allowed_ips" && key != "local-address" && key != "local_address" && key != "address" && key != "ip" {
		return nil
	}
	if limit > 0 && strings.Count(value, ",") >= limit {
		return errNodeFields
	}
	return nil
}

func checkYAMLNodeFields(ctx context.Context, root *yaml.Node) error {
	work := 0
	charge := func() error {
		work++
		if work > maxYAMLNodes {
			return errNodeFields
		}
		return ctx.Err()
	}
	var walk func(*yaml.Node, string, int, *int, *int) error
	walk = func(n *yaml.Node, key string, depth int, nodes, bytes *int) error {
		if err := charge(); err != nil {
			return err
		}
		if n == nil || depth > 64 {
			return errNodeFields
		}
		if n.Kind == yaml.AliasNode {
			return walk(n.Alias, key, depth+1, nodes, bytes)
		}
		if nodes != nil {
			*nodes++
			*bytes += len(n.Value)
			if *nodes > ir.MaxNodeExtraNodes || *bytes > ir.MaxNodeExtraBytes || depth > 16 {
				return errNodeFields
			}
		}
		limit := nodeFieldLimit(key)
		switch n.Kind {
		case yaml.ScalarNode:
			return checkNodeScalar(key, n.Value)
		case yaml.SequenceNode:
			if limit > 0 && len(n.Content) > limit {
				return errNodeFields
			}
			for _, c := range n.Content {
				if err := walk(c, "", depth+1, nodes, bytes); err != nil {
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
				if nodes != nil {
					*nodes++
					*bytes += len(k)
					if *nodes > ir.MaxNodeExtraNodes || *bytes > ir.MaxNodeExtraBytes {
						return errNodeFields
					}
				}
				child := n.Content[i+1]
				if nodes == nil && (k == "obfs-opts" || k == "extra" || k == "plugin-opts" || k == "plugin_opts") {
					count, size := 0, 0
					if err := walk(child, k, 0, &count, &size); err != nil {
						return err
					}
					continue
				}
				childKey := k
				if key == "headers" || key == "ws-headers" || key == "http_headers" || key == "http-headers" {
					childKey = "header-values"
				} // repeated header values share the 32-item limit
				if err := walk(child, childKey, depth+1, nodes, bytes); err != nil {
					return err
				}
			}
		}
		return nil
	}

	var scanRoot func(*yaml.Node, int) error
	scanRoot = func(m *yaml.Node, depth int) error {
		if depth > 64 {
			return errNodeFields
		}
		if err := charge(); err != nil {
			return err
		}
		if m == nil {
			return nil
		}
		if m.Kind == yaml.AliasNode {
			return scanRoot(m.Alias, depth+1)
		}
		if m.Kind == yaml.SequenceNode {
			for _, c := range m.Content {
				if err := scanRoot(c, depth+1); err != nil {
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
				if err := walk(m.Content[i+1], "", 0, nil, nil); err != nil {
					return err
				}
			}
			if key == "<<" {
				if err := scanRoot(m.Content[i+1], depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return scanRoot(rootMap(root), 0)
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
	var walk func(*yaml.Node, int) error
	walk = func(n *yaml.Node, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if n == nil || depth > 64 {
			return errNodeFields
		}
		if n.Kind == yaml.DocumentNode || n.Kind == yaml.SequenceNode {
			for _, c := range n.Content {
				if err := walk(c, depth+1); err != nil {
					return err
				}
			}
			return nil
		}
		if n.Kind == yaml.AliasNode {
			return walk(n.Alias, depth+1)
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
				if err := walk(n.Content[i+1], depth+1); err != nil {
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
				if err := checkYAMLNodeFields(ctx, wrapper); err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					rejected = append(rejected, "")
					seq.Content[j] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
				}
			}
		}
		return nil
	}
	err := walk(root, 0)
	return rejected, err
}
