package yamlcheck

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"

	"go.yaml.in/yaml/v3"
)

var ErrComplexity = errors.New("invalid YAML: expansion too complex")
var ErrValue = errors.New("invalid YAML: unsupported value")

type Limits struct {
	MaxMergeCopies                                                int
	MaxExpandedNodes, MaxExpandedBytes, MaxDepth                  int
	MaxExpandedContainers, MaxAliasExpansions, MaxAliasContainers int
}

func (l Limits) defaults() Limits {
	if l.MaxExpandedNodes <= 0 {
		l.MaxExpandedNodes = 400000
	}
	if l.MaxExpandedBytes <= 0 {
		l.MaxExpandedBytes = 16 << 20
	}
	if l.MaxExpandedContainers <= 0 {
		l.MaxExpandedContainers = 35000
	}
	if l.MaxAliasExpansions <= 0 {
		l.MaxAliasExpansions = 16000
	}
	if l.MaxAliasContainers <= 0 {
		l.MaxAliasContainers = 4000
	}
	if l.MaxMergeCopies <= 0 {
		l.MaxMergeCopies = 50000
	}
	if l.MaxDepth <= 0 {
		l.MaxDepth = 64
	}
	return l
}

type decoder struct {
	ctx                                                 context.Context
	limits                                              Limits
	nodes, bytes                                        int
	containers, aliasNodes, aliasContainers, aliasDepth int
	stack                                               map[*yaml.Node]bool
	scalars                                             map[*yaml.Node]any
	mergeCopies                                         int
	build                                               bool
}

// Decode first charges the complete expansion without allocating output values.
// Scalar Node.Decode is safe after charging binary bytes. Mapping and sequence
// decoding never enters yaml.v3's quadratic duplicate-key implementation.
func Decode(ctx context.Context, root *yaml.Node, limits Limits) (any, error) {
	d := decoder{ctx: ctx, limits: limits.defaults(), stack: make(map[*yaml.Node]bool)}
	if _, err := d.value(root, 0); err != nil {
		return nil, err
	}
	d.nodes, d.bytes, d.build = 0, 0, true
	d.containers, d.aliasNodes, d.aliasContainers, d.aliasDepth = 0, 0, 0, 0
	d.mergeCopies = 0
	d.scalars = make(map[*yaml.Node]any)
	return d.value(root, 0)
}

func DecodeMap(ctx context.Context, root *yaml.Node, limits Limits) (map[string]any, error) {
	v, err := Decode(ctx, root, limits)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, ErrValue
	}
	return m, nil
}

func (d *decoder) value(n *yaml.Node, depth int) (any, error) {
	if err := d.ctx.Err(); err != nil {
		return nil, err
	}
	if n == nil || depth > d.limits.MaxDepth || d.stack[n] {
		return nil, ErrComplexity
	}
	d.nodes++
	if d.nodes > d.limits.MaxExpandedNodes {
		return nil, ErrComplexity
	}
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		d.containers++
		if d.containers > d.limits.MaxExpandedContainers {
			return nil, ErrComplexity
		}
		if d.aliasDepth > 0 {
			d.aliasContainers++
		}
	}
	if d.aliasDepth > 0 {
		d.aliasNodes++
	}
	if d.aliasNodes > d.limits.MaxAliasExpansions || d.aliasContainers > d.limits.MaxAliasContainers {
		return nil, ErrComplexity
	}
	d.stack[n] = true
	defer delete(d.stack, n)
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) != 1 {
			return nil, ErrValue
		}
		return d.value(n.Content[0], depth+1)
	case yaml.AliasNode:
		d.aliasDepth++
		defer func() { d.aliasDepth-- }()
		return d.value(n.Alias, depth+1)
	case yaml.ScalarNode:
		size := len(n.Value)
		if n.ShortTag() == "!!binary" {
			size = base64.StdEncoding.DecodedLen(len(n.Value))
		}
		if size > d.limits.MaxExpandedBytes-d.bytes {
			return nil, ErrComplexity
		}
		d.bytes += size
		if !d.build {
			return nil, nil
		}
		// The parser has already resolved string tags. Reuse their immutable
		// value without creating a scalar decoder or retaining a cache entry
		// for every rule and mapping key in a large ordinary subscription.
		if n.ShortTag() == "!!str" {
			return n.Value, nil
		}
		if v, ok := d.scalars[n]; ok {
			return v, nil
		}
		var v any
		if n.ShortTag() == "!!binary" {
			raw, err := base64.StdEncoding.DecodeString(strings.Map(func(r rune) rune {
				if r == '\n' || r == '\r' {
					return -1
				}
				return r
			}, n.Value))
			if err != nil {
				return nil, ErrValue
			}
			v = string(raw)
		} else if err := n.Decode(&v); err != nil {
			return nil, ErrValue
		}
		d.scalars[n] = v
		return v, nil
	case yaml.SequenceNode:
		var out []any
		if d.build {
			out = make([]any, 0, len(n.Content))
		}
		for _, child := range n.Content {
			v, err := d.value(child, depth+1)
			if err != nil {
				return nil, err
			}
			if d.build {
				out = append(out, v)
			}
		}
		return out, nil
	case yaml.MappingNode:
		if len(n.Content)%2 != 0 {
			return nil, ErrValue
		}
		var out map[string]any
		if d.build {
			out = make(map[string]any, len(n.Content)/2)
		}
		explicit := make(map[string]struct{}, len(n.Content)/2)
		var merge *yaml.Node
		for i := 0; i < len(n.Content); i += 2 {
			k, err := ScalarKey(n.Content[i])
			if err != nil {
				return nil, err
			}
			if _, ok := explicit[k]; ok {
				return nil, ErrDuplicateKey
			}
			explicit[k] = struct{}{}
			if k == "<<" && n.Content[i].ShortTag() == "!!merge" {
				merge = n.Content[i+1]
				copies, err := mergeKeyCount(d.ctx, merge, 0, d.limits.MaxMergeCopies-d.mergeCopies)
				if err != nil {
					return nil, err
				}
				d.mergeCopies += copies
				continue
			}
			if _, err = d.value(n.Content[i], depth+1); err != nil {
				return nil, err
			}
			v, err := d.value(n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			if d.build {
				out[k] = v
			}
		}
		if merge != nil {
			defaults, err := d.merge(merge, depth+1)
			if err != nil {
				return nil, err
			}
			for _, m := range defaults {
				for k, v := range m {
					if err := d.ctx.Err(); err != nil {
						return nil, err
					}
					if _, ok := out[k]; !ok {
						out[k] = v
					}
				}
			}
		}
		return out, nil
	}
	return nil, ErrValue
}

