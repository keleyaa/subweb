package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestR49DuplicateKeysHTTP(t *testing.T) {
	const source = "https://source.example/sub?token=private"
	const config = "https://rules.example/config.ini"
	const list = "https://rules.example/domains?key=private"
	feed := func(n int) string {
		return "proxies: []\nmap: {\n" + strings.Repeat(" a: 1,", n) + " b: 2}"
	}
	for _, tc := range []struct {
		name, code, message string
		status, ruleKeys    int
	}{
		{"inline", "parse_failed", "inline node could not be parsed", http.StatusBadRequest, 0},
		{"remote", "parse_failed", "upstream subscription could not be parsed", http.StatusBadGateway, 0},
		{"rules-2000", "config_invalid", "invalid Clash ruleset payload", http.StatusBadRequest, 2000},
		{"rules-8000", "config_invalid", "invalid Clash ruleset payload", http.StatusBadRequest, 8000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := dnsSources{}
			q := url.Values{"url": {source}, "target": {"clash"}}
			switch {
			case tc.ruleKeys != 0:
				q.Set("target", "singbox")
				q.Set("config", config)
				f[source] = "proxies: [{name: n, type: trojan, server: node.example, port: 443, password: p}]\n"
				f[config] = "[custom]\ncustom_proxy_group=A\x60select\x60[]DIRECT\nruleset=A,clash-domain:" + list + "\n"
				f[list] = dnsFixture(strings.Repeat("a: 1\n", tc.ruleKeys) + "payload: [x.example]\n")
			case tc.name == "inline":
				q.Set("url", base64.RawURLEncoding.EncodeToString([]byte(feed(1500))))
				if len(q.Get("url")) != 12034 || len(q.Encode()) > 16384 {
					t.Fatal("inline fixture must fit the default query limit")
				}
			default:
				f[source] = dnsFixture(feed(8000))
			}
			s := newTestServer(t)
			s.eng = engine.New(f, ruleset.New(f, 1, 1, 0))
			for _, workers := range []int{1, 4} {
				t.Run(fmt.Sprint(workers), func(t *testing.T) {
					for _, inspect := range []string{"0", "1"} {
						q.Set("inspect", inspect)
						results := concurrentYAMLRequests(s, "/sub?"+q.Encode(), workers)
						for _, out := range results {
							var body struct {
								Error struct{ Code, Message string }
							}
							if out.Code != tc.status || out.Body.Len() >= 256 || json.Unmarshal(out.Body.Bytes(), &body) != nil ||
								body.Error.Code != tc.code || body.Error.Message != tc.message || strings.Contains(out.Body.String(), "private") {
								t.Errorf("inspect=%s status=%d size=%d code=%q", inspect, out.Code, out.Body.Len(), body.Error.Code)
							}
						}
						t.Logf("inspect=%s status=%d bytes=%d", inspect, results[0].Code, results[0].Body.Len())
					}
				})
			}
		})
	}
}

// Separate clients exercise all four global slots with the default per-IP cap.
func concurrentYAMLRequests(s *Server, path string, workers int) []*httptest.ResponseRecorder {
	results := make([]*httptest.ResponseRecorder, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "api.example.com"
		req.RemoteAddr = fmt.Sprintf("203.0.113.%d:1234", i+1)
		results[i] = httptest.NewRecorder()
		wg.Go(func() {
			<-start
			s.ServeHTTP(results[i], req)
		})
	}
	close(start)
	wg.Wait()
	return results
}
