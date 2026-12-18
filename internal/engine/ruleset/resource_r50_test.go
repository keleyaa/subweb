package ruleset

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestR50ClashPrecheck(t *testing.T) {
	flowLine := "k: " + strings.Repeat("[", 500) + "x" + strings.Repeat("]", 500) + "\n"
	for name, body := range map[string]string{
		"deep":     "payload: [a]\nmeta: " + strings.Repeat("[", 8000) + "x" + strings.Repeat("]", 8000),
		"no-comma": "payload: [a]\n" + strings.Repeat(flowLine, (4<<20)/len(flowLine)),
		"nel":      "payload:\u0085" + strings.Repeat("- a\u0085", (4<<20)/len("- a\u0085")),
		"ls":       "payload:\u2028" + strings.Repeat("- a\u2028", (4<<20)/len("- a\u2028")),
		"ps":       "payload:\u2029" + strings.Repeat("- a\u2029", (4<<20)/len("- a\u2029")),
		"mapping":  strings.Repeat("k: abcdefghijklmnop\n", 220000),
	} {
		t.Run(name, func(t *testing.T) {
			data := []byte(body)
			for _, workers := range []int{1, 4} {
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				start := time.Now()
				var wg sync.WaitGroup
				for range workers {
					wg.Go(func() {
						if err := precheckClashPayload(t.Context(), data); err == nil {
							t.Error("dense ruleset accepted before AST")
						}
					})
				}
				wg.Wait()
				elapsed := time.Since(start)
				runtime.ReadMemStats(&after)
				if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= uint64(workers)*16<<20 {
					t.Fatalf("precheck allocated %d", allocated)
				}
				t.Logf("bytes=%d workers=%d elapsed=%s allocated=%d", len(data), workers, elapsed, after.TotalAlloc-before.TotalAlloc)
			}
		})
	}
}

func TestR50ClashUniqueResource(t *testing.T) {
	for _, n := range []int{50000, 150000} {
		var b strings.Builder
		b.WriteString("payload: [a.example]\n")
		for i := range n {
			fmt.Fprintf(&b, "k%d: 1\n", i)
		}
		data := []byte(b.String())
		for _, workers := range []int{1, 4} {
			t.Run(fmt.Sprintf("%d/%d", n, workers), func(t *testing.T) {
				var wg sync.WaitGroup
				for range workers {
					wg.Go(func() {
						ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
						defer cancel()
						start := time.Now()
						_, err := parseClashPayloadItems(ctx, data)
						elapsed := time.Since(start)
						if elapsed > 200*time.Millisecond {
							t.Errorf("slow cancellation %s", elapsed)
						}
						t.Logf("elapsed=%s err=%v", elapsed, err)
					})
				}
				wg.Wait()
			})
		}
	}
}
