package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const r33Hy = r32SG + `{"type":"hysteria","tag":"hy","server":"n.example","server_port":443,"up_mbps":10,"down_mbps":10,"tls":{"enabled":true},"auth":`
const r33Any = r32SG + `{"type":"anytls","tag":"a","server":"n.example","server_port":443,"password":"test","tls":{"enabled":true},`

func TestSingBoxAuthAndTimersR33(t *testing.T) {
	for _, tc := range []struct{ auth, key, want string }{{"[65,66,67]", "auth_str", "ABC"}, {"[255,0,128]", "auth", "/wCA"}, {`"QUJD"`, "auth_str", "ABC"}} {
		node := fixtureOutbounds(t, r33Hy+tc.auth+`}]}`, true)["hy"]
		if node[tc.key] != tc.want {
			t.Errorf("lost %s: %v", tc.auth, node)
		}
	}
	for _, bad := range []string{"[256]", "[-1]", "[1.5]", `["1"]`, "true", `"bad!"`} {
		checkStrictFilter(t, fidelityEngine(r33Hy+bad+`}]}`), ir.TargetSingBox, "auth")
	}
	for _, duration := range []string{"1d", "1d2h3.5s", "+0.5d", "-1d", "-3.5s", "2h1d30m", "1.25d1ms"} {
		src := sb13v + fmt.Sprintf(`"transport":{"type":"grpc","idle_timeout":%q,"ping_timeout":%q}}]}`, duration, duration)
		node := fixtureOutbounds(t, src, true)["V"]
		tr, _ := node["transport"].(map[string]any)
		if tr["idle_timeout"] != duration || tr["ping_timeout"] != duration {
			t.Errorf("lost timer %q: %v", duration, tr)
		}
		src = r32Hy2 + fmt.Sprintf(`"server_port":443,"hop_interval":%q}]}`, duration)
		if got := fixtureOutbounds(t, src, true)["hy"]["hop_interval"]; got != duration {
			t.Errorf("lost hop %s: %v", duration, got)
		}
	}
	for _, bad := range []string{"d", "1dd", "1.2.3d", "1d-2s", "1day", "999999999999999d", "1d2", "1msd"} {
		src := sb13v + fmt.Sprintf(`"transport":{"type":"grpc","idle_timeout":%q}}]}`, bad)
		checkStrictFilter(t, fidelityEngine(src), ir.TargetSingBox, "idle_timeout")
	}
	for _, tc := range []struct{ src, field string }{
		{r32Hy2 + `"server_port":443,"hop_interval":"1d"}]}`, "hop-interval: 86400"},
		{r33Any + `"idle_session_timeout":"1d"}]}`, "idle-session-timeout: 86400"},
		{sb13tu + `,"heartbeat":"1d"}]}`, "heartbeat-interval: 86400000"},
	} {
		if !strings.Contains(string(convertFixture(t, tc.src, ir.TargetClash, true)), tc.field) {
			t.Errorf("missing %q", tc.field)
		}
	}
}

func TestStrictECHPathAndRealityR33(t *testing.T) {
	const src = sb13v + `"tls":{"enabled":true,"ech":{"enabled":true,"config_path":"/local/fixture-only.pem"}}}]}`
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetMixed} {
		e := fidelityEngine(src)
		checkStrictFilter(t, e, target, "ech.config_path")
		o := dnsOptions(target)
		diag, err := e.Inspect(t.Context(), o)
		if err != nil || strings.Contains(string(diag.Body), "fixture-only") {
			t.Errorf("exposed source path %s", target)
		}
		o.Preserve = false
		o.StrictDNS = true
		if _, err := e.Convert(t.Context(), o); err != nil {
			t.Errorf("preserve=0 %s: %v", target, err)
		}
	}
	const vh = r32Clash + "  - {name: v, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, reality-opts: "
	for _, raw := range []string{"{}", "{short-id: ''}"} {
		checkStrictFilter(t, fidelityEngine(vh+raw+"}\n"), ir.TargetClash, "public-key")
	}
	if r := inspectFixture(t, vh+"null}\n", ir.TargetClash); r.OutputNodes != 2 {
		t.Fatalf("null REALITY should not be enabled: %+v", r)
	}
}

func TestMihomoListTypesR33(t *testing.T) {
	for _, tc := range []struct{ option, field string }{
		{"alpn: h2", "alpn"},
		{"network: h2, h2-opts: {host: a}", "h2-opts.host"},
		{"network: http, http-opts: {path: x}", "http-opts.path"},
		{"network: ws, ws-opts: {headers: {Host: [a]}}", "ws-opts.headers"},
		{"network: xhttp, xhttp-opts: {headers: {X-Test: [a]}}", "xhttp-opts.headers"},
		{"network: http, http-opts: {headers: {Host: a}}", "http-opts.headers"},
		{"allowed-ips: '10.0.0.0/8'", "allowed-ips"},
		{"peers: [{allowed-ips: '10.0.0.0/8'}]", "peers[0].allowed-ips"},
	} {
		src := r32Clash + r33VMess + "cipher: auto, " + tc.option + "}\n"
		checkStrictFilter(t, fidelityEngine(src), ir.TargetClash, tc.field)
	}
	for _, opts := range []string{"network: http, http-opts: {path: [x], headers: {X-Test: [value]}}", "network: ws, ws-opts: {headers: {X-Test: value}}"} {
		src := r32Clash + r33VMess + "cipher: auto, alpn: [h2], tls: true, " + opts + "}\n"
		if body := string(convertFixture(t, src, ir.TargetClash, true)); !strings.Contains(body, "X-Test") || !strings.Contains(body, "value") {
			t.Errorf("headers lost: %s", opts)
		}
	}
}
