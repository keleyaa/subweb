package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestSingBoxAnyTLSOptionsR33(t *testing.T) {
	for _, k := range []string{"idle_session_check_interval", "idle_session_timeout", "min_idle_session"} {
		bad := []string{"true", "{}", "[]", `"invalid"`}
		if k == "min_idle_session" {
			bad = append(bad, `"1"`, "1.5", "9223372036854775808", "-9223372036854775808", "-9223372036854775809")
		} else {
			bad = append(bad, "12", "null", `""`, `"1d+2s"`)
		}
		for _, v := range bad {
			t.Run(k+"="+v, func(t *testing.T) {
				src := r33Any + fmt.Sprintf(`%q:%s}]}`, k, v)
				checkStrictFilter(t, fidelityEngine(src), ir.TargetSingBox, k)
			})
		}
	}
	for _, n := range []string{"1.0", "0", "-1", "-9223372036854774784", "9223372036854774784"} {
		got := fixtureOutbounds(t, r33Any+`"min_idle_session":`+n+`}]}`, true)["a"]
		if got["min_idle_session"] == nil {
			t.Errorf("lost min_idle_session=%s", n)
		}
	}
	checkStrictOmission(t, fidelityEngine(r32Clash+"  - {name: a, type: anytls, server: n.example, port: 443, password: demo, min-idle-session: 9223372036854775807}\n"), ir.TargetSingBox, "min-idle-session")
	for _, value := range []string{"1d2h", "-1s", "-1d", "0", "0s", "+1.25d"} {
		src := r33Any + fmt.Sprintf(`"idle_session_check_interval":%[1]q,"idle_session_timeout":%[1]q,"min_idle_session":-1}]}`, value)
		ob := fixtureOutbounds(t, src, true)["a"]
		if ob["idle_session_check_interval"] != value || ob["idle_session_timeout"] != value || ob["min_idle_session"] != float64(-1) {
			t.Errorf("lost options %q: %v", value, ob)
		}
		if strings.HasPrefix(value, "-") {
			checkStrictOmission(t, fidelityEngine(src), ir.TargetClash, "idle_session_timeout")
		}
	}
}

func TestSingBoxQUICOptionsR33(t *testing.T) {
	const tls = `"tls":{"enabled":true,"utls":{"enabled":true,"fingerprint":"chrome"}}`
	for _, src := range []string{
		r32Hy + `"server_port":443}]}`,
		r32Hy2 + `"server_port":443}]}`,
		sb13tu + `}]}`,
		sb13v + `"tls":{"enabled":true},"transport":{"type":"quic"}}]}`,
	} {
		src = r32SG + strings.Replace(strings.TrimPrefix(src, r32SG), `"tls":{"enabled":true}`, tls, 1)
		checkStrictOmission(t, fidelityEngine(src), ir.TargetSingBox, "client-fingerprint")
		if body := convertFixture(t, src, ir.TargetSingBox, true); strings.Contains(string(body), `"utls"`) {
			t.Errorf("uTLS cannot dial a sing-box QUIC transport: %s", body)
		}
	}
	checkStrictFilter(t, fidelityEngine(r33Reality+`false},"transport":{"type":"quic"}}]}`), ir.TargetSingBox, "REALITY")
	src := sb13v + tls + `,"transport":{"type":"ws","path":"/"}}]}`
	if got := fixtureOutbounds(t, src, true)["V"]["tls"].(map[string]any); got["utls"] == nil {
		t.Fatal("lost fingerprint on TLS over TCP")
	}
}

const r33Reality = r32SG + `{"type":"vless","tag":"v","server":"n.example","server_port":443,"uuid":"` + r32ID + `","tls":{"enabled":true,"reality":{"enabled":true,"public_key":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},"disable_sni":`

func TestSingBoxDialOptionsR33(t *testing.T) {
	const prefix = r32Clash + "  - {name: m, type: trojan, server: n.example, port: 443, password: demo, "
	for _, b := range []bool{true, false} {
		src := prefix + fmt.Sprintf("interface-name: en0, disable-sni: %[1]t, tfo: %[1]t, mptcp: %[1]t}\n", b)
		for range 2 {
			ob := fixtureOutbounds(t, src, true)["m"]
			tls, _ := ob["tls"].(map[string]any)
			if ob["bind_interface"] != "en0" || tls["disable_sni"] != b || ob["tcp_fast_open"] != b || ob["tcp_multi_path"] != b {
				t.Errorf("mapped options lost: %v", ob)
			}
			src = string(convertFixture(t, src, ir.TargetSingBox, true))
		}
		wg := fmt.Sprintf(`{"endpoints":[{"type":"wireguard","tag":"wg","private_key":"AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=","address":["10.0.0.2/32"],"peers":[{"address":"192.0.2.1","port":1234,"public_key":"IiMkJSYnKCkqKywtLi8wMTIzNDU2Nzg5Ojs8PT4/QEE=","allowed_ips":["0.0.0.0/0"]}],"tcp_multi_path":%t,"tcp_fast_open":%t,"bind_interface":"en0"}]}`, b, !b)
		var config struct{ Endpoints []map[string]any }
		if err := json.Unmarshal(convertFixture(t, wg, ir.TargetSingBox, true), &config); err != nil || len(config.Endpoints) != 1 {
			t.Fatalf("wireguard: %v %v", config, err)
		}
		ep := config.Endpoints[0]
		if ep["tcp_multi_path"] != b || ep["tcp_fast_open"] != !b || ep["bind_interface"] != "en0" {
			t.Fatalf("lost endpoint options: %v", ep)
		}
	}
	for key, val := range map[string]string{"ip-version": "ipv4", "routing-mark": "29", "max-open-streams": "10", "initial-stream-receive-window": "1030", "congestion-controller-type": "bbr"} {
		checkStrictOmission(t, fidelityEngine(prefix+key+": "+val+"}\n"), ir.TargetSingBox, key)
	}
	checkStrictFilter(t, fidelityEngine(r33Reality+"true}}]}"), ir.TargetSingBox, "disable_sni")
	const mh = r32Clash + "  - {name: m, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, reality-opts: {public-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA}, disable-sni: true}\n"
	checkStrictFilter(t, fidelityEngine(mh), ir.TargetSingBox, "REALITY")
	if ob := fixtureOutbounds(t, r33Reality+"false}}]}", true)["v"]; ob["tls"].(map[string]any)["disable_sni"] != false {
		t.Errorf("explicit false lost: %v", ob)
	}
}

