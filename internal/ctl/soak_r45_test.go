package ctl

import "testing"

// This pin is for the archived R45 run, never a throughput threshold for a
// new machine. The live soak script checks its own duration and workload.
func TestR45SoakCounters(t *testing.T) {
	checkSoakEvidence45(t, "r45", soakRun44{
		samples: 27,
		peak:    285.1,
		engine:  "duration=5m0.048919593s workers=4 conversions=1272871 60000-rule-conversions=4",
		http:    "300.01s",
		digest:  "227bffcd9bd4ecd45878dda64dec6e1e94f330cfe327f01e2fbe1aa2d56db60c",
	})
}
