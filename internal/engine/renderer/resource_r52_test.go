package renderer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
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
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		t.Run(string(target), func(t *testing.T) {
			p := ir.CompiledPlan{Target: target}
			for i := range 10000 {
				p.Nodes = append(p.Nodes, ir.ProxyNode{Name: strings.Repeat("a", 500) + fmt.Sprintf("%014b", i)})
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
			seen := map[string]bool{}
			for _, n := range q.Nodes {
				if seen[n.Name] {
					t.Fatal("duplicate")
				}
				seen[n.Name] = true
			}
			t.Logf("elapsed=%s allocated=%d", elapsed, b.TotalAlloc-a.TotalAlloc)
			deadline := 50 * time.Millisecond
			if os.Getenv("R52_RESOURCE_CHECK") == "1" {
				deadline = 100 * time.Millisecond
			}
			if r52Race {
				deadline = 5 * time.Second
			}
			if elapsed > deadline || b.TotalAlloc-a.TotalAlloc > 32<<20 {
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
	if _, issue := fakeIPRule(entry); issue == "" {
		t.Fatal("long regex accepted")
	}
	if time.Since(start) > 20*time.Millisecond {
		t.Fatal("regex parsing was not bounded")
	}
	if _, issue := fakeIPRule("DOMAIN-REGEX,^example[.]com$,fake-ip"); issue != "" {
		t.Fatal(issue)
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
