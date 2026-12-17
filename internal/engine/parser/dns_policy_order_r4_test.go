package parser

import (
	"context"
	"testing"
)

func TestMihomoDNSPolicyOrderIsDeterministicAndSpecific(t *testing.T) {
	config := map[string]any{"nameserver-policy": map[string]any{
		"+.example.com": "192.0.2.1", "+.corp.example.com": "192.0.2.2",
		"host.example.com": "192.0.2.3", "another.example.com": "192.0.2.4",
	}}
	want := []string{"another.example.com", "host.example.com", "corp.example.com", "example.com"}
	for range 50 {
		dns, err := parseMihomoDNS(context.Background(), config, nil, nil)
		if err != nil || len(dns.Policies) != len(want) {
			t.Fatalf("unexpected DNS policies: %+v, %v", dns.Policies, err)
		}
		for i, rule := range dns.Policies {
			if rule.Pattern != want[i] {
				t.Fatalf("policy %d: got %q, want %q", i, rule.Pattern, want[i])
			}
		}
	}
}
