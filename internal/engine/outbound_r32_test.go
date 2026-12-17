package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const (
	r32ID    = "11111111-1111-4111-8111-111111111111"
	r32Key   = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	r32Clash = "proxies:\n  - {name: usable, udp: true, type: trojan, server: ok.example, port: 443, password: sample}\n"
	r32Surge = "[Proxy]\nusable = trojan, ok.example, 443, password=sample\n"
	r32SG    = `{"outbounds":[{"type":"trojan","tag":"usable","server":"ok.example","server_port":443,"password":"sample","tls":{"enabled":true}},`
)

func TestSingBoxOutboundFieldChecks(t *testing.T) {
	const anyTLS = r32Clash + "  - {name: A, udp: true, type: anytls, server: n.example, port: 443, password: test, tfo: true}\n"
	const tuic = r32SG + `{"type":"tuic","tag":"u","server":"n.example","server_port":443,"password":"test","tls":{"enabled":true},`
	const vmess = r32SG + `{"type":"vmess","tag":"v","server":"n.example","server_port":443,"uuid":"` + r32ID + `","security":`
	for _, tc := range []struct{ src, field string }{
		{anyTLS, "tcp_fast_open"},
		{r32Surge + "A = anytls, n.example, 443, password=test, tfo=true\n", "tcp_fast_open"},
		{r32Surge + "A = anytls, n.example, 443, password=test, tfo=1\n", "tcp_fast_open"},
		{r32SG + `{"type":"anytls","tag":"A","server":"n.example","server_port":443,"tls":{"enabled":true},"password":"test","tcp_fast_open":true}]}`, "tcp_fast_open"},
		{tuic + `"uuid":"no"}]}`, "uuid"},
		{tuic + `"uuid":"` + r32ID + `","congestion_control":"bad"}]}`, "congestion_control"},
		{tuic + `"uuid":"` + r32ID + `","udp_relay_mode":"invalid"}]}`, "udp_relay_mode"},
		{vmess + `"unsupported"}]}`, "security"},
		{r32Clash + "  - {name: V, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, reality-opts: {public-key: " + r32Key + "}, ech-opts: {enable: true, config: AQID}}\n", "ECH"},
		{"trojan://sample@ok.example:443#usable\nvless://" + r32ID + "@n.example:443?security=reality&pbk=" + r32Key + "&ech=AQID#V", "ECH"},
		{r32SG + `{"type":"vless","tag":"V","server":"n.example","server_port":443,"uuid":"` + r32ID + `","tls":{"enabled":true,"reality":{"enabled":true,"public_key":"` + r32Key + `"},"ech":{"enabled":true}}}]}`, "ECH"},
	} {
		t.Run(tc.field, func(t *testing.T) { checkStrictFilter(t, fidelityEngine(tc.src), ir.TargetSingBox, tc.field) })
	}
	for _, force := range []bool{false, true} {
		opts := dnsOptions(ir.TargetSingBox)
		opts.TFO = &force
		opts.StrictDNS = true
		source := strings.Replace(anyTLS, "tfo: true", "tfo: false", 1)
		if !force {
			source = anyTLS
		}
		out, err := fidelityEngine(source).Convert(t.Context(), opts)
		var ce Error
		if force {
			if !errors.As(err, &ce) || ce.Code != "node_incompatible" || ce.Status != 422 {
				t.Errorf("forced on: %v", err)
			}
		} else if err != nil || strings.Contains(string(out.Body), "tcp_fast_open") || !strings.Contains(string(out.Body), `"type": "anytls"`) {
			t.Errorf("forced off: %v", err)
		}
	}
	for _, security := range []string{"AUTO", "none", "zero", "aes-128-cfb", "aes-128-gcm", "chacha20-poly1305"} {
		if got := fixtureOutbounds(t, vmess+`"`+security+`"}]}`, true)["v"]["security"]; got != strings.ToLower(security) {
			t.Errorf("security=%v", got)
		}
	}
}

