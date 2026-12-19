package yamlcheck

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func FuzzPrecheckVsYAML(f *testing.F) {
	flow := "{" + strings.Repeat("a,", 32) + "a}"
	for _, seed := range []string{
		"a: |1\n\uFEFF k: " + flow + "\n",
		"a: |\n\uFEFF k: " + flow + "\n",
		"a: 1\n\uFEFF# k: " + flow + "\n",
		"a: 1\n\uFEFF  k: " + flow + "\n",
		"a:\n  |\n \"\nproxies: {a,a,a,a,a,a,a,a}\n",
		"a: 'don''t\n  {count, this}'\nb: []\n",
		"a: &a {key: value}\nb: *a\n",
		"a: |\n  \uFEFF# {a,b,c,d,e,f}\nb: []\n",
		"\uFEFFproxies: [{name: test}]\n",
		"\uFEFF\uFEFF" + flow + "\n",
		"\uFEFF\uFEFF\uFEFF" + flow + "\n",
		"\uFEFF\uFEFF[red, green, blue, yellow]\n",
		"\uFEFF\uFEFF\uFEFF[red, green, blue, yellow]\n",
		"\uFEFF\uFEFF- {name: test}\n",
		"\uFEFF\uFEFF# comment\n",
		"\uFEFF\uFEFFk: {name: test}\n",
		"# [a,b,c,d]\na: \"escaped\\\"quote\"\n",
	} {
		f.Add(seed)
	}
	for _, separator := range []string{"\r", "\u0085", "\u2028", "\u2029", "\r\n"} {
		f.Add(strings.ReplaceAll("a: |\n  text\n\uFEFF# k: "+flow+"\n", "\n", separator))
		f.Add("\uFEFF\uFEFF" + flow + separator)
		f.Add("\uFEFF\uFEFF[red, green," + separator + "blue, yellow]" + separator)
	}
	for _, separator := range []string{"\n", "\r", "\u0085", "\u2028", "\u2029", "\r\n"} {
		for _, prefix := range []string{"a", "0", "#", "|", "-", ";"} {
			f.Add("\uFEFF\uFEFF" + separator + prefix + flow + "\n")
		}
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			return
		}
		limits := PrecheckLimits{Collections: 4, Commas: 2, Entries: 4, Mappings: 4, Lines: 12, Depth: 8}
		data := []byte(input)
		precheck := Precheck(t.Context(), data, limits)
		if strings.HasPrefix(input, "\uFEFF\uFEFF") {
			// Check small over-budget flow values even when the AST node
			// count would fit the allowance for uncounted YAML syntax.
			stripped := strings.TrimLeft(input, "\uFEFF")
			if want := Precheck(t.Context(), []byte(stripped), limits); precheck != want {
				t.Fatalf("stream BOMs changed the precheck result: got %v, want %v", precheck, want)
			}
		}
		if precheck != nil {
			return
		}
		const nodeAllowance = 16
		limit := limits.Collections + limits.Commas + limits.Entries + limits.Mappings + nodeAllowance
		decoder := yaml.NewDecoder(bytes.NewReader(TrimStreamBOMs(data)))
		count := 0
		for {
			var root yaml.Node
			if err := decoder.Decode(&root); err == io.EOF {
				return
			} else if err != nil {
				return
			}
			pending := []*yaml.Node{&root}
			for len(pending) > 0 {
				node := pending[len(pending)-1]
				pending = pending[:len(pending)-1]
				count++
				if count > limit {
					t.Fatalf("precheck accepted YAML with more than %d AST nodes", limit)
				}
				pending = append(pending, node.Content...)
			}
		}
	})
}
