package parser

import (
	"context"
	"errors"
	"fmt"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR51SurgeHeaderIsolation(t *testing.T) {
	var b strings.Builder
	b.WriteString("[Proxy]\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, "N%d = trojan, node.example, 443, password=p\n", i)
	}
	b.WriteString("Bad = vless, node.example, 443, username=11111111-1111-4111-8111-111111111111, tls=true, transport=xhttp")
	for i := 0; i < 65; i++ {
		fmt.Fprintf(&b, ", xhttp-header=X-%d:value", i)
	}
	p, err := ParseSubscriptionContext(context.Background(), []byte(b.String()), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 100 || p.RejectedCount != 1 {
		t.Fatalf("nodes=%d rejected=%d err=%v", len(p.Nodes), p.RejectedCount, err)
	}
}

func TestR51LargeYAMLQueueCancellation(t *testing.T) {
	release, err := yamlcheck.AcquireLargeParse(t.Context(), yamlcheck.LargeDocumentBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	input := []byte("proxies: []\n#" + strings.Repeat("x", yamlcheck.LargeDocumentBytes))
	if _, err := parseMihomoSubscription(ctx, input, input, ir.SourceMeta{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestR51RawDNSBeforeClone(t *testing.T) {
	items := make([]any, 40000)
	for i := range items {
		items[i] = map[string]any{"k": i}
	}
	if _, err := parseMihomoDNS(t.Context(), map[string]any{"junk": items}, nil, nil); !errors.Is(err, ir.ErrRawMihomoDNSLimit) {
		t.Fatal(err)
	}
}
