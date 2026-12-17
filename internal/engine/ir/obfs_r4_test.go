package ir

import (
	"strings"
	"testing"
)

func TestTextObfsRequiresSupportedMode(t *testing.T) {
	for _, target := range []Target{TargetSurge6, TargetLoon, TargetQuanX} {
		for _, mode := range []string{"", "invalid", "http", "tls"} {
			n := ProxyNode{Protocol: ProtoSS, Plugin: "obfs"}
			if mode != "" {
				n.PluginOpts = map[string]any{"mode": mode}
			}
			ok, reason := SupportsNode(target, n)
			want := mode == "http" || mode == "tls"
			if ok != want || (!want && !strings.Contains(reason, "混淆模式")) {
				t.Errorf("%s mode %q supported=%t (%s), want %t", target, mode, ok, reason, want)
			}
		}
	}
}
