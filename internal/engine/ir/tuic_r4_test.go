package ir

import (
	"strings"
	"testing"
)

func TestTUICTokenTargetCapabilities(t *testing.T) {
	for _, target := range []Target{TargetSurge6, TargetLoon, TargetSingBox, TargetMixed, TargetShadowrocket, TargetV2RayN, TargetV2RayNG} {
		if ok, reason := SupportsNode(target, ProxyNode{Protocol: ProtoTUIC, Token: "fixture"}); ok || !strings.Contains(reason, "TUIC v4") {
			t.Errorf("%s did not report unsupported TUIC v4: %v %q", target, ok, reason)
		}
		if ok, reason := SupportsNode(target, ProxyNode{Protocol: ProtoTUIC, Server: "tuic.example", UUID: "11111111-1111-1111-1111-111111111111", Password: "fixture"}); !ok {
			t.Errorf("%s rejected TUIC v5: %s", target, reason)
		}
	}
	if ok, reason := SupportsNode(TargetClash, ProxyNode{Protocol: ProtoTUIC, Token: "fixture"}); !ok {
		t.Errorf("Clash rejected TUIC v4: %s", reason)
	}
}
