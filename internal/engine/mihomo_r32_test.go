package engine

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const r32SSPlugin = r32SG + `{"type":"shadowsocks","tag":"ss","server":"ss.example","server_port":443,"method":"aes-128-gcm","password":"sample","tcp_multi_path":true,"plugin":"v2ray-plugin","plugin_opts":"`

func TestR32MihomoExtraFields(t *testing.T) {
	const source = r32Clash + "  - {name: extra, type: trojan, server: n.example, port: 443, password: sample, mptcp: true, smux: {enabled: true, protocol: smux}, ip-version: ipv4, client-fingerprint: chrome, interface-name: eth99, routing-mark: 29, disable-sni: true, max-open-streams: 10, initial-stream-receive-window: 10000, congestion-controller-type: bbr}\n"
	e := fidelityEngine(source)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetClashR, ir.TargetStash} {
		opts := dnsOptions(target)
		out, err := e.Convert(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"mptcp", "smux", "ip-version", "client-fingerprint", "interface-name", "routing-mark", "disable-sni", "max-open-streams", "initial-stream-receive-window", "congestion-controller-type"} {
			allowed := target != ir.TargetClashR && (target != ir.TargetStash || field != "smux")
			count := strings.Count(string(out.Body), field+":")
			if allowed && count != 1 || !allowed && count != 0 {
				t.Errorf("%s field %s count=%d", target, field, count)
			}
			if !allowed {
				checkStrictOmission(t, e, target, field)
			}
		}
	}
	spx := r32Clash + "  - {name: R, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, reality-opts: {public-key: " + r32Key + ", spider-x: /some}}\n"
	checkStrictOmission(t, fidelityEngine(spx), ir.TargetStash, "spider-x")
}

func TestR32SingBoxMPTCPAndPlugin(t *testing.T) {
	const src = r32SSPlugin + `tls;host=cdn.example;path=/abc;mux=0"}]}`
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		for _, set := range []string{"true", "false"} {
			input := strings.Replace(src, `"tcp_multi_path":true`, `"tcp_multi_path":`+set, 1)
			opts := dnsOptions(target)
			opts.StrictDNS = true
			out, err := fidelityEngine(input).Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"plugin: v2ray-plugin", "mode: websocket", "host: cdn.example", "path: /abc", "tls: true", "mux: false", "mptcp: " + set} {
				if !strings.Contains(string(out.Body), field) {
					t.Errorf("%s: missing %s", target, field)
				}
			}
			ob := fixtureOutbounds(t, string(out.Body), true)["ss"]
			if ob["tcp_multi_path"] != (set == "true") {
				t.Errorf("%s: tcp_multi_path=%v", target, ob["tcp_multi_path"])
			}
		}
		for opts, field := range map[string]string{"mode=quic;tls": "mode", "host=": "host", "path=relative": "path", "mux=bad": "mux", "key=unsupported": "v2ray-plugin"} {
			checkStrictFilter(t, fidelityEngine(r32SSPlugin+opts+`"}]}`), target, field)
		}
		out, err := fidelityEngine(r32SSPlugin+`tls"}]}`).Convert(t.Context(), dnsOptions(target))
		if err != nil || !strings.Contains(string(out.Body), "host: cloudfront.com") || !strings.Contains(string(out.Body), "path: /") || !strings.Contains(string(out.Body), "mux: true") {
			t.Errorf("%s: defaults lost: %v", target, err)
		}
	}
	for opts, field := range map[string]string{"mode=quic": "tls", "mode=bad": "mode", "mux=true": "mux"} {
		checkStrictFilter(t, fidelityEngine(r32SSPlugin+opts+`"}]}`), ir.TargetSingBox, field)
	}
}
