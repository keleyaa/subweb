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
type Budget struct {
	used         time.Duration
	compilations int
}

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

// Compile charges both the count and elapsed CPU time of a selector compilation.
func (b *Budget) Compile(ctx context.Context, pattern string) (*regexp2.Regexp, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(pattern) > 4096 || b.compilations >= 2048 || b.used >= total {
		return nil, ErrLimit
	}
	b.compilations++
	start := time.Now()
	re, err := regexp2.Compile(pattern, regexp2.None)
	b.used += time.Since(start)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if b.used >= total {
		return nil, ErrLimit
	}
	if re != nil {
		re.MatchTimeout = MatchTimeout
	}
	return re, err
}

// ChargeCompile reserves a compilation in callers with dialect-specific handling.
func (b *Budget) ChargeCompile(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.compilations >= 2048 || b.used >= total {
		return ErrLimit
	}
	b.compilations++
	return nil
}
