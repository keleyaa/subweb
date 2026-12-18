package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"strings"
	"sync"
	"testing"
	"time"
)

func r52Run(t *testing.T, raw string, target ir.Target, sources, workers int, inline bool, queryBytes int) {
	t.Helper()
	e := dnsFixtureEngine(raw)
	opts := dnsOptions(target)
	opts.Preserve = false
	opts.SourceURLs = nil
	if inline {
		e = New(nil, nil)
	}
	for i := range sources {
		u := fmt.Sprintf("https://feed.example/%d", i)
		if inline {
			u = base64.StdEncoding.EncodeToString([]byte(raw))
		}
		opts.SourceURLs = append(opts.SourceURLs, u)
	}
	if queryBytes > 0 && len(strings.Join(opts.SourceURLs, "|")) != queryBytes {
		t.Fatalf("query=%d expected=%d", len(strings.Join(opts.SourceURLs, "|")), queryBytes)
	}
	start := time.Now()
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			_, err := e.Convert(t.Context(), opts)
			if target == ir.TargetSingBox && (inline || strings.Contains(raw, "p: &p")) {
				var required Error
				if !errors.As(err, &required) || required.Status != 422 || required.Code != "config_invalid" {
					t.Errorf("scalar budget must return 422 config_invalid, got %v", err)
				}
			}
			var ce Error
			if !errors.As(err, &ce) || ce.Status < 400 || ce.Status >= 500 {
				// Remote structural parse rejection uses the established 502 source-error API.
				if !errors.As(err, &ce) || ce.Status != 502 || ce.Code != "parse_failed" {
					t.Errorf("unexpected error %v", err)
				}
			}
		})
	}
	wg.Wait()
	t.Logf("input=%d sources=%d workers=%d elapsed=%s", len(raw), sources, workers, time.Since(start))
}
func r52Inline() string {
	// Eight fields reuse a binary scalar and each proxy reuses the complete node.
	// This stays inside input, alias, ALPN and header limits while exceeding the
	// aggregate node scalar budget without contacting any upstream.
	raw := "p: &p !!binary " + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x01", 384))) + "\na: &a [" + strings.Repeat("*p,", 15) + "*p]\nn: &n {name: n, type: trojan, server: p.example, port: 443, password: *p, alpn: *a, sni: *p, username: *p, network: h2, h2-opts: {host: *a}}\nproxies: [" + strings.Repeat("*n,", 129) + "*n]\n"
	// 1,206 raw bytes encode to 1,608 Base64 bytes. Ten sources plus separators
	// reproduce the PRD's exact 16,089-byte inline query.
	if len(raw) > 1206 {
		panic(len(raw))
	}
	return raw + "#" + strings.Repeat("p", 1206-len(raw)-2) + "\n"
}
func r52Password(rawChar string, nodes int) string {
	raw := "p: &p !!binary " + base64.StdEncoding.EncodeToString([]byte(strings.Repeat(rawChar, 16<<10))) + "\nproxies:\n"
	for i := range nodes {
		raw += fmt.Sprintf(" - {name: n%d, type: trojan, server: p.example, port: 443, password: *p}\n", i)
	}
	target := 133837 // Approximately 130.7 KiB, including an inert comment.
	if rawChar == "\"" {
		target = 103014
	} // Approximately 100.6 KiB.
	if len(raw) < target {
		raw += "#" + strings.Repeat("p", target-len(raw)-2) + "\n"
	}
	return raw
}
func TestR52ScalarAmplification(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("inline/%d", workers), func(t *testing.T) { r52Run(t, r52Inline(), ir.TargetSingBox, 10, workers, true, 16089) })
		t.Run(fmt.Sprintf("remote/%d", workers), func(t *testing.T) { r52Run(t, r52Password("\x01", 950), ir.TargetSingBox, 4, workers, false, 0) })
	}
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
		t.Run(string(target)+"/4", func(t *testing.T) { r52Run(t, r52Password("\"", 980), target, 4, 4, false, 0) })
	}
	t.Run("v2rayn/4", func(t *testing.T) {
		raw := "p: &p !!binary " + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x01", (14<<20)/32))) + "\nproxies: [{name: n, type: trojan, server: p.example, port: 443, password: *p, alpn: [" + strings.Repeat("*p,", 31) + "*p]}]"

		r52Run(t, raw, ir.TargetV2RayN, 4, 4, false, 0)
	})
}
func TestR52DialerBomb(t *testing.T) {
	raw := "s: &s '" + strings.Repeat("a,", 31500) + "a'\nproxies: [{name: n, type: trojan, server: p.example, port: 443, password: p, dialer-proxy: g0}]\nproxy-groups:\n"
	for i := range 250 {
		raw += fmt.Sprintf(" - {name: g%d, type: select, proxies: *s}\n", i)
	}
	raw = strings.Replace(raw, ", type", ",type", 8)
	if len(raw) != 73752 {
		t.Fatalf("dialer source bytes=%d", len(raw))
	}
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprint(workers), func(t *testing.T) { r52Run(t, raw, ir.TargetClash, 10, workers, false, 0) })
	}
}
func TestR52CertificateBomb(t *testing.T) {
	raw := "{\"outbounds\":[{\"type\":\"trojan\",\"tag\":\"n\",\"server\":\"p.example\",\"server_port\":443,\"password\":\"p\",\"tls\":{\"enabled\":true,\"certificate_public_key_sha256\":\"" + strings.Repeat("a,", 1900000) + "a\"}}]}"
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprint(workers), func(t *testing.T) { r52Run(t, raw, ir.TargetSingBox, 10, workers, false, 0) })
	}
}
func TestR52JSONBomb(t *testing.T) {
	for _, key := range []string{"dns", "outbounds", "endpoints", "vmess"} {
		t.Run(key, func(t *testing.T) {
			raw := "{\"" + key + "\":[" + strings.Repeat("{\"x\":1},", 149000) + "{\"x\":1}]}"
			if key == "vmess" {
				raw = strings.Replace(raw, "\"vmess\":", "\"junk\":", 1)
				raw = "vmess://" + base64.StdEncoding.EncodeToString([]byte(raw))
			}
			r52Run(t, raw, ir.TargetSingBox, 10, 4, false, 0)
		})
	}
}
func TestR52WireGuardBomb(t *testing.T) {
	peer := map[string]any{"address": "p.example", "port": 443, "public_key": strings.Repeat("A", 43) + "=", "allowed_ips": strings.Split(strings.Repeat("::/0,", 255)+"::/0", ",")}
	peers := make([]any, 256)
	for i := range peers {
		peers[i] = peer
	}
	nodes := make([]any, 8)
	for i := range nodes {
		nodes[i] = map[string]any{"type": "wireguard", "tag": fmt.Sprint(i), "private_key": strings.Repeat("A", 43) + "=", "address": []string{"10.0.0.2/32"}, "peers": peers}
	}
	raw, err := json.Marshal(map[string]any{"outbounds": nodes})
	if err != nil {
		t.Fatal(err)
	}
	r52Run(t, string(raw), ir.TargetClash, 7, 1, false, 0)
}
func TestR52NodeListDNSReleased(t *testing.T) {
	e := dnsFixtureEngine("proxies: [{name: n, type: trojan, server: p.example, port: 443, password: p}]\ndns: {enable: true, nameserver: [1.1.1.1], extension: {custom: true}}")
	opts := dnsOptions(ir.TargetClash)
	opts.NodeListOnly = true
	opts.Preserve = true
	plan, _, _, err := e.plan(context.Background(), opts)
	if err != nil || plan.DNS.RawMihomoDNS != nil {
		t.Fatalf("retained DNS %v", err)
	}
}
func TestR52NodeFieldErrorMapping(t *testing.T) {
	err := renderError(ir.ErrNodeFieldLimit)
	if err.Status != 422 || err.Code != "config_invalid" {
		t.Fatal(err)
	}
}

