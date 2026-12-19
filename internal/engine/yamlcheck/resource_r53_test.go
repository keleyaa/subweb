package yamlcheck

import (
	"context"
	"errors"
	"runtime"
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
	for _, separator := range []string{"\r", "\u0085", "\u2028", "\u2029", "\r\n"} {
		valid := strings.ReplaceAll("a: |\n  ©€\nb: []\n", "\n", separator)
		if err := Precheck(t.Context(), []byte(valid), limits); err != nil {
			t.Errorf("YAML line separator %q: %v", separator, err)
		}
		invalid := strings.ReplaceAll("a: |\n  value\nb: {a,b,c,d,e,f}\n", "\n", separator)
		if err := Precheck(t.Context(), []byte(invalid), limits); !errors.Is(err, errYAMLStructure) {
			t.Errorf("YAML line separator %q escaped the flow budget: %v", separator, err)
		}
	}
}

func TestR53LargeBlockScalarPrecheck(t *testing.T) {
	flow := "proxies: {" + strings.Repeat("a,", 1900000) + "a}\n"
	limits := PrecheckLimits{Collections: 75000, Commas: 150000, Entries: 50000, Mappings: 75000, Lines: 150000, Depth: 64}
	for _, prefix := range []string{
		"a:\n  |\n \"\n", "a:\n  |\n '\n", "a:\n  >\n \"\n",
		"a:\n  &label |\n \"\n", "? a\n:\n  |\n \"\n", "---\na:\n  |1\n \"\n",
	} {
		body := []byte(prefix + flow + "\"\n")
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		err := Precheck(t.Context(), body, limits)
		elapsed := time.Since(start)
		runtime.ReadMemStats(&after)
		if !errors.Is(err, errYAMLStructure) || after.TotalAlloc-before.TotalAlloc >= 8<<20 {
			t.Fatalf("precheck err=%v allocated=%d", err, after.TotalAlloc-before.TotalAlloc)
		}
		ctx := t.Context()
		if allocs := testing.AllocsPerRun(5, func() { _ = Precheck(ctx, body, limits) }); allocs > 4 {
			t.Fatalf("precheck used %.0f allocations", allocs)
		}
		t.Logf("input=%d allocated=%d r53_timing_ns=%d limit_ns=100000000", len(body), after.TotalAlloc-before.TotalAlloc, elapsed.Nanoseconds())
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
