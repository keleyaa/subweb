package engine

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func input45(t *testing.T, id, src string, target ir.Target, valid bool) {
	t.Helper()
	dir := "SUBWEB_R45_DUMP"
	if !valid {
		dir = "SUBWEB_R45_PROBES"
	}
	dumpKernelFixture(t, os.Getenv(dir), id+"-input", target, []byte(src), inspect.Report{})
}

func convert45(t *testing.T, id string, e *Engine, opts ir.ConversionOptions) (Output, inspect.Report) {
	t.Helper()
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
	switch opts.Target {
	case ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox:
		dumpKernelFixture(t, os.Getenv("SUBWEB_R45_DUMP"), id, opts.Target, out.Body, rep)
	}
	return out, rep
}

func intact45(t *testing.T, id string, e *Engine, opts ir.ConversionOptions, n int) Output {
	t.Helper()
	out, rep := convert45(t, id, e, opts)
	if rep.InputNodes != n || rep.OutputNodes != n || len(rep.FilteredNodes) != 0 || len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
		t.Errorf("nodes %d/%d filtered=%v warnings=%v %v", rep.OutputNodes, rep.InputNodes, rep.FilteredNodes, rep.Warnings, out.Meta.Warnings)
	}
	checkR40Strict(t, e, opts, "")
	return out
}
