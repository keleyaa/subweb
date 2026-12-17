package engine

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestINICertificatePinRoundTrips(t *testing.T) {
	const hy = `Hysteria2,hy.example,443,"sample",sni=hy.example`
	pin := strings.Repeat("a1", 32)
	for _, tc := range []struct {
		target        ir.Target
		input, output string
	}{
		{ir.TargetLoon, "tls-cert-sha256", "tls-cert-sha256"},
		{ir.TargetLoon, "tls-pubkey-sha256", "tls-pubkey-sha256"},
		{ir.TargetSurge6, "tls-cert-sha256", "server-cert-fingerprint-sha256"},
		{ir.TargetSurfboard, "tls-cert-sha256", "server-cert-fingerprint-sha256"},
	} {
		source := "[Proxy]\nhy = " + hy + "," + tc.input + "=" + pin
		opts := ir.ConversionOptions{Target: tc.target, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}}
		out, err := New(stubFetcher{source}, nil).Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), tc.output+"="+pin) {
			t.Errorf("%s lost %s: %v", tc.target, tc.input, err)
			continue
		}
		opts.Target = ir.TargetLoon
		back, err := New(stubFetcher{"[Proxy]\n" + string(out.Body)}, nil).Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(back.Body), tc.input+"="+pin) {
			t.Errorf("lost %s reading %s: %v", tc.input, tc.target, err)
		}
	}
}

func TestSurgeTLSPinRoundTrip(t *testing.T) {
	pin := "server-cert-fingerprint-sha256=" + strings.Repeat("a1", 32)
	for _, node := range []string{
		"tuic-v5,node.example,443,password=sample,uuid=11111111-1111-1111-1111-111111111111",
		"anytls,node.example,443,password=sample",
	} {
		opts := ir.ConversionOptions{Target: ir.TargetSurge6, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub"}}
		source := "[Proxy]\nn = " + node + "," + pin
		out, err := New(stubFetcher{source}, nil).Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), pin) {
			t.Errorf("lost Surge certificate pin for %s: %v", node, err)
		}
	}
}

func TestNativeBandwidthAndCertificatePinRoundTrips(t *testing.T) {
	for _, tc := range []struct {
		name, source, expected string
		target                 ir.Target
	}{
		{"mihomo", "proxies:\n  - {name: hy, type: hysteria2, server: proxy.example, port: 443, password: sample, up: 2 Gbps, down: 500 Kbps}\n", "500 Kbps", ir.TargetClash},
		{"hysteria", "proxies:\n  - {name: hy, type: hysteria, server: proxy.example, port: 443, auth-str: sample, up: 500 Kbps, down: 640 KBps}\n", "500 Kbps", ir.TargetSingBox},
		{"pubkey", `{"outbounds":[{"type":"trojan","tag":"pinned","server":"proxy.example","server_port":443,"password":"sample","tls":{"enabled":true,"insecure":true,"certificate_public_key_sha256":["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa="]}}]}`, "certificate_public_key_sha256", ir.TargetSingBox},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := stubFetcher{tc.source}
			e := New(f, ruleset.New(f, 16, 1<<20, time.Minute))
			out, err := e.Convert(context.Background(), ir.ConversionOptions{Target: tc.target, SourceURLs: []string{"https://source.example/sub"}})
			if err != nil || !strings.Contains(string(out.Body), tc.expected) {
				t.Fatalf("converted configuration lost %s: %v", tc.expected, err)
			}
			if tc.target == ir.TargetSingBox && !json.Valid(out.Body) {
				t.Fatal("invalid JSON output")
			}
			if dir := os.Getenv("SUBWEB_FIDELITY_DUMP"); dir != "" {
				if err := os.WriteFile(dir+"/"+tc.name+".out", out.Body, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
