package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func dumpR41(t *testing.T, id string, target ir.Target, cfg []byte, rep inspect.Report) {
	t.Helper()
	dumpKernelFixture(t, os.Getenv("SUBWEB_R41_DUMP"), id, target, cfg, rep)
}

func dumpKernelFixture(t *testing.T, dir, id string, target ir.Target, cfg []byte, rep inspect.Report) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+"."+string(target))
	// A reused fixture ID would silently reduce the real-kernel replay count.
	for name, content := range map[string][]byte{path: cfg, path + ".diag": data} {
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := f.Write(content)
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if writeErr != nil {
			t.Fatal(writeErr)
		}
	}
}

func convertR41(t *testing.T, id, src string, opts ir.ConversionOptions) (Output, inspect.Report) {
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
	dumpR41(t, id, opts.Target, out.Body, rep)
	return out, rep
}

func intactR41(t *testing.T, id, src string, opts ir.ConversionOptions) Output {
	t.Helper()
	out, rep := convertR41(t, id, src, opts)
	if rep.InputNodes != 2 || rep.OutputNodes != 2 || len(rep.FilteredNodes) != 0 || len(rep.Warnings) != 0 || len(out.Meta.Warnings) != 0 {
		t.Fatalf("unexpected node loss or warnings: %d/%d %v %v", rep.OutputNodes, rep.InputNodes, rep.Warnings, out.Meta.Warnings)
	}
	checkR40Strict(t, fidelityEngine(src), opts, "")
	return out
}

func TestR41DirectAliases(t *testing.T) {
	for _, kind := range []string{"selector", "urltest"} {
		extra := ""
		if kind == "selector" {
			extra = `,"default":"d2"`
		}
		id := "01-" + kind
		src := detour40("Proxy", `{"type":"direct","tag":"d1"},{"type":"direct","tag":"d2"},{"type":"`+kind+`","tag":"Proxy","outbounds":["d1","Entry","d2"]`+extra+`}`)
		dumpR41(t, id+"-input", ir.TargetSingBox, []byte(src), inspect.Report{})
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash} {
			t.Run(kind+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				opts.AppendType = true
				out := intactR41(t, id, src, opts)
				if target == ir.TargetSingBox {
					all, root, entry := inspectOutbound40(t, out.Body)
					g := all[root]
					if g.Type != kind || !slices.Equal(g.Members, []string{"direct", entry}) || all["direct"].Type != "direct" || kind == "selector" && g.Default != "direct" {
						t.Errorf("duplicate or unbound member: %+v", g)
					}
				} else {
					g, entry := chainGroup40(t, out)
					if fmt.Sprint(g["proxies"]) != "[DIRECT "+entry+"]" || kind == "selector" && g["default-selected"] != "DIRECT" {
						t.Errorf("wrong group: %v", g)
					}
				}
			})
		}
	}
}

func TestR41BlockMember(t *testing.T) {
	for _, tc := range []struct {
		id, group string
		aliases   bool
	}{
		{"selector", `{"type":"selector","tag":"Proxy","outbounds":["Entry","blk"],"default":"blk"}`, false},
		{"urltest", `{"type":"urltest","tag":"Proxy","outbounds":["Entry","blk"]}`, false},
		{"aliases", `{"type":"selector","tag":"Proxy","outbounds":["Entry","blk","direct","REJECT"],"default":"REJECT"},{"type":"direct","tag":"direct"},{"type":"block","tag":"REJECT"}`, true},
	} {
		src := detour40("Proxy", tc.group+`,{"type":"block","tag":"blk"},{"type":"block","tag":"unused"}`)
		id := "04-" + tc.id
		dumpR41(t, id+"-input", ir.TargetSingBox, []byte(src), inspect.Report{})
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash} {
			t.Run(tc.id+"/"+string(target), func(t *testing.T) {
				out := intactR41(t, id, src, dnsOptions(target))
				if target == ir.TargetSingBox {
					all, root, entry := inspectOutbound40(t, out.Body)
					g := all[root]
					if all["unused"].Type != "" || len(g.Members) < 2 || g.Members[0] != entry || g.Members[1] != "blk" || all["blk"].Type != "block" {
						t.Fatalf("wrong block: %v", g)
					}
					if tc.aliases {
						if len(g.Members) != 4 || g.Members[2] != "direct" || g.Default != g.Members[3] || all[g.Default].Type != "block" {
							t.Errorf("wrong alias: %v", g)
						}
					} else if len(g.Members) != 2 || g.Type != tc.id || tc.id == "selector" && g.Default != "blk" {
						t.Errorf("wrong group: %v", g)
					}
				} else {
					g, entry := chainGroup40(t, out)
					want := entry + " REJECT"
					if tc.aliases {
						want += " DIRECT"
					}
					if fmt.Sprint(g["proxies"]) != "["+want+"]" || tc.id != "urltest" && g["default-selected"] != "REJECT" {
						t.Errorf("wrong group: %v", g)
					}
				}
			})
		}
	}
}

func TestR41BlockDetour(t *testing.T) {
	for _, tc := range []struct{ id, ref, groups string }{
		{"leaf", "blk", `{"type":"block","tag":"blk"}`},
		{"only", "Proxy", `{"type":"selector","tag":"Proxy","outbounds":["blk"]},{"type":"block","tag":"blk"}`},
	} {
		src := detour40(tc.ref, tc.groups)
		dumpR41(t, "04-"+tc.id+"-input", ir.TargetSingBox, []byte(src), inspect.Report{})
		out := intactR41(t, "04-"+tc.id, src, dnsOptions(ir.TargetSingBox))
		all, root, _ := inspectOutbound40(t, out.Body)
		if root != tc.ref || all["blk"].Type != "block" || tc.id == "only" && !slices.Equal(all[root].Members, []string{"blk"}) {
			t.Errorf("missing block: %v", all)
		}
	}
}