// The Engine path retains the normal DNS diagnostic while rejecting the
// expensive regex before any regexp2 syntax tree can be constructed.
func TestR52FakeIPRegexConversion(t *testing.T) {
	raw := "proxies: [{name: n, type: trojan, server: p.example, port: 443, password: p}]\ndns: {enable: true, enhanced-mode: fake-ip, nameserver: [1.1.1.1], fake-ip-filter-mode: rule, fake-ip-filter: ['DOMAIN-REGEX," + strings.Repeat("()", 1800000) + ",fake-ip']}\n"
	e := dnsFixtureEngine(raw)
	opts := dnsOptions(ir.TargetClash)
	opts.Preserve = true
	start := time.Now()
	result, err := e.Convert(t.Context(), opts)
	if err != nil {
		var ce Error
		if !errors.As(err, &ce) || ce.Status < 400 {
			t.Fatal(err)
		}
	} else {
		found := false
		for _, w := range result.Meta.Warnings {
			if strings.Contains(w, "正则") || strings.Contains(w, "regex") {
				found = true
			}
		}
		if !found {
			t.Fatal("missing overlength regex diagnostic")
		}
	}
	t.Logf("input=%d elapsed=%s", len(raw), time.Since(start))
}

// Both Inspect and Convert use renderPlan for final error classification.
func TestR52RenderPlanCancellation(t *testing.T) {
	for _, expired := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		want := context.Canceled
		if expired {
			cancel()
			ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			want = context.DeadlineExceeded
		} else {
			cancel()
		}
		_, _, err := renderPlan(ctx, &ir.CompiledPlan{Target: ir.TargetClash}, ir.ConversionOptions{})
		cancel()
		if !errors.Is(err, want) {
			t.Fatalf("got %v want %v", err, want)
		}
	}
}
