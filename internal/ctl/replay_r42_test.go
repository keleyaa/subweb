package ctl

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the offline paths even in CI without a browser, daemon or Redis.
// The isolated full gates require the explicit source-checkout commands.
func TestR42SourceGates(t *testing.T) {
	// Go's ./... wildcard skips testdata. Build the exact program the
	// migration gate uses, even if Python or Docker is unavailable.
	t.Run("redis-verify.go", func(t *testing.T) {
		cmd := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", filepath.Join(t.TempDir(), "redis-verify"), "./scripts/testdata/redis-verify.go")
		cmd.Dir = "../.."
		cmd.Env = append(os.Environ(), "GOPROXY=off", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("redis verifier: %v\n%s", err, out)
		}
	})
	manual := fileR39(t, "docs/deployment.md")
	for _, tc := range []struct {
		script, runtime, command string
		flags                    []string
	}{
		{"browser-gate.mjs", "node", "node scripts/browser-gate.mjs", nil},
		{"redis-gate.py", "python3", "python3 -I scripts/redis-gate.py", []string{"-I", "-O"}},
	} {
		t.Run(tc.script, func(t *testing.T) {
			path := filepath.Join("../..", "scripts", tc.script)
			st, err := os.Stat(path)
			if err != nil || !st.Mode().IsRegular() || st.Mode()&0111 == 0 {
				t.Fatalf("missing executable %s: %v", tc.script, err)
			}
			if !strings.Contains(manual, tc.command+" --self-test") || !strings.Contains(manual, tc.command+"\n") && !strings.Contains(manual, tc.command+" subweb:") {
				t.Error("missing source replay instructions")
			}
			runtime, err := exec.LookPath(tc.runtime)
			if err != nil {
				t.Skipf("%s not installed", tc.runtime)
			}
			for _, test := range []struct {
				arg, contains string
				rc            int
			}{
				{"--self-test", "self-test passed", 0},
				{"--help", "usage:", 0},
				{"https://example.test", "usage:", 2},
				{"--privileged", "usage:", 2},
			} {
				args := append(tc.flags, path, test.arg)
				cmd := exec.CommandContext(t.Context(), runtime, args...)
				cmd.Env = []string{"PATH=" + t.TempDir(), "DOCKER_HOST=tcp://example.test:2375"}
				out, err := cmd.CombinedOutput()
				if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != test.rc || !bytes.Contains(out, []byte(test.contains)) {
					t.Errorf("unexpected %s: %v %s", test.arg, err, out)
				}
			}
		})
	}
}
