package engine

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
	"go.yaml.in/yaml/v3"
)

type dialerFetcher map[string]string

func (f dialerFetcher) Fetch(_ context.Context, rawURL, _ string) (netguard.FetchResult, error) {
	return netguard.FetchResult{Body: []byte(f[rawURL])}, nil
}

func TestConversionPreservesSourceScopedDialerChains(t *testing.T) {
	const source = `proxies:
  - {name: exit, type: ss, server: exit.example.com, port: 443, cipher: aes-128-gcm, password: sample, dialer-proxy: 香港}
  - {name: 香港, type: ss, server: entry.example.com, port: 443, cipher: aes-128-gcm, password: sample}
`
	f := dialerFetcher{"https://one.example/sub": source, "https://two.example/sub": source}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	opts := ir.ConversionOptions{
		Target: ir.TargetClash, SourceURLs: []string{"https://one.example/sub", "https://two.example/sub"},
		Emoji: true, AppendType: true, Sort: true,
	}
	out, err := e.Convert(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Proxies []struct {
			Name   string `yaml:"name"`
			Dialer string `yaml:"dialer-proxy"`
		} `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(out.Body, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Proxies) != 4 {
		t.Fatalf("expected four proxies, got %+v", config.Proxies)
	}
	var dialers []string
	for _, proxy := range config.Proxies {
		if proxy.Dialer != "" {
			dialers = append(dialers, proxy.Dialer)
		}
	}
	if len(dialers) != 2 || dialers[0] == dialers[1] {
		t.Fatalf("source-local dialers were merged: %+v", config.Proxies)
	}
	if path := os.Getenv("SUBWEB_DIALER_DUMP"); path != "" {
		if err := os.WriteFile(path, out.Body, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	opts.Exclude = "香港"
	if _, err := e.Convert(context.Background(), opts); err == nil {
		t.Fatal("conversion retained nodes after their required dialers were removed")
	}
	report, err := e.Inspect(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		OutputNodes   int
		FilteredNodes []ir.FilteredNode
	}
	if json.Unmarshal(report.Body, &parsed) != nil || parsed.OutputNodes != 0 || len(parsed.FilteredNodes) != 4 {
		t.Fatalf("invalid report after filtering dialers: %s", report.Body)
	}
}

func TestSingBoxConversionPreservesSourceScopedDialerChains(t *testing.T) {
	const source = `{"outbounds":[
		{"type":"shadowsocks","tag":"entry","server":"entry.example.com","server_port":443,"method":"aes-128-gcm","password":"sample"},
		{"type":"shadowsocks","tag":"exit","server":"exit.example.com","server_port":443,"method":"aes-128-gcm","password":"sample","detour":"entry"}
	],"endpoints":[
		{"type":"wireguard","tag":"wg","address":["172.16.0.2/32"],"private_key":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","peers":[{"address":"wg.example.com","port":51820,"public_key":"BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB="}],"detour":"entry"}
	]}`
	f := dialerFetcher{"https://one.example/sub": source, "https://two.example/sub": source}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetSingBox, SourceURLs: []string{"https://one.example/sub", "https://two.example/sub"}, AppendType: true, Sort: true}
	out, err := e.Convert(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Outbounds []struct {
			Tag    string `json:"tag"`
			Detour string `json:"detour"`
		} `json:"outbounds"`
		Endpoints []struct {
			Tag    string `json:"tag"`
			Detour string `json:"detour"`
		} `json:"endpoints"`
	}
	if err := json.Unmarshal(out.Body, &config); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, item := range config.Outbounds {
		if item.Detour != "" {
			counts[item.Detour]++
		}
	}
	for _, item := range config.Endpoints {
		counts[item.Detour]++
	}
	if len(config.Endpoints) != 2 || len(counts) != 2 {
		t.Fatalf("source-local chains missing: %s", out.Body)
	}
	for tag, count := range counts {
		if tag == "" || count != 2 {
			t.Fatalf("each source's exit and endpoint must use its own entry: %s", out.Body)
		}
	}
	if path := os.Getenv("SUBWEB_SINGBOX_DIALER_DUMP"); path != "" {
		if err := os.WriteFile(path, out.Body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSingBoxFiltersUnsupportedTLSAndMultiplexOutbounds(t *testing.T) {
	const source = `proxies:
  - {name: plain, type: socks5, server: plain.example.com, port: 1080}
  - {name: secure, type: socks5, server: secure.example.com, port: 443, tls: true}
  - {name: chained, type: ss, server: exit.example.com, port: 443, cipher: aes-128-gcm, password: sample, dialer-proxy: secure}
  - {name: mux-http, type: http, server: http.example.com, port: 443, smux: {enabled: true, protocol: smux}}
  - {name: mux-ss, type: ss, server: ss.example.com, port: 443, cipher: aes-128-gcm, password: sample, smux: {enabled: true, protocol: smux}}
`
	f := dialerFetcher{"https://one.example/sub": source}
	e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
	opts := ir.ConversionOptions{Target: ir.TargetSingBox, SourceURLs: []string{"https://one.example/sub"}}
	out, err := e.Convert(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Outbounds []struct {
			Tag string `json:"tag"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(out.Body, &config); err != nil {
		t.Fatal(err)
	}
	tags := map[string]bool{}
	for _, ob := range config.Outbounds {
		tags[ob.Tag] = true
	}
	if !tags["plain"] || !tags["mux-ss"] || tags["secure"] || tags["chained"] || tags["mux-http"] {
		t.Fatalf("incorrect sing-box outbounds: %+v", config.Outbounds)
	}
	if path := os.Getenv("SUBWEB_SINGBOX_CAPABILITIES_DUMP"); path != "" {
		if err := os.WriteFile(path, out.Body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
