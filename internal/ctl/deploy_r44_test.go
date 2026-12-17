package ctl

import (
	"regexp"
	"strings"
	"testing"
)

type releaseEdit44 struct {
	name, from, to string
	accept         bool
}

func runEdits44(t *testing.T, edits []releaseEdit44) {
	t.Helper()
	w, m := fileR39(t, ".github/workflows/release.yml"), fileR39(t, "docs/deployment.md")
	if !releaseScripts40(w, m) {
		t.Fatal("release baseline rejected")
	}
	for _, edit := range edits {
		t.Run(edit.name, func(t *testing.T) {
			changed := strings.Replace(w, edit.from, edit.to, 1)
			if w == changed || strings.Count(w, edit.from) != 1 {
				t.Fatalf("ambiguous fixture: %s", edit.from)
			}
			if releaseScripts40(changed, m) != edit.accept {
				t.Errorf("workflow accepted=%v, want %v", !edit.accept, edit.accept)
			}
		})
	}
}

func TestR44ReleaseProducers(t *testing.T) {
	const platforms = "platforms: linux/amd64,linux/arm64"
	const args = "build-args: VERSION=${{ github.ref_name }}"
	const tags = "tags: ${{ steps.tags.outputs.tags }}"
	const runner = "runs-on: ubuntu-latest"
	const classify = `bash scripts/release-tags.sh "$GITHUB_REF_NAME" "${{ steps.meta.outputs.repo }}" >> "$GITHUB_OUTPUT"`
	edits := []releaseEdit44{
		{"arm-missing", platforms, "platforms: linux/amd64", false},
		{"platform-extra", platforms, platforms + ",linux/386", false},
		{"platform-duplicate", platforms, platforms + ",linux/amd64", false},
		{"platform-reversed", platforms, "platforms: linux/arm64, linux/amd64", true},
		{"platform-lines", platforms, "platforms: |\n            linux/arm64\n            linux/amd64", true},
		{"version", args, "build-args: VERSION=latest", false},
		{"duplicate-version", args, "build-args: |\n            VERSION=${{ github.ref_name }}\n            VERSION=latest", false},
		{"fixed-tag", tags, "tags: fixed", false},
		{"producer-missing", "id: tags", "id: unrelated", false},
		{"tag-script", classify, "echo tags=latest", false},
		{"tag-disabled", "id: tags", "id: tags\n        if: false", false},
		{"publish-prerelease", "prerelease: ${{ steps.tags.outputs.prerelease }}", "prerelease: false", false},
		{"job-disabled", runner, runner + "\n    if: false", false},
		{"job-continue", runner, runner + "\n    continue-on-error: true", false},
		{"job-defaults", runner, runner + "\n    defaults:\n      run:\n        shell: sh", false},
		{"env-inherited", "jobs:\n  release:", "env:\n  VERSION: x\njobs:\n  release:", false},
		{"build-context", "context: .", "context: other", false},
		{"dockerfile", "context: .", "context: .\n          file: other", false},
		{"publish-tag", "generate_release_notes: true", "generate_release_notes: true\n          tag_name: other", false},
		{"pack-env", "shell: bash\n        env:", "shell: bash\n        env:\n          GOFLAGS: other", false},
		{"pack-working-directory", "shell: bash", "shell: bash\n        working-directory: other", false},
	}
	w := fileR39(t, ".github/workflows/release.yml")
	for _, action := range []string{"docker/build-push-action", "softprops/action-gh-release"} {
		curr := regexp.MustCompile(regexp.QuoteMeta(action) + `@[a-f0-9]{40}`).FindString(w)
		for _, ref := range []string{"main", "v6", strings.Repeat("0", 39), strings.Repeat("x", 40), strings.Repeat("0", 41)} {
			edits = append(edits, releaseEdit44{action + "-" + ref, curr, action + "@" + ref, false})
		}
	}
	for _, pair := range [][2]string{{"Normalize lowercase", "Classify release"}, {"Classify release", "Build and push"}, {"Normalize lowercase", "Build and push"}, {"Build and push", "Build cross-platform"}, {"Build cross-platform", "Publish GitHub"}} {
		i, j := strings.Index(w, "      - name: "+pair[0]), strings.Index(w, "      - name: "+pair[1])
		if i < 0 || j <= i {
			t.Fatal("missing ordered producer")
		}
		end := len(w)
		if k := strings.Index(w[j+1:], "      - name: "); k >= 0 {
			end = j + 1 + k
		}
		edits = append(edits, releaseEdit44{pair[1] + "-before-" + pair[0], w[i:end], w[j:end] + "\n" + w[i:j], false})
	}
	runEdits44(t, edits)
}

