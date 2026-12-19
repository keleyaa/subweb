package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestR53BlockScalarBoundaries(t *testing.T) {
	for _, mode := range []string{"subscription", "ruleset", "both"} {
		t.Run(mode, func(t *testing.T) {
			prefix := "a:\n  |\n \"\n"
			entries := strings.Repeat("a,", 1900000)
			sub := []byte(prefix + "proxies: {" + entries + "a}\n")
			payload := prefix + "payload: {" + entries + "a}\n"
			start := time.Now()
			var wg sync.WaitGroup
			if mode != "ruleset" {
				wg.Go(func() {
					_, err := parser.ParseSubscriptionContext(t.Context(), sub, ir.SourceMeta{})
					if err == nil || err.Error() != "YAML structure too complex" {
						t.Errorf("subscription did not reject before AST decode: %v", err)
					}
				})
			}
			if mode != "subscription" {
				wg.Go(func() {
					config := "https://rules.example/config"
					url := "https://rules.example/fixture"
					fetcher := dialerFetcher{
						config: "[custom]\ncustom_proxy_group=Test`select`[]DIRECT\nruleset=Test,clash-classic:" + url,
						url:    payload,
					}
					compiler := ruleset.New(fetcher, 1, 1, 0)
					_, err := compiler.Compile(t.Context(), ir.ConversionOptions{ConfigURL: config}, nil)
					var ruleErr ruleset.Error
					if !errors.As(err, &ruleErr) || !strings.Contains(ruleErr.Detail, "条目超过上限") {
						t.Errorf("ruleset did not reject before AST decode: %v", err)
					}
				})
			}
			wg.Wait()
			t.Logf("input=%d elapsed=%s", len(sub), time.Since(start))
		})
	}
}

func r53ConvertWorkers(t *testing.T, raw string, target ir.Target, sources, workers int, check func(Output, error)) {
	t.Helper()
	e := dnsFixtureEngine(raw)
	opts := dnsOptions(target)
	opts.SourceURLs = make([]string, sources)
	for i := range opts.SourceURLs {
		opts.SourceURLs[i] = fmt.Sprintf("https://feed.example/%d", i)
	}
	start := time.Now()
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			out, err := e.Convert(t.Context(), opts)
			check(out, err)
		})
	}
	wg.Wait()
	t.Logf("input=%d sources=%d workers=%d elapsed=%s", len(raw), sources, workers, time.Since(start))
}

func TestR53SurgeDNSResources(t *testing.T) {
	raw := "[General]\ndns-server = https://1.1.1.1/dns-query#" + strings.Repeat("&", 4000000) +
		"\n[Proxy]\nn = trojan, proxy.example, 443, password=test\n"
	r53ConvertWorkers(t, raw, ir.TargetClash, 4, 4, func(out Output, err error) {
		if err != nil {
			var e Error
			if !errors.As(err, &e) || e.Status != 422 || e.Code != "dns_incompatible" {
				t.Errorf("unexpected DNS rejection: %v", err)
			}
		} else if len(out.Body) == 0 {
			t.Error("empty conversion")
		}
	})
}

func TestR53ScalarCollectionResources(t *testing.T) {
	for _, mode := range []string{"ports", "ech"} {
		t.Run(mode, func(t *testing.T) {
			var raw strings.Builder
			count := 35
			if mode == "ports" {
				raw.WriteString("value: &data " + strings.Repeat("1,", 199999) + "1\nproxies:\n")
			} else {
				count = 15
				raw.WriteString("value: &data |\n  -----BEGIN ECH CONFIGS-----\n")
				raw.WriteString(strings.Repeat("  AA\n", 330000))
				raw.WriteString("  -----END ECH CONFIGS-----\nproxies:\n")
			}
			for i := range count {
				if mode == "ports" {
					fmt.Fprintf(&raw, "  - {name: n%d, type: hysteria2, server: p.example, port: 443, password: p, ports: *data}\n", i)
				} else {
					fmt.Fprintf(&raw, "  - {name: n%d, type: trojan, server: p.example, port: 443, password: p, ech-opts: {enable: true, config: *data}}\n", i)
				}
			}
			r53ConvertWorkers(t, raw.String(), ir.TargetSingBox, 1, 4, func(out Output, err error) {
				var e Error
				if !errors.As(err, &e) || (e.Status != 400 && e.Status != 422 && e.Status != 502) || len(out.Body) != 0 {
					t.Errorf("expected rejected config, code=%v, bytes=%d", err, len(out.Body))
				}
			})
		})
	}
}

