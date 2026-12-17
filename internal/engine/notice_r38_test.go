package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR38ShortFlowAttribution(t *testing.T) {
	src := "proxies:\n  - {name: V, type: vless, server: node.example, port: 443, uuid: " + r32ID + ", tls: true, flow: vision}\n"
	for _, tc := range []struct {
		target ir.Target
		terms  []string
	}{
		{ir.TargetClash, []string{"Mihomo", "忽略"}},
		{ir.TargetStash, []string{"Stash", "未在 Stash 验证", "忽略"}},
	} {
		t.Run(string(tc.target), func(t *testing.T) {
			e := fidelityEngine(src)
			o := dnsOptions(tc.target)
			out, err := e.Convert(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			diag, err := e.Inspect(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			var report inspect.Report
			if err := json.Unmarshal(diag.Body, &report); err != nil {
				t.Fatal(err)
			}
			for _, ws := range [][]string{out.Meta.Warnings, report.Warnings} {
				for _, term := range tc.terms {
					if !strings.Contains(strings.Join(ws, " "), term) {
						t.Errorf("missing %q in %v", term, ws)
					}
				}
			}
			o.StrictDNS = true
			if _, err := e.Convert(t.Context(), o); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestR38DiscardedClientSections(t *testing.T) {
	for _, name := range []string{"tun", "sniffer", "listeners", "experimental", "sub-rules", "profile"} {
		t.Run(name, func(t *testing.T) {
			source := r32Clash + name + ": {}\n"
			e, o := fidelityEngine(source), dnsOptions(ir.TargetClash)
			out, err := e.Convert(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			diag, err := e.Inspect(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			var report inspect.Report
			if err := json.Unmarshal(diag.Body, &report); err != nil {
				t.Fatal(err)
			}
			for _, ws := range [][]string{out.Meta.Warnings, report.Warnings} {
				if !strings.Contains(strings.Join(ws, " "), name) {
					t.Errorf("missing section %q in %v", name, ws)
				}
			}
		})
	}
	t.Run("nested-only", func(t *testing.T) {
		src := r32Clash + "dns: {enable: true, nameserver: [223.5.5.5], hosts: {profile: 1.1.1.1}}\n"
		out, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(ir.TargetClash))
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range out.Meta.Warnings {
			if strings.Contains(w, "客户端段落") {
				t.Errorf("nested field reported: %s", w)
			}
		}
	})
}
