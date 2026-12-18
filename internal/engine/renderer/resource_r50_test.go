package renderer

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR50YAMLScalarAllocation(t *testing.T) {
	values := make([]any, 100000)
	for i := range values {
		switch i % 3 {
		case 0:
			values[i] = 1.5
		case 1:
			values[i] = uint64(9223372036854775808)
		case 2:
			values[i] = nil
		}
	}
	values[3] = float64(0)
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	root := anyToYAMLNode(values)
	runtime.ReadMemStats(&b)
	runtime.KeepAlive(root)
	t.Logf("slice allocated=%d", b.TotalAlloc-a.TotalAlloc)
	if got := b.TotalAlloc - a.TotalAlloc; got >= 40<<20 {
		t.Fatalf("scalar allocations %d exceed 40 MiB", got)
	}
	if root.Content[0].Value != "1.5" || root.Content[1].Value != "9223372036854775808" || root.Content[2].Tag != "!!null" || root.Content[3].Value != "0" {
		t.Fatal("scalar semantics changed")
	}
	mapping := make(map[string]any, len(values))
	for i, value := range values {
		mapping[fmt.Sprint(i)] = value
	}
	runtime.GC()
	runtime.ReadMemStats(&a)
	root = anyToYAMLNode(mapping)
	runtime.ReadMemStats(&b)
	runtime.KeepAlive(root)
	t.Logf("mapping allocated=%d", b.TotalAlloc-a.TotalAlloc)
	if got := b.TotalAlloc - a.TotalAlloc; got >= 40<<20 {
		t.Fatalf("mapping scalar allocations %d exceed 40 MiB", got)
	}
	want := map[string]string{"0": "1.5", "1": "9223372036854775808", "2": "null", "3": "0"}
	for i := 0; i < len(root.Content); i += 2 {
		if expected, ok := want[root.Content[i].Value]; ok && root.Content[i+1].Value != expected {
			t.Fatalf("mapping scalar changed for key %s", root.Content[i].Value)
		}
	}
}

func TestR50MaximumLegitimatePlan(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetClash, DNS: ir.SemanticDNS{HasSourceDNS: true, Hosts: make(map[string]string, 20000)}}
	for i := range 5000 {
		plan.Nodes = append(plan.Nodes, ir.ProxyNode{Name: fmt.Sprintf("node-%d", i), Protocol: ir.ProtoSS, Server: "node.example.com", Port: 443, Cipher: "aes-128-gcm", Password: "example"})
	}
	members := make([]string, 5000)
	for i := range members {
		members[i] = plan.Nodes[i].Name
	}
	for i := range 100 {
		plan.Groups = append(plan.Groups, ir.ProxyGroup{Name: fmt.Sprintf("group-%d", i), Type: "select", Proxies: members})
	}
	for i := range 60000 {
		plan.Rules = append(plan.Rules, ir.Rule{Type: "DOMAIN", Payload: fmt.Sprintf("r%d.example.com", i), Target: "group-0"})
	}
	for i := range 20000 {
		plan.DNS.Hosts[fmt.Sprintf("h%d.example.com", i)] = "1.1.1.1"
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox, ir.TargetSurge6} {
		t.Run(string(target), func(t *testing.T) {
			p := plan
			p.Target = target
			body, _, err := RenderContext(t.Context(), &p, ir.ConversionOptions{Preserve: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(body) < 1<<20 || len(body) >= maxRenderBytes {
				t.Fatalf("invalid output length %d", len(body))
			}
			t.Logf("nodes=5000 hosts=20000 rules=60000 group-members=500000 bytes=%d", len(body))
		})
	}
}
