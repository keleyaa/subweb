package ir

import (
	"errors"
	"strings"
	"testing"
)

func TestR47ExpandedDNSBoundary(t *testing.T) {
	d := SemanticDNS{Policies: make([]DNSPolicyRule, MaxDNSPolicies)}
	servers := make([]DNSServer, MaxDNSPolicyTargets/MaxDNSPolicies)
	size := MaxDNSPolicyBytes / MaxDNSPolicyTargets
	for i := range servers {
		servers[i] = DNSServer{Host: "192.0.2.1", Path: strings.Repeat("x", size-len("192.0.2.1")-1)}
	}
	for i := range d.Policies {
		d.Policies[i] = DNSPolicyRule{Pattern: "a", Servers: servers}
	}
	if err := d.CheckLimits(); err != nil {
		t.Fatal(err)
	}
	d.Policies[0].Pattern = "ab"
	if err := d.CheckLimits(); !errors.Is(err, ErrDNSPolicyBytes) {
		t.Errorf("bytes: %v", err)
	}
	d.Policies[0].Pattern = "a"
	d.Policies[0].Servers = append(servers, DNSServer{})
	if err := d.CheckLimits(); !errors.Is(err, ErrTooManyDNSTargets) {
		t.Errorf("targets: %v", err)
	}
}
