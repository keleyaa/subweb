package yamlcheck

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestR53BlockScalarPrecheck(t *testing.T) {
	limits := PrecheckLimits{Collections: 16, Commas: 4, Entries: 16, Mappings: 32, Lines: 32, Depth: 8}
	for _, header := range []string{"a:\n  |\n \"", "a:\n  |-\n '", "a:\n  >\n \"", "a:\n  &label |\n \"", "? a\n:\n  |\n \"", "---\na:\n  |1\n \""} {
		t.Run(header, func(t *testing.T) {
			body := []byte(header + "\nproxies: {a,b,c,d,e,f}\n")
			if err := Precheck(t.Context(), body, limits); !errors.Is(err, errYAMLStructure) {
				t.Fatalf("flow keys after block scalar escaped their budget: %v", err)
			}
		})
	}
	for _, raw := range []string{
		"a:\n  |\n \"\nproxies: []", "a:\n   |2\n  {'a': \"b\"}\n",
		"- |\n \"a {b}\"\n- value\n", "a: >-\n  \"{some text}\"\n",
		"a: 'don''t\n  {count, this}'\nb: []",
		"a: \"continued\\\n  string\"\nb: []",
		"a:\n  |\n    quotes {in, block}\nb: []\n...\n",
	} {
		if err := Precheck(t.Context(), []byte(raw), limits); err != nil {
			t.Errorf("valid document %q: %v", raw, err)
		}
	}
	for _, raw := range []string{"a: 'open\nb: {}", "a: \"open" + strings.Repeat("\nb: [a, b, c, d, e, f]", 2) + "\n  closed\""} {
		if err := Precheck(t.Context(), []byte(raw), limits); !errors.Is(err, errYAMLStructure) {
			t.Errorf("unclosed or unbounded multiline quote: %v", err)
		}
	}
}

func TestR53MergeSequences(t *testing.T) {
	for _, tc := range []struct {
		yaml string
		want error
	}{
		{"a: &a {}\nb: {<<: [[*a]]}", ErrValue},
		{"a: &a {<<: *a}", ErrComplexity},
		{"a: &a {v: 1}\nb: {<<: [*a, {w: 2}]}", nil},
	} {
		var n yaml.Node
		if err := yaml.Unmarshal([]byte(tc.yaml), &n); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		_, err := DecodeMap(ctx, &n, Limits{})
		cancel()
		if !errors.Is(err, tc.want) {
			t.Errorf("%q got %v want %v", tc.yaml, err, tc.want)
		}
	}
}
