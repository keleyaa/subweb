package parser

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
)

func TestR50YAMLPrecheck(t *testing.T) {
	for name, body := range map[string]string{
		"explicit-flow":  "proxies: []\nm:\n  ? |\n    key\n  : [" + strings.Repeat("{},", (4<<20)/3) + "]",
		"explicit-lines": "proxies: []\nm:\n  ? |\n    key\n  :\n" + strings.Repeat("   - 1\n", (4<<20)/7),
		"split-key":      "proxies: []\nm:\n  ?\n  |\n    key\n  : [" + strings.Repeat("{},", (4<<20)/3) + "]",
		"sequence-key":   "proxies: []\nm:\n  - ? |\n      key\n    : [" + strings.Repeat("{},", (4<<20)/3) + "]",
		"mapping":        strings.Repeat("k: 1\n", 200001),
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
						if err := precheckYAML(t.Context(), data); err == nil {
							t.Error("dense YAML accepted before AST build")
						}
					})
				}
				wg.Wait()
				elapsed := time.Since(start)
				runtime.ReadMemStats(&after)
				if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= uint64(workers)*8<<20 {
					t.Fatalf("precheck allocated %d", allocated)
				}
				t.Logf("bytes=%d workers=%d elapsed=%s allocated=%d", len(data), workers, elapsed, after.TotalAlloc-before.TotalAlloc)
			}
		})
	}
}

