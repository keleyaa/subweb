package ruleset

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR55RulesetBOMBudget(t *testing.T) {
	const configURL = "https://rules.example/config"
	const payloadURL = "https://rules.example/payload"
	body := "\uFEFF\uFEFF\uFEFF{" + strings.Repeat("a,", 130000) + "a}\n"
	data := []byte(body)
	fetcher := mapFetcher{
		configURL:  "[custom]\ncustom_proxy_group=Main`select`[]DIRECT\nruleset=Main,clash-classic:" + payloadURL + "\n",
		payloadURL: body,
	}
	compiler := New(fetcher, 1, 1, 0)
	for _, tc := range []struct {
		name string
		run  func(t *testing.T) error
	}{
		{"payload", func(t *testing.T) error {
			_, err := parseClashPayloadItems(t.Context(), data)
			return err
		}},
		{"compiler", func(t *testing.T) error {
			_, err := compiler.CompileWithSources(t.Context(), ir.ConversionOptions{ConfigURL: configURL, Target: ir.TargetClash}, nil, nil)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			err := tc.run(t)
			elapsed := time.Since(start)
			runtime.ReadMemStats(&after)
			allocated := after.TotalAlloc - before.TotalAlloc
			if allocated >= 8<<20 {
				t.Errorf("ruleset rejection allocated %d bytes", allocated)
			}
			var failure Error
			if !errors.As(err, &failure) || failure != ruleItemLimit(maxRuleListItems) {
				t.Fatalf("expected precheck rule limit, got %v", err)
			}
			t.Logf("input=%d allocated=%d r55_timing_ns=%d limit_ns=50000000", len(body), allocated, elapsed.Nanoseconds())
		})
	}
}

func TestR55RulesetBOMCompatibility(t *testing.T) {
	for count := range 4 {
		prefix := strings.Repeat("\uFEFF", count)
		for _, body := range []string{"payload: ['DOMAIN,example.test']\n", "DOMAIN,example.test\n"} {
			items, err := parseClashPayloadItems(t.Context(), []byte(prefix+body))
			if err != nil || !slices.Equal(items, []string{"DOMAIN,example.test"}) {
				t.Errorf("BOM count %d: items=%q err=%v", count, items, err)
			}
		}
		if _, err := parseClashPayloadItems(t.Context(), []byte(prefix+"payload: [unfinished")); err == nil {
			t.Errorf("malformed YAML fell back to text with %d BOMs", count)
		}
	}
}
