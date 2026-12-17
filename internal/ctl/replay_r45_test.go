package ctl

import (
	"regexp"
	"strings"
	"testing"
)

func TestR45SoakEvidence(t *testing.T) {
	for name, run := range map[string]soakRun44{"r43": soak43, "r44": soak44} {
		t.Run(name, func(t *testing.T) { checkSoakEvidence45(t, name, run) })
	}
}

func checkSoakEvidence45(t *testing.T, name string, run soakRun44) {
	t.Helper()
	record := fileR39(t, "docs/verification/"+name+"-soak.txt")
	http := fileR39(t, "scripts/http-gate.py")
	if !run.matches(record, http) {
		t.Fatal("original record rejected")
	}
	// Only change a single column at a time. All replacements preserve
	// the layout, so counting lines or checking just the peak is insufficient.
	for _, set := range []struct {
		pattern string
		count   int
		fields  []string
	}{
		{`(?m)^([0-9.]+)MiB / 1GiB \| ([0-9.]+)% \| ([0-9]+)$`, run.samples, []string{"1.01", "0.01", "1"}},
		{`(?m)^sha256:([a-f0-9]{64}) (linux/\S+) ([0-9]+) ([0-9]+)$`, 1, []string{strings.Repeat("0", 64), "linux/amd64", "1", "0"}},
	} {
		matches := regexp.MustCompile(set.pattern).FindAllStringSubmatchIndex(record, -1)
		if len(matches) != set.count {
			t.Fatalf("fixture rows: got %d, want %d", len(matches), set.count)
		}
		for row, m := range matches {
			for field, replacement := range set.fields {
				a, b := m[2+2*field], m[3+2*field]
				changed := record[:a] + replacement + record[b:]
				if changed == record || run.matches(changed, http) {
					t.Errorf("changed row %d field %d accepted: %s", row, field, record[m[0]:m[1]])
				}
			}
		}
	}
}
