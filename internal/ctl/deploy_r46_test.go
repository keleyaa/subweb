package ctl

import (
	"strings"
	"testing"
)

func TestR46ReleaseRedirect(t *testing.T) {
	const indent = "\n          "
	const tags = `bash scripts/release-tags.sh "$GITHUB_REF_NAME" "${{ steps.meta.outputs.repo }}" >> "$GITHUB_OUTPUT"`
	var edits []releaseEdit44
	for _, step := range []struct{ name, cmd string }{{"meta", metaCommand44}, {"tags", tags}} {
		left, right, ok := strings.Cut(step.cmd, " >> ")
		if !ok {
			t.Fatal("missing redirect")
		}
		for _, tc := range []struct {
			name, sep string
			accept    bool
		}{
			{"continued", "\\" + indent + ">> ", true},
			{"compact", ">>", true},
			{"split-append", ">\\" + indent + ">", true},
			{"compact-target", " >>", true},
			{"overwrite", ">", false},
			{"separate", "> >", false},
			{"literal", `'>>'`, false},
			{"escaped", `\>>`, false},
			{"joined-word", "\\" + indent + "suffix>>", false},
			{"extra-fd", " 2>>", false},
			{"extra-command", "&& echo extra >>", false},
			{"extra-pipeline", "|echo extra>>", false},
			{"redirect-both", "&>>", false},
			{"extra-comment", "\\" + indent + "# >> ", false},
		} {
			edits = append(edits, releaseEdit44{step.name + "-" + tc.name, "run: " + step.cmd, "run: |" + indent + left + tc.sep + right, tc.accept})
		}
	}
	edits = append(edits,
		releaseEdit44{"pipe", `"$archive" | grep -Fx './LICENSE'`, `"$archive"|grep -Fx './LICENSE'`, true},
		releaseEdit44{"pipe-stderr", `"$archive" | grep -Fx './LICENSE'`, `"$archive"|&grep -Fx './LICENSE'`, false},
		releaseEdit44{"and", "release-assets && sha256sum", "release-assets&&sha256sum", true},
		releaseEdit44{"or", "release-assets && sha256sum", "release-assets||sha256sum", false},
		releaseEdit44{"checksum", "images.env > SHA256SUMS.txt", "images.env>SHA256SUMS.txt", true},
	)
	runEdits44(t, edits)
}

func TestR46ReleaseBoundaries(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"cmd<input", "cmd < input", true},
		{"cmd 2>>file", "cmd 2 >> file", false},
		{"cmd {fd}>file", "cmd {fd} > file", false},
		{`cmd "2">file`, "cmd 2 > file", true},
		{`cmd "a|b"`, `cmd "a | b"`, false},
		{`cmd a\>b`, `cmd a\ > b`, false},
		{"cmd a&&b", "cmd a & & b", false},
		{"cmd a||b", "cmd a | | b", false},
	} {
		if (releaseLine44(tc.a) == releaseLine44(tc.b)) != tc.same {
			t.Errorf("normalization of %q and %q, want equal=%t", tc.a, tc.b, tc.same)
		}
	}
}
