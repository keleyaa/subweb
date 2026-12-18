package ctl

import (
	"strings"
	"testing"
)

func TestR43ReleaseContract(t *testing.T) {
	w, m := fileR39(t, ".github/workflows/release.yml"), fileR39(t, "docs/deployment.md")
	const assets = "files: release-assets/*"
	const paths = "files: |\n            release-assets/images.env\n            release-assets/subweb-*.tar.gz\n            release-assets/subweb-linux-*\n            release-assets/SHA256SUMS.txt"
	const cp1 = `cp compose.yaml .env.example LICENSE "$bundle_dir/"`
	const cp2 = `cp scripts/{verify-deployment.sh,verify-deployment-selftest.sh,verify-nginx-r50.sh,release-tags.sh} "$bundle_dir/scripts/"`
	const line = "\n            "
	const arch = "for arch in amd64 arm64; do"
	const checksum = "sha256sum subweb-linux-* subweb-*.tar.gz images.env"
	const digest = "IMAGE_DIGEST: ${{ steps.docker.outputs.digest }}"
	for _, tc := range []struct {
		id, from, to string
		valid        bool
	}{
		{"harden", "mkdir -p release-assets", "set -euo pipefail\n          mkdir -p release-assets", true},
		{"join-build", "go build -trimpath \\\n              -ldflags=", "go build -trimpath -ldflags=", true},
		{"meta-comment", `echo "repo=${GITHUB_REPOSITORY,,}"`, `echo "no repository" # repo=${GITHUB_REPOSITORY,,}`, false},
		{"reverse", arch, "for arch in arm64 amd64; do", true},
		{"copies", cp1 + line + cp2, cp2 + line + cp1, true},
		{"sums-order", checksum, "sha256sum images.env subweb-*.tar.gz subweb-linux-*", true},
		{"listed", assets, paths, true},
		{"digest", digest, "IMAGE_DIGEST: ${{ steps.tags.outputs.tags }}", false},
		{"version", "RELEASE_VERSION: ${{ github.ref_name }}", "RELEASE_VERSION: latest", false},
		{"repository", "IMAGE_REPOSITORY: ${{ steps.meta.outputs.repo }}", "IMAGE_REPOSITORY: other/subweb", false},
		{"missing-tag", digest, "# " + digest, false},
		{"wrong-producer", "id: docker", "id: replaced", false},
		{"publish-archives-only", assets, "files: release-assets/*.tar.gz", false},
		{"no-sums", assets, strings.TrimSuffix(paths, "\n            release-assets/SHA256SUMS.txt"), false},
		{"no-binaries", assets, strings.Replace(paths, "            release-assets/subweb-linux-*\n", "", 1), false},
		{"no-env", assets, strings.Replace(paths, "            release-assets/images.env\n", "", 1), false},
		{"no-arm", assets, strings.Replace(paths, "linux-*", "linux-amd64", 1), false},
		{"negation", assets, "files: |\n            release-assets/*\n            !release-assets/SHA256SUMS.txt", false},
		{"skip-publish", "- name: Publish GitHub Release", "- name: Publish GitHub Release\n        if: false", false},
		{"bad-order", "mkdir -p release-assets", "set +e\n          mkdir -p release-assets", false},
		{"duplicate", arch, "for arch in amd64 amd64; do", false},
		{"extra-arch", arch, "for arch in amd64 arm64 386; do", false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			altered := strings.Replace(w, tc.from, tc.to, 1)
			if altered == w {
				t.Fatalf("unmatched fixture %q", tc.from)
			}
			if releaseScripts40(altered, m) != tc.valid {
				t.Errorf("release mutation %q want valid=%v", tc.id, tc.valid)
			}
		})
	}
}
