package engine

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const (
	sb13v  = r32SG + `{"tag":"V","type":"vmess","server":"n.example","server_port":443,"uuid":"` + r32ID + `","security":"auto",`
	sb13tu = r32SG + `{"tag":"V","type":"tuic","server":"n.example","server_port":443,"uuid":"` + r32ID + `","password":"sample","tls":{"enabled":true},"udp_over_stream":true`
)

func TestR32SingBoxSnellAndQUIC(t *testing.T) {
	src := r32SG + `{"type":"snell","tag":"sn","server":"n.example","server_port":443,"version":4,"psk":"example-123456","obfs_mode":"tls","obfs_host":"s.example"}]}`
	ob := fixtureOutbounds(t, src, true)["sn"]
	if ob["obfs_mode"] != "tls" || ob["obfs_host"] != "s.example" {
		t.Errorf("lost obfs: %v", ob)
	}
	for _, proto := range []string{"vmess", "trojan", "vless"} {
		prefix := strings.Replace(sb13v, `"vmess"`, `"`+proto+`"`, 1)
		src := prefix + `"password":"sample","tls":{"enabled":true},"transport":{"type":"quic"}}]}`
		tr, _ := fixtureOutbounds(t, src, true)["V"]["transport"].(map[string]any)
		if tr["type"] != "quic" {
			t.Errorf("lost %s quic", proto)
		}
		checkStrictFilter(t, fidelityEngine(strings.Replace(src, `"enabled":true},"transport"`, `"enabled":false},"transport"`, 1)), ir.TargetSingBox, "quic")
	}
}

func TestR32SingBoxExtraOptions(t *testing.T) {
	const tls = `"tls":{"enabled":true,"min_version":"1.2","max_version":"1.3","cipher_suites":["TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"],"curve_preferences":["X25519","P256"],"disable_sni":true,"fragment":true,"fragment_fallback_delay":"300ms","record_fragment":false}`
	const src = sb13v + tls + `,"global_padding":true,"authenticated_length":true,"transport":{"type":"grpc","service_name":"sample","idle_timeout":"2m","ping_timeout":"2.5s","permit_without_stream":true}}]}`
	ob := fixtureOutbounds(t, src, true)["V"]
	tl, _ := ob["tls"].(map[string]any)
	tr, _ := ob["transport"].(map[string]any)
	if ob["global_padding"] != true || ob["authenticated_length"] != true || tl["min_version"] != "1.2" || tl["max_version"] != "1.3" || tl["disable_sni"] != true || tl["fragment"] != true || tl["fragment_fallback_delay"] != "300ms" || tl["record_fragment"] != false || tl["cipher_suites"] == nil || tl["curve_preferences"] == nil || tr["idle_timeout"] != "2m" || tr["ping_timeout"] != "2.5s" || tr["permit_without_stream"] != true {
		t.Errorf("lost fields: %v", ob)
	}
	for _, field := range []string{"global_padding", "authenticated_length", "min_version", "max_version", "cipher_suites", "curve_preferences", "fragment", "fragment_fallback_delay", "idle_timeout", "ping_timeout", "permit_without_stream"} {
		checkStrictOmission(t, fidelityEngine(src), ir.TargetClash, field)
	}
	http := sb13v + `"transport":{"type":"http","idle_timeout":"123ms","ping_timeout":"30s"}}]}`
	tr, _ = fixtureOutbounds(t, http, true)["V"]["transport"].(map[string]any)
	if tr["idle_timeout"] != "123ms" || tr["ping_timeout"] != "30s" {
		t.Errorf("lost http timers: %v", tr)
	}
	const meta = r32SG + `{"type":"anytls","tag":"V","server":"n.example","server_port":443,"password":"sample","tls":{"enabled":true},"client_metadata":"only-in-client-config"}]}`
	if got := fixtureOutbounds(t, meta, true)["V"]["client_metadata"]; got != "only-in-client-config" {
		t.Errorf("client_metadata not retained")
	}
	checkStrictOmission(t, fidelityEngine(meta), ir.TargetClash, "client_metadata")
	diag, err := fidelityEngine(meta).Inspect(t.Context(), dnsOptions(ir.TargetClash))
	if err != nil || strings.Contains(string(diag.Body), "only-in-client-config") {
		t.Errorf("metadata in diagnostic: %v", err)
	}
	if got := fixtureOutbounds(t, sb13tu+`}]}`, true)["V"]["udp_over_stream"]; got != true {
		t.Errorf("udp_over_stream=%v", got)
	}
	checkStrictOmission(t, fidelityEngine(sb13tu+`}]}`), ir.TargetClash, "udp_over_stream")
	for _, mode := range []string{"native", "quic"} {
		checkStrictFilter(t, fidelityEngine(sb13tu+`,"udp_relay_mode":"`+mode+`"}]}`), ir.TargetSingBox, "udp_over_stream")
	}
}

func TestR32SingBoxVersionsAndExtensions(t *testing.T) {
	const prefix = sb13v + `"tls":{"enabled":true,`
	for field, val := range map[string]string{"max_version": `"1.2","ech":{"enabled":true}`, "min_version": `"invalid"`, "curve_preferences": `["bad"]`, "cipher_suites": `["bad"]`, "fragment_fallback_delay": `"bad"`, "fragment": `"yes"`} {
		checkStrictFilter(t, fidelityEngine(prefix+`"`+field+`":`+val+`}}]}`), ir.TargetSingBox, field)
	}
	const ech = prefix + `"min_version":"1.2","ech":{"enabled":true}}}]}`
	checkStrictOmission(t, fidelityEngine(ech), ir.TargetSingBox, "min_version")
	if got := fixtureOutbounds(t, ech, true)["V"]["tls"].(map[string]any)["min_version"]; got != "1.3" {
		t.Errorf("got min_version %v", got)
	}
	src := "vless://" + r32ID + "@n.example:443?security=reality&pbk=" + r32Key + "&spx=%2Ffoo#V"
	checkStrictOmission(t, fidelityEngine(src), ir.TargetSingBox, "spider-x")
}
