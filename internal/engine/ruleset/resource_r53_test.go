package ruleset

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR53RuleScans(t *testing.T) {
	for _, line := range []string{"; comment\n", "# comment\n", "// comment\n", "URL-REGEX,https://example.invalid/" + strings.Repeat("x", 64) + "\n"} {
		rules := make([]iniRuleset, 1024)
		for i := range rules {
			rules[i] = iniRuleset{kind: "list", src: "fixture"}
		}
		body := []byte(strings.Repeat(line, (3<<20)/len(line)))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		start := time.Now()
		p := newRulePayloads(rules)
		var err error
		attempts := 0
		for i, rule := range rules {
			attempts++
			err = p.apply(ctx, i, rule, body, false, func(ir.Rule) error { return nil })
			if err != nil {
				break
			}
		}
		elapsed := time.Since(start)
		cancel()
		t.Logf("r53_timing_ns=%d limit_ns=250000000", elapsed.Nanoseconds())
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("1024-entry scan missed the budget: err=%v elapsed=%s", err, elapsed)
		}
		if attempts > 2*maxRuleBodyBytes/len(body)+1 || p.uniqueItems > maxRuleListItems || p.items > 2*maxTotalRuleItems+maxRuleListItems {
			t.Fatalf("unbounded replay attempts=%d unique=%d evaluated=%d", attempts, p.uniqueItems, p.items)
		}
	}
}

func TestR53BinaryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := parseClashPayloadItems(ctx, []byte("payload: [!!binary YQ==]")); !errors.Is(err, context.Canceled) {
		t.Fatalf("binary payload cancellation: %v", err)
	}
}

func TestR53CachedRuleReplay(t *testing.T) {
	rules := []iniRuleset{{kind: "clash-classical", src: "fixture", group: "First"}, {kind: "clash-classical", src: "fixture", group: "Second"}}
	p := newRulePayloads(rules)
	body := []byte("payload: ['DOMAIN,example.com']")
	var got []ir.Rule
	for i, rule := range rules {
		if err := p.apply(t.Context(), i, rule, body, false, func(r ir.Rule) error { got = append(got, r); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if p.items != 2 {
		t.Errorf("one cached entry used twice charged %d items", p.items)
	}
	if p.scanLines != 2 || p.scanBytes != 2*len(body) || p.uniqueItems != 1 {
		t.Errorf("cached scan costs: lines=%d bytes=%d unique=%d", p.scanLines, p.scanBytes, p.uniqueItems)
	}
}

func TestR53CachedCommentScanBudget(t *testing.T) {
	rules := make([]iniRuleset, 1024)
	for i := range rules {
		rules[i] = iniRuleset{kind: "list", src: "fixture"}
	}
	p := newRulePayloads(rules)
	body := []byte("#" + strings.Repeat("x", 3<<20))
	start := time.Now()
	for i, rule := range rules {
		err := p.apply(t.Context(), i, rule, body, false, func(ir.Rule) error {
			t.Fatal("comment produced a rule")
			return nil
		})
		if err != nil {
			if p.scanBytes <= 2*maxRuleBodyBytes || p.scanBytes != (i+1)*len(body) || p.scanLines != i+1 || p.uniqueItems != 0 || i > 2*maxRuleBodyBytes/len(body) {
				t.Fatalf("replay failed before scan byte limit: %v", err)
			}
			t.Logf("r53_timing_ns=%d limit_ns=250000000", time.Since(start).Nanoseconds())
			return
		}
	}
	t.Fatal("cached comments bypassed the aggregate scan budget")
}