func TestR50YAMLLegalBlockScalars(t *testing.T) {
	for _, body := range []string{
		"m:\n  ? |\n    key\n  : value\n",
		"m: |\n text\n",
		"m: >\n text\n",
		"m: |2\n  text\n",
		"m: |-\n text\n",
	} {
		data := "proxies: [{name: n, type: ss, server: p.example, port: 443, cipher: aes-128-gcm, password: p}]\n" + body
		p, err := ParseSubscriptionContext(t.Context(), []byte(data), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 {
			t.Fatalf("legal block scalar rejected: %v", err)
		}
	}
}

func TestR50YAMLUniqueCancellation(t *testing.T) {
	var b strings.Builder
	b.WriteString("proxies: []\n")
	for i := 0; i < 50000; i++ {
		fmt.Fprintf(&b, "k%d: 1\n", i)
	}
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &cancelDuringParse{Context: parent, cancel: cancel}
	_, err := ParseSubscriptionContext(ctx, []byte(b.String()), ir.SourceMeta{})
	if !errors.Is(err, context.Canceled) || ctx.checks > 70 {
		t.Fatalf("cancellation: %v after %d context checks", err, ctx.checks)
	}
}

func TestR50YAMLExpansion(t *testing.T) {
	for name, body := range map[string]string{
		"direct-1MiB": "proxies: []\na: &a !!binary " + strings.Repeat("YWFh", (1<<20)/4) + "\nb: [" + strings.Repeat("*a,", 200) + "]",
		"direct-4MiB": "proxies: []\na: &a !!binary " + strings.Repeat("YWFh", ((4<<20)-1024)/4) + "\nb: [" + strings.Repeat("*a,", 200) + "]",
		"dag":         "proxies: []\na: &a !!binary " + strings.Repeat("YWFh", 1024) + "\nb: &b [" + strings.Repeat("*a,", 10) + "]\nc: &c [" + strings.Repeat("*b,", 10) + "]\nd: &d [" + strings.Repeat("*c,", 10) + "]\ne: [" + strings.Repeat("*d,", 100) + "]",
	} {
		t.Run(name, func(t *testing.T) {
			data := []byte(body)
			for _, workers := range []int{1, 4} {
				t.Run(fmt.Sprint(workers), func(t *testing.T) {
					runtime.GC()
					var before, after runtime.MemStats
					runtime.ReadMemStats(&before)
					var wg sync.WaitGroup
					for range workers {
						wg.Go(func() {
							_, err := ParseSubscriptionContext(t.Context(), data, ir.SourceMeta{})
							if err == nil {
								t.Error("binary amplification accepted")
							}
						})
					}
					wg.Wait()
					runtime.ReadMemStats(&after)
					allocated := after.TotalAlloc - before.TotalAlloc
					t.Logf("workers=%d allocated=%d", workers, allocated)
					if allocated > uint64(workers)*32<<20 {
						t.Fatalf("allocation budget exceeded: %d", allocated)
					}
				})
			}
		})
	}
}

func TestR50YAMLUniqueResource(t *testing.T) {
	for _, n := range []int{50000, 150000} {
		var b strings.Builder
		b.WriteString("proxies: []\n")
		for i := range n {
			fmt.Fprintf(&b, "k%d: 1\n", i)
		}
		data := []byte(b.String())
		for _, workers := range []int{1, 4} {
			t.Run(fmt.Sprintf("%d/%d", n, workers), func(t *testing.T) {
				var elapsed [4]time.Duration
				var wg sync.WaitGroup
				for i := range workers {
					wg.Go(func() {
						ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
						defer cancel()
						start := time.Now()
						profile, err := ParseSubscriptionContext(ctx, data, ir.SourceMeta{})
						elapsed[i] = time.Since(start)
						if (err != nil && !errors.Is(err, context.DeadlineExceeded)) || len(profile.Nodes) != 0 {
							t.Errorf("unexpected result for a canceled or empty subscription: %v", err)
						}
					})
				}
				wg.Wait()
				t.Logf("r50_timing_ns=%d limit_ns=200000000", max(elapsed[0], elapsed[1], elapsed[2], elapsed[3]).Nanoseconds())
			})
		}
	}
}

func r50FieldPayloads() map[string][]byte {
	uri := "vless://id@proxy.example:443?"
	csv := strings.Repeat("a,", 600000) + "a"
	vm := `{"add":"proxy.example","port":443,"id":"id","alpn":"` + csv + `"}`
	return map[string][]byte{
		"uri-extra":     []byte(uri + "type=xhttp&extra=" + strings.Repeat("[", 3900000)),
		"uri-alpn":      []byte(uri + "alpn=" + strings.Repeat("a,", 1900000)),
		"uri-host":      []byte(uri + "type=h2&host=" + csv),
		"vmess-alpn":    []byte("vmess://" + base64.StdEncoding.EncodeToString([]byte(vm))),
		"singbox-alpn":  []byte(`{"outbounds":[{"type":"trojan","server":"p.example","server_port":443,"password":"p","tls":{"enabled":true,"alpn":[` + strings.Repeat(`"a",`, 500000) + `"a"]}}]}`),
		"mihomo-floats": []byte("proxies: [{name: n, type: vless, server: p.example, port: 443, uuid: id, xhttp-opts: {extra: [" + strings.Repeat("1.5,", 99999) + "1.5]}}]\n"),
		"surge-headers": []byte("[Proxy]\nn = trojan, p.example, 443, password=p, ws=true, ws-headers=" + strings.Repeat("A:b|", (3<<20)/4)),
		"surge-alpn":    []byte("[Proxy]\nn = trojan, p.example, 443, password=p, alpn=" + strings.Repeat("a,", (3<<20)/2)),
		"ss-plugin":     []byte("ss://YWVzLTEyOC1nY206cA@p.example:443?plugin=v2ray-plugin%3B" + strings.Repeat("a%3Db%3B", 350000)),
	}
}
func TestR50NodeFieldAttacks(t *testing.T) {
	for name, body := range r50FieldPayloads() {
		t.Run(name, func(t *testing.T) {
			for _, workers := range []int{1, 4} {
				runtime.GC()
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				var wg sync.WaitGroup
				for range workers {
					wg.Go(func() {
						p, err := ParseSubscriptionContext(t.Context(), body, ir.SourceMeta{})
						if err == nil && len(p.Nodes) > 0 {
							t.Error("oversized node accepted")
						}
					})
				}
				wg.Wait()
				runtime.ReadMemStats(&after)
				allocated := after.TotalAlloc - before.TotalAlloc
				if allocated >= uint64(workers)*32<<20 {
					t.Fatalf("workers=%d allocated=%d", workers, allocated)
				}
				runtime.GC()
				runtime.ReadMemStats(&after)
				if after.HeapAlloc > before.HeapAlloc+uint64(workers)*16<<20 {
					t.Fatalf("retained bytes=%d", after.HeapAlloc-before.HeapAlloc)
				}
				t.Logf("workers=%d allocated=%d", workers, allocated)
			}
		})
	}
}

func TestR50MaximumLegitimateSubscription(t *testing.T) {
	var b strings.Builder
	b.WriteString("proxies:\n")
	for i := range 5000 {
		fmt.Fprintf(&b, "- {name: n%d, type: ss, server: node.example.com, port: 443, cipher: aes-128-gcm, password: example}\n", i)
	}
	b.WriteString("hosts:\n")
	for i := range 20000 {
		fmt.Fprintf(&b, "  h%d.example.com: 1.1.1.1\n", i)
	}
	p, err := ParseSubscriptionContext(t.Context(), []byte(b.String()), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Nodes) != 5000 || len(p.DNS.Hosts) != 20000 {
		t.Fatalf("nodes=%d hosts=%d", len(p.Nodes), len(p.DNS.Hosts))
	}
}
