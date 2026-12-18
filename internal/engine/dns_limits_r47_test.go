package engine

import (
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func singBoxPolicies47(n int) string {
	return `{"outbounds":[{"type":"trojan","tag":"n","server":"node.example","server_port":443,"password":"test"}],"dns":{"servers":[{"type":"udp","server":"192.0.2.53","tag":"s"}],"rules":[{"server":"s","domain":[` +
		strings.Repeat(`"a.b",`, n-1) + `"a.b"]}]}}`
}

func mihomoPolicies47(field string, n int) string {
	var s strings.Builder
	s.WriteString("proxies:\n  - {name: node, type: trojan, server: one.example, port: 443, password: test}\ndns:\n  enable: true\n  nameserver: [192.0.2.53]\n  " + field + ":\n    ? '")
	for i := range n {
		if i > 0 {
			s.WriteByte(',')
		}
		fmt.Fprintf(&s, "d%d.example", i)
	}
	s.WriteString("'\n    : 192.0.2.54\n")
	return s.String()
}

func expectDNSLimit47(t *testing.T, e *Engine, opts ir.ConversionOptions, limit int) {
	t.Helper()
	for _, run := range []struct {
		name string
		fn   func() (Output, error)
	}{
		{"convert", func() (Output, error) { return e.Convert(t.Context(), opts) }},
		{"inspect", func() (Output, error) { return e.Inspect(t.Context(), opts) }},
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		out, err := run.fn()
		runtime.ReadMemStats(&after)
		var ce Error
		if !errors.As(err, &ce) || ce.Status != http.StatusBadRequest || ce.Code != "config_invalid" ||
			!strings.Contains(ce.Detail, strconv.Itoa(limit)) || len(ce.Detail) > 128 || strings.Contains(ce.Detail, ".example") || len(out.Body) != 0 {
			t.Fatalf("%s returned %d bytes, error %.150v", run.name, len(out.Body), err)
		}
		// Total allocation bounds peak Go heap growth even between GC samples.
		if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 64<<20 {
			t.Fatalf("%s allocated %d bytes", run.name, allocated)
		} else {
			t.Logf("%s allocated %.1f MiB", run.name, float64(allocated)/(1<<20))
		}
	}
}

func TestR47DNSPolicyBoundary(t *testing.T) {
	const limit = ir.MaxDNSPolicies
	for _, tc := range []struct {
		name       string
		makeSource func(int) string
	}{
		{"sing-box", singBoxPolicies47},
		{"mihomo", func(n int) string { return mihomoPolicies47("nameserver-policy", n) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := dnsOptions(ir.TargetSingBox)
			out, err := dnsFixtureEngine(tc.makeSource(limit)).Convert(t.Context(), opts)
			if err != nil || strings.Count(string(out.Body), `"tag": "dns-policy-`) != limit {
				t.Fatalf("at limit: %d bytes, %v", len(out.Body), err)
			}
			expectDNSLimit47(t, dnsFixtureEngine(tc.makeSource(limit+1)), opts, limit)
		})
	}
}

func TestR47DNSMultiSourceBudget(t *testing.T) {
	opts := dnsOptions(ir.TargetSingBox)
	opts.SourceURLs = append(opts.SourceURLs, "https://two.example/sub")
	f := dialerFetcher{opts.SourceURLs[0]: singBoxPolicies47(ir.MaxDNSPolicies - 1), opts.SourceURLs[1]: mihomoPolicies47("proxy-server-nameserver-policy", 1)}
	e := New(f, ruleset.New(f, 8, 1<<20, 0))
	if _, err := e.Convert(t.Context(), opts); err != nil {
		t.Fatalf("combined boundary: %v", err)
	}
	f[opts.SourceURLs[1]] = mihomoPolicies47("proxy-server-nameserver-policy", 2)
	expectDNSLimit47(t, e, opts, ir.MaxDNSPolicies)
}

func TestR47DNSLargeInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source func() string
	}{
		{"sing-box", func() string {
			// Use a few single-label domains to fit all 700,000 entries
			// just below the upstream 4 MiB limit.
			return strings.Replace(singBoxPolicies47(700_000), `"a.b"`, `"x"`, 3200)
		}},
		{"mihomo", func() string { return mihomoPolicies47("nameserver-policy", 200_000) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := tc.source()
			t.Logf("source size %d bytes", len(source))
			expectDNSLimit47(t, dnsFixtureEngine(source), dnsOptions(ir.TargetSingBox), ir.MaxDNSPolicies)
		})
	}
}

func TestR47DNSMergedHostsAndInline(t *testing.T) {
	opts := dnsOptions(ir.TargetSingBox)
	opts.SourceURLs = append(opts.SourceURLs, "https://two.example/sub")
	f := dialerFetcher{
		opts.SourceURLs[0]: "hosts: {a: '" + strings.Repeat("192.0.2.1,", ir.MaxDNSHostEntries-1) + "192.0.2.1'}",
		opts.SourceURLs[1]: "hosts: {b: 192.0.2.2}",
	}
	expectDNSLimit47(t, New(f, nil), opts, ir.MaxDNSHostEntries)
	opts.SourceURLs = []string{singBoxPolicies47(ir.MaxDNSPolicies + 1)}
	expectDNSLimit47(t, New(nil, nil), opts, ir.MaxDNSPolicies)
}
