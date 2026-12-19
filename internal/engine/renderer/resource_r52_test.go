package renderer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR52JSONStreaming(t *testing.T) {
	// Control-byte escaping exceeds the writer budget without a full encoded buffer.
	value := make([]string, 768)
	for i := range value {
		value[i] = strings.Repeat("\x01", 16<<10)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	body, err := marshalIndentContext(t.Context(), value)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrRenderLimit) || body != nil {
		t.Fatalf("body=%d err=%v", len(body), err)
	}
	t.Logf("allocated=%d", after.TotalAlloc-before.TotalAlloc)
	ceiling := uint64(210 << 20)
	if r52Race {
		ceiling = 500 << 20
	} // Race builds disable encoder buffer pooling.
	if after.TotalAlloc-before.TotalAlloc > ceiling {
		t.Fatal("JSON encoder buffered oversized output")
	}
	got, err := marshalIndentContext(t.Context(), map[string]any{"z": "<", "a": 1})
	if err != nil || !bytes.Equal(got, []byte("{\n  \"a\": 1,\n  \"z\": \"<\"\n}\n")) {
		t.Fatalf("%s %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = marshalIndentContext(ctx, value); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestR52ScalarNodeBytes(t *testing.T) {
	n := ir.ProxyNode{Password: strings.Repeat("\x01", 2<<20)}
	if allocations := testing.AllocsPerRun(10, func() { _ = scalarNodeBytes(n) }); allocations != 0 {
		t.Fatalf("allocations=%g", allocations)
	}
	if scalarNodeBytes(n) < len(n.Password) {
		t.Fatal("undercharged")
	}
}
func TestR52NameCollisions(t *testing.T) {
	base := strings.Repeat("a", 500)
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		t.Run(string(target), func(t *testing.T) {
			p := ir.CompiledPlan{Target: target}
			for i := range 10000 {
				p.Nodes = append(p.Nodes, ir.ProxyNode{Name: base + fmt.Sprintf("%014b", i)})
			}
			// Binary suffixes become delimiter-only names, all sanitized to the same base.
			for i := range p.Nodes {
				p.Nodes[i].Name = strings.NewReplacer("0", ",", "1", ";").Replace(p.Nodes[i].Name)
			}
			runtime.GC()
			var a, b runtime.MemStats
			runtime.ReadMemStats(&a)
			start := time.Now()
			q := normalizeTextNames(p)
			elapsed := time.Since(start)
			runtime.ReadMemStats(&b)
			if len(q.Nodes) != len(p.Nodes) {
				t.Fatalf("got %d names, want %d", len(q.Nodes), len(p.Nodes))
			}
			for i, node := range q.Nodes {
				want := base
				if i > 0 {
					want += " " + strconv.Itoa(i+1)
				}
				if node.Name != want {
					t.Fatalf("name %d did not use the next collision suffix", i)
				}
			}
			allocated, allocations := b.TotalAlloc-a.TotalAlloc, b.Mallocs-a.Mallocs
			t.Logf("allocated=%d allocations=%d r52_timing_ns=%d limit_ns=100000000", allocated, allocations, elapsed.Nanoseconds())
			// Allow for the plan copy and map growth, and a fixed number of
			// allocations per name. Reprobing old suffixes exceeds this bound.
			if allocated > 32<<20 || allocations > uint64(8*len(p.Nodes)+512) {
				t.Fatal("collision budget exceeded")
			}
		})
	}
}
func TestR52YAMLWriterError(t *testing.T) {
	// A small DOM with a large scalar stays on the standard yaml.v3 path.
	root := anyToYAMLNode(map[string]any{"large": strings.Repeat("\x01", 20<<20)})
	_, err := encodeYAMLDocumentContext(t.Context(), root)
	if !errors.Is(err, ErrRenderLimit) {
		t.Fatalf("lost writer error %v", err)
	}
}

func TestR52NormalizeCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := normalizeTextNamesContext(ctx, ir.CompiledPlan{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestR52FakeIPRegex(t *testing.T) {
	entry := "DOMAIN-REGEX," + strings.Repeat("()", 1800000) + ",fake-ip"
	start := time.Now()
	_, issue := fakeIPRule(entry)
	elapsed := time.Since(start)
	if issue != "正则表达式超过长度上限" {
		t.Fatalf("long regex missed the length guard: %q", issue)
	}
	if allocs := testing.AllocsPerRun(5, func() { _, _ = fakeIPRule(entry) }); allocs != 0 {
		t.Fatalf("long regex rejection allocated %.0f times", allocs)
	}
	t.Logf("r52_timing_ns=%d limit_ns=20000000", elapsed.Nanoseconds())
	if _, issue := fakeIPRule("DOMAIN-REGEX,^example[.]com$,fake-ip"); issue != "" {
		t.Fatal(issue)
	}
	boundary := strings.Repeat("a", 4096)
	if _, issue := fakeIPRule("DOMAIN-REGEX," + boundary + ",fake-ip"); issue != "" {
		t.Fatalf("4096-byte regex rejected: %s", issue)
	}
	if _, issue := fakeIPRule("DOMAIN-REGEX," + boundary + "a,fake-ip"); issue != "正则表达式超过长度上限" {
		t.Fatalf("4097-byte regex missed the length guard: %q", issue)
	}
}

func TestR52FakeIPRegexCount(t *testing.T) {
	entries := make([]string, 2049)
	for i := range entries {
		entries[i] = "DOMAIN-REGEX,^example[.]com$,fake-ip"
	}
	d := ir.SemanticDNS{EnhancedMode: "fake-ip", FakeIPFilterMode: "rule", FakeIPFilter: entries, RawMihomoDNS: map[string]any{"fake-ip-filter": entries}}
	var meta ir.SourceMeta
	if err := filterDNSRuleSetsContext(t.Context(), &d, nil, false, &meta); err != nil {
		t.Fatal(err)
	}
	if got, ok := d.RawMihomoDNS["fake-ip-filter"].([]string); !ok || len(got) != 2048 {
		t.Fatal("regex count was not bounded")
	}
	meta.FinalizeWarnings()
	if len(meta.Warnings) == 0 {
		t.Fatal("missing regex count diagnostic")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := filterDNSRuleSetsContext(ctx, &d, nil, false, &meta); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
