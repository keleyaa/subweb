package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
)

type r35MultiFetcher struct {
	body map[string]string
}

func (f r35MultiFetcher) Fetch(_ context.Context, raw, _ string) (netguard.FetchResult, error) {
	return netguard.FetchResult{Body: []byte(f.body[raw])}, nil
}

func TestR35GeneralOnlyDNSMergedIntoConversion(t *testing.T) {
	const nodes, dns = "https://nodes.example/sub", "https://dns.example/sub"
	fetcher := r35MultiFetcher{body: map[string]string{
		nodes: "trojan://sample@n.example:443#Node",
		dns:   "[GENERAL]\nDNS-SERVER = 223.5.5.5\n",
	}}
	engine := New(fetcher, ruleset.New(fetcher, 8, 1<<20, 0))
	opts := dnsOptions(ir.TargetClash)
	opts.SourceURLs = []string{nodes, dns}
	opts.Preserve = true
	out, err := engine.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(string(out.Body), "223.5.5.5") {
		t.Errorf("second DNS-only subscription was not merged: %v, warnings=%v", err, out.Meta.Warnings)
	}
	diag, err := engine.Inspect(t.Context(), opts)
	if err != nil || !strings.Contains(string(diag.Body), "translated") {
		t.Errorf("DNS-only conversion diagnosis missing: %v, %s", err, diag.Body)
	}
}

func TestR35VMessTypedTLSTranslation(t *testing.T) {
	body, _ := json.Marshal(map[string]any{
		"ps": "V", "add": "n.example", "port": 443, "id": r32ID,
		"net": "splithttp", "path": "/stream", "tls": true,
		"alpn": []string{"h2", "http/1.1"},
	})
	link := "vmess://" + base64.StdEncoding.EncodeToString(body)
	opts := dnsOptions(ir.TargetClash)
	opts.StrictDNS = true
	out, err := fidelityEngine(link).Convert(t.Context(), opts)
	if err != nil || len(out.Meta.Warnings) != 0 {
		t.Fatalf("conversion failed: %v, %v", err, out.Meta.Warnings)
	}
	profile, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 {
		t.Fatalf("output is not parseable: %v", err)
	}
	n := profile.Nodes[0]
	if !n.TLS.Enabled || n.Transport.Network != "xhttp" || n.Transport.Path != "/stream" ||
		strings.Join(n.TLS.ALPN, ",") != "h2,http/1.1" {
		t.Errorf("VMess translation lost TLS or transport fields: %+v", n)
	}
}
