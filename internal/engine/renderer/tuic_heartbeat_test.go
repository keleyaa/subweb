package renderer

import (
	"errors"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestMihomoTUICHeartbeatUsesMilliseconds(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{{"7s", 7000}, {"7000", 7000}, {"7000ms", 7000}, {"1.5s", 1500}} {
		node, err := serializeMihomoNode(ir.ProxyNode{
			Name: "fixture", Protocol: ir.ProtoTUIC, Server: "proxy.example", Port: 443,
			UUID: "00000000-0000-0000-0000-000000000000", Password: "fixture", Heartbeat: tc.value,
		}, ir.TargetClash, ir.ConversionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]any
		if err := node.Decode(&decoded); err != nil {
			t.Fatal(err)
		}
		if decoded["heartbeat-interval"] != tc.want {
			t.Errorf("heartbeat %q became %v, want %d", tc.value, decoded["heartbeat-interval"], tc.want)
		}
	}
	for _, value := range []string{"0", "-5s", "-100", "500us", "bad"} {
		_, err := serializeMihomoNode(ir.ProxyNode{Protocol: ir.ProtoTUIC, Heartbeat: value}, ir.TargetClash, ir.ConversionOptions{})
		if !errors.Is(err, ErrNodeIncompatible) {
			t.Errorf("accepted heartbeat %q: %v", value, err)
		}
	}
}

func TestSingBoxTUICHeartbeatRejectsInvalidDirectRender(t *testing.T) {
	for _, value := range []string{"0", "-1ms", "bad", "9223372036855", "9223372036854775808"} {
		n := ir.ProxyNode{Name: "fixture", Protocol: ir.ProtoTUIC, Server: "n.example", Port: 443, Heartbeat: value}
		plan := ir.CompiledPlan{Target: ir.TargetSingBox, Nodes: []ir.ProxyNode{n}}
		if _, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetSingBox, NodeListOnly: true}); !errors.Is(err, ErrNodeIncompatible) {
			t.Errorf("%q: %v", value, err)
		}
	}
}
