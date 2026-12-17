// Package regexbudget bounds the aggregate cost of user supplied selectors.
package regexbudget

import (
	"context"
	"errors"
	"time"

	"github.com/dlclark/regexp2"
)

const (
	MatchTimeout = 50 * time.Millisecond
	total        = 250 * time.Millisecond
)

var ErrLimit = errors.New("regex budget exhausted")

type key struct{}

// Budget is local to the sequential filtering and group compilation phases.
// Account only time inside regexp2, never subscription or ruleset fetches.
type Budget struct{ used time.Duration }

func WithBudget(ctx context.Context) context.Context {
	return context.WithValue(ctx, key{}, new(Budget))
}

func For(ctx context.Context) *Budget {
	if b, ok := ctx.Value(key{}).(*Budget); ok {
		return b
	}
	return new(Budget)
}

func (b *Budget) Match(ctx context.Context, re *regexp2.Regexp, name string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	start := time.Now()
	if deadline, ok := ctx.Deadline(); ok && deadline.Sub(start) <= MatchTimeout {
		return false, ErrLimit
	}
	if b.used >= total {
		return false, ErrLimit
	}
	matched, err := re.MatchString(name)
	b.used += time.Since(start)
	if ctx.Err() == context.Canceled {
		return false, context.Canceled
	}
	if b.used >= total || ctx.Err() == context.DeadlineExceeded {
		return false, ErrLimit
	}
	return matched, err
}
