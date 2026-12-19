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
	for _, line := range []string{"; comment\n", "# comment\n", "// comment\n"} {
		body := []byte(strings.Repeat(line, (3<<20)/len(line)))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		p := newRulePayloads([]iniRuleset{{kind: "list", src: "fixture"}})
		err := p.apply(ctx, 0, iniRuleset{kind: "list", src: "fixture"}, body, false, func(ir.Rule) error { return nil })
		cancel()
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("comment list missed the scan budget: %v", err)
		}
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
}
