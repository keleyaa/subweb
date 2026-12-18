package renderer

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestR50LargeYAMLSemantics(t *testing.T) {
	values := map[string]any{
		"strings":                        []any{"", "null", "true", "1.5", "a\nb\t\x00", "a\u0085b\u0080c\u007f\ufffe\uffff", "a\u2028b\u2029c", "中文😀", "a: [b] #c"},
		"numbers":                        []any{nil, true, false, 1.5, int64(-9223372036854775808), uint64(18446744073709551615), math.Inf(1), math.Inf(-1), math.NaN()},
		"nested":                         []any{map[string]any{}, []any{}, map[string]any{"x": []any{map[string]any{"y": "z"}}}},
		"time":                           time.Date(2026, 12, 18, 1, 2, 3, 0, time.UTC),
		strings.Repeat("long-key-", 256): "long mapping keys stay valid",
	}
	root := anyToYAMLNode(values)
	root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "binary"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!binary", Value: "aGVsbG8="})
	got, err := encodeLargeYAML(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	want, err := yaml.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	canonical := func(body []byte) []byte {
		t.Helper()
		var value any
		if err := yaml.Unmarshal(body, &value); err != nil {
			t.Fatal(err)
		}
		encoded, err := yaml.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	if !bytes.Equal(canonical(got), canonical(want)) {
		t.Fatalf("large YAML changed scalar or collection semantics\ngot %s\nwant %s", got, want)
	}
}

func TestR50LargeYAMLGuards(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := encodeLargeYAML(ctx, anyToYAMLNode("ok")); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled encoding returned %v", err)
	}
	for _, node := range []*yaml.Node{
		nil,
		{Kind: yaml.AliasNode},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: string([]byte{0xff})},
		{Kind: yaml.ScalarNode, Tag: "!!str", Anchor: "anchor", Value: "x"},
		{Kind: yaml.MappingNode, Content: []*yaml.Node{anyToYAMLNode("key"), nil}},
	} {
		if _, err := encodeLargeYAML(t.Context(), node); !errors.Is(err, ErrTextField) {
			t.Fatalf("invalid node returned %v", err)
		}
	}
	writer := renderWriter{ctx: t.Context()}
	block := make([]byte, 1<<20)
	for range 64 {
		if _, err := writer.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := writer.Write([]byte{'x'}); !errors.Is(err, ErrRenderLimit) {
		t.Fatalf("output limit returned %v", err)
	}
}
