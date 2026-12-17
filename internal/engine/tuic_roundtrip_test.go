package engine

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"go.yaml.in/yaml/v3"
)

func TestSingBoxTUICHeartbeatConvertsToMihomoMilliseconds(t *testing.T) {
	const source = `{"outbounds":[{"type":"tuic","tag":"tuic","server":"proxy.example.com","server_port":443,"uuid":"11111111-1111-1111-1111-111111111111","password":"sample","heartbeat":"7s","tls":{"enabled":true}}]}`
	fetcher := stubFetcher{body: source}
	engine := New(fetcher, ruleset.New(fetcher, 16, 1<<20, time.Minute))
	result, err := engine.Convert(context.Background(), ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"https://source.example.com/sub"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Proxies []struct {
			Heartbeat int `yaml:"heartbeat-interval"`
		} `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(result.Body, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Proxies) != 1 || config.Proxies[0].Heartbeat != 7000 {
		t.Fatalf("TUIC heartbeat not preserved: %s", result.Body)
	}
	if path := os.Getenv("SUBWEB_TUIC_DUMP"); path != "" {
		if err := os.WriteFile(path, result.Body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
