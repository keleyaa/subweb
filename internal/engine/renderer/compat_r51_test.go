package renderer

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR51TextCompatibility(t *testing.T) {
	// Hashes were measured from the unchanged f78378e renderer with this fixture.
	want := map[ir.Target]string{
		ir.TargetV2RayN:       "8c7def43d4b170ca42856a99e87f948f58529ae8b0b33d93325128740e39817e",
		ir.TargetV2RayNG:      "8c7def43d4b170ca42856a99e87f948f58529ae8b0b33d93325128740e39817e",
		ir.TargetMixed:        "8c7def43d4b170ca42856a99e87f948f58529ae8b0b33d93325128740e39817e",
		ir.TargetShadowrocket: "8c7def43d4b170ca42856a99e87f948f58529ae8b0b33d93325128740e39817e",
		ir.TargetSurge6:       "662a4097e0fcc822e29d3744b5b9bffe729ca9ab6cf4489123a91686f4f3358f",
		ir.TargetLoon:         "8da686ca1e2043d5b68f8a7af72e1a92c864d21058ef9452f0babf751b364cd2",
		ir.TargetQuanX:        "571cc32fc9e94cee086c448b3806b7140793132df6ae4fc67a8bcb9254362763",
		ir.TargetQuan:         "8c7def43d4b170ca42856a99e87f948f58529ae8b0b33d93325128740e39817e",
	}
	plan := ir.CompiledPlan{}
	members := make([]string, 5000)
	for i := range 5000 {
		members[i] = fmt.Sprintf("node-%04d", i)
		plan.Nodes = append(plan.Nodes, ir.ProxyNode{Name: members[i], Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443, Password: "example"})
	}
	plan.Groups = []ir.ProxyGroup{{Name: "select", Type: "select", Proxies: members}, {Name: "empty", Type: "select"}}
	plan.Rules = []ir.Rule{{Type: "DOMAIN", Payload: "example.com", Target: "select"}, {Type: "GEOIP", Payload: "LAN", Target: "DIRECT"}, {Type: "MATCH", Target: "select"}}
	for _, target := range []ir.Target{ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetMixed, ir.TargetShadowrocket, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX, ir.TargetQuan} {
		t.Run(string(target), func(t *testing.T) {
			plan.Target = target
			body, _, err := RenderContext(t.Context(), &plan, ir.ConversionOptions{})
			if err != nil {
				t.Fatal(err)
			}
			sum := fmt.Sprintf("%x", sha256.Sum256(body))
			if sum != want[target] {
				t.Fatalf("output changed for %s, sha256=%s", target, sum)
			}
			t.Logf("target=%s bytes=%d sha256=%s", target, len(body), sum)
		})
	}
}
