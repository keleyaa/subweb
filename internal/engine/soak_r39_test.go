//go:build subweb_soak

package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
)

type soak39Fetcher struct{ list []byte }

func (f soak39Fetcher) Fetch(_ context.Context, u, _ string) (netguard.FetchResult, error) {
	switch u {
	case "https://fixture.example/sub":
		return netguard.FetchResult{Body: []byte("proxies:\n  - {name: test, type: trojan, server: node.example, port: 443, password: sample}\n")}, nil
	case "https://fixture.example/config":
		return netguard.FetchResult{Body: []byte("[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy,https://fixture.example/list\n")}, nil
	case "https://fixture.example/list":
		return netguard.FetchResult{Body: f.list}, nil
	default:
		return netguard.FetchResult{}, fmt.Errorf("unexpected fixture URL")
	}
}

func TestResourceSoakR39(t *testing.T) {
	var builder strings.Builder
	// The generated MATCH rule completes the 60,000-rule output.
	for i := 0; i < 59999; i++ {
		fmt.Fprintf(&builder, "DOMAIN,node%d.example\n", i)
	}
	big := soak39Fetcher{list: []byte(builder.String())}
	small := soak39Fetcher{list: []byte("DOMAIN,sample.example\n")}
	opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{"https://fixture.example/sub"}, ConfigURL: "https://fixture.example/config"}
	start := time.Now()
	deadline := start.Add(300 * time.Second)
	var total, large atomic.Int64
	var wg sync.WaitGroup
	failures := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iteration := 0; time.Now().Before(deadline); iteration++ {
				fixture := small
				if iteration == 0 {
					fixture = big
				}
				eng := NewWithTimeout(fixture, ruleset.New(fixture, 4, 4<<20, 0), 30*time.Second)
				output, err := eng.Convert(t.Context(), opts)
				if err != nil {
					failures <- err
					return
				}
				if !strings.Contains(string(output.Body), "MATCH,") {
					failures <- fmt.Errorf("missing final rule")
					return
				}
				if iteration == 0 {
					if n := strings.Count(string(output.Body), "DOMAIN,"); n != 59999 {
						failures <- fmt.Errorf("large conversion has %d domain rules", n)
						return
					}
					large.Add(1)
				}
				total.Add(1)
			}
		}()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	elapsed := time.Since(start)
	t.Logf("duration=%s workers=4 conversions=%d 60000-rule-conversions=%d", elapsed, total.Load(), large.Load())
	if elapsed < 300*time.Second || total.Load() < 1000 || large.Load() != 4 {
		t.Errorf("resource acceptance criteria not met")
	}
}
