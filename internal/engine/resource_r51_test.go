package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/renderer"
)

func r51AliasSource() string {
	source := "proxies: [{name: n, type: trojan, server: p.example, port: 443, password: p}]\ndns:\n a: &a {k: 1}\n b: &b [" + strings.Repeat("*a,", 19) + "*a]\n c: &c [" + strings.Repeat("*b,", 19) + "*b]\n d: &d [" + strings.Repeat("*c,", 19) + "*c]\n e: [" + strings.Repeat("*d,", 9) + "*d]\n"
	return source + "#" + strings.Repeat("p", 404-len(source)-2) + "\n"
}
func TestR51AliasConversion(t *testing.T) {
	for _, mode := range []string{"inline", "remote", "remote-preserve"} {
		for _, workers := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s/%d", mode, workers), func(t *testing.T) {
				source := r51AliasSource()
				e := dnsFixtureEngine(source)
				opts := dnsOptions(ir.TargetClash)
				opts.Preserve = mode == "remote-preserve"
				opts.SourceURLs = nil
				if mode == "inline" {
					e = New(nil, nil)
				}
				for i := range 10 {
					u := fmt.Sprintf("https://feed.example/%d", i)
					if mode == "inline" {
						u = base64.StdEncoding.EncodeToString([]byte(strings.TrimSuffix(source, "\n") + fmt.Sprintf("%d\n", i)))
					}
					opts.SourceURLs = append(opts.SourceURLs, u)
				}
				if mode == "inline" && len(strings.Join(opts.SourceURLs, "|")) != 5409 {
					t.Fatal("inline fixture must contain exactly 5,409 query bytes")
				}
				start := time.Now()
				var wg sync.WaitGroup
				for range workers {
					wg.Go(func() {
						_, err := e.Convert(t.Context(), opts)
						var ce Error
						want := 502
						if mode == "inline" {
							want = 400
						}
						if !errors.As(err, &ce) || ce.Status != want || ce.Code != "parse_failed" {
							t.Errorf("unexpected %v", err)
						}
					})
				}
				wg.Wait()
				t.Logf("source=%d elapsed=%s", len(source), time.Since(start))
			})
		}
	}
}
func TestR51ExtraAmplification(t *testing.T) {
	var b strings.Builder
	b.WriteString("extra: &x {padding: '")
	b.WriteString(strings.Repeat("\"", 60000))
	b.WriteString("'}\nproxies:\n")
	for i := range 250 {
		fmt.Fprintf(&b, " - {name: n%d, type: vless, server: p.example, port: 443, uuid: id, network: xhttp, xhttp-opts: {extra: *x}}\n", i)
	}
	// Match the PRD's approximately 95.9 KiB per source without changing the
	// 250 nodes sharing one 60,000-quote XHTTP extra mapping.
	b.WriteString("#" + strings.Repeat("p", 98202-b.Len()-2) + "\n")
	for _, target := range []ir.Target{ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetMixed, ir.TargetShadowrocket, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		for _, workers := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s/%d", target, workers), func(t *testing.T) {
				e := dnsFixtureEngine(b.String())
				opts := dnsOptions(target)
				opts.Preserve = false
				opts.SourceURLs = []string{"https://feed.example/1", "https://feed.example/2"}
				var wg sync.WaitGroup
				runtime.GC()
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				start := time.Now()
				for range workers {
					wg.Go(func() {
						_, err := e.Convert(t.Context(), opts)
						var ce Error
						if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "config_invalid" {
							t.Errorf("unexpected %v", err)
						}
					})
				}
				wg.Wait()
				runtime.ReadMemStats(&after)
				allocated := after.TotalAlloc - before.TotalAlloc
				t.Logf("input=%d workers=%d elapsed=%s allocated=%d", b.Len()*2, workers, time.Since(start), allocated)
				if workers == 1 && allocated >= 250<<20 {
					t.Fatal("single conversion allocated at least 250 MiB")
				}
			})
		}
	}
}
func TestR51RenderErrorMapping(t *testing.T) {
	var e Error
	if err := renderError(renderer.ErrRenderLimit); !errors.As(err, &e) || e.Status != 422 || e.Code != "config_invalid" {
		t.Fatal(err)
	}
}
func TestR51NativeDNSReleased(t *testing.T) {
	e := dnsFixtureEngine("proxies: [{name: n, type: trojan, server: p.example, port: 443, password: p}]\ndns: {enable: true, nameserver: [1.1.1.1], extension: {custom: true}}")
	opts := dnsOptions(ir.TargetClash)
	opts.Preserve = false
	plan, _, _, err := e.plan(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if plan.DNS.RawMihomoDNS != nil {
		t.Fatal("native DNS retained without preserve")
	}
}
