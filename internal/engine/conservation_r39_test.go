package engine

import (
	"encoding/json"
	"slices"

	"errors"
	"go.yaml.in/yaml/v3"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

// Distinct names and hosts make membership checks independent of Inspect's
// counters. Decode URI lists first: the outer and VMess payloads are Base64.
func TestR39NodeConservation(t *testing.T) {
	const control = "proxies:\n  - {name: Control39, type: ss, server: control.example, port: 443, cipher: aes-128-gcm, password: sample}\n"
	const trojan = "type: trojan, password: p"
	const ss = "type: ss, cipher: aes-128-gcm, password: sample"
	const vless = "type: vless, uuid: " + r32ID
	const vmess = "type: vmess, uuid: " + r32ID
	const pin = ", fingerprint: 'ab:cd'"
	const mieru = "type: mieru, username: u, password: sample, transport: TCP"
	shapes := map[string]string{
		"ss": ss, "trojan": trojan, "http": "type: http", "socks": "type: socks5",
		"ws": trojan + ", network: ws, ws-opts: {path: /path}", "grpc": trojan + ", network: grpc, grpc-opts: {grpc-service-name: demo}",
		"vmess": vmess + ", cipher: auto", "vless": vless, "vision": vless + ", flow: xtls-rprx-vision, tls: true",
		"tuic": "type: tuic, uuid: " + r32ID + ", password: p", "hy2": "type: hysteria2, password: p",
		"anytls": "type: anytls, password: p", "snell": "type: snell, psk: p, version: 4",
		"mieru": mieru, "mieru-mux": mieru + ", multiplexing: MULTIPLEXING_LOW",
		"socks-tls": "type: socks5, tls: true", "pin": trojan + pin, "hy-obfs": "type: hysteria2, password: p, obfs: salamander, obfs-password: q",
		"stls": trojan + ", shadow-tls-opts: {host: n.example, password: p, version: 3}",
		"ssh":  "type: ssh, username: u, password: p", "unsupported": "type: unknown-protocol",
		"node": ss + ", dialer-proxy: Control39", "missing": ss + ", dialer-proxy: nowhere",
		"cycle": ss + ", dialer-proxy: Candidate39", "group": ss + ", dialer-proxy: Chain39",
		"bad-tfo": trojan + ", tfo: [true]", "text": trojan,
	}
	targets := strings.Fields("clash stash surge6 quanx loon singbox surfboard shadowrocket v2rayn v2rayng mixed clashr quan surge4")
	if len(shapes) != 27 || len(targets) != 14 {
		t.Fatal("incomplete matrix")
	}
	for id, fields := range shapes {
		host := "candidate.example"
		if id == "text" {
			host = "a=b"
		}
		src := control + "  - {name: Candidate39, server: '" + host + "', port: 443, " + fields + "}\n"
		if id == "group" {
			src += strings.Replace(r39Group, "usable", "Control39", 1)
		}
		for _, dst := range targets {
			t.Run(id+"/"+dst, func(t *testing.T) {
				target, ok := ir.ParseTarget(dst, "")
				if !ok {
					t.Fatal(dst)
				}
				o := dnsOptions(target)
				e := fidelityEngine(src)
				out, err := e.Convert(t.Context(), o)
				if err != nil {
					t.Fatalf("control must survive: %v", err)
				}
				diag, err := e.Inspect(t.Context(), o)
				var report inspect.Report
				if err != nil || json.Unmarshal(diag.Body, &report) != nil || report.InputNodes != 2 {
					t.Fatalf("input count: %d, %v", report.InputNodes, err)
				}
				kept := strings.Contains(string(out.Body), host)
				controlKept := strings.Contains(string(out.Body), "control.example")
				if ir.IsURIListTarget(target) {
					p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
					if err != nil {
						t.Fatal(err)
					}
					kept, controlKept = false, false
					if p.RejectedCount != 0 || len(p.Nodes) != report.OutputNodes {
						t.Errorf("URI readback count mismatch: %d/%d, rejected %d", len(p.Nodes), report.OutputNodes, p.RejectedCount)
					}
					for _, n := range p.Nodes {
						if n.DialerProxy != "" {
							t.Errorf("unexpected URI dialer: %q", n.DialerProxy)
						}
						kept = kept || n.Name == "Candidate39" && n.Server == host
						controlKept = controlKept || n.Name == "Control39" && n.Server == "control.example"
					}
				}
				if !controlKept {
					t.Fatal("missing control")
				}
				if id == "group" || id == "node" {
					want := target == ir.TargetClash || id == "group" && target == ir.TargetStash || id == "node" && target == ir.TargetSingBox
					if kept != want {
						t.Errorf("dialer retained=%t, want %t", kept, want)
					}
					if kept {
						assertChain39(t, out.Body, id, target)
					}
				}
				if kept {
					if report.OutputNodes != 2 || len(report.FilteredNodes) != 0 {
						t.Error("unexpected filtering")
					}
					return
				}
				if report.OutputNodes != 1 || len(report.FilteredNodes) != 1 || report.FilteredNodes[0].Name != "Candidate39" || report.FilteredNodes[0].Reason == "" {
					t.Errorf("missing filtered node: %+v", report.FilteredNodes)
				}
				for _, warnings := range [][]string{out.Meta.Warnings, report.Warnings} {
					if !strings.Contains(strings.Join(warnings, " "), "Candidate39") {
						t.Errorf("unnamed loss: %v", warnings)
					}
				}
				o.StrictDNS = true
				_, err = e.Convert(t.Context(), o)
				var ce Error
				if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" {
					t.Errorf("strict: %v", err)
				}
			})
		}
	}
}

func assertChain39(t *testing.T, body []byte, shape string, target ir.Target) {
	t.Helper()
	if target == ir.TargetSingBox {
		var cfg struct {
			Outbounds []struct{ Tag, Server, Detour string }
		}
		if err := json.Unmarshal(body, &cfg); err != nil {
			t.Fatal(err)
		}
		var control, candidate bool
		for _, n := range cfg.Outbounds {
			if n.Tag == "Control39" && n.Server == "control.example" && n.Detour == "" {
				control = true
			}
			if n.Tag == "Candidate39" && n.Server == "candidate.example" && n.Detour == "Control39" {
				candidate = true
			}
		}
		if shape != "node" || !control || !candidate {
			t.Error("broken sing-box node detour")
		}
		return
	}
	if target != ir.TargetClash && target != ir.TargetStash {
		t.Fatalf("unexpected dialer on %s", target)
	}
	var cfg struct {
		Proxies []struct {
			Name, Server string
			Dialer       string `yaml:"dialer-proxy"`
		}
		Groups []struct {
			Name, Type string
			Proxies    []string
		} `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	want := "Control39"
	if shape == "group" {
		want = "Chain39"
		found := 0
		for _, g := range cfg.Groups {
			if g.Name == want && g.Type == "select" && slices.Equal(g.Proxies, []string{"Control39", "DIRECT"}) {
				found++
			}
		}
		if found != 1 {
			t.Errorf("missing or altered group %q", want)
		}
	}
	control, candidate := false, false
	for _, n := range cfg.Proxies {
		if n.Name == "Control39" && n.Server == "control.example" && n.Dialer == "" {
			control = true
		}
		if n.Name == "Candidate39" && n.Server == "candidate.example" && n.Dialer == want {
			candidate = true
		}
	}
	if !control || !candidate {
		t.Errorf("missing dialer-proxy to %q", want)
	}
}
