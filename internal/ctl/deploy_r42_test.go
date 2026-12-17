package ctl

import (
	"strings"
	"testing"
)

func TestR42ReleaseCommands(t *testing.T) {
	workflow := fileR39(t, ".github/workflows/release.yml")
	manual := fileR39(t, "docs/deployment.md")
	const sums = `(cd release-assets && sha256sum subweb-linux-* subweb-*.tar.gz images.env > SHA256SUMS.txt)`
	const arch = `for arch in amd64 arm64; do`
	if !releaseScripts40(workflow, manual) {
		t.Fatal("release commands missing")
	}
	for _, tc := range []struct{ id, from, to string }{
		{"no-sums", sums, ""},
		{"true", sums, "true"},
		{"comment", sums, "# " + sums},
		{"algorithm", "sha256sum subweb-linux-*", "sha1sum subweb-linux-*"},
		{"archives", "subweb-*.tar.gz images.env >", "images.env >"},
		{"environment", "images.env > SHA256SUMS.txt", "> SHA256SUMS.txt"},
		{"redirect", "> SHA256SUMS.txt", ">> SHA256SUMS.txt"},
		{"rename", sums, strings.Replace(sums, "SHA256SUMS.txt", "checksums", 1)},
		{"skip-arm", arch, "for arch in amd64; do"},
		{"skip-amd", arch, "for arch in arm64; do"},
		{"wrong-arch", `GOARCH="$arch" go build`, `GOARCH=amd64 go build`},
		{"readme-alt", `s|<img .*`, `s|<other .*`},
		{"readme-link", "href=\"#文档索引\"", "href=\"#missing\""},
		{"readme-delete", `/docs\/README\.md/d`, `/docs\/README\.md/p`},
		{"archive-name", `archive="release-assets/subweb-${RELEASE_VERSION}-linux-${arch}.tar.gz"`, `archive="release-assets/single.tar.gz"`},
		{"loop-end", "          done\n          " + sums, "          " + sums + "\n          done"},
		{"extra", sums, sums + "\n          true"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			mutant := strings.Replace(workflow, tc.from, tc.to, 1)
			if mutant == workflow {
				t.Fatalf("fixture does not match %s", tc.from)
			}
			if releaseScripts40(mutant, manual) {
				t.Errorf("accepted modified release command: %s", tc.id)
			}
		})
	}
}
