package engine

import (
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSourceLabelContractR33(t *testing.T) {
	const base = "https://feed.example.com/sub?x=%23"
	for _, end := range []string{"#HK", "#", "#本地标签", "#100%"} {
		f := &fragmentSourceFetcher{}
		opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{base + end}, NodeListOnly: true}
		if _, err := New(f, nil).Convert(t.Context(), opts); err != nil || f.got != base {
			t.Errorf("local label %q sent to fetcher: %q, %v", end, f.got, err)
		}
		opts.NodeListOnly = false
		opts.ProviderMode = true
		if err := ValidateOptions(opts); err == nil {
			t.Errorf("provider accepted %q", end)
		}
		opts.ProviderMode = false
		opts.SourceURLs = []string{base}
		opts.ConfigURL = "https://rules.example.com/rules.ini" + end
		if err := ValidateOptions(opts); err == nil {
			t.Errorf("remote config accepted %q", end)
		}
	}
}