func TestTUICOptionsR33(t *testing.T) {
	const start = `{"outbounds":[{"type":"shadowsocks","tag":"ok","server":"ok.example","server_port":443,"method":"aes-128-gcm","password":"sample"},{"type":"tuic","tag":"u","server":"n.example","server_port":443,"password":"test","tls":{"enabled":true},"uuid":"` + r32ID + `",`
	for _, tc := range []struct {
		key, value string
		uri        bool
	}{
		{"congestion_control", `"bbr"`, true}, {"udp_relay_mode", `"native"`, true}, {"zero_rtt_handshake", "true", false}, {"zero_rtt_handshake", "false", false}, {"heartbeat", `"5s"`, false},
	} {
		src := start + fmt.Sprintf(`%q:%s}]}`, tc.key, tc.value)
		targets := []ir.Target{ir.TargetSurge4, ir.TargetSurge6, ir.TargetSurfboard, ir.TargetQuanX, ir.TargetLoon, ir.TargetClashR}
		for _, target := range append(targets, r33ShareTargets...) {
			t.Run(string(target)+tc.key+tc.value, func(t *testing.T) {
				if ir.IsURIListTarget(target) && target != ir.TargetQuan && tc.uri {
					data := convertFixture(t, src, target, true)
					if ob := fixtureOutbounds(t, string(data), true)["u"]; ob[tc.key] != strings.Trim(tc.value, `"`) {
						t.Errorf("lost TUIC option %s: %v", tc.key, ob)
					}
				} else {
					checkStrictOmission(t, fidelityEngine(src), target, tc.key)
				}
			})
		}
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash} {
			data := convertFixture(t, src, target, true)
			ob := fixtureOutbounds(t, string(data), true)["u"]
			if tc.key == "heartbeat" {
				if got := ob[tc.key]; got != "5s" && got != "5000ms" {
					t.Errorf("%s lost heartbeat: %v", target, got)
				}
			} else if fmt.Sprint(ob[tc.key]) != strings.Trim(tc.value, `"`) {
				t.Errorf("%s lost %s: %v", target, tc.key, ob)
			}
		}
	}
}

func TestCommonTextOptionsR33(t *testing.T) {
	const prefix = "proxies:\n  - {name: ok, udp: true, type: ss, server: ok.example, port: 443, password: test, cipher: aes-128-gcm}\n" + r33VMess + "cipher: auto, tls: true, "
	for _, tc := range []struct{ key, value string }{
		{"mptcp", "true"}, {"mptcp", "false"}, {"smux", "{enabled: true, protocol: smux}"}, {"tfo", "true"}, {"tfo", "false"}, {"client-fingerprint", "chrome"}, {"client-fingerprint", "firefox"},
	} {
		src := prefix + tc.key + ": " + tc.value + "}\n"
		targets := []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetLoon, ir.TargetQuanX, ir.TargetSurfboard}
		for _, target := range append(targets, r33ShareTargets...) {
			t.Run(string(target)+tc.key+tc.value, func(t *testing.T) {
				switch {
				case tc.key == "tfo" && ir.IsTextTarget(target):
					key := "tfo="
					if target == ir.TargetLoon || target == ir.TargetQuanX {
						key = "fast-open="
					}
					data := convertFixture(t, src, target, false)
					if !strings.Contains(string(data), key+tc.value) {
						t.Errorf("missing %s%s", key, tc.value)
					}
					if target != ir.TargetQuanX {
						p, err := parser.ParseSubscription(data, ir.SourceMeta{})
						if err != nil || len(p.Nodes) != 2 || p.Nodes[1].TFO != (tc.value == "true") || !p.Nodes[1].TFOSet {
							t.Errorf("TFO changed on reimport: %v", err)
						}
					}
				case tc.key == "client-fingerprint" && (target == ir.TargetLoon && tc.value == "chrome" || ir.IsURIListTarget(target)):
					data := convertFixture(t, src, target, false)
					p, err := parser.ParseSubscription(data, ir.SourceMeta{})
					if err != nil || len(p.Nodes) != 2 || p.Nodes[1].TLS.ClientFingerprint != tc.value {
						t.Errorf("fingerprint changed on reimport: %v", err)
					}
				default:
					checkStrictOmission(t, fidelityEngine(src), target, tc.key)
				}
			})
		}
	}
}
