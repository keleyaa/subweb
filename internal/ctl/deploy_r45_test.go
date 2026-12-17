package ctl

import (
	"regexp"
	"strings"
	"testing"
)

func TestR45ReleaseAllowlist(t *testing.T) {
	const verify = "Verify frontend and Go tests"
	const prefix = "      - name: Normalize lowercase GHCR repository name"
	const smoke = "      - name: Verify the native container before publishing"
	const login = "      - name: Log in to GHCR"
	const files = "files: release-assets/*"
	const grants = "permissions:\n  contents: write\n  packages: write"
	w := fileR39(t, ".github/workflows/release.yml")
	start, end := strings.Index(w, smoke), strings.Index(w, login)
	if start < 0 || end <= start {
		t.Fatal("missing container check")
	}
	edits := []releaseEdit44{
		{"extra-step", prefix, "      - name: Unexpected\n        run: echo unexpected\n\n" + prefix, false},
		{"extra-action", files, files + "\n      - uses: example/action@main", false},
		{"extra-job", "jobs:", "jobs:\n  other:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo unexpected", false},
		{"missing-smoke", w[start:end], "", false},
		{"write-all", grants, "permissions: write-all", false},
		{"extra-permission", grants, grants + "\n  actions: write", false},
		{"job-permission", "runs-on: ubuntu-latest", "runs-on: ubuntu-latest\n    permissions: write-all", false},
		{"other-tags", `"v*.*.*"`, `"v*"`, false},
		{"other-trigger", "on:\n  push:", "on:\n  workflow_dispatch:\n  push:", false},
		{"other-filter", "    tags:\n", "    branches: [main]\n    tags:\n", false},
		{"second-document", files, files + "\n---\nname: Other", false},
		{"unknown-key", "name: Release", "name: Release\nrun-name: other", false},
		{"check-name", verify, "Different tests", false},
		{"check-env", verify, verify + "\n        env:\n          OPTION: other", false},
		{"check-shell", verify, verify + "\n        shell: sh", false},
		{"check-id", verify, verify + "\n        id: extra", false},
		{"checkout-with", " # v4\n\n      - uses: actions/setup-node", "\n        with:\n          fetch-depth: 0\n\n      - uses: actions/setup-node", false},
		{"node-version", `node-version: "24"`, `node-version: "22"`, false},
		{"go-file", "go-version-file: go.mod", "go-version-file: other.mod", false},
		{"login-host", "registry: ghcr.io", "registry: example.invalid", false},
		{"login-field", "registry: ghcr.io", "registry: ghcr.io\n          extra: true", false},
		{"smoke-arch", "--platform linux/amd64", "--platform linux/arm64", false},
		{"permissions-order", grants, "permissions: {packages: write, contents: write}", true},
	}
	for _, line := range []string{"npm ci", "node scripts/browser-gate.mjs --self-test", "bash scripts/verify-deployment-selftest.sh", "bash scripts/smoke-container.sh subweb:release-smoke"} {
		edits = append(edits, releaseEdit44{"extra-" + line, line, line + "\n          echo unexpected", false})
	}
	refs := regexp.MustCompile(`uses: ([a-z0-9/-]+)@[a-f0-9]{40}`).FindAllStringSubmatch(w, -1)
	if len(refs) != 7 {
		t.Fatalf("missing pinned action: %d", len(refs))
	}
	for _, m := range refs {
		for _, ref := range []string{"main", strings.Repeat("1", 40)} {
			edits = append(edits, releaseEdit44{m[1] + "-" + ref, m[0], "uses: " + m[1] + "@" + ref, false})
		}
	}
	runEdits44(t, edits)
}

func TestR45ReleaseContinuation(t *testing.T) {
	const indent = "\n          "
	const tags = `bash scripts/release-tags.sh "$GITHUB_REF_NAME" "${{ steps.meta.outputs.repo }}" >> "$GITHUB_OUTPUT"`
	var edits []releaseEdit44
	for _, step := range []struct{ name, command string }{{"meta", metaCommand44}, {"tags", tags}} {
		left, right, ok := strings.Cut(step.command, " >> ")
		if !ok {
			t.Fatal("missing redirect")
		}
		continued := left + " \\" + indent + ">> " + right
		for _, tc := range []struct {
			name, text string
			accept     bool
		}{
			{"redirect", continued, true},
			{"indent", left + "\\" + indent + "  >> " + right, true},
			{"two-joins", left + " \\" + indent + ">> \\" + indent + "  " + right, true},
			{"ordinary-comment", "# output" + indent + continued + indent + "# done", true},
			{"comment-backslash", "# output \\" + indent + step.command, false},
			{"continued-comment", left + " \\" + indent + "# output" + indent + ">> " + right, false},
			{"dangling", step.command + " \\", false},
			{"dangling-line", step.command + indent + "\\", false},
			{"double-slash", left + " \\\\" + indent + ">> " + right, false},
			{"extra", continued + indent + "echo unexpected", false},
			{"trailing-extra", continued + " \\" + indent + "&& echo unexpected", false},
			{"adjacent-redirect", left + "\\" + indent + ">> " + right, true},
			{"different-word", left + "\\" + indent + "suffix>> " + right, false},
			{"extra-option", "set -euo pipefail" + indent + continued, false},
		} {
			edits = append(edits, releaseEdit44{step.name + "-" + tc.name, "run: " + step.command, "run: |" + indent + tc.text, tc.accept})
		}
	}
	edits = append(edits,
		releaseEdit44{"tags-literal", "run: " + tags, "run: |" + indent + strings.Replace(tags, "scripts/release-tags.sh", "'scripts/rel\\"+indent+"ease-tags.sh'", 1), false},
		releaseEdit44{"tags-expression", "run: " + tags, "run: |" + indent + strings.Replace(tags, "steps.meta", "steps.\\"+indent+"meta", 1), false},
		releaseEdit44{"pack-comment", "mkdir -p release-assets", "# output \\" + indent + "mkdir -p release-assets", false})
	runEdits44(t, edits)
}
