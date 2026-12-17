package ctl

import "testing"

// This pin is for the archived R46 run, never a throughput threshold for a
// new machine. The live soak script checks its own duration and workload.
func TestR46SoakCounters(t *testing.T) {
	checkSoakEvidence45(t, "r46", soakRun44{
		samples: 27,
		peak:    348.3,
		engine:  "duration=5m0.062988929s workers=4 conversions=1268127 60000-rule-conversions=4",
		http:    "300.01s",
		digest:  "32e78aaea449fae881a446e7e5bb997db74e137278f7a5b1b52f99a605b08c75",
	})
}
