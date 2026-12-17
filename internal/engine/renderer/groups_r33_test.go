package renderer

import (
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestMihomoGroupTypesR33(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		plan := ir.CompiledPlan{
			Target: target, PrimaryGroup: "Main",
			Groups: []ir.ProxyGroup{{Name: "Main", Proxies: []string{"DIRECT"}}},
			Rules:  []ir.Rule{{Type: "MATCH", Target: "Main"}},
		}
		for _, kind := range []string{"", "select", "url-test", "fallback", "load-balance"} {
			plan.Groups[0].Type = kind
			body, _, err := Render(plan, ir.ConversionOptions{})
			if err != nil {
				t.Fatalf("%s %q: %v", target, kind, err)
			}
			var got struct {
				Groups []struct {
					Type    string
					Proxies []string
				} `yaml:"proxy-groups"`
			}
			if err := yaml.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			want := kind
			if want == "" {
				want = "select"
			}
			if len(got.Groups) != 1 || got.Groups[0].Type != want || len(got.Groups[0].Proxies) != 1 || got.Groups[0].Proxies[0] != "DIRECT" {
				t.Errorf("%s %q: unexpected groups %+v", target, kind, got.Groups)
			}
		}
		for _, kind := range []string{"relay", "other"} {
			for _, member := range []string{"DIRECT", "unknown"} {
				plan.Groups[0].Type = kind
				plan.Groups[0].Proxies = []string{member}
				body, _, err := Render(plan, ir.ConversionOptions{})
				if !errors.Is(err, ErrRuleIncompatible) || !strings.Contains(err.Error(), kind) || len(body) != 0 {
					t.Errorf("%s group %q member %q: want explicit rejection, got %d bytes, %v", target, kind, member, len(body), err)
				}
			}
		}
		if body, _, err := Render(plan, ir.ConversionOptions{NodeListOnly: true}); err != nil || strings.Contains(string(body), "proxy-groups:") {
			t.Errorf("%s: node lists should not render policy groups: %v", target, err)
		}
	}
}
