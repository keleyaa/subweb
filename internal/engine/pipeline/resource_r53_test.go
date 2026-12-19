package pipeline

import (
	"context"
	"errors"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR53DNSGroupCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d := Dialers{DNS: &ir.SemanticDNS{}}
	if err := d.prepareDNSGroups(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("DNS group cancellation: %v", err)
	}
}