const metaCommand44 = `echo "repo=${GITHUB_REPOSITORY,,}" >> "$GITHUB_OUTPUT"`

func TestR44ReleaseMeta(t *testing.T) {
	const indent = "\n          "
	const extra = "echo unexpected"
	const original = "run: " + metaCommand44
	for _, tc := range []struct {
		name, cmd string
		ok        bool
	}{
		{"comments", "# output" + indent + indent + metaCommand44 + indent + "# end", true},
		{"commented", "# " + metaCommand44, false},
		{"comment-decoy", "# " + metaCommand44 + indent + extra, false},
		{"before", extra + indent + metaCommand44, false},
		{"after", metaCommand44 + indent + extra, false},
		{"inline", metaCommand44 + " && " + extra, false},
		{"duplicated", metaCommand44 + indent + metaCommand44, false},
		{"literal", strings.Replace(metaCommand44, `"repo=${GITHUB_REPOSITORY,,}"`, `'repo=${GITHUB_REPOSITORY,,}'`, 1), false},
		{"truncated", strings.Replace(metaCommand44, ">>", ">", 1), false},
	} {
		runEdits44(t, []releaseEdit44{{"meta-" + tc.name, original, "run: |" + indent + tc.cmd, tc.ok}})
	}
}

func TestR44ReleaseSpelling(t *testing.T) {
	const loop = "for arch in amd64 arm64; do"
	const mkdir = "mkdir -p release-assets"
	const digest = "IMAGE_DIGEST: ${{ steps.docker.outputs.digest }}"
	const cp = `cp compose.yaml .env.example LICENSE "$bundle_dir/"`
	const image = "build-args: VERSION=${{ github.ref_name }}"
	const runTags = `"$GITHUB_REF_NAME" "${{ steps.meta.outputs.repo }}"`
	const grep = `grep -Fx './LICENSE'`
	const output = "images.env > SHA256SUMS.txt)"
	const braces = `cp docs/{architecture,configuration,deployment,operations}.md`
	runEdits44(t, []releaseEdit44{
		{"quoted-arch", loop, `for arch in "amd64" "arm64"; do`, true},
		{"shell-spacing", loop, "for  arch \t in  'arm64'   amd64  ;   do", true},
		{"quoted-mkdir", mkdir, `mkdir   "-p"  'release-assets'`, true},
		{"quoted-dir", mkdir, `mkdir -p "release-assets"`, true},
		{"copy", cp, `cp  'compose.yaml' ".env.example"  'LICENSE' "$bundle_dir/"`, true},
		{"fixed-literal", grep, "grep  -Fx   ./LICENSE", true},
		{"quoted-output", output, `"images.env"   >   'SHA256SUMS.txt')`, true},
		{"meta-spacing", metaCommand44, strings.Replace(metaCommand44, " >> ", "   >>  ", 1), true},
		{"compact", digest, "IMAGE_DIGEST: ${{steps.docker.outputs.digest}}", true},
		{"spaces", digest, "IMAGE_DIGEST: ${{    steps.docker.outputs.digest  }}", true},
		{"build-compact", image, "build-args: VERSION=${{github.ref_name}}", true},
		{"tag-script", runTags, `"$GITHUB_REF_NAME"   "${{steps.meta.outputs.repo}}"`, true},
		{"two-in-one", loop, `for arch in "amd64 arm64"; do`, false},
		{"keyword", loop, `"for" arch in amd64 arm64; do`, false},
		{"literal-company", digest, "IMAGE_DIGEST: ${{steps.docker.outputs.di gest}}", false},
		{"literal-arg", cp, `cp compose.yaml .env.example LICENSE '$bundle_dir/'`, false},
		{"quoted-braces", braces, `cp "docs/{architecture,configuration,deployment,operations}.md"`, false},
		{"unquoted-var", cp, `cp compose.yaml .env.example LICENSE $bundle_dir/`, false},
		{"glob", "sha256sum subweb-linux-*", `sha256sum 'subweb-linux-*'`, false},
		{"extra-cmd", mkdir, mkdir + "; echo extra", false},
		{"comment-backslash", mkdir, "# comment\\\n          echo extra\n          " + mkdir, false},
		{"continuation-word", mkdir, "mkdir -p rele\\\n            ase-assets", false},
		{"continuation-separator", mkdir, "mkdir -p\\\n            release-assets", true},
		{"broken-quote", mkdir, `mkdir -p "release-assets`, false},
		{"nbsp", loop, "for arch in amd64\u00a0arm64; do", false},
		{"literal-redirect", output, "images.env '>' SHA256SUMS.txt)", false},
	})
}
