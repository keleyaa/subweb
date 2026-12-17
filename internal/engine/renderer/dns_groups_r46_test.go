package renderer

import (
	"fmt"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"testing"
)

func TestR46ConcreteGroupDepth(t *testing.T) {
	server := ir.DNSServer{DetourTag: "root", DetourGroup: true}
	for _, extra := range []int{0, 1} {
		for _, shortFirst := range []bool{true, false} {
			// The same two-level branch is reached both directly and via the chain.
			long := "shared"
			groups := map[string]ir.ProxyGroup{
				"shared": {Name: "shared", Proxies: []string{"bottom"}},
				"bottom": {Name: "bottom", Proxies: []string{"DIRECT"}},
			}
			for i := 0; i < ir.MaxDNSGroupDepth-3+extra; i++ {
				key := fmt.Sprintf("child%d", i)
				groups[key] = ir.ProxyGroup{Name: key, Proxies: []string{long}}
				long = key
			}
			refs := []string{"shared", long}
			if !shortFirst {
				refs[0], refs[1] = refs[1], refs[0]
			}
			dns := ir.SemanticDNS{
				RawMihomoDNS:    map[string]any{"enable": true},
				SourceDNSGroups: []ir.ProxyGroup{{Name: "root", Proxies: refs}},
				NestedDNSGroups: groups,
			}
			if got := concreteDNSDialer(dns, server); got != (extra == 0) {
				t.Errorf("extra=%d shortFirst=%t concrete=%t", extra, shortFirst, got)
			}
		}
	}
}
