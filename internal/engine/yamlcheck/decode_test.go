package yamlcheck

import (
	"context"
	"errors"
	"go.yaml.in/yaml/v3"
	"strings"
	"testing"
)

func TestR50Decode(t *testing.T) {
	var n yaml.Node
	data := "a: &a {x: first, nested: {x: 1}}\nb: &b {x: second, y: 2}\nc: {<<: [*a, *b], y: 3}\nvalues: [null, true, 1, 9223372036854775808, 1.5, '1', !!binary YQ==]\n"
	if err := yaml.Unmarshal([]byte(data), &n); err != nil {
		t.Fatal(err)
	}
	m, err := DecodeMap(t.Context(), &n, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	c := m["c"].(map[string]any)
	if c["x"] != "first" || c["y"] != 3 {
		t.Fatalf("merge: %v", c)
	}
	values := m["values"].([]any)
	if values[0] != nil || values[1] != true || values[3] != uint64(9223372036854775808) || values[6] != "a" {
		t.Fatalf("scalar types: %#v", values)
	}
}
func TestR50DecodeBudgets(t *testing.T) {
	for _, data := range []string{
		"a: &a !!binary " + strings.Repeat("YWFh", 4096) + "\nb: [" + strings.Repeat("*a,", 100) + "]",
		"a: &a [*a]",
		"key: &k a\n*k: 1\na: 2",
	} {
		var n yaml.Node
		if err := yaml.Unmarshal([]byte(data), &n); err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeMap(t.Context(), &n, Limits{MaxExpandedBytes: 65536}); err == nil {
			t.Fatal("unbounded expansion accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := DecodeMap(ctx, &yaml.Node{}, Limits{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
