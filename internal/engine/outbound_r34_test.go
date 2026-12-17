package engine

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const r34Other = "trojan://sample@ok.example:443#ok\n"

func TestWireGuardKeyContentR34(t *testing.T) {
	const key = r32Key + "="
	const flat = r32Clash + "  - {name: wg, udp: true, type: wireguard, server: wg.example, port: 51820, ip: 192.0.2.2, private-key: %q, public-key: %q, pre-shared-key: %q}\n"
	const multi = `{"outbounds":[{"type":"trojan","tag":"ok","server":"ok.example","server_port":443,"password":"sample","tls":{"enabled":true}}],"endpoints":[{"type":"wireguard","tag":"wg","address":["192.0.2.2/32"],"private_key":%q,"peers":[{"address":"first.example","port":51820,"public_key":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","allowed_ips":["10.0.0.0/8"]},{"address":"wg.example","port":51821,"public_key":%q,"pre_shared_key":%q,"allowed_ips":["192.0.2.0/24"]}]}]}`
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
		for _, src := range []string{flat, multi} {
			for _, bad := range []string{"bogus", "AAAA", r32Key, "_" + key[1:]} {
				checkStrictFilter(t, fidelityEngine(fmt.Sprintf(src, bad, key, key)), target, "private-key")
				checkStrictFilter(t, fidelityEngine(fmt.Sprintf(src, key, bad, key)), target, "public-key")
				checkStrictFilter(t, fidelityEngine(fmt.Sprintf(src, key, key, bad)), target, "pre-shared-key")
			}
			for _, psk := range []string{"", key} {
				opts := dnsOptions(target)
				opts.StrictDNS = true
				out, err := fidelityEngine(fmt.Sprintf(src, key, key, psk)).Convert(t.Context(), opts)
				if err != nil || !strings.Contains(string(out.Body), "wg.example") || strings.Count(string(out.Body), key) < 2 || (strings.Contains(string(out.Body), "pre-shared-key") || strings.Contains(string(out.Body), "pre_shared_key")) != (psk != "") {
					t.Errorf("%s: failed to retain WireGuard keys (psk=%t): %v", target, psk != "", err)
				}
			}
		}
	}
}

// Public ECHConfigList generated for public.example by sing-box 1.14.9.
const echListR34 = "AEn+DQBFAAAgACBdvUuhYNJ9GsPCl2v7VH/v/fxNicPIV1+e1pmjsAhmDgAMAAEAAQABAAIAAQADAA5wdWJsaWMuZXhhbXBsZQAA"

func TestMihomoECHContentR34(t *testing.T) {
	const uri = "vless://" + r32ID + "@n.example:443?security=tls&ech="
	const mh = r32Clash + "  - {name: E, type: trojan, server: n.example, port: 443, password: test, ech-opts: {enable: true"
	const sb = r32SG + `{"type":"trojan","tag":"E","server":"n.example","server_port":443,"password":"test","tls":{"enabled":true,"ech":{"enabled":true,"config":`
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		for _, src := range []string{
			r34Other + uri + "%21%21%21#E", mh + ", config: ''}}\n", mh + ", config: 'Zh=='}}\n",
			sb + `["!!!"]}}}]}`, sb + `[""]}}}]}`, sb + `[]}}}]}`,
		} {
			checkStrictFilter(t, fidelityEngine(src), target, "ECH")
			opts := dnsOptions(target)
			opts.StrictDNS, opts.Preserve = true, false
			if out, err := fidelityEngine(src).Convert(t.Context(), opts); err != nil || !strings.Contains(string(out.Body), "n.example") || strings.Contains(string(out.Body), "ech-opts") {
				t.Errorf("%s preserve=0: %v", target, err)
			}
		}
		for _, src := range []string{uri + url.QueryEscape(echListR34) + "#E", sb + `["-----BEGIN ECH CONFIGS-----","` + echListR34 + `","-----END ECH CONFIGS-----"]}}}]}`} {
			if !strings.Contains(string(convertFixture(t, src, target, false)), echListR34) {
				t.Errorf("%s: static ECH lost", target)
			}
		}
		for _, suffix := range []string{"", ", query-server-name: lookup.example", ", config: '', query-server-name: lookup.example"} {
			body := string(convertFixture(t, mh+suffix+"}}\n", target, false))
			if !strings.Contains(body, "ech-opts:") || !strings.Contains(body, "enable: true") || suffix != "" && !strings.Contains(body, "lookup.example") {
				t.Errorf("%s: discovery ECH lost", target)
			}
		}
	}
}

