package ruleset

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/regexbudget"
)

func TestR51RegexCompileClassification(t *testing.T) {
	const u = "https://example.com/config"
	for _, tc := range []struct {
		name, pattern, want string
		exhaust             bool
	}{
		{"syntax", "(", "invalid group regex", false}, {"budget", ".*", "group regex budget exceeded", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := regexbudget.WithBudget(t.Context())
			if tc.exhaust {
				for i := range 2048 {
					if _, err := regexbudget.For(ctx).Compile(ctx, fmt.Sprintf("a%d", i)); err != nil {
						t.Fatal(err)
					}
				}
			}
			f := mapFetcher{u: "[custom]\ncustom_proxy_group=G`select`" + tc.pattern + "\n"}
			_, err := New(f, 1, 1024, 0).Compile(ctx, ir.ConversionOptions{ConfigURL: u, ProviderMode: true}, nil)
			var ce Error
			if !errors.As(err, &ce) || !strings.Contains(ce.Detail, tc.want) {
				t.Fatalf("got %v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f := mapFetcher{u: "[custom]\ncustom_proxy_group=G`select`.*\n"}
	_, err := New(f, 1, 1024, 0).Compile(ctx, ir.ConversionOptions{ConfigURL: u}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation became %v", err)
	}
}
