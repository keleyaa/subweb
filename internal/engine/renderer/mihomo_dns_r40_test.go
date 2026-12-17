package renderer

import (
	"maps"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR40MixedPolicyKeepsUsableSets(t *testing.T) {
	original := map[string]any{
		"geosite:one,two":                   "geo",
		"rule-set:one,two":                  "sets",
		"+.a,rule-set:one,rule-set:two,+.b": "mixed",
		"+.b,rule-set:":                     "empty",
		"+.c,rule-set:two":                  "overlap",
		"+.c":                               "specific",
	}
	want := map[string]any{"geosite:one,two": "geo", "rule-set:one": "sets", "+.a,rule-set:one,+.b": "mixed", "+.b": "empty", "+.c": "specific"}
	const key = "nameserver-policy"
	d := ir.SemanticDNS{RawMihomoDNS: map[string]any{key: original}}
	meta := ir.SourceMeta{}
	if err := filterDNSRuleSets(&d, map[string]bool{"one": true}, false, &meta); err != nil {
		t.Fatal(err)
	}
	if got := d.RawMihomoDNS[key].(map[string]any); !maps.Equal(got, want) || !meta.DNSRuleSetDropped || len(original) != 6 || original["+.c,rule-set:two"] != "overlap" {
		t.Fatalf("cleaned=%v original=%v", got, original)
	}
}
