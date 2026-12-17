package engine

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

func TestEmptyPolicyListDroppedForAllTargets(t *testing.T) {
	fetcher := stubFetcher{`proxies:
  - {name: fixture, type: trojan, server: node.example, port: 443, password: fixture}
dns:
  nameserver: [192.0.2.53]
  nameserver-policy:
    '+.corp.example': []
    '+.example.net': [192.0.2.54]
`}
	converter := New(fetcher, ruleset.New(fetcher, 8, 1<<20, time.Minute))
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
		t.Run(string(target), func(t *testing.T) {
			opts := ir.ConversionOptions{Target: target, Preserve: true, SourceURLs: []string{"https://feed.example/sub"}}
			output, err := converter.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			if target == ir.TargetSingBox {
				if strings.Contains(string(output.Body), "corp.example") || !strings.Contains(string(output.Body), "example.net") {
					t.Fatalf("incorrect sing-box DNS policy output: %s", output.Body)
				}
			} else {
				var cfg struct {
					DNS struct {
						Policy map[string]any `yaml:"nameserver-policy"`
					}
				}
				if err := yaml.Unmarshal(output.Body, &cfg); err != nil {
					t.Fatal(err)
				}
				if _, ok := cfg.DNS.Policy["+.corp.example"]; ok {
					t.Fatal("empty policy remained")
				}
				if _, ok := cfg.DNS.Policy["+.example.net"]; !ok {
					t.Fatal("valid policy was removed")
				}
			}
			report, err := converter.Inspect(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			var inspection inspect.Report
			if err := json.Unmarshal(report.Body, &inspection); err != nil {
				t.Fatal(err)
			}
			if inspection.DNSStatus != "dns_policy_dropped" || len(inspection.Warnings) == 0 {
				t.Fatalf("missing diagnosis: %s", report.Body)
			}
			opts.StrictDNS = true
			_, err = converter.Convert(t.Context(), opts)
			var failure Error
			if !errors.As(err, &failure) || failure.Code != "dns_incompatible" || failure.Status != http.StatusUnprocessableEntity {
				t.Fatalf("strict mode accepted a dropped DNS policy: %v", err)
			}
		})
	}
}
