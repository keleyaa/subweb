package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
)

func TestRound4ConvertsRealTransportAndResolverPolicyInputs(t *testing.T) {
	const rawVLESS = "vless://11111111-1111-1111-1111-111111111111@node.example:443?type=raw#RawNode"
	const mihomoPolicy = `proxies:
  - {name: fixture, type: trojan, server: node.example, port: 443, password: fixture}
dns:
  enable: true
  nameserver: [https://resolver.example/dns-query]
  nameserver-policy:
    "+.corp.example": [192.0.2.53, 192.0.2.54]
`
	for _, tc := range []struct {
		target, input string
		want          []string
	}{
		{"clash", rawVLESS, []string{"RawNode", "type: vless"}},
		{"loon", rawVLESS, []string{"RawNode", "VLESS"}},
		{"singbox", mihomoPolicy, []string{"corp.example", "192.0.2.53", "192.0.2.54", `"action": "evaluate"`}},
	} {
		t.Run(tc.target, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tc.input)
			}))
			t.Cleanup(upstream.Close)
			server := newTestServer(t)
			fetcher := netguard.NewFetcher(netguard.Options{AllowLoopbackHTTP: true})
			server.eng = engine.New(fetcher, ruleset.New(fetcher, 8, 1<<20, time.Minute))
			gateway := httptest.NewServer(server)
			t.Cleanup(gateway.Close)
			query := url.Values{"target": {tc.target}, "url": {upstream.URL}}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, gateway.URL+"/sub?"+query.Encode(), nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = "api.example.com"
			res, err := gateway.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != http.StatusOK {
				t.Fatalf("conversion returned %d: %s (%v)", res.StatusCode, body, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(body), want) {
					t.Errorf("conversion omitted %q", want)
				}
			}
		})
	}
}
