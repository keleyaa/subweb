package engine

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestR55StreamBOMConversion(t *testing.T) {
	const sourceURL = "https://feed.example/sub"
	const configURL = "https://rules.example/config"
	const payloadURL = "https://rules.example/payload"
	const proxy = "{name: example, type: trojan, server: proxy.example, port: 443, password: test}"
	entries := strings.Repeat("a,", 1900000)
	for _, mode := range []string{"ruleset", "subscription"} {
		t.Run(mode, func(t *testing.T) {
			f := dialerFetcher{sourceURL: "proxies: [" + proxy + "]\n"}
			opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{sourceURL}}
			if mode == "ruleset" {
				f[configURL] = "[custom]\ncustom_proxy_group=Main`select`[]DIRECT\nruleset=Main,clash-classic:" + payloadURL + "\n"
				f[payloadURL] = "\uFEFF\uFEFF\uFEFF{" + entries + "a}\n"
				opts.ConfigURL = configURL
			} else {
				f[sourceURL] = "\uFEFF\uFEFF{" + entries + "proxies: [" + proxy + "]}\n"
			}
			out, err := New(f, ruleset.New(f, 1, 1, 0)).Convert(t.Context(), opts)
			var failure Error
			if len(out.Body) != 0 || !errors.As(err, &failure) {
				t.Fatalf("rejected document produced %d bytes, err=%v", len(out.Body), err)
			}
			if mode == "ruleset" {
				if failure.Status != http.StatusBadRequest || failure.Code != "config_invalid" || !strings.Contains(failure.Detail, "条目超过上限") {
					t.Fatalf("ruleset did not hit the precheck limit: %v", err)
				}
			} else if failure.Status != http.StatusBadGateway || failure.Code != "parse_failed" {
				t.Fatalf("unexpected subscription rejection: %v", err)
			}
		})
	}
}
