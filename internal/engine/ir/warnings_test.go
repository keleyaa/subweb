package ir

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWarningIdentityAndBudget(t *testing.T) {
	var m SourceMeta
	prefix := strings.Repeat("名", 500)
	m.AddWarning(prefix + "甲")
	m.AddWarning(prefix + "乙")
	m.AddWarning(prefix + "甲")
	m.FinalizeWarnings()
	if len(m.Warnings) != 2 || !strings.HasSuffix(m.Warnings[0], "（共 2 次）") {
		t.Errorf("expected two distinct warnings with the first repeated twice")
	}
	for _, s := range m.Warnings {
		if !utf8.ValidString(s) || len(s) > 1024 {
			t.Errorf("invalid display length %d", len(s))
		}
	}
}

func TestMergeUnpublishedWarnings(t *testing.T) {
	var src, dst SourceMeta
	src.AddWarning("甲")
	dst.MergeWarnings(src, 1)
	dst.FinalizeWarnings()
	if !slices.Equal(dst.Warnings, []string{"甲"}) {
		t.Fatalf("unpublished warning lost: %v", dst.Warnings)
	}
	dst.Warnings = append(dst.Warnings, "甲", "乙")
	dst.FinalizeWarnings()
	dst.FinalizeWarnings()
	if !slices.Equal(dst.Warnings, []string{"甲（共 2 次）", "乙"}) {
		t.Errorf("repeated finalization: %v", dst.Warnings)
	}
}

func TestOmittedWarningCounts(t *testing.T) {
	var dst SourceMeta
	for source := 1; source <= 2; source++ {
		var m SourceMeta
		for i := 0; i < 130; i++ {
			m.AddWarning(fmt.Sprint(i))
		}
		m.FinalizeWarnings()
		dst.MergeWarnings(m, source)
	}
	dst.FinalizeWarnings()
	if len(dst.Warnings) != 101 || dst.Warnings[100] != "另有 30 种告警已省略（共 60 次，来源 1、2）" {
		t.Errorf("incorrect omission summary: %s", dst.Warnings[len(dst.Warnings)-1])
	}
}

func TestMergedWarningConservation(t *testing.T) {
	rng := rand.New(rand.NewPCG(25, 26))
	for round := 0; round < 20; round++ {
		var m SourceMeta
		total := 0
		kinds := map[string]bool{}
		for i := 1; i <= 5; i++ {
			var src SourceMeta
			for j := 0; j < 250; j++ {
				s := fmt.Sprintf("告警%d", rng.IntN(220))
				src.AddWarning(s)
				kinds[s] = true
				total++
			}
			if i%2 == 0 {
				src.FinalizeWarnings()
			}
			m.MergeWarnings(src, i)
		}
		m.FinalizeWarnings()
		if len(m.Warnings) != 101 {
			t.Fatalf("got %d entries", len(m.Warnings))
		}
		got := 0
		for _, s := range m.Warnings[:100] {
			n := 1
			if _, suffix, ok := strings.Cut(s, "（共 "); ok {
				if _, err := fmt.Sscanf(suffix, "%d 次）", &n); err != nil {
					t.Fatal(err)
				}
			}
			got += n
		}
		var hidden, occurrences int
		if _, err := fmt.Sscanf(m.Warnings[100], "另有 %d 种告警已省略（共 %d 次", &hidden, &occurrences); err != nil || hidden+100 != len(kinds) || got+occurrences != total {
			t.Fatalf("got %d/%d of %d/%d: %s", got, hidden, total, len(kinds), m.Warnings[100])
		}
	}
}

func TestWarningOverflowStillCountsAndReservesEngineDiagnostics(t *testing.T) {
	var src, dst SourceMeta
	for i := 0; i < maxWarningKinds+200; i++ {
		src.AddWarning(fmt.Sprint(i))
	}
	src.FinalizeWarnings()
	dst.MergeWarnings(src, 1)
	dst.AddEngineWarning("诊断")
	dst.AddEngineWarning("诊断")
	dst.FinalizeWarnings()
	want := fmt.Sprintf("另有至少 %d 种告警已省略（共 %d 次，来源 1）", maxWarningKinds-99, maxWarningKinds+200-99)
	if len(dst.Warnings) != 101 || dst.Warnings[99] != "诊断（共 2 次）" || dst.Warnings[100] != want || len(dst.warningLog.entries) > maxWarningKinds+maxWarnings {
		t.Errorf("omission accounting or priority lost: %s", dst.Warnings[len(dst.Warnings)-1])
	}
}
