package renderer

import (
	"errors"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR47RenderDNSLimits(t *testing.T) {
	for _, tc := range []struct {
		dns  ir.SemanticDNS
		want error
	}{
		{ir.SemanticDNS{Policies: make([]ir.DNSPolicyRule, ir.MaxDNSPolicies), ProxyPolicies: make([]ir.DNSPolicyRule, 1)}, ir.ErrTooManyDNSPolicies},
		{ir.SemanticDNS{FakeIPFilter: make([]string, ir.MaxDNSFakeIPFilters+1)}, ir.ErrTooManyDNSFilters},
	} {
		tc.dns.HasSourceDNS = true
		plan := ir.CompiledPlan{Target: ir.TargetSingBox, DNSPreserved: true, DNS: tc.dns}
		opts := ir.ConversionOptions{Target: ir.TargetSingBox, Preserve: true}
		if body, _, err := Render(plan, opts); !errors.Is(err, tc.want) || len(body) > 0 {
			t.Errorf("Render returned %d bytes and %v, want %v", len(body), err, tc.want)
		}
		if dns, err := singboxDNS(plan, opts, "proxy", nil, nil); !errors.Is(err, tc.want) || dns != nil {
			t.Errorf("singboxDNS returned %v, want %v", err, tc.want)
		}
	}
}
