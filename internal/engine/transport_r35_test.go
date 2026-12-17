package engine

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestVisionTransportR35(t *testing.T) {
	const base = r32Clash + "  - {name: V, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, flow: xtls-rprx-vision, "
	const sb = r32SG + `{"type":"vless","tag":"V","server":"n.example","server_port":443,"uuid":"` + r32ID + `","tls":{"enabled":true},"flow":"xtls-rprx-vision","multiplex":{"enabled":true}}]}`
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetMixed, ir.TargetLoon, ir.TargetQuanX} {
		t.Run(string(target), func(t *testing.T) {
			for _, network := range strings.Fields("ws grpc xhttp h2 http httpupgrade quic") {
				e := fidelityEngine(base + "network: " + network + "}\n")
				checkStrictFilter(t, e, target, "flow")
				checkStrictFilter(t, e, target, "network")
			}
			for _, src := range []string{base + "smux: {enabled: true}}\n", sb} {
				e := fidelityEngine(src)
				checkStrictFilter(t, e, target, "flow")
				checkStrictFilter(t, e, target, "multiplex")
			}
			for _, extra := range []string{"smux: {enabled: false}", "reality-opts: {public-key: " + r32Key + ", short-id: '12'}"} {
				out, err := fidelityEngine(base+"network: tcp, "+extra+"}\n").Convert(t.Context(), dnsOptions(target))
				if err != nil {
					t.Fatal(err)
				}
				if target == ir.TargetQuanX {
					if !strings.Contains(string(out.Body), "n.example:443") {
						t.Error("lost valid QuanX Vision node")
					}
					continue
				}
				profile, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
				if err != nil || len(profile.Nodes) != 2 {
					t.Errorf("lost valid Vision node: %v", err)
				}
			}
		})
	}
}

func TestH2PreservationR35(t *testing.T) {
	const prefix = r32Clash + r33VMess + "cipher: auto, tls: true, network: h2, h2-opts: {path: /h2, "
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetClashR, ir.TargetStash} {
		checkStrictFilter(t, fidelityEngine(prefix+"headers: {Host: host.example, X-Test: abc}}}\n"), target, "h2-opts.headers")
		checkStrictFilter(t, fidelityEngine(prefix+"method: POST}}\n"), target, "h2-opts.method")
		for _, fields := range []string{"headers: {hOsT: host.example}", "method: GET, host: [host.example], headers: {host: ignored.example}"} {
			opts := dnsOptions(target)
			opts.StrictDNS = true
			out, err := fidelityEngine(prefix+fields+"}}\n").Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			body := string(out.Body)
			if !strings.Contains(body, "h2-opts:") || !strings.Contains(body, "host.example") || strings.Contains(body, "ignored.example") ||
				strings.Contains(body, "headers:") || strings.Contains(body, "method:") {
				t.Errorf("%s: expected only host and path in h2-opts", target)
			}
		}
	}
}

func TestSnellECHPreservationR35(t *testing.T) {
	const src = r32Surge + "S = snell, n.example, 443, psk=sample, version=4, ech-config=" + echListR34 + "\n"
	checkStrictFilter(t, fidelityEngine(src), ir.TargetSingBox, "ECH")
}

func TestMihomoTransportR35(t *testing.T) {
	const base = r32Clash + "  - {name: v, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, "
	for _, tc := range []struct{ source, network, want string }{
		{base + "network: ' WS ', ws-opts: {path: /ws, headers: {Host: ws.example}}}\n", "ws", "ws.example"},
		{base + "network: XHTTP, xhttp-opts: {path: /x, mode: auto}}\n", "xhttp", "path: /x"},
		{r32Clash + "  - {name: h, type: hysteria, server: n.example, port: 443, auth-str: foo, up: 10, down: 20, protocol: ' WeChat-Video '}\n", "wechat-video", "protocol: wechat-video"},
	} {
		opts := dnsOptions(ir.TargetClash)
		opts.StrictDNS = true
		out, err := fidelityEngine(tc.source).Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), tc.want) {
			t.Errorf("%s missing %q: %v", tc.network, tc.want, err)
			continue
		}
		p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 2 || p.Nodes[1].Transport.Network != tc.network {
			t.Errorf("network %s lost: %v", tc.network, err)
		}
	}
	const fast = "v2ray-http-upgrade-fast-open"
	for _, upgrade := range []string{"false", "true"} {
		src := base + "network: ws, ws-opts: {path: /ws, v2ray-http-upgrade: " + upgrade + ", " + fast + ": true}}\n"
		e := fidelityEngine(src)
		for range 2 {
			out, err := e.Convert(t.Context(), dnsOptions(ir.TargetClash))
			if err != nil || len(out.Meta.Warnings) != 0 || !strings.Contains(string(out.Body), fast+": true") {
				t.Errorf("upgrade %s lost fast-open: %v %v", upgrade, err, out.Meta.Warnings)
				break
			}
			e = fidelityEngine(string(out.Body))
		}
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetStash, ir.TargetMixed} {
			checkStrictOmission(t, fidelityEngine(src), target, fast)
		}
	}
}

func TestMihomoSnellObfsR35(t *testing.T) {
	const base = r32Clash + "  - {name: s, type: snell, server: n.example, port: 443, psk: sample, version: 4, obfs-opts: "
	for _, mode := range []string{"http", "HTTP", " TLS ", "{mode: HTTP, host: front.example}"} {
		src := base + mode + "}\n"
		want := "http"
		if strings.TrimSpace(mode) == "TLS" {
			want = "tls"
		}
		p, err := parser.ParseSubscription([]byte(src), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 2 {
			t.Fatalf("%s: %v", mode, err)
		}
		n := p.Nodes[1]
		if n.Plugin != want || n.Obfs != want || n.PluginOpts["mode"] != want {
			t.Errorf("%q mode not normalized", mode)
		}
		out, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(ir.TargetClash))
		if err != nil || !strings.Contains(string(out.Body), "mode: "+want) || strings.Contains(mode, "host:") && !strings.Contains(string(out.Body), "host: front.example") {
			t.Errorf("%q mode not preserved: %v", mode, err)
		}
		if want == "http" {
			for target, marker := range map[ir.Target]string{ir.TargetSingBox: `"obfs_mode": "http"`, ir.TargetSurge6: "obfs=http"} {
				body, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(target))
				if err != nil || !strings.Contains(string(body.Body), marker) {
					t.Errorf("%s lost %q: %v", target, mode, err)
				}
			}
		}
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSurge6, ir.TargetSingBox} {
		checkStrictFilter(t, fidelityEngine(base+"bogus}\n"), target, "obfs")
	}
}
