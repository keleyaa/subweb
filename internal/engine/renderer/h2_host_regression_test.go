package renderer

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"go.yaml.in/yaml/v3"
)

func TestMihomoHTTP2HostListRoundTrip(t *testing.T) {
	const source = `proxies:
  - name: h2
    type: vmess
    server: proxy.example
    port: 443
    uuid: 11111111-1111-1111-1111-111111111111
    cipher: auto
    tls: true
    network: h2
    h2-opts:
      host: [first.example, second.example]
      path: /proxy
`
	profile, err := parser.ParseSubscription([]byte(source), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 {
		t.Fatalf("parse source: %v", err)
	}
	body, _, err := Render(ir.CompiledPlan{Target: ir.TargetClash, Nodes: profile.Nodes}, ir.ConversionOptions{NodeListOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	var output struct {
		Proxies []struct {
			Options struct {
				Host []string `yaml:"host"`
				Path string   `yaml:"path"`
			} `yaml:"h2-opts"`
		} `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(body, &output); err != nil {
		t.Fatal(err)
	}
	if len(output.Proxies) != 1 || !reflect.DeepEqual(output.Proxies[0].Options.Host, []string{"first.example", "second.example"}) || output.Proxies[0].Options.Path != "/proxy" {
		t.Fatalf("HTTP/2 transport changed: %s", body)
	}
	if dir := os.Getenv("SUBWEB_H2_DUMP_DIR"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "h2.yaml"), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
