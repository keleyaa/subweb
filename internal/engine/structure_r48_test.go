package engine

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR48StructureErrors(t *testing.T) {
	items := strings.Repeat("{},", 150_000) + "{}"
	for _, source := range []string{
		`{"private.example":[` + items + `],"outbounds":[]}`,
		"proxies: [" + items + "] # private.example",
	} {
		e := dnsFixtureEngine(source)
		for _, status := range []int{http.StatusBadGateway, http.StatusBadRequest} {
			opts := dnsOptions(ir.TargetClash)
			if status == http.StatusBadRequest {
				opts.SourceURLs = []string{source}
			}
			for _, run := range []func() (Output, error){
				func() (Output, error) { return e.Convert(t.Context(), opts) },
				func() (Output, error) { return e.Inspect(t.Context(), opts) },
			} {
				out, err := run()
				var ce Error
				if !errors.As(err, &ce) || ce.Status != status || ce.Code != "parse_failed" || len(out.Body) != 0 ||
					len(ce.Detail) > 128 || strings.Contains(ce.Detail, "private.example") {
					t.Errorf("want safe %d parse_failed, got %d bytes, %.150v", status, len(out.Body), err)
				}
			}
		}
	}
}
