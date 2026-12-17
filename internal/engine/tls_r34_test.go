package engine

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

const vlessTLSR34 = `{"outbounds":[{"type":"vless","tag":"V","server":"n.example","server_port":443,"uuid":"` + r32ID + `","tls":{"enabled":true,`

func TestEnabledUTLSDefaultR34(t *testing.T) {
	for raw, want := range map[string]string{
		`{"enabled":true}`: "chrome", `{"enabled":true,"fingerprint":""}`: "chrome",
		`{"enabled":true,"fingerprint":"firefox"}`: "firefox", `{"enabled":false,"fingerprint":"chrome"}`: "",
	} {
		src := vlessTLSR34 + `"utls":` + raw + `}}]}`
		for _, list := range []bool{false, true} {
			for _, preserve := range []bool{false, true} {
				opts := dnsOptions(ir.TargetSingBox)
				opts.NodeListOnly, opts.Preserve, opts.StrictDNS = list, preserve, true
				out, err := fidelityEngine(src).Convert(t.Context(), opts)
				if err != nil || len(out.Meta.Warnings) != 0 || strings.Contains(string(out.Body), `"utls":`) != (want != "") {
					t.Errorf("utls=%s list=%t preserve=%t: %v %v", raw, list, preserve, err, out.Meta.Warnings)
				}
				p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
				if err != nil || len(p.Nodes) != 1 || p.Nodes[0].TLS.ClientFingerprint != want {
					t.Errorf("utls=%s list=%t preserve=%t: expected %q on reimport, err %v", raw, list, preserve, want, err)
				}
			}
		}
	}
	const quic = `{"outbounds":[{"type":"hysteria2","tag":"hy","server":"n.example","server_port":443,"password":"sample","tls":{"enabled":true,"utls":{"enabled":true}}}]}`
	checkStrictOmission(t, fidelityEngine(quic), ir.TargetSingBox, "client-fingerprint")
}

func TestSingBoxTLSExtrasR34(t *testing.T) {
	const tls = sb13v + `"tls":{"enabled":true,`
	for _, raw := range []string{"5s", "750ms", "1d", "0s", "-1s"} {
		src := tls + `"handshake_timeout":"` + raw + `","engine":"go"}}]}`
		for _, list := range []bool{false, true} {
			opts := dnsOptions(ir.TargetSingBox)
			opts.StrictDNS, opts.NodeListOnly = true, list
			out, err := fidelityEngine(src).Convert(t.Context(), opts)
			if err != nil || len(out.Meta.Warnings) != 0 || !strings.Contains(string(out.Body), `"handshake_timeout": "`+raw+`"`) {
				t.Errorf("lost %s, list=%t: %v, %v", raw, list, err, out.Meta.Warnings)
			}
			if got := fixtureOutbounds(t, string(out.Body), list)["V"]["tls"].(map[string]any); got["handshake_timeout"] != raw {
				t.Errorf("handshake_timeout changed on reimport: %v", got)
			}
		}
		checkStrictOmission(t, fidelityEngine(src), ir.TargetClash, "handshake_timeout")
	}
	for _, bad := range []string{`"never"`, `"1d+2s"`, `""`, `-5`, `true`, `[]`, `null`} {
		checkStrictFilter(t, fidelityEngine(tls+`"handshake_timeout":`+bad+`}}]}`), ir.TargetSingBox, "handshake_timeout")
	}
	const credentials = `"client_certificate_path":"/example-only/c.pem","client_key_path":"/example-only/k.pem","client_certificate":["example-only-cert"],"client_key":"example-only-key"`
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetMixed} {
		for _, engine := range []string{"apple", "windows"} {
			e := fidelityEngine(tls + credentials + `,"engine":"` + engine + `"}}]}`)
			for _, field := range []string{"engine", "client_certificate_path", "client_key_path", "client_certificate", "client_key"} {
				checkStrictOmission(t, e, target, field)
			}
			opts := dnsOptions(target)
			out, err := e.Convert(t.Context(), opts)
			diag, diagErr := e.Inspect(t.Context(), opts)
			if err != nil || diagErr != nil || strings.Contains(string(out.Body)+string(diag.Body)+strings.Join(out.Meta.Warnings, ""), "example-only") ||
				strings.Contains(string(out.Body), "client_key") || strings.Contains(string(out.Body), "client_certificate") || strings.Contains(string(out.Body), `"engine"`) {
				t.Errorf("%s: TLS metadata leaked or conversion failed: %v %v", target, err, diagErr)
			}
		}
	}
}

func TestLoonTLSProfileR34(t *testing.T) {
	const ini = "[Proxy]\nn1 = trojan, n.example, 443, password=sample, tls=true, sni=n.example, tls-profile="
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetMixed, ir.TargetSingBox, ir.TargetLoon} {
		for profile, want := range map[string]string{"safari-ios18": "safari", "safari-ios-26": "safari", "chrome147": "chrome", "chrome": "chrome", "default": "", "global": "", "unmapped": ""} {
			e := fidelityEngine(ini + profile + "\n")
			opts := dnsOptions(target)
			versioned := profile == "safari-ios18" || profile == "safari-ios-26" || profile == "chrome147"
			opts.StrictDNS = profile != "unmapped" && !(target == ir.TargetSingBox && versioned)
			if !opts.StrictDNS {
				want = ""
				checkStrictOmission(t, e, target, "client-fingerprint")
				checkStrictOmission(t, e, target, "tls-profile")
			}
			out, err := e.Convert(t.Context(), opts)
			if err != nil || opts.StrictDNS && len(out.Meta.Warnings) != 0 {
				t.Errorf("%s %s: unexpected warnings %v, err %v", target, profile, out.Meta.Warnings, err)
				continue
			}
			p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 || p.Nodes[0].TLS.ClientFingerprint != want {
				t.Errorf("%s %s: expected fingerprint %q on reimport, err %v", target, profile, want, err)
			}
			if target == ir.TargetSingBox && want == "" && strings.Contains(string(out.Body), `"utls":`) {
				t.Errorf("sing-box should omit the uTLS block for %q", profile)
			}
			if target == ir.TargetLoon && strings.Contains(string(out.Body), "tls-profile="+profile) != (want != "") {
				t.Errorf("unexpected Loon profile on round trip: %s", profile)
			}
		}
	}
	// REALITY cannot omit uTLS. Never silently substitute its default
	// Chrome profile for an explicitly requested versioned profile.
	const reality = "[Proxy]\nok = trojan, ok.example, 443, password=sample\nV = vless, n.example, 443, username=" + r32ID + ", public-key=" + r32Key + ", tls-profile="
	checkStrictFilter(t, fidelityEngine(reality+"safari-ios18\n"), ir.TargetSingBox, "client-fingerprint")
	for _, fp := range strings.Fields("firefox120 safari16 chrome_psk chrome_padding_psk_shuffle chrome_pq") {
		src := "proxies:\n  - {name: n, type: trojan, server: n.example, port: 443, password: sample, client-fingerprint: " + fp + "}\n"
		opts := dnsOptions(ir.TargetClash)
		opts.StrictDNS = true
		out, err := fidelityEngine(src).Convert(t.Context(), opts)
		if err != nil || len(out.Meta.Warnings) != 0 || !strings.Contains(string(out.Body), "client-fingerprint: "+fp+"\n") {
			t.Errorf("native fingerprint %q lost: %v", fp, err)
		}
	}
}
