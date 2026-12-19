package yamlcheck

import (
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestR55StreamBOMBudget(t *testing.T) {
	limits := PrecheckLimits{Collections: 4, Commas: 2, Entries: 4, Mappings: 4, Lines: 12, Depth: 8}
	for _, tc := range []struct{ name, prefix string }{
		{"double", "\uFEFF\uFEFF"},
		{"triple", "\uFEFF\uFEFF\uFEFF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.prefix + "[red, green, blue, yellow]\n#" + strings.Repeat(" ", 3800000) + "\n")
			ctx := t.Context()
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			err := Precheck(ctx, body, limits)
			elapsed := time.Since(start)
			runtime.ReadMemStats(&after)
			if !errors.Is(err, errYAMLStructure) || errors.Is(err, ErrLineBOMStructure) {
				t.Fatalf("unexpected stream BOM budget result: %v", err)
			}
			allocated := after.TotalAlloc - before.TotalAlloc
			if allocated >= 8<<20 {
				t.Fatalf("precheck allocated %d bytes", allocated)
			}
			if allocs := testing.AllocsPerRun(5, func() { _ = Precheck(ctx, body, limits) }); allocs > 4 {
				t.Fatalf("precheck used %.0f allocations", allocs)
			}
			t.Logf("input=%d allocated=%d r55_timing_ns=%d limit_ns=20000000", len(body), allocated, elapsed.Nanoseconds())
		})
	}
}

func TestR55StreamBOMResources(t *testing.T) {
	flow := "{" + strings.Repeat("a,", 1900000) + "a}\n"
	for _, tc := range []struct {
		name   string
		prefix string
		limits PrecheckLimits
	}{
		{"subscription", "\uFEFF\uFEFF", PrecheckLimits{Collections: 100000, Commas: 150000, Entries: 150000, Mappings: 200000, Lines: 300000, Depth: 64}},
		{"ruleset", "\uFEFF\uFEFF\uFEFF", PrecheckLimits{Collections: 75000, Commas: 120000, Entries: 60000, Mappings: 75000, Lines: 150000, Depth: 64}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.prefix + flow)
			ctx := t.Context()
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			err := Precheck(ctx, body, tc.limits)
			elapsed := time.Since(start)
			runtime.ReadMemStats(&after)
			allocated := after.TotalAlloc - before.TotalAlloc
			if !errors.Is(err, errYAMLStructure) || errors.Is(err, ErrLineBOMStructure) || allocated >= 8<<20 {
				t.Fatalf("stream BOM precheck err=%v allocated=%d", err, allocated)
			}
			if allocs := testing.AllocsPerRun(5, func() { _ = Precheck(ctx, body, tc.limits) }); allocs > 4 {
				t.Fatalf("precheck used %.0f allocations", allocs)
			}
			t.Logf("input=%d allocated=%d r55_timing_ns=%d limit_ns=20000000", len(body), allocated, elapsed.Nanoseconds())
		})
	}
}

func TestR55LegalBOMPrecheck(t *testing.T) {
	limits := PrecheckLimits{Collections: 2, Commas: 2, Entries: 4, Mappings: 4, Lines: 12, Depth: 8}
	for _, body := range []string{
		"\uFEFF{proxies: []}\n",
		"\uFEFF\uFEFF{proxies: []}\n",
		"\uFEFF\uFEFF\uFEFFa: |\n  \uFEFFtext {a,b,c,d,e}\n",
	} {
		if err := Precheck(t.Context(), []byte(body), limits); err != nil {
			t.Fatalf("valid BOM document rejected: %v", err)
		}
	}
}
