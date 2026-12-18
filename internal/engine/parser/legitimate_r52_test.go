package parser

import (
	"fmt"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"strings"
	"testing"
)

func TestR52ComplexLegitimate(t *testing.T) {
	var b strings.Builder
	b.WriteString("proxies:\n")
	for i := range 5000 {
		fmt.Fprintf(&b, " - {name: n%d, type: vless, server: proxy.example, port: 443, uuid: 00000000-0000-4000-8000-000000000001, tls: true, servername: proxy.example, alpn: [h2, http/1.1], reality-opts: {public-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA, short-id: ab}, network: ws, ws-opts: {path: /ws, headers: {Host: proxy.example}}, smux: {enabled: true, protocol: smux}}\n", i)
	}
	p, err := ParseSubscriptionContext(t.Context(), []byte(b.String()), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 5000 {
		t.Fatalf("nodes=%d err=%v", len(p.Nodes), err)
	}
	t.Logf("input=%d nodes=%d", b.Len(), len(p.Nodes))
}
func TestR52DNSHostsShape(t *testing.T) {
	for _, hosts := range []any{make([]any, 40000), map[string]any{"large": strings.Repeat("x", ir.MaxDNSHostBytes+1)}} {
		_, err := parseMihomoDNS(t.Context(), map[string]any{"hosts": hosts}, nil, nil)
		if err == nil {
			t.Fatal("unbounded or non-map hosts accepted")
		}
	}
}
