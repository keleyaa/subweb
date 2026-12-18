package parser

import (
	"bytes"
	"encoding/base64"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR48JSONLarge(t *testing.T) {
	data := []byte(`{"outbounds":[` + strings.Repeat(`{},`, 1_398_087) + `{}]}`)
	t.Run("single", func(t *testing.T) { parseLarge48(t, data, 1, "JSON structure too complex") })
	t.Run("four", func(t *testing.T) { parseLarge48(t, data, 4, "JSON structure too complex") })
	t.Run("scalars", func(t *testing.T) {
		// Exactly one million tokens. Even malformed scalar candidates
		// would otherwise allocate a slot in each tag/diagnostic pass.
		raw := []byte(`{"outbounds":[{},` + strings.Repeat("0,  ", 999_992) + `0]}`)
		parseLarge48(t, raw, 4, "JSON structure too complex")
	})
	t.Run("base64", func(t *testing.T) {
		raw := []byte(`{"outbounds":[` + strings.Repeat(`{},`, 1_048_560) + `{}]}`)
		parseLarge48(t, base64.StdEncoding.AppendEncode(nil, raw), 1, "JSON structure too complex")
	})
	t.Run("valid", func(t *testing.T) { parseLarge48(t, largeSingBox48(), 4, "") })
}

func parseLarge48(t *testing.T, data []byte, workers int, wantErr string) {
	t.Helper()
	if len(data) < MaxSubscriptionSize*9/10 || len(data) > MaxSubscriptionSize {
		t.Fatalf("fixture size %d is not near 4 MiB", len(data))
	}
	checkParseBudget(t, data, workers, wantErr)
}

// Give each reader an independent input buffer. Measure just the calls, not
// fixture construction. The isolated cgroup gate also includes the fixtures.
func checkParseBudget(t *testing.T, data []byte, workers int, wantErr string) {
	t.Helper()
	inputs := make([][]byte, workers)
	inputs[0] = data
	for i := 1; i < workers; i++ {
		inputs[i] = bytes.Clone(data)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, input := range inputs {
		wg.Go(func() {
			<-start
			p, err := ParseSubscription(input, ir.SourceMeta{})
			if wantErr == "" {
				if err != nil || len(p.Nodes) != maxNodes || p.RejectedCount != 0 || p.Nodes[maxNodes-1].Name != "n4999" {
					t.Errorf("nodes=%d rejected=%d err=%v", len(p.Nodes), p.RejectedCount, err)
				}
			} else if err == nil || err.Error() != wantErr || len(p.Nodes) != 0 || p.RejectedCount != 0 || p.Meta.Format != "" {
				t.Errorf("partial format=%q nodes=%d rejected=%d err=%.150v", p.Meta.Format, len(p.Nodes), p.RejectedCount, err)
			}
		})
	}
	close(start)
	wg.Wait()
	runtime.ReadMemStats(&after)
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("workers=%d bytes=%d allocated=%.2f MiB", workers, len(data), float64(allocated)/(1<<20))
	if wantErr != "" && allocated >= uint64(workers)*(64<<20) {
		t.Errorf("allocated %d bytes, want less than 64 MiB per worker", allocated)
	}
}
