package ir

import "testing"

func TestHysteria2ObfuscationTargetCapabilities(t *testing.T) {
	for _, node := range []ProxyNode{
		{Protocol: ProtoHysteria2, Obfs: "salamander", ObfsPassword: "fixture"},
		{Protocol: ProtoHysteria2, ObfsPassword: "fixture"},
	} {
		for _, target := range []Target{TargetSurge6, TargetSurge4, TargetSurfboard, TargetLoon} {
			if ok, why := SupportsNode(target, node); ok || why == "" {
				t.Errorf("%s silently discarded Hysteria2 obfuscation: %q", target, why)
			}
		}
	}
	for _, target := range []Target{TargetClash, TargetStash, TargetSingBox, TargetMixed} {
		node := ProxyNode{Protocol: ProtoHysteria2, Server: "hy.example", Obfs: "salamander", ObfsPassword: "fixture"}
		if ok, why := SupportsNode(target, node); !ok {
			t.Errorf("%s rejected supported Hysteria2 obfuscation: %q", target, why)
		}
	}
}
