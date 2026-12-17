package regexbudget

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/dlclark/regexp2"
)

func TestBudgetSharedOnlyWithinAConversion(t *testing.T) {
	ctx := WithBudget(t.Context())
	filter := For(ctx)
	selectors := For(context.WithoutCancel(ctx))
	if filter != selectors {
		t.Fatal("filter and group phases received separate budgets")
	}
	re := regexp2.MustCompile("node", regexp2.None)
	filter.used = total
	if ok, err := selectors.Match(ctx, re, "node"); ok || !errors.Is(err, ErrLimit) {
		t.Fatalf("exhausted shared budget: %v/%v", ok, err)
	}
	next := WithBudget(ctx)
	if ok, err := For(next).Match(next, re, "node"); !ok || err != nil {
		t.Fatalf("another conversion inherited the exhausted budget: %v/%v", ok, err)
	}
}

func TestBudgetDeadlineAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), MatchTimeout)
		defer cancel()
		re := regexp2.MustCompile("node", regexp2.None)
		budget := For(ctx)
		if _, err := budget.Match(ctx, re, "node"); !errors.Is(err, ErrLimit) || ctx.Err() != nil {
			t.Fatalf("a match was started too near the deadline: %v", err)
		}
		cancel()
		if _, err := budget.Match(ctx, re, "node"); !errors.Is(err, context.Canceled) {
			t.Fatalf("caller cancellation was lost: %v", err)
		}
	})
}
