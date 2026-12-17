package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
)

func TestNodeRejectionHTTPR37(t *testing.T) {
	const control = "  - {name: ok, type: trojan, password: sample, server: ok.example, port: 443}\n"
	const mieru = "type: mieru, username: u, password: p, transport: TCP"
	const vless = "type: vless, uuid: 11111111-1111-4111-8111-111111111111, network: xhttp"
	const wg = "type: wireguard, ip: 10.0.0.2, private-key: AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=, public-key: AgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fICE="
	const ssr = "type: ssr, cipher: aes-128-cfb, protocol: origin, obfs: plain, password: sample"
	for _, tc := range []struct{ targets, fields, reason string }{
		{"clash", "type: anytls, password: p, min-idle-session: bogus", "min-idle-session"},
		{"clash stash", wg + ", mtu: 67", "mtu"},
		{"clash", mieru + ", multiplexing: OFF", "multiplexing"},
		{"clash", vless + ", xhttp-opts: {mode: AUTO}", "xhttp mode"},
		{"singbox surge4", ssr, "ssr"},
		{"singbox surge4", mieru, "mieru"},
		{"singbox", vless, "xhttp"},
	} {
		for _, target := range strings.Fields(tc.targets) {
			t.Run(target+"/"+tc.reason, func(t *testing.T) {
				node := "  - {name: N, server: n.example, port: 443, " + tc.fields + "}\n"
				get := sourceDNSRequest(t, target, "proxies:\n"+control+node)
				normal := get("")
				if normal.Code != http.StatusOK || !strings.Contains(normal.Body.String(), "ok.example") || strings.Contains(normal.Body.String(), "n.example") {
					t.Errorf("expected only the control, status %d", normal.Code)
				}
				diag := get("&inspect=1")
				var report inspect.Report
				if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil || report.OutputNodes != 1 || len(report.FilteredNodes) != 1 ||
					!strings.Contains(report.FilteredNodes[0].Reason, tc.reason) || !strings.Contains(strings.Join(report.Warnings, " "), tc.reason) {
					t.Fatalf("missing rejection: %d %+v", diag.Code, report)
				}
				reason := report.FilteredNodes[0].Reason
				for _, args := range []string{"&strict=1", "&strict=1&inspect=1"} {
					strict := get(args)
					if strict.Code != http.StatusUnprocessableEntity || !strings.Contains(strict.Body.String(), "node_incompatible") || !strings.Contains(strict.Body.String(), reason) {
						t.Errorf("strict %s: %d %s", args, strict.Code, strict.Body)
					}
				}
				single := sourceDNSRequest(t, target, "proxies:\n"+node)("")
				if single.Code != http.StatusBadRequest || !strings.Contains(single.Body.String(), "no_nodes") || !strings.Contains(single.Body.String(), reason) {
					t.Errorf("single: %d %s", single.Code, single.Body)
				}
			})
		}
	}
}
