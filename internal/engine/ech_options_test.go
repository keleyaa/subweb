package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestMihomoECHSwitch(t *testing.T) {
	for _, enable := range []string{"true", "false", ""} {
		for _, config := range []string{"AAEC", "outdated-config", ""} {
			opts := ""
			if enable != "" {
				opts += "enable: " + enable
			}
			if config != "" {
				if opts != "" {
					opts += ", "
				}
				opts += "config: " + config
			}
			for _, tls := range []bool{true, false} {
				src := fmt.Sprintf("proxies:\n  - {name: n, type: vless, uuid: 11111111-1111-1111-1111-111111111111, server: n.example, port: 443, tls: %t, ech-opts: {%s}}\n", tls, opts)
				active := enable == "true"
				e := dnsFixtureEngine(src)
				for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetMixed} {
					for _, keep := range []bool{false, true} {
						t.Run(fmt.Sprintf("%s/%s/tls=%t/keep=%t", target, opts, tls, keep), func(t *testing.T) {
							opt := dnsOptions(target)
							opt.Preserve = keep
							opt.NodeListOnly = true
							out, err := e.Convert(t.Context(), opt)
							// A bare switch has no share-link representation. Both
							// kernels require a decodable static configuration.
							if keep && active && (target == ir.TargetMixed && config == "" || target != ir.TargetMixed && config == "outdated-config") {
								problem, ok := err.(Error)
								if !ok || problem.Code != "no_nodes" {
									t.Fatalf("silent ECH downgrade: %v", err)
								}
								diag, err := e.Inspect(t.Context(), opt)
								var rep inspect.Report
								if err != nil || json.Unmarshal(diag.Body, &rep) != nil || rep.ECHInputNodes != 1 || rep.ECHOutputNodes != 0 || rep.OutputNodes != 0 || len(rep.FilteredNodes) != 1 || !strings.Contains(rep.FilteredNodes[0].Reason, "ECH") {
									t.Errorf("missing ECH diagnosis: %v", err)
								}
								return
							}
							if err != nil {
								t.Fatal(err)
							}
							parsed, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
							if err != nil || len(parsed.Nodes) != 1 {
								t.Fatalf("readback: %v, count=%d", err, len(parsed.Nodes))
							}
							got := parsed.Nodes[0].TLS
							want := keep && active && (target != ir.TargetMixed || config != "")
							if got.Enabled != (tls || active) || got.ECH.Enabled != want || !want && got.ECH.Config != "" {
								t.Errorf("TLS=%t ECH=%+v, want TLS=%t ECH=%t", got.Enabled, got.ECH, tls || active, want)
							}
							var rep inspect.Report
							diag, err := e.Inspect(t.Context(), opt)
							if err != nil || json.Unmarshal(diag.Body, &rep) != nil || (rep.ECHInputNodes == 1) != active || (rep.ECHOutputNodes == 1) != want {
								t.Errorf("inspect ECH %d -> %d, err=%v", rep.ECHInputNodes, rep.ECHOutputNodes, err)
							}
						})
					}
				}
			}
		}
	}
}

func TestSingBoxDisabledTLSDiscardsNestedFields(t *testing.T) {
	const head = `{"outbounds":[{"type":"vmess","tag":"plain","server":"node.example","server_port":443,"uuid":"11111111-1111-1111-1111-111111111111"`
	const tail = `}]}`
	for _, sw := range []string{`"enabled":false,`, ""} {
		src := head + `,"tls":{` + sw + `"server_name":"unused.example","insecure":true,"alpn":["h2"],"utls":{"enabled":true,"fingerprint":"chrome"},"ech":{"enabled":true,"config":["AQID"]},"reality":{"enabled":true,"public_key":"key"},"certificate_public_key_sha256":["pin"]}` + tail
		e, plain := dnsFixtureEngine(src), dnsFixtureEngine(head+tail)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetClashR, ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX, ir.TargetQuan, ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG} {
			o := dnsOptions(target)
			o.NodeListOnly = true
			got, err := e.Convert(t.Context(), o)
			if err != nil {
				t.Fatalf("%s: %v", target, err)
			}
			want, err := plain.Convert(t.Context(), o)
			if err != nil || string(got.Body) != string(want.Body) {
				t.Errorf("%s retained disabled TLS: %s %v", target, got.Body, err)
			}
			r, err := e.Inspect(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			var d inspect.Report
			if json.Unmarshal(r.Body, &d) != nil || d.ECHInputNodes != 0 || d.ECHOutputNodes != 0 || d.OutputNodes != 1 {
				t.Errorf("%s: %s", target, r.Body)
			}
		}
	}
}

func TestRequiredTLSAndImplicitECH(t *testing.T) {
	for _, prefix := range []string{"trojan://pw", "hy2://pw", "hysteria://pw", "anytls://pw", "tuic://11111111-1111-1111-1111-111111111111:pw"} {
		src := prefix + "@node.example:443?security=none#n"
		p, err := parser.ParseSubscription([]byte(src), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || !p.Nodes[0].TLS.Enabled {
			t.Errorf("%s: missing TLS (%v)", prefix, err)
		}
	}
	pin := strings.Repeat("a", 64)
	e := dnsFixtureEngine("hy2://pw@node.example:443?security=none&pinSHA256=" + pin + "#n")
	if _, err := e.Convert(t.Context(), dnsOptions(ir.TargetSingBox)); err == nil {
		t.Fatal("lost mandatory certificate pin")
	}
	if out, err := e.Convert(t.Context(), dnsOptions(ir.TargetMixed)); err != nil || len(out.Body) == 0 {
		t.Fatalf("native pin: %v", err)
	} else if p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{}); err != nil || len(p.Nodes) != 1 || p.Nodes[0].TLS.CertFingerprintSHA256 != pin {
		t.Errorf("native pin not preserved: %v", err)
	}
	for _, src := range []string{
		"vless://11111111-1111-1111-1111-111111111111@node.example:443?ech-query-server-name=ech.example#n",
		"[Proxy]\nn = vmess, node.example, 443, username=11111111-1111-1111-1111-111111111111, ech-config=AAEC\n",
	} {
		e := dnsFixtureEngine(src)
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetSurge6} {
			o := dnsOptions(target)
			o.NodeListOnly = true
			out, err := e.Convert(t.Context(), o)
			if target == ir.TargetSurge6 && strings.HasPrefix(src, "vless:") {
				if err == nil {
					t.Fatal("unsupported VLESS emitted")
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s: %v", target, err)
			}
			body := out.Body
			if target == ir.TargetSurge6 {
				body = append([]byte("[Proxy]\n"), body...)
			}
			p, err := parser.ParseSubscription(body, ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 || !p.Nodes[0].TLS.Enabled || !p.Nodes[0].TLS.ECH.Enabled {
				t.Errorf("%s: %s: %v", target, body, err)
			}
		}
	}
}
