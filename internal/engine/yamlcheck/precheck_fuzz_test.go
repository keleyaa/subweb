package yamlcheck

import (
	"bytes"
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
		"# [a,b,c,d]\na: \"escaped\\\"quote\"\n",
	} {
		f.Add(seed)
	}
	for _, separator := range []string{"\r", "\u0085", "\u2028", "\u2029", "\r\n"} {
		f.Add(strings.ReplaceAll("a: |\n  text\n\uFEFF# k: "+flow+"\n", "\n", separator))
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			return
		}
		limits := PrecheckLimits{Collections: 4, Commas: 2, Entries: 4, Mappings: 4, Lines: 12, Depth: 8}
		if Precheck(t.Context(), []byte(input), limits) != nil {
			return
		}
		var root yaml.Node
		if err := yaml.NewDecoder(bytes.NewBufferString(input)).Decode(&root); err != nil {
			return
		}
		const nodeAllowance = 16
		limit := limits.Collections + limits.Commas + limits.Entries + limits.Mappings + nodeAllowance
		pending := []*yaml.Node{&root}
		count := 0
		for len(pending) > 0 {
			node := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			count++
			if count > limit {
				t.Fatalf("precheck accepted YAML with more than %d AST nodes", limit)
			}
			pending = append(pending, node.Content...)
		}
	})
}