func TestSnellVersionForMihomo(t *testing.T) {
	const snell = `{"type":"snell","tag":"s","server":"n.example","server_port":443,"version":6,"psk":"example-key-6"}]}`
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		for _, s := range []string{r32SG + snell, r32Surge + "s = snell, n.example, 443, psk=example-key-6, version=6\n"} {
			e := fidelityEngine(s)
			for _, list := range []bool{false, true} {
				for _, preserve := range []bool{false, true} {
					opts := dnsOptions(target)
					opts.NodeListOnly, opts.Preserve = list, preserve
					out, err := e.Convert(t.Context(), opts)
					if err != nil || strings.Contains(string(out.Body), "example-key-6") || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "Snell") {
						t.Errorf("%s list=%v preserve=%v: %v", target, list, preserve, err)
					}
					opts.StrictDNS = true
					_, err = e.Convert(t.Context(), opts)
					var ce Error
					if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" {
						t.Errorf("strict: %v", err)
					}
				}
			}
		}
		for _, version := range []string{"", "version: 1,", "version: 2,"} {
			src := r32Clash + "  - {name: s, type: snell, server: n.example, port: 443, " + version + " psk: example-key-6}\n"
			out, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(target))
			if err != nil || !strings.Contains(string(out.Body), "psk: example-key-6") || !strings.Contains(string(out.Body), "udp: false") {
				t.Errorf("%s implicit UDP %q: %v", target, version, err)
			}
			checkStrictFilter(t, fidelityEngine(strings.Replace(src, "psk:", "udp: true, psk:", 1)), target, "UDP")
		}
		for v := -1; v <= 7; v++ {
			ok, _ := ir.SupportsNode(target, ir.ProxyNode{Protocol: ir.ProtoSnell, Password: "sample-key-12", SnellVersion: v})
			if ok != (v >= 0 && v <= 5) {
				t.Errorf("%s version %d allowed=%t", target, v, ok)
			}
		}
	}
}

func TestR32SurgeStaticECHOnly(t *testing.T) {
	const node = "  - {name: e, udp: true, type: trojan, server: e.example, port: 443, password: test, ech-opts: {enable: true"
	var cases = []string{
		r32Clash + node + "}}\n",
		r32Clash + node + ", query-server-name: lookup.example}}\n",
		r32Clash + node + ", config: ''}}\n",
		r32Clash + node + ", config: '!!'}}\n",
		"trojan://test@ok.example:443#ok\ntrojan://test@e.example:443?ech-query-server-name=lookup.example#e",
		r32SG + `{"type":"trojan","tag":"e","server":"e.example","server_port":443,"password":"test","tls":{"enabled":true,"ech":{"enabled":true}}}]}`,
	}
	for _, p := range []string{"http", "socks5", "ss, cipher: aes-128-gcm, password: test", "snell, udp: true, version: 4, psk: example-key-6", "vmess, udp: true, uuid: " + r32ID} {
		cases = append(cases, r32Clash+"  - {name: e, server: e.example, port: 443, type: "+p+", ech-opts: {enable: true, config: AQID}}\n")
	}
	for _, src := range cases {
		e := fidelityEngine(src)
		checkStrictFilter(t, e, ir.TargetSurge6, "ECH")
		opts := dnsOptions(ir.TargetSurge6)
		opts.NodeListOnly = true
		diag, err := e.Inspect(t.Context(), opts)
		if err != nil || !strings.Contains(string(diag.Body), `"echInputNodes": 1`) || !strings.Contains(string(diag.Body), `"echOutputNodes": 0`) {
			t.Errorf("ECH counters %v", err)
		}
		opts.Preserve, opts.StrictDNS = false, true
		got, err := e.Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(got.Body), "e.example") || strings.Contains(string(got.Body), "ech-config=") {
			t.Errorf("preserve off %v: %s", err, got.Body)
		}
	}
	e := fidelityEngine(r32Clash + node + ", config: AQID}}\n")
	opts := dnsOptions(ir.TargetSurge6)
	opts.StrictDNS = true
	out, err := e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(string(out.Body), "ech-config=AQID") {
		t.Errorf("static: %v", err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil || !strings.Contains(string(diag.Body), `"echOutputNodes": 1`) {
		t.Errorf("static diag %v", err)
	}
}

func TestR32RealityWithoutPublicKey(t *testing.T) {
	const link = "vless://" + r32ID + "@n.example:443?security=reality&flow=xtls-rprx-vision"
	const two = "trojan://sample@ok.example:443#ok\n" + link
	for _, src := range []string{two + "#V", two + "&pbk=#V", two + "&pbk=%20%20#V", strings.Replace(two, "&flow=xtls-rprx-vision", "", 1) + "#V",
		r32SG + `{"type":"vless","tag":"v","server":"n.example","server_port":443,"uuid":"` + r32ID + `","tls":{"enabled":true,"reality":{"enabled":true,"public_key":" "}}}]}`,
		r32Clash + "  - {name: v, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, reality-opts: {public-key: ''}}\n"} {
		e := fidelityEngine(src)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetLoon, ir.TargetQuanX} {
			checkStrictFilter(t, e, target, "REALITY")
		}
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox, ir.TargetMixed} {
		opts := dnsOptions(target)
		opts.StrictDNS = true
		e := fidelityEngine(link + "&pbk=" + r32Key + "&fp=chrome#V")
		diag, err := e.Inspect(t.Context(), opts)
		if err != nil || !strings.Contains(string(diag.Body), `"outputNodes": 1`) {
			t.Errorf("valid %s: %v", target, err)
		}
		_, err = fidelityEngine(link+"#V").Convert(t.Context(), opts)
		var ce Error
		if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" || !strings.Contains(ce.Detail, "pbk") {
			t.Errorf("missing key %s: %v", target, err)
		}
	}
}
