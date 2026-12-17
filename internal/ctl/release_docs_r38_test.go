package ctl

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestReleaseManualsR38(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	const manuals = "docs/{architecture,configuration,deployment,operations}.md"
	if regexp.MustCompile(`\bcp\s+-[rR]\s+docs\b`).Match(b) || !strings.Contains(string(b), "cp "+manuals+" ") {
		t.Fatal("release must copy only the four public manuals")
	}
}

func TestOriginEnvIsolationR38(t *testing.T) {
	t.Setenv("APP_ORIGIN", "https://other.example:8443")
	for _, entry := range sanitizedEnv() {
		if strings.HasPrefix(entry, "APP_ORIGIN=") {
			t.Fatal("APP_ORIGIN leaked into a separate compose environment")
		}
	}
}
