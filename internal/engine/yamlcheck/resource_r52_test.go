package yamlcheck

import (
	"context"
	"errors"
	"fmt"
	"go.yaml.in/yaml/v3"
	"runtime"
	"testing"
	"time"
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
			_, err := DecodeMap(t.Context(), root, Limits{})
			elapsed := time.Since(start)
			runtime.ReadMemStats(&b)
			if !errors.Is(err, ErrComplexity) {
				t.Fatal(err)
			}
			t.Logf("elapsed=%s allocated=%d", elapsed, b.TotalAlloc-a.TotalAlloc)
			if elapsed > 20*time.Millisecond || b.TotalAlloc-a.TotalAlloc > 16<<20 {
				t.Fatal("merge preflight exceeded budget")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := DecodeMap(ctx, root, Limits{}); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}
