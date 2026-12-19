package ruleset

import (
	"context"
	"errors"
	"fmt"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const (
	config47 = "https://example.com/rules.ini"
	header47 = "[custom]\ncustom_proxy_group=A`select`[]DIRECT\ncustom_proxy_group=B`select`[]DIRECT\n"
)

func requireItemLimit47(t *testing.T, err error, limit int) {
	t.Helper()
	var ce Error
	if !errors.As(err, &ce) || ce.Code != "config_invalid" || ce.Status != http.StatusBadRequest ||
		!strings.Contains(ce.Detail, strconv.Itoa(limit)) || strings.Contains(ce.Detail, "example.com") || strings.Contains(ce.Detail, "private") {
		t.Fatalf("want safe %d limit, got %.150v", limit, err)
	}
}

func TestR47ClashItemLimits(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		prefix, item, suffix string
	}{
		{"flow", "payload: [", "a.b,", "]"},
		{"block", "payload:\n", "  - a.b\n", ""},
		{"classic", "payload: [", "'DOMAIN,a.b,no-resolve',", "]"},
		{"plain", "", "a.b\r\n", ""},
		{"empty entries", "payload: [", "'',", "]"},
		{"null entries", "payload: [", "null,", "]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, count := range []int{maxRules, maxRules + 1} {
				body := tc.prefix + strings.Repeat(tc.item, count) + tc.suffix
				items, err := parseClashPayloadItems(t.Context(), []byte(body))
				if count == maxRules {
					if err != nil || len(items) != count {
						t.Fatalf("allowed %d: got %d, %v", count, len(items), err)
					}
				} else {
					requireItemLimit47(t, err, maxRules)
					if items != nil {
						t.Fatal("returned a partial payload")
					}
				}
			}
		})
	}
}

func TestR47CompilerItemBudget(t *testing.T) {
	opts := ir.ConversionOptions{ConfigURL: config47}
	f := mapFetcher{}
	for _, kind := range []string{"clash-domain:", "clash-ipcidr:", "clash-classic:", ""} {
		t.Run("kind="+kind, func(t *testing.T) {
			item := "a.b"
			switch kind {
			case "clash-ipcidr:":
				item = "192.0.2.0/24"
			case "clash-classic:", "":
				item = "DOMAIN,a.b"
			}
			var config strings.Builder
			config.WriteString(header47)
			for i := range 3 {
				u := fmt.Sprintf("https://example.com/list%d?key=private", i)
				fmt.Fprintf(&config, "ruleset=A,%s%s\n", kind, u)
				if i < 2 {
					f[u] = strings.Repeat(item+"\n", maxRules)
				} else {
					f[u] = item + "\n"
				}
				if i == 0 {
					fmt.Fprintf(&config, "ruleset=B,%s%s\n", kind, u)
				}
				f[config47] = config.String()
				res, err := New(f, 1, 1, 0).CompileWithSources(t.Context(), opts, nil, nil)
				if i < 2 {
					if err != nil || len(res.Rules) != 3 || res.Rules[0].Target != "A" || res.Rules[1].Target != "B" {
						t.Fatalf("list %d: rules=%d err=%v", i, len(res.Rules), err)
					}
				} else {
					requireItemLimit47(t, err, 2*maxRules)
					if len(res.Rules) > 0 {
						t.Fatal("partial rules")
					}
				}
			}
		})
	}
}

func TestR47ClashLargeConcurrent(t *testing.T) {
	for _, tc := range []struct{ name, start, item, end string }{
		{"flow", "payload: [", "a.b,", "]"},
		{"block", "payload:\n", "  - a.b\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := (MaxRuleListBytes - len(tc.start) - len(tc.end)) / len(tc.item)
			body := tc.start + strings.Repeat(tc.item, n) + tc.end
			f := mapFetcher{config47: header47}
			for i := range 2 {
				u := fmt.Sprintf("https://example.com/r%d?key=private", i)
				f[config47] += "ruleset=A,clash-domain:" + u + "\n"
				f[u] = body
			}
			const workers = 4
			done := make(chan error, workers)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			for range workers {
				go func() {
					_, err := New(f, 1, 1, 0).CompileWithSources(t.Context(), ir.ConversionOptions{ConfigURL: config47}, nil, nil)
					done <- err
				}()
			}
			for range workers {
				requireItemLimit47(t, <-done, maxRules)
			}
			runtime.ReadMemStats(&after)
			// Includes all eight synthetic 4 MiB downloads. Even cumulative
			// allocations must stay below the budget for a single large AST.
			allocated := after.TotalAlloc - before.TotalAlloc
			t.Logf("workers=%d body=%d items=%d allocated=%.1f MiB", workers, len(body), n, float64(allocated)/(1<<20))
			if allocated > 64<<20 {
				t.Fatalf("allocated %d bytes", allocated)
			}
		})
	}
}

