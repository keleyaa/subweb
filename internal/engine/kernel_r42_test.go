package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func inputR42(t *testing.T, id, src string, format ir.Target) {
	t.Helper()
	dumpKernelFixture(t, os.Getenv("SUBWEB_R42_DUMP"), id+"-input", format, []byte(src), inspect.Report{})
}

func convertR42(t *testing.T, id, src string, opts ir.ConversionOptions) (Output, inspect.Report) {
	t.Helper()
	e := fidelityEngine(src)
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var rep inspect.Report
	if err := json.Unmarshal(diag.Body, &rep); err != nil {
		t.Fatal(err)
	}
	dumpKernelFixture(t, os.Getenv("SUBWEB_R42_DUMP"), id, opts.Target, out.Body, rep)
	return out, rep
}

func intactR42(t *testing.T, id, src string, opts ir.ConversionOptions) Output {
	t.Helper()
	out, rep := convertR42(t, id, src, opts)
	if rep.InputNodes != 2 || rep.OutputNodes != 2 || len(rep.FilteredNodes) != 0 || len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
		t.Fatalf("unexpected node loss or warnings: %d/%d %v %v", rep.OutputNodes, rep.InputNodes, rep.Warnings, out.Meta.Warnings)
	}
	checkR40Strict(t, fidelityEngine(src), opts, "")
	return out
}

func TestR42EarlyRejection(t *testing.T) {
	for _, tc := range []struct{ id, adapter, fields string }{
		{"port", "Vmess", "type: vmess, alterId: 0, server: bad.example, port: 70000, uuid: " + r32ID + ", cipher: auto"},
		{"mark", "Vmess", "type: vmess, alterId: 0, server: bad.example, port: 443, uuid: " + r32ID + ", routing-mark: 1.5, cipher: auto"},
		{"server", "vMeSs", "type: vmess, alterId: 0, port: 443, uuid: " + r32ID + ", cipher: auto"},
		{"ss", "Shadowsocks", "type: ss, server: bad.example, port: 70000, cipher: aes-128-gcm, password: example"},
		{"ssr", "ShadowsocksR", "type: ssr, server: bad.example, port: 70000, cipher: aes-128-cfb, password: example, protocol: origin, obfs: plain"},
		{"hysteria2", "Hysteria2", "type: hysteria2, server: bad.example, port: 70000, password: example"},
		{"hy2", "Hysteria2", "type: hy2, server: bad.example, port: 70000, password: example"},
	} {
		for _, by := range []string{"type", "filter"} {
			exclusion := "exclude-type: " + tc.adapter
			if by == "filter" {
				exclusion = "exclude-filter: '^Bad$'"
			}
			src := r32Clash + "  - {name: Bad, " + tc.fields + "}\n" + r39Exit + "Chain}\nproxy-groups:\n  - {name: Chain, type: select, proxies: [Bad, usable], " + exclusion + "}\n"
			id := "01-" + tc.id + "-" + by
			// Missing server and the hy2 shorthand are converter-only inputs.
			if tc.id != "hy2" && tc.id != "server" {
				inputR42(t, id, src, ir.TargetClash)
			}
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					opts := dnsOptions(target)
					out, rep := convertR42(t, id, src, opts)
					if rep.InputNodes != 3 || rep.OutputNodes != 2 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Bad" {
						t.Errorf("wrong attribution: %v", rep.FilteredNodes)
					}
					for _, list := range [][]string{out.Meta.Warnings, rep.Warnings} {
						if len(list) != 1 || !strings.Contains(list[0], "Bad") || strings.Contains(list[0], "Exit39") {
							t.Errorf("warnings: %v", list)
						}
					}
					e := fidelityEngine(src)
					opts.StrictDNS = true
					for _, fn := range []func() (Output, error){func() (Output, error) { return e.Convert(t.Context(), opts) }, func() (Output, error) { return e.Inspect(t.Context(), opts) }} {
						_, err := fn()
						checkR40Error(t, err, 422, "node_incompatible", "Bad")
						var ce Error
						if errors.As(err, &ce) && strings.Contains(ce.Detail, "Exit39") {
							t.Errorf("misattributed strict rejection: %s", ce.Detail)
						}
					}
					g, entry := chainGroup40(t, out)
					if fmt.Sprint(g["proxies"]) != "["+entry+"]" {
						t.Errorf("wrong chain %v", g)
					}
				})
			}
		}
	}
}
