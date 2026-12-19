package yamlcheck

import (
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestR54LineBOMPrecheck(t *testing.T) {
	limits := PrecheckLimits{Collections: 100000, Commas: 150000, Entries: 150000, Mappings: 200000, Lines: 300000, Depth: 64}
	flow := "k: {" + strings.Repeat("a,", 1900000) + "a}\n"
	for _, tc := range []struct{ name, prefix string }{
		{"pipe-explicit", "a: |1\n\uFEFF "},
		{"pipe-auto", "a: |\n\uFEFF "},
		{"comment", "a: 1\n\uFEFF# "},
		{"space-flow", "a: 1\n\uFEFF  "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.prefix + flow)
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			err := Precheck(t.Context(), body, limits)
			elapsed := time.Since(start)
			runtime.ReadMemStats(&after)
			if !errors.Is(err, errYAMLStructure) || !errors.Is(err, ErrLineBOMStructure) || err.Error() != errYAMLStructure.Error() {
				t.Fatalf("line BOM hid a dense YAML mapping: %v", err)
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 8<<20 {
				t.Fatalf("precheck allocated %d bytes", allocated)
			}
			ctx := t.Context()
			if allocs := testing.AllocsPerRun(5, func() { _ = Precheck(ctx, body, limits) }); allocs > 4 {
				t.Fatalf("precheck used %.0f allocations", allocs)
			}
			t.Logf("input=%d allocated=%d r54_timing_ns=%d limit_ns=20000000", len(body), after.TotalAlloc-before.TotalAlloc, elapsed.Nanoseconds())
		})
	}
}

func TestR54LegalBOMPrecheck(t *testing.T) {
	limits := PrecheckLimits{Collections: 16, Commas: 8, Entries: 16, Mappings: 32, Lines: 32, Depth: 8}
	for _, body := range []string{
		"\uFEFFproxies: [{name: node, type: trojan}]\n",
		"a: |\n  \uFEFFtext\nproxies: []\n",
		"a: |1\n \uFEFFtext {a,b,c,d,e,f,g,h,i,j}\n",
		"# " + strings.Repeat("{a,", 1200000) + "\nproxies: []\n",
	} {
		if err := Precheck(t.Context(), []byte(body), limits); err != nil {
			t.Fatalf("valid BOM or comment rejected: %v", err)
		}
	}
}

func TestR54StructureClassification(t *testing.T) {
	limits := PrecheckLimits{Collections: 4, Commas: 2, Entries: 4, Mappings: 4, Lines: 12, Depth: 8}
	flow := "k: {a,a,a,a}\n"
	for _, prefix := range []string{"", "\uFEFF", "a: 1\n", "\uFEFFa: 1\n"} {
		err := Precheck(t.Context(), []byte(prefix+flow), limits)
		if !errors.Is(err, errYAMLStructure) || errors.Is(err, ErrLineBOMStructure) {
			t.Fatalf("ordinary structural rejection changed classification: %v", err)
		}
	}
}
