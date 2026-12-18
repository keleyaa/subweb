package pipeline

import (
	"context"
	"github.com/keleyaa/subweb/internal/engine/regexbudget"
	"strings"
	"testing"
)

func TestR50StaticFilterBudget(t *testing.T) {
	for _, pattern := range []string{strings.Repeat("x`", 150000), "x"} {
		ctx := t.Context()
		if pattern == "x" {
			c, cancel := context.WithCancel(ctx)
			cancel()
			ctx = c
		}
		if _, err := staticMatches(ctx, regexbudget.For(ctx), "filter", pattern, nil); err == nil {
			t.Fatal("compile budget/cancellation ignored")
		}
	}
}
