package parser

import (
	"testing"
)

func TestXrayTransportAliases(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  string
	}{
		{"type=raw", "tcp"},
		{"type=none", "tcp"},
		{"network=raw", "tcp"},
		{"type=raw&headerType=http", "http"},
		{"type=none&headerType=http", "http"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			node, err := ParseShareURI("vless://11111111-1111-1111-1111-111111111111@proxy.example:443?" + tc.query)
			if err != nil {
				t.Fatal(err)
			}
			if node.Transport.Network != tc.want {
				t.Fatalf("network=%q, want %q", node.Transport.Network, tc.want)
			}
		})
	}
}