func TestRealityKeyContentR34(t *testing.T) {
	link := func(key, sid string) string {
		return "vless://" + r32ID + "@n.example:443?security=reality&fp=chrome&pbk=" + url.QueryEscape(key) + "&sid=" + url.QueryEscape(sid) + "#V"
	}
	for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash, ir.TargetMixed} {
		for _, key := range []string{"not-a-valid-key", r32Key + "=", "+" + r32Key[1:], "/" + r32Key[1:], r32Key[:42], r32Key[:3] + "\n" + r32Key[3:]} {
			checkStrictFilter(t, fidelityEngine(r34Other+link(key, "aa")), target, "public-key")
		}
		for _, sid := range []string{"0123456789abcdef0123", "zzzz", "0", "0123456789abcdef0"} {
			checkStrictFilter(t, fidelityEngine(r34Other+link(r32Key, sid)), target, "short-id")
		}
		for _, sid := range []string{"", "0A", "0123456789abcdef"} {
			opts := dnsOptions(target)
			opts.StrictDNS = true
			out, err := fidelityEngine(link(r32Key, sid)).Convert(t.Context(), opts)
			if err != nil || target != ir.TargetMixed && (!strings.Contains(string(out.Body), r32Key) || !strings.Contains(string(out.Body), sid)) {
				t.Errorf("%s: valid REALITY sid %q lost: %v", target, sid, err)
			}
		}
	}
}

func TestMihomoSSMethodsR34(t *testing.T) {
	link := func(method, password string) string {
		return "ss://" + base64.RawURLEncoding.EncodeToString([]byte(method+":"+password)) + "@n.example:443#S"
	}
	key16 := base64.StdEncoding.EncodeToString(make([]byte, 16))
	key32 := r32Key + "="
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetClashR} {
		for _, tc := range []struct{ method, password string }{
			{"bogus", "sample"}, {"AES-128-GCM", "sample"},
			{"2022-blake3-aes-256-gcm", "AAAA"}, {"2022-blake3-aes-256-gcm", "notbase64"},
			{"2022-blake3-aes-128-gcm", key16 + ":" + key32},
			{"2022-blake3-chacha20-poly1305", key32 + ":" + key32},
			{"2022-blake3-chacha8-poly1305", key32 + ":" + key32},
		} {
			checkStrictFilter(t, fidelityEngine(r34Other+link(tc.method, tc.password)), target, "cipher")
		}
		for _, method := range strings.Fields("aes-128-ctr aes-192-ctr aes-256-ctr aes-128-cfb aes-192-cfb aes-256-cfb rc4-md5 chacha20 chacha20-ietf xchacha20 aes-128-gcm aes-192-gcm aes-256-gcm chacha20-ietf-poly1305 xchacha20-ietf-poly1305 none 2022-blake3-aes-128-gcm 2022-blake3-aes-256-gcm 2022-blake3-chacha20-poly1305 2022-blake3-chacha8-poly1305 aes-128-ccm aes-192-ccm aes-256-ccm aes-128-gcm-siv aes-256-gcm-siv chacha8-ietf-poly1305 xchacha8-ietf-poly1305 lea-128-gcm lea-192-gcm lea-256-gcm rabbit128-poly1305 aegis-128l aegis-256 aez-384 deoxys-ii-256-128") {
			password := "sample"
			switch method {
			case "2022-blake3-aes-128-gcm":
				password = key16 + ":" + key16
			case "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305", "2022-blake3-chacha8-poly1305":
				password = key32
			case "none":
				password = ""
			}
			opts := dnsOptions(target)
			opts.StrictDNS = true
			out, err := fidelityEngine(link(method, password)).Convert(t.Context(), opts)
			if err != nil || !strings.Contains(string(out.Body), "cipher: "+method+"\n") {
				t.Errorf("%s lost %s: %v", target, method, err)
			}
		}
	}
	checkStrictFilter(t, fidelityEngine(r34Other+link("chacha20", "sample")), ir.TargetSingBox, "method")
}
