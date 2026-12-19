package engine

import (
	"errors"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestR56BOMPrefixConversion(t *testing.T) {
	const sourceURL = "https://feed.example/sub"
	const prefix = "\uFEFF\uFEFF\na{\"proxies\":[], "
	const suffix = "a}\n"
	for _, size := range []string{"130k", "4MiB"} {
		t.Run(size, func(t *testing.T) {
			count, maxAlloc := 130000, uint64(8<<20)
			if size == "4MiB" {
				count = (parser.MaxSubscriptionSize - len(prefix) - len(suffix)) / 2
				maxAlloc = 64 << 20
			}
			body := prefix + strings.Repeat("a,", count) + suffix
			if size == "4MiB" {
				body += strings.Repeat("\n", parser.MaxSubscriptionSize-len(body))
			}
			fetcher := dialerFetcher{sourceURL: body}
			engine := New(fetcher, ruleset.New(fetcher, 1, 1, 0))
			opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{sourceURL}}
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			out, err := engine.Convert(t.Context(), opts)
			elapsed := time.Since(start)
			runtime.ReadMemStats(&after)
			var failure Error
			if len(out.Body) != 0 || !errors.As(err, &failure) || failure.Status != http.StatusBadGateway || failure.Code != "parse_failed" {
				t.Fatalf("subscription produced %d bytes, err=%v", len(out.Body), err)
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= maxAlloc {
				t.Fatalf("rejection allocated %d bytes, want under %d", allocated, maxAlloc)
			}
			t.Logf("input=%d allocated=%d elapsed=%s", len(body), after.TotalAlloc-before.TotalAlloc, elapsed)
		})
	}
}
