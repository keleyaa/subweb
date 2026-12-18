package parser

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR48JSONBudget(t *testing.T) {
	const limit = "JSON structure too complex"
	const containers = 150_000
	objects := strings.Repeat(`{},`, containers-3) + `{}`
	for _, tc := range []struct{ name, source string }{
		{"outbounds", `{"outbounds":[` + objects + `,{}]}`},
		{"endpoints", `{"endpoints":[` + objects + `,{}]}`},
		{"servers", `{"dns":{"servers":[` + objects + `]}}`},
		{"route-only", `{"route":{"rules":[` + objects + `]}}`},
		{"nested", `{"outbounds":[],"dns":{"rules":[{"domain":[[` + objects + `]]}]}}`},
		{"scalar-candidates", `{"outbounds":[` + strings.Repeat("0,", 74_999) + `0],"end\u0070oints":[` + strings.Repeat("0,", 74_999) + `0]}`},
		{"probe", `{"private.example":[` + objects + `,{}],"outbounds":[]}`},
		{"base64", base64.StdEncoding.EncodeToString([]byte(`{"outbounds":[` + objects + `,{}]}`))},
		{"tokens", `{"outbounds":[],"other":[` + strings.Repeat("0,", 1_000_000-8) + `0]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParseSubscription([]byte(tc.source), ir.SourceMeta{})
			if err == nil || err.Error() != limit || p.Meta.Format != "" || len(p.Nodes) != 0 || p.RejectedCount != 0 {
				t.Fatalf("format=%q nodes=%d rejected=%d err=%v, want only %q", p.Meta.Format, len(p.Nodes), p.RejectedCount, err, limit)
			}
		})
	}
	t.Run("vmess", func(t *testing.T) {
		body := `{"add":"proxy.example","port":443,"extra":[` + objects + `,{}]}`
		if _, err := ParseShareURI("vmess://" + base64.StdEncoding.EncodeToString([]byte(body))); err == nil || (err.Error() != limit && !errors.Is(err, errNodeFields)) {
			t.Fatalf("VMess structure: %v", err)
		}
	})
}

func TestR48JSONBoundary(t *testing.T) {
	// Root, outbounds, the node and other count as four containers. The skeleton
	// has sixteen tokens including keys, opening and closing delimiters.
	for _, values := range []string{
		strings.Repeat(`{},`, 150_000-5) + `{}`,
		strings.Repeat("0,", 1_000_000-17) + "0",
	} {
		p, err := ParseSubscription([]byte(`{"outbounds":[{"type":"socks","server":"p.example","server_port":1080}],"other":[`+values+`]}`), ir.SourceMeta{})
		if err != nil || p.Meta.Format != "singbox" {
			t.Fatalf("legal boundary: %q %v", p.Meta.Format, err)
		}
	}
}

func TestR48JSONCanceled(t *testing.T) {
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &cancelDuringParse{Context: parent, cancel: cancel}
	data := []byte(`{"outbounds":[` + strings.Repeat(`{},`, 1_000_000) + `{}]}`)
	if _, err := ParseSubscriptionContext(ctx, data, ir.SourceMeta{}); !errors.Is(err, context.Canceled) || ctx.checks > 70 {
		t.Fatalf("cancellation: %v after %d checks", err, ctx.checks)
	}
}

func largeSingBox48() []byte {
	var b strings.Builder
	b.Grow(MaxSubscriptionSize)
	b.WriteString(`{"outbounds":[`)
	for i := range maxNodes {
		if i != 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"tag":"n%d","type":"trojan","server":"proxy.example","server_port":443,"password":"p","tls":{"enabled":true}}`, i)
	}
	b.WriteString(`],"route":{"rules":[`)
	for i := range 60_000 {
		if i != 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"domain_suffix":["host%d.example"],"outbound":"n1"}`, i)
	}
	b.WriteString(`]}}`)
	return []byte(b.String())
}
