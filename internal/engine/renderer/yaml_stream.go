package renderer

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Large generated profiles contain no aliases. Write their block collections
// directly to bound encoding overhead in addition to the retained output tree.
// Go quoted strings use the double-quoted escape sequences supported by YAML.
func encodeLargeYAML(ctx context.Context, root *yaml.Node) ([]byte, error) {
	dst := renderWriter{ctx: ctx}
	out := bufio.NewWriterSize(&dst, 32<<10)
	write := func(s string) error { _, err := io.WriteString(out, s); return err }
	var quoted []byte
	quote := func(value string) error {
		quoted = strconv.AppendQuote(quoted[:0], value)
		_, err := out.Write(quoted)
		return err
	}
	scalar := func(n *yaml.Node) error {
		if n == nil || n.Kind != yaml.ScalarNode || n.Anchor != "" {
			return ErrTextField
		}
		switch n.ShortTag() {
		case "!!str":
			if !utf8.ValidString(n.Value) {
				if err := write("!!binary "); err != nil {
					return err
				}
				return quote(base64.StdEncoding.EncodeToString([]byte(n.Value)))
			}
			return quote(n.Value)
		case "!!int", "!!float", "!!bool", "!!null":
			return write(n.Value)
		case "!!timestamp", "!!binary":
			if err := write(n.ShortTag() + " "); err != nil {
				return err
			}
			return quote(n.Value)
		default:
			return ErrTextField
		}
	}
	inline := func(n *yaml.Node) bool { return n == nil || n.Kind == yaml.ScalarNode || len(n.Content) == 0 }
	var node func(*yaml.Node, int) error
	node = func(n *yaml.Node, indent int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if indent > 160 {
			return ErrRenderLimit
		}
		if n == nil || n.Anchor != "" {
			return ErrTextField
		}
		switch n.Kind {
		case yaml.ScalarNode:
			return scalar(n)
		case yaml.SequenceNode, yaml.MappingNode:
			if len(n.Content) == 0 {
				if n.Kind == yaml.MappingNode {
					return write("{}")
				}
				return write("[]")
			}
			step := 1
			if n.Kind == yaml.MappingNode {
				step = 2
				if len(n.Content)%2 != 0 {
					return ErrTextField
				}
			}
			for i := 0; i < len(n.Content); i += step {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := write(strings.Repeat(" ", indent)); err != nil {
					return err
				}
				value := n.Content[i]
				if step == 2 {
					// YAML simple keys are limited to 1,024 characters. Keep a
					// conservative bound that also covers quoted escape expansion.
					explicit := value != nil && len(value.Value) > 128
					if explicit {
						if err := write("? "); err != nil {
							return err
						}
					}
					if err := scalar(value); err != nil {
						return err
					}
					if explicit {
						if err := write("\n" + strings.Repeat(" ", indent)); err != nil {
							return err
						}
					}
					if err := write(":"); err != nil {
						return err
					}
					value = n.Content[i+1]
				} else if err := write("-"); err != nil {
					return err
				}
				if inline(value) {
					if err := write(" "); err != nil {
						return err
					}
					if err := node(value, indent+2); err != nil {
						return err
					}
					if err := write("\n"); err != nil {
						return err
					}
				} else {
					if err := write("\n"); err != nil {
						return err
					}
					if err := node(value, indent+2); err != nil {
						return err
					}
				}
			}
			return nil
		default:
			return ErrTextField
		}
	}
	if err := node(root, 0); err != nil {
		return nil, fmt.Errorf("encode yaml: %w", err)
	}
	if err := out.Flush(); err != nil {
		return nil, err
	}
	return dst.buf.Bytes(), nil
}

func largeYAML(root *yaml.Node) bool {
	remaining := 20000
	var walk func(*yaml.Node) bool
	walk = func(n *yaml.Node) bool {
		remaining--
		if remaining <= 0 {
			return true
		}
		for _, child := range n.Content {
			if walk(child) {
				return true
			}
		}
		return false
	}
	return walk(root)
}
