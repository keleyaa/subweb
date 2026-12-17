package ctl

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Bind the executable and documented pull to the same complete digest.
// A prefix, a comment or an additional pull cannot supply the pin.
func redisPin44(script, checklist string) bool {
	pins := regexp.MustCompile(`(?m)^REDIS = "(redis:7-bookworm@sha256:[0-9a-f]{64})"$`).FindAllStringSubmatch(script, -1)
	if len(pins) != 1 || strings.Count(script, "\nREDIS = ") != 1 {
		return false
	}
	found := false
	for line := range strings.SplitSeq(checklist, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "docker pull redis:") {
			if found || line != "docker pull "+pins[0][1] {
				return false
			}
			found = true
		}
	}
	return found
}

// Each archived run has its own observations. Fresh runs can have
// different throughput and are evaluated by the original soak scripts.
type soakRun44 struct {
	samples int
	peak    float64
	engine  string
	http    string
	digest  string
}

var soak43 = soakRun44{27, 340.2, "duration=5m0.059354429s workers=4 conversions=1568927 60000-rule-conversions=4", "300.01s",
	"376cc9a61e14f5bf14d113702784abc6bb716b423a2389edbbe27a8598fa523a"}
var soak44 = soakRun44{27, 290.3, "duration=5m0.069554929s workers=4 conversions=1294597 60000-rule-conversions=4", "300.01s",
	"b584b64ea23410288c0e2cd67d68dba12360be43ebf8a81655df5f926b0198ab"}

// Recompute sample count and peak from Docker stats and the HTTP totals
// from the recorded workload. Keep the exact engine counters per run.
func (run soakRun44) matches(record, http string) bool {
	samples := regexp.MustCompile(`(?m)^([0-9]+(?:\.[0-9]+)?)MiB / 1GiB \| [0-9.]+% \| [1-9][0-9]*$`).FindAllStringSubmatch(record, -1)
	peak := 0.0
	for _, sample := range samples {
		value, err := strconv.ParseFloat(sample[1], 64)
		if err != nil || value <= 0 {
			return false
		}
		peak = max(peak, value)
	}
	summary := fmt.Sprintf("共 %d 个样本，内存采样最大值 %.1f MiB", len(samples), peak)
	if len(samples) != run.samples || peak != run.peak || strings.Count(record, summary) != 1 || strings.Count(record, "MiB /") != len(samples) {
		return false
	}

	// For this completed record, 300 s / 0.5 s per tick yielded one
	// inspection and three conversions per tick across four workers.
	const workers, seconds, interval = 4, 300, 0.5
	statements := map[string]int{}
	for line := range strings.SplitSeq(http, "\n") {
		statements[strings.TrimSpace(line)]++
	}
	for _, line := range []string{
		fmt.Sprintf("WORKERS = %d", workers),
		fmt.Sprintf("DURATION = %d", seconds),
		fmt.Sprintf("tick += %.1f", interval),
		fmt.Sprintf("inspect = (sum(counts) + index) %% %d == %d", workers, workers-1),
	} {
		if statements[line] != 1 {
			return false
		}
	}
	const ticks = int(seconds / interval)
	for _, line := range []string{
		"    soak_r39_test.go:84: " + run.engine,
		"exit and OOMKilled 0 false",
		"exit OOMKilled restarts 0 false 0",
		fmt.Sprintf("HTTP PASS duration=%s workers=%d conversions=%d inspections=%d errors=0", run.http, workers, ticks*(workers-1), ticks),
	} {
		if strings.Count(record, "\n"+line+"\n") != 1 {
			return false
		}
	}
	// Also pin every archived byte, including non-peak memory, CPU, PID,
	// image identity and platform. Never reuse this digest for a new run.
	return strings.Count(record, " conversions=") == 2 && strings.Count(record, "HTTP PASS") == 1 &&
		fmt.Sprintf("%x", sha256.Sum256([]byte(record))) == run.digest
}

func TestR44SoakCounters(t *testing.T) {
	record := fileR39(t, "docs/verification/r44-soak.txt")
	http := fileR39(t, "scripts/http-gate.py")
	if !soak44.matches(record, http) {
		t.Fatal("R44 raw counters or workload do not match the record")
	}
	for _, part := range []string{"1294597", "60000-rule-conversions=4", "290.3 MiB", "共 27", "inspections=600", "conversions=1800"} {
		if soak44.matches(strings.Replace(record, part, "changed", 1), http) {
			t.Errorf("changed R44 counter accepted: %s", part)
		}
	}
}

func TestR44ReplayEvidence(t *testing.T) {
	script := fileR39(t, "scripts/redis-gate.py")
	doc := fileR39(t, "docs/deployment.md")
	soak := fileR39(t, "docs/verification/r43-soak.txt")
	http := fileR39(t, "scripts/http-gate.py")
	if !redisPin44(script, doc) || !soak43.matches(soak, http) {
		t.Fatal("invalid baseline evidence")
	}
	const prefix = "redis:7-bookworm@sha256:"
	for _, changed := range []string{prefix + strings.Repeat("f", 64), prefix, prefix + strings.Repeat("0", 65)} {
		mutant := regexp.MustCompile(prefix+`[a-f0-9]{64}`).ReplaceAllString(doc, changed)
		if mutant == doc || redisPin44(script, mutant) {
			t.Errorf("accepted wrong Redis pin %s", changed)
		}
	}
	for _, tc := range []struct{ old, new string }{
		{"共 27", "共 26"}, {"340.2 MiB", "341.2 MiB"}, {"340.2MiB", "341.2MiB"}, {"54.49MiB / 1GiB | 98.77% | 8\n", ""},
		{"1568927", "1568928"}, {"60000-rule-conversions=4", "60000-rule-conversions=3"}, {"conversions=1800", "conversions=1801"},
		{"inspections=600", "inspections=601"}, {"errors=0", "errors=1"}, {"exit and OOMKilled 0 false", "exit and OOMKilled 137 true"},
	} {
		mutant := strings.Replace(soak, tc.old, tc.new, 1)
		if mutant == soak || soak43.matches(mutant, http) {
			t.Errorf("accepted changed observation %q", tc.old)
		}
	}
	for _, part := range []string{"tick += 0.5", "DURATION = 300", "WORKERS = 4", "index) % 4 == 3"} {
		if soak43.matches(soak, strings.Replace(http, part, "changed", 1)) {
			t.Errorf("accepted changed HTTP workload %q", part)
		}
	}
}
