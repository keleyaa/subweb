package yamlcheck

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestR52InlineMergeBudget(t *testing.T) {
	for _, fixture := range [][2]int{{50, 50000}, {59, 150000}} {
		t.Run(fmt.Sprint(fixture), func(t *testing.T) {
			root := &yaml.Node{Kind: yaml.MappingNode}
			for i := range fixture[1] {
				root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: fmt.Sprint(i)}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "v"})
			}
			for range fixture[0] {
				root = &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}, root}}
			}
			runtime.GC()
			var a, b runtime.MemStats
			runtime.ReadMemStats(&a)
			start := time.Now()
			got, err := DecodeMap(t.Context(), root, Limits{})
			elapsed := time.Since(start)
			runtime.ReadMemStats(&b)
			if !errors.Is(err, ErrComplexity) || got != nil {
				t.Fatalf("merge preflight result=%v err=%v", got, err)
			}
			t.Logf("allocated=%d r52_timing_ns=%d limit_ns=20000000", b.TotalAlloc-a.TotalAlloc, elapsed.Nanoseconds())
			if b.TotalAlloc-a.TotalAlloc > 16<<20 {
				t.Fatal("merge preflight exceeded budget")
			}
			d := decoder{ctx: t.Context(), limits: (Limits{}).defaults(), stack: make(map[*yaml.Node]bool)}
			_, err = d.value(root, 0)
			// The preflight may charge the leaf's keys, but must stop
			// before traversing its values or revisiting that leaf. Allow
			// one extra mapping and merge key when the copy budget is spent.
			maxSteps := fixture[1] + 2*(fixture[0]-1) + 1 + 2
			if !errors.Is(err, ErrComplexity) || d.nodes > 2 || d.mergeCopies > 50000 || d.mergeSteps > maxSteps {
				t.Fatalf("merge preflight err=%v nodes=%d copies=%d steps=%d", err, d.nodes, d.mergeCopies, d.mergeSteps)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := DecodeMap(ctx, root, Limits{}); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}
