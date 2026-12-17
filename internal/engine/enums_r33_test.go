package engine

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/renderer"
)

const r33VMess = "  - {name: v, type: vmess, server: n.example, port: 443, uuid: " + r32ID + ", alterId: 0, "

func TestCrossTargetEnumsR33(t *testing.T) {
	const hy = r32Clash + "  - {name: h, type: hysteria2, server: n.example, port: 443, password: sample, "
	const hySB = r32SG + `{"type":"hysteria2","tag":"h","server":"n.example","server_port":443,"password":"sample","tls":{"enabled":true},"obfs":`
	const vmSB = r32SG + `{"type":"vmess","tag":"v","server":"n.example","server_port":443,"uuid":"` + r32ID + `",`
	const mux = r32Clash + r33VMess + "cipher: auto, smux: {enabled: true, protocol: "
	badLink := "vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"ps":"v","add":"n.example","port":443,"id":"`+r32ID+`","scy":"unsupported"}`))
	for _, tc := range []struct{ src, field string }{
		{r32Clash + r33VMess + "cipher: unsupported}\n", "cipher"},
		{vmSB + `"security":"unsupported"}]}`, "security"},
		{"trojan://sample@ok.example:443#usable\n" + badLink, "security"},
		{hy + "obfs: gecko}\n", "obfs"},
		{hy + "obfs: bogus, obfs-password: test}\n", "obfs"},
		{hySB + `{"type":"salamander"}}]}`, "obfs"},
		{hySB + `{"type":"Gecko","password":"test"}}]}`, "obfs"},
		{hySB + `"gecko"}]}`, "obfs"},
		{hySB + `{"type":"gecko","password":1}}]}`, "obfs.password"},
		{mux + "1}}\n", "smux.protocol"},
		{mux + "SMUX}}\n", "smux.protocol"},
		{mux + "[smux]}}\n", "smux.protocol"},
		{vmSB + `"multiplex":{"enabled":true,"protocol":"bad"}}]}`, "multiplex.protocol"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox, ir.TargetMixed} {
				checkStrictFilter(t, fidelityEngine(tc.src), target, tc.field)
			}
		})
	}
	if _, ok := renderer.EncodeShareURI(ir.ProxyNode{Protocol: ir.ProtoVMess, Server: "n.example", Port: 443, UUID: r32ID, Cipher: "unsupported"}); ok {
		t.Fatal("exported invalid VMess scy")
	}
}

func TestCrossTargetValidEnumsR33(t *testing.T) {
	for _, method := range strings.Fields("auto none zero aes-128-cfb aes-128-gcm chacha20-poly1305") {
		src := "proxies:\n" + r33VMess + "cipher: " + strings.ToUpper(method) + "}\n"
		if got := fixtureOutbounds(t, src, true)["v"]["security"]; got != method {
			t.Errorf("sing-box security %v, want %s", got, method)
		}
		if !strings.Contains(string(convertFixture(t, src, ir.TargetClash, true)), "cipher: "+method) {
			t.Errorf("Clash cipher not normalized for %s", method)
		}
		for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard} {
			if method == "aes-128-cfb" {
				checkStrictFilter(t, fidelityEngine(r32Clash+r33VMess+"cipher: AES-128-CFB}\n"), target, "cipher")
				continue
			}
			wire, want := method, method
			switch method {
			case "zero":
				wire, want = "none", "none"
			case "chacha20-poly1305":
				wire = "chacha20-ietf-poly1305"
			}
			input := src
			for pass := 1; pass <= 2; pass++ {
				body := convertFixture(t, input, target, false)
				p, err := parser.ParseSubscription(body, ir.SourceMeta{})
				if err != nil || len(p.Nodes) != 1 || p.Nodes[0].VMessSecurity() != want || !strings.Contains(string(body), "encrypt-method="+wire) {
					t.Errorf("%s pass %d: lost %s, want %s (%v)", target, pass, method, want, err)
				}
				input = string(body)
			}
		}
		links, err := base64.StdEncoding.DecodeString(string(convertFixture(t, src, ir.TargetMixed, true)))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.TrimSpace(string(links)), "vmess://"))
		var vmess struct{ Scy string }
		if err != nil || json.Unmarshal(raw, &vmess) != nil || vmess.Scy != method {
			t.Errorf("VMess scy %q want %q: %v", vmess.Scy, method, err)
		}
	}
	src := "[Proxy]\nv = vmess, n.example, 443, username=" + r32ID + ", encrypt-method=chacha20-ietf-poly1305\n"
	if got := fixtureOutbounds(t, src, true)["v"]["security"]; got != "chacha20-poly1305" {
		t.Errorf("Surge VMess alias: %v", got)
	}
	for _, proto := range []string{"", "smux", "h2mux", "yamux"} {
		src := "proxies:\n" + r33VMess + "cipher: auto, smux: {enabled: true, protocol: '" + proto + "'}}\n"
		out := fixtureOutbounds(t, src, true)["v"]["multiplex"].(map[string]any)
		if out["enabled"] != true || proto != "" && out["protocol"] != proto {
			t.Errorf("mux %q: %v", proto, out)
		}
	}
	for _, obfs := range []string{"gecko", "salamander"} {
		src := "proxies:\n  - {name: h, type: hysteria2, server: n.example, port: 443, password: sample, obfs: " + obfs + ", obfs-password: test}\n"
		out := fixtureOutbounds(t, src, true)["h"]["obfs"].(map[string]any)
		if out["type"] != obfs || out["password"] != "test" {
			t.Errorf("obfs %q: %v", obfs, out)
		}
	}
}
