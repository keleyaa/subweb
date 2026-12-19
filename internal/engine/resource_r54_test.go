package engine

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestR54BOMConversion(t *testing.T) {
	const sourceURL = "https://feed.example/sub"
	const configURL = "https://rules.example/config"
	const payloadURL = "https://rules.example/payload"
	const validSource = "proxies: [{name: n, type: trojan, server: p.example, port: 443, password: p}]\n"
	flow := "k: {" + strings.Repeat("a,", 1900000) + "a}\n"
	for _, mode := range []string{"subscription-block", "subscription-comment", "ruleset-comment"} {
		t.Run(mode, func(t *testing.T) {
			f := dialerFetcher{sourceURL: validSource}
			opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{sourceURL}}
			switch mode {
			case "subscription-block":
				f[sourceURL] += "a: |1\n\uFEFF " + flow
			case "subscription-comment":
				f[sourceURL] += "a: 1\n\uFEFF# " + flow
			case "ruleset-comment":
				f[configURL] = "[custom]\ncustom_proxy_group=Test`select`[]DIRECT\nruleset=Test,clash-classic:" + payloadURL + "\n"
				f[payloadURL] = "a: 1\n\uFEFF# " + flow + "payload: []\n"
				opts.ConfigURL = configURL
			}
			e := New(f, ruleset.New(f, 1, 1, 0))
			out, err := e.Convert(t.Context(), opts)
			var failure Error
			if !errors.As(err, &failure) || len(out.Body) != 0 {
				t.Fatalf("dense BOM input produced bytes=%d error=%v", len(out.Body), err)
			}
			if mode == "ruleset-comment" {
				if failure.Code != "config_invalid" || !strings.Contains(failure.Detail, "条目超过上限") && !strings.Contains(failure.Detail, "invalid Clash ruleset payload") {
					t.Fatalf("unexpected ruleset rejection: %v", err)
				}
			} else if failure.Status != http.StatusUnprocessableEntity || failure.Code != "config_invalid" {
				t.Fatalf("subscription rejection status=%d code=%s", failure.Status, failure.Code)
			}
		})
	}
}