func TestR53RenderResources(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetV2RayN} {
		t.Run(string(target), func(t *testing.T) {
			var raw strings.Builder
			width := 16 << 10
			if target == ir.TargetV2RayN {
				width = 16000
			}
			raw.WriteString("value: &data !!binary " + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x01", width))) + "\nproxies:\n")
			if target == ir.TargetSingBox {
				for i := range 246 {
					fmt.Fprintf(&raw, "  - {name: n%d, type: trojan, server: p.example, port: 443, password: *data}\n", i)
				}
			} else {
				for i := range 96 {
					fmt.Fprintf(&raw, "  - {name: n%d, type: vmess, server: p.example, port: 443, uuid: 00000000-0000-4000-8000-000000000001, network: ws, ws-opts: {path: *data}}\n", i)
				}
			}
			r53ConvertWorkers(t, raw.String(), target, 4, 4, func(out Output, err error) {
				if target == ir.TargetSingBox {
					var e Error
					if !errors.As(err, &e) || e.Status != 422 || e.Code != "config_invalid" {
						t.Errorf("oversized encoded output: bytes=%d, err=%v", len(out.Body), err)
					}
				} else if len(out.Body) < 60<<20 || len(out.Body) > 64<<20 || err != nil {
					t.Errorf("bounded URI encoding: bytes=%d, err=%v", len(out.Body), err)
				}
			})
		})
	}
}

func TestR53MihomoInvalidUTF8Conversion(t *testing.T) {
	e := dnsFixtureEngine("proxies: [{name: n, type: trojan, server: p.example, port: 443, password: !!binary /+8=, sni: !!binary /+8=, network: ws, ws-opts: {path: !!binary /+8=}}]")
	out, err := e.Convert(t.Context(), dnsOptions(ir.TargetSingBox))
	if err != nil {
		t.Fatal(err)
	}
	var config struct{ Outbounds []map[string]any }
	if err := json.Unmarshal(out.Body, &config); err != nil {
		t.Fatal(err)
	}
	for _, node := range config.Outbounds {
		if node["tag"] == "n" {
			if node["password"] != "\uFFFD\uFFFD" ||
				node["tls"].(map[string]any)["server_name"] != "\uFFFD\uFFFD" ||
				node["transport"].(map[string]any)["path"] != "\uFFFD\uFFFD" {
				t.Fatal("invalid UTF-8 was not replaced consistently")
			}
			return
		}
	}
	t.Fatal("node was not rendered")
}

func TestR53DNSHostsAcrossSources(t *testing.T) {
	piece := strings.Repeat("192.0.2.1,", 1500) + "192.0.2.1"
	// Two profiles can fit individually but still exhaust the total host entries.
	source := "proxies: [{name: n, type: trojan, server: p.example, port: 443, password: p}]\nhosts:\n"
	for i := range 8 {
		source += fmt.Sprintf("  h%d.example: '%s'\n", i, piece)
	}
	e := dnsFixtureEngine(source)
	opts := dnsOptions(ir.TargetClash)
	opts.SourceURLs = []string{"https://feed.example/1", "https://feed.example/2"}
	_, err := e.Convert(t.Context(), opts)
	var e53 Error
	if !errors.As(err, &e53) || !strings.Contains(e53.Detail, "DNS hosts") {
		t.Fatal(err)
	}
}

func TestR53YAMLTraversalCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	raw := []byte("proxies: [{name: n, type: trojan, server: p.example, port: 443, password: p}]")
	if _, err := parser.ParseSubscriptionContext(ctx, raw, ir.SourceMeta{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