func (d *decoder) merge(n *yaml.Node, depth int) ([]map[string]any, error) {
	// All alias chains and merge containers enter value and share its budgets.
	v, err := d.value(n, depth)
	if err != nil {
		return nil, err
	}
	target := n
	for target != nil && target.Kind == yaml.AliasNode {
		target = target.Alias
	}
	if target == nil {
		return nil, ErrValue
	}
	if target.Kind != yaml.MappingNode && target.Kind != yaml.SequenceNode {
		return nil, ErrValue
	}
	if !d.build {
		return nil, nil
	}
	if m, ok := v.(map[string]any); ok {
		return []map[string]any{m}, nil
	}
	seq, ok := v.([]any)
	if !ok {
		return nil, ErrValue
	}
	out := make([]map[string]any, 0, len(seq))
	for _, child := range seq {
		m, ok := child.(map[string]any)
		if !ok {
			return nil, ErrValue
		}
		out = append(out, m)
	}
	return out, nil
}

// ScalarKey resolves scalar alias keys without expanding their values.
func ScalarKey(n *yaml.Node) (string, error) {
	if n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", ErrComplexKey
	}
	return n.Value, nil
}

// CheckAST bounds traversal before recursive key validation or expansion.
func CheckAST(ctx context.Context, root *yaml.Node, maxNodes, maxDepth, maxAliases int) error {
	nodes, aliases := 0, 0
	var walk func(*yaml.Node, int) error
	walk = func(n *yaml.Node, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		nodes++
		if n == nil || nodes > maxNodes || depth > maxDepth {
			return ErrComplexity
		}
		if n.Kind == yaml.AliasNode {
			aliases++
			if aliases > maxAliases {
				return ErrComplexity
			}
		}
		for _, child := range n.Content {
			if err := walk(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root, 0)
}

// Count merge contributions without constructing maps. Duplicate keys are
// conservatively charged because considering them is still work.
func mergeKeyCount(ctx context.Context, n *yaml.Node, depth, remaining int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if n == nil || depth > 64 || remaining < 0 {
		return 0, ErrComplexity
	}
	if n.Kind == yaml.AliasNode {
		return mergeKeyCount(ctx, n.Alias, depth+1, remaining)
	}
	count := 0
	switch n.Kind {
	case yaml.MappingNode:
		count = len(n.Content) / 2
		if count > remaining {
			return 0, ErrComplexity
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			if i%512 == 0 {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
			}
			if n.Content[i].Value == "<<" && n.Content[i].ShortTag() == "!!merge" {
				count--
				c, err := mergeKeyCount(ctx, n.Content[i+1], depth+1, remaining-count)
				if err != nil {
					return 0, err
				}
				count += c
			}
		}
	case yaml.SequenceNode:
		for _, c := range n.Content {
			keys, err := mergeKeyCount(ctx, c, depth+1, remaining-count)
			if err != nil {
				return 0, err
			}
			count += keys
		}
	default:
		return 0, ErrValue
	}
	if count > remaining {
		return 0, ErrComplexity
	}
	return count, nil
}
