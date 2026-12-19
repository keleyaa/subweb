package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR50ExpansionErrorMapping(t *testing.T) {
	body := "proxies: []\na: &a !!binary " + strings.Repeat("YWFh", 2200) + "\nb: &b [" + strings.Repeat("*a,", 10) + "]\nc: &c [" + strings.Repeat("*b,", 10) + "]\nd: &d [" + strings.Repeat("*c,", 10) + "]\ne: [" + strings.Repeat("*d,", 149) + "*d]"
	if len(body) != 9399 || len(base64.StdEncoding.EncodeToString([]byte(body))) != 12532 {
		t.Fatal("inline DAG fixture size changed")
	}
	for _, inline := range []bool{false, true} {
		e := dnsFixtureEngine(body)
		opts := dnsOptions(ir.TargetClash)
		status := 502
		if inline {
			opts.SourceURLs = []string{base64.StdEncoding.EncodeToString([]byte(body))}
			status = 400
		}
		for _, run := range []func(context.Context, ir.ConversionOptions) (Output, error){e.Convert, e.Inspect} {
			for _, workers := range []int{1, 4} {
				var wg sync.WaitGroup
				for range workers {
					wg.Go(func() {
						_, err := run(t.Context(), opts)
						var ce Error
						if !errors.As(err, &ce) || ce.Status != status || ce.Code != "parse_failed" || len(ce.Detail) > 128 {
							t.Errorf("inline=%v workers=%d error=%v", inline, workers, err)
						}
					})
				}
				wg.Wait()
			}
		}
	}
}

func TestR50ConvertUniqueCancellation(t *testing.T) {
	var b strings.Builder
	b.WriteString("proxies: []\n")
	for i := range 150000 {
		fmt.Fprintf(&b, "k%d: 1\n", i)
	}
	e := dnsFixtureEngine(b.String())
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := e.Convert(ctx, dnsOptions(ir.TargetClash))
	var failure Error
	// A fast run can finish parsing before the deadline and find no nodes.
	if !errors.Is(err, context.DeadlineExceeded) && (!errors.As(err, &failure) || failure.Code != "no_nodes") {
		t.Fatalf("unexpected result for a canceled or empty subscription: %v", err)
	}
	t.Logf("r50_timing_ns=%d limit_ns=200000000", time.Since(start).Nanoseconds())
}