func TestR47LargeClashDecodeCancellation(t *testing.T) {
	release, err := yamlcheck.AcquireLargeParse(t.Context(), yamlcheck.LargeDocumentBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// Only large documents must wait for the process-wide decoder.
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	if _, err := parseClashPayloadItems(ctx, []byte("payload: [example.com]")); err != nil {
		t.Fatalf("small document blocked: %v", err)
	}
	body := []byte("payload: [example.com]\n#" + strings.Repeat("x", yamlcheck.LargeDocumentBytes))
	if _, err := parseClashPayloadItems(ctx, body); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting decoder returned %v", err)
	}
}

func TestR47ClashAliasBytes(t *testing.T) {
	for _, tc := range []struct {
		width int
		valid bool
	}{{MaxRuleListBytes / 2, true}, {MaxRuleListBytes/2 + 1, false}} {
		body := []byte("payload: [&name '" + strings.Repeat("a", tc.width) + "', *name]")
		items, err := parseClashPayloadItems(t.Context(), body)
		if tc.valid {
			if err != nil || len(items) != 2 || items[0] != items[1] {
				t.Fatalf("valid aliases: %v", err)
			}
		} else {
			var ce Error
			if !errors.As(err, &ce) || ce.Code != "config_invalid" || ce.Status != 400 || !strings.Contains(ce.Detail, "4 MiB") || len(items) > 0 {
				t.Fatalf("excess alias bytes: %v", err)
			}
		}
	}
}

func TestR47ValidCommunityLists(t *testing.T) {
	f := mapFetcher{config47: header47}
	for i := range 3 {
		u := fmt.Sprintf("https://example.com/%d.yaml", i)
		f[config47] += "ruleset=A,clash-domain:" + u + "\n"
		var body strings.Builder
		body.WriteString("payload:\n")
		for j := i; j < maxRules-1; j += 3 {
			fmt.Fprintf(&body, "  - '+.d%d.example'\n", j)
		}
		f[u] = body.String()
	}
	// Independent compilers must all finish when contending for the same
	// process-wide YAML decoder. Each consumes three different payloads.
	const workers = 4
	done := make(chan error, workers)
	for range workers {
		go func() {
			res, err := New(f, 1, 1, 0).Compile(t.Context(), ir.ConversionOptions{ConfigURL: config47}, nil)
			if err == nil && (len(res.Rules) != maxRules || res.Rules[maxRules-1].Type != "MATCH" || res.Rules[0].Payload != "d0.example") {
				err = fmt.Errorf("unexpected result with %d rules", len(res.Rules))
			}
			done <- err
		}()
	}
	for range workers {
		if err := <-done; err != nil {
			t.Errorf("valid multi-list: %v", err)
		}
	}
}

func TestR47CombinedDecodedBytes(t *testing.T) {
	// Each file downloads a 64 KiB scalar and expands to 4 MiB. Charge
	// every decoded byte, even when whitespace is removed before matching.
	const copies = 64
	value := "a.b" + strings.Repeat(" ", MaxRuleListBytes/copies-len("a.b"))
	body := "payload: [&domain '" + value + "'" + strings.Repeat(", *domain", copies-1) + "]"
	f := mapFetcher{config47: header47}
	opts := ir.ConversionOptions{ConfigURL: config47}
	for i := range maxRuleBodyBytes / MaxRuleListBytes {
		u := fmt.Sprintf("https://example.com/%d?key=private", i)
		f[u] = body
		f[config47] += "ruleset=A,clash-domain:" + u + "\n"
	}
	// A reused list is counted once even if it serves two groups.
	f[config47] += "ruleset=B,clash-domain:https://example.com/0?key=private\n"
	result, err := New(f, 1, 1, 0).CompileWithSources(t.Context(), opts, nil, nil)
	if err != nil || len(result.Rules) != 3 || result.Rules[0].Payload != "a.b" || result.Rules[1].Target != "B" {
		t.Fatalf("decoded byte boundary: %d rules, %v", len(result.Rules), err)
	}
	f[config47] += "ruleset=A,clash-domain:https://example.com/extra?key=private\n"
	f["https://example.com/extra?key=private"] = "payload: [x]\n"
	result, err = New(f, 1, 1, 0).CompileWithSources(t.Context(), opts, nil, nil)
	var ce Error
	if !errors.As(err, &ce) || ce.Status != http.StatusBadRequest || ce.Code != "config_invalid" || !strings.Contains(ce.Detail, "32 MiB") || strings.Contains(ce.Detail, "private") || len(result.Rules) != 0 {
		t.Fatalf("combined byte overflow: %d rules, %v", len(result.Rules), err)
	}
}
