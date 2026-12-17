package engine

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestUDPOverridesAcrossTextTargets(t *testing.T) {
	for _, tc := range []struct {
		proto, fields string
	}{
		{"ss", ", cipher: aes-256-gcm, password: test"},
		{"trojan", ", password: test"},
		{"socks5", ""},
		{"http", ""},
		{"vmess", ", uuid: 11111111-1111-1111-1111-111111111111"},
	} {
		src := "proxies:\n  - {name: test, type: " + tc.proto + ", server: n.example, port: 443" + tc.fields + "}\n"
		e := New(stubFetcher{src}, nil)
		for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX} {
			for _, enabled := range []bool{true, false} {
				value := strconv.FormatBool(enabled)
				t.Run(string(target)+"/"+tc.proto+"/"+value, func(t *testing.T) {
					opts := ir.ConversionOptions{Target: target, SourceURLs: []string{"https://source.example/sub"}, UDP: &enabled}
					out, err := e.Convert(t.Context(), opts)
					if err != nil {
						t.Fatal(err)
					}
					want, warn := "udp-relay="+value, false
					switch {
					case target == ir.TargetLoon:
						want = "udp=" + value
					case target == ir.TargetQuanX:
					case tc.proto == "http":
						want, warn = "", enabled
					case target != ir.TargetSurfboard && (tc.proto == "vmess" || tc.proto == "trojan"):
						want, warn = "", !enabled
					}
					if want == "" && strings.Contains(string(out.Body), "udp-relay=") || want != "" && !strings.Contains(string(out.Body), want) {
						t.Errorf("expected UDP option %q", want)
					}
					diag, err := e.Inspect(t.Context(), opts)
					var report inspect.Report
					if err != nil || json.Unmarshal(diag.Body, &report) != nil || !slices.Equal(report.Warnings, out.Meta.Warnings) ||
						strings.Contains(strings.Join(report.Warnings, " "), "UDP") != warn {
						t.Errorf("want UDP warning=%t got %v err=%v", warn, report.Warnings, err)
					}
				})
			}
		}
	}
}

func TestSurgeImplicitUDP(t *testing.T) {
	for _, proxy := range []string{"snell, n.example, 443, psk=test, version=4", "mieru, n.example, 443, user, password"} {
		for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard} {
			var baseline []byte
			for _, arg := range []string{"", ", udp=true", ", udp=false", ", udp-relay=false", ", udp-relay=true"} {
				src := "[Proxy]\ntest = " + proxy + arg + "\nok = trojan, a.example, 443, password=test\n"
				p, err := parser.ParseSubscription([]byte(src), ir.SourceMeta{})
				if err != nil || len(p.Nodes) != 2 {
					t.Fatalf("parse: %v, warnings=%v", err, p.Meta.Warnings)
				}
				n := p.Nodes[0]
				if n.UDPSet != (arg != "") || n.UDP != strings.HasSuffix(arg, "true") {
					t.Errorf("%s %q: UDPSet=%t UDP=%t", n.Protocol, arg, n.UDPSet, n.UDP)
				}
				e := New(stubFetcher{src}, nil)
				opts := ir.ConversionOptions{Target: target, SourceURLs: []string{"https://source.example/sub"}, NodeListOnly: true}
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				if arg == "" {
					baseline = out.Body
				}
				supported := n.Protocol == ir.ProtoSnell
				if supported && target == ir.TargetSurfboard && arg != "" {
					if !strings.Contains(string(out.Body), "udp-relay="+strconv.FormatBool(n.UDP)) {
						t.Errorf("Surfboard Snell lost %s", arg)
					}
				} else if !bytes.Equal(out.Body, baseline) {
					t.Errorf("%s %s %q changed output", target, n.Protocol, arg)
				}
				diag, err := e.Inspect(t.Context(), opts)
				var r inspect.Report
				warning := ""
				if !supported {
					warning = "mieru"
				} else if target != ir.TargetSurfboard && strings.HasSuffix(arg, "false") {
					warning = "关闭 UDP"
				}
				if err != nil || json.Unmarshal(diag.Body, &r) != nil || (r.OutputNodes == 2) != supported || (len(r.FilteredNodes) == 0) != supported ||
					!slices.Equal(r.Warnings, out.Meta.Warnings) || (len(r.Warnings) > 0) != (warning != "") || !strings.Contains(strings.Join(r.Warnings, " "), warning) {
					t.Errorf("%s %s %q: output=%d warnings=%v err=%v", target, n.Protocol, arg, r.OutputNodes, r.Warnings, err)
				}
			}
		}
	}
}

// INI Snell and Mieru previously defaulted to TCP-only for native formats.
// Removing the implicit Surge warning must not silently enable UDP elsewhere.
func TestINIDefaultUDPNativeOutputs(t *testing.T) {
	for _, tc := range []struct {
		proxy   string
		targets []ir.Target
	}{
		{"snell, n.example, 443, psk=test, version=4", []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox}},
		{"mieru, n.example, 443, user, password", []ir.Target{ir.TargetClash}},
	} {
		for _, target := range tc.targets {
			opts := ir.ConversionOptions{Target: target, SourceURLs: []string{"https://source.example/sub"}, NodeListOnly: true}
			convert := func(explicit string) []byte {
				t.Helper()
				e := New(stubFetcher{"[Proxy]\ntest = " + tc.proxy + explicit + "\n"}, nil)
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				return out.Body
			}
			implicit := convert("")
			if !bytes.Equal(implicit, convert(", udp=false")) || bytes.Equal(implicit, convert(", udp=true")) {
				t.Errorf("%s: default transport changed for %s", target, strings.Split(tc.proxy, ",")[0])
			}
		}
	}
}
