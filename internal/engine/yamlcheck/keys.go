// Package yamlcheck validates parsed YAML before decoding it into Go values.
package yamlcheck

import (
	"context"
	"errors"

	"go.yaml.in/yaml/v3"
)

var (
	ErrDuplicateKey = errors.New("invalid YAML: duplicate mapping key")
	ErrComplexKey   = errors.New("invalid YAML: unsupported complex mapping key")
)

// yaml.v3 compares Kind and Value, regardless of tag or quoting. In particular,
// the scalar keys 1 and "1" collide, while an alias retains its own identity.
type key struct {
	kind  yaml.Kind
	value string
}

// CheckKeys stops at the first invalid explicit key. Node.Decode would otherwise
// collect an error for every pair of duplicates. Visit anchors at their definition
// only, so a merge can supply defaults without colliding with local overrides.
func CheckKeys(ctx context.Context, n *yaml.Node) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var seen map[key]struct{}
	if n.Kind == yaml.MappingNode {
		seen = make(map[key]struct{})
	}
	for i, child := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			target := child
			if child.Kind == yaml.AliasNode {
				target = child.Alias
			}
			if target == nil || target.Kind != yaml.ScalarNode {
				return ErrComplexKey
			}
			k := key{child.Kind, child.Value}
			if _, ok := seen[k]; ok {
				return ErrDuplicateKey
			}
			seen[k] = struct{}{}
			continue
		}
		if err := CheckKeys(ctx, child); err != nil {
			return err
		}
	}
	return nil
}
