package ctl

import (
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestR40UnitPathArguments(t *testing.T) {
	const usage = "usage: verify-deployment.sh [--check-unit-paths DIR | --check-listener]"
	for _, args := range [][]string{{}, {"deploy/systemd"}, {"deploy/systemd", "extra"}, {"deploy/systemd", "extra", "more"}} {
		cmd := exec.CommandContext(t.Context(), "bash", append([]string{"../../scripts/verify-deployment.sh", "--check-unit-paths"}, args...)...)
		out, err := cmd.CombinedOutput()
		if len(args) == 1 {
			if err != nil || len(out) != 0 {
				t.Errorf("valid arguments: %v %s", err, out)
			}
		} else if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 2 || strings.TrimSpace(string(out)) != usage {
			t.Errorf("args=%q: want exit 2 and usage, got %v %q", args, err, out)
		}
	}
}

// Match the release commands to the inventory in installation step 1.
// TestR39ReleaseBundleVerification also executes the packaging block.
var releaseInventory = []string{
	"subweb", "compose.yaml", ".env.example", "LICENSE", "README.md",
	"docs/architecture.md", "docs/configuration.md", "docs/deployment.md", "docs/operations.md",
	"deploy/images.env", "deploy/nginx", "deploy/systemd",
	"scripts/verify-deployment.sh", "scripts/verify-deployment-selftest.sh", "scripts/verify-nginx-r50.sh", "scripts/release-tags.sh",
}

func releaseScripts40(workflow, manual string) bool {
	if !releaseWorkflow43(workflow) {
		return false
	}
	inventory, rest, ok := strings.Cut(manual, "\n2. ")
	if !ok {
		return false
	}
	_, inventory, ok = strings.Cut(inventory, "压缩包顶层包含")
	if !ok {
		return false
	}
	inventory, _, ok = strings.Cut(inventory, "将命令中的版本")
	if !ok {
		return false
	}
	steps, _, ok := strings.Cut(rest, "\n5. ")
	if !ok {
		return false
	}
	_, step4, ok := strings.Cut(steps, "\n4. ")
	if !ok || !strings.Contains(step4, "bash scripts/verify-deployment.sh") || !strings.Contains(step4, "`bash scripts/verify-deployment-selftest.sh`") || !strings.Contains(step4, "`bash scripts/verify-deployment-selftest.sh --static`") || !strings.Contains(step4, "systemd-analyze") {
		return false
	}
	var listed []string
	for _, match := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(inventory, -1) {
		listed = append(listed, match[1])
	}
	files := slices.Clone(releaseInventory)
	slices.Sort(files)
	slices.Sort(listed)
	return slices.Equal(files, listed)
}

func TestR40ReleaseInventory(t *testing.T) {
	w := fileR39(t, ".github/workflows/release.yml")
	m := fileR39(t, "docs/deployment.md")
	if !releaseScripts40(w, m) {
		t.Error("release script inventory or selftest instructions missing")
	}
	for _, mutant := range []string{strings.Replace(w, "release-tags.sh}", "release-tags.sh,extra.sh}", 1), strings.Replace(w, ",release-tags.sh}", "}", 1), w + "\ncp scripts/extra.sh \"$bundle_dir/scripts/\""} {
		if releaseScripts40(mutant, m) {
			t.Error("undocumented change in package scripts went undetected")
		}
	}
	for _, missing := range []string{"`README.md`", "`scripts/release-tags.sh`", "bash scripts/verify-deployment-selftest.sh"} {
		if releaseScripts40(w, strings.Replace(m, missing, "", 1)) {
			t.Errorf("manual missing %s passed", missing)
		}
	}
}
