package engine

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSingBoxOutboundEnumsR33(t *testing.T) {
	const vless = "vless://" + r32ID + "@n.example:443?security=tls&"
	const uri = "trojan://sample@ok.example:443#usable\n"
	const sbV = r32SG + `{"type":"vless","tag":"n","server":"n.example","server_port":443,"uuid":"` + r32ID + `",`
	const mhV = r32Clash + "  - {name: n, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, "
	const sbSS = r32SG + `{"type":"shadowsocks","tag":"n","server":"n.example","server_port":443,`
	key16 := base64.StdEncoding.EncodeToString(make([]byte, 16))
	key32 := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, tc := range []struct{ src, field string }{
		{mhV + "client-fingerprint: firefox120}\n", "client-fingerprint"},
		{sbV + `"tls":{"enabled":true,"utls":{"enabled":true,"fingerprint":"bogus"}}}]}`, "client-fingerprint"},
		{uri + vless + "fp=bogus#n", "client-fingerprint"},
		{uri + vless + "flow=xtls-rprx-vision-udp443#n", "flow"},
		{mhV + "flow: xtls-rprx-vision-udp443}\n", "flow"},
		{sbV + `"flow":"bogus","tls":{"enabled":true}}]}`, "flow"},
		{r32Clash + "  - {name: n, type: ss, server: n.example, port: 443, cipher: chacha20, password: sample}\n", "method"},
		{r32Clash + "  - {name: n, type: ss, server: n.example, port: 443, cipher: aes-128-ccm, password: sample}\n", "method"},
		{sbSS + `"method":"2022-blake3-aes-128-gcm","password":"` + key32 + `"}]}`, "method"},
		{sbSS + `"method":"2022-blake3-aes-256-gcm","password":"` + key32 + ":" + key16 + `"}]}`, "method"},
		{sbSS + `"method":"2022-blake3-chacha20-poly1305","password":"` + key32 + ":" + key32 + `"}]}`, "method"},
		{sbSS + `"method":"2022-blake3-aes-256-gcm","password":"!"}]}`, "method"},
	} {
		t.Run(tc.field, func(t *testing.T) { checkStrictFilter(t, fidelityEngine(tc.src), ir.TargetSingBox, tc.field) })
	}
	for _, fp := range strings.Fields("chrome firefox edge safari 360 qq ios android random randomized chrome_psk chrome_psk_shuffle chrome_padding_psk_shuffle chrome_pq chrome_pq_psk") {
		node := fixtureOutbounds(t, mhV+"flow: xtls-rprx-vision, client-fingerprint: '"+fp+"'}\n", true)["n"]
		if node["flow"] != "xtls-rprx-vision" || node["tls"].(map[string]any)["utls"].(map[string]any)["fingerprint"] != fp {
			t.Errorf("lost valid client-fingerprint %s or flow", fp)
		}
	}
	for _, method := range strings.Fields("aes-128-ctr aes-192-ctr aes-256-ctr aes-128-cfb aes-192-cfb aes-256-cfb rc4-md5 chacha20-ietf xchacha20 aes-128-gcm aes-192-gcm aes-256-gcm chacha20-ietf-poly1305 xchacha20-ietf-poly1305 none 2022-blake3-aes-128-gcm 2022-blake3-aes-256-gcm 2022-blake3-chacha20-poly1305") {
		password := "sample"
		switch method {
		case "2022-blake3-aes-128-gcm":
			password = key16 + ":" + key16
		case "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
			password = key32
		case "none":
			password = ""
		}
		node := fixtureOutbounds(t, sbSS+fmt.Sprintf(`"method":%q,"password":%q}]}`, method, password), true)["n"]
		if node["method"] != method || node["password"] != password {
			t.Errorf("lost valid method %s", method)
		}
		mh := r32Clash + fmt.Sprintf("  - {name: n, type: ss, server: n.example, port: 443, cipher: %s, password: %q}\n", method, password)
		node = fixtureOutbounds(t, mh, true)["n"]
		if node["method"] != method || node["password"] != password {
			t.Errorf("lost Mihomo method %s", method)
		}
	}
}

func TestSingBoxSurgeECHR33(t *testing.T) {
	const ss = "s = ss, n.example, 443, encrypt-method=aes-128-gcm, password=sample, ech-config=AQID\n"
	const snell = "b = snell, n.example, 443, version=4, psk=sample, obfs=tls, ech-config=AQID\n"
	for _, bad := range []string{ss, snell, "bad = trojan, n.example, 443, password=sample, ech-config=broken!\n"} {
		checkStrictFilter(t, fidelityEngine(r32Surge+bad), ir.TargetSingBox, "ECH")
	}
	for i, src := range []string{r32Surge + ss, r32Surge + ss + snell} {
		rep := inspectFixture(t, src, ir.TargetSingBox)
		if rep.ECHInputNodes != i+1 || rep.ECHOutputNodes != 0 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != i+1 {
			t.Errorf("unexpected counts %+v", rep)
		}
		if got := fixtureOutbounds(t, src, true); len(got) != 1 || got["usable"] == nil {
			t.Error("unsupported ECH survived")
		}
		opts := dnsOptions(ir.TargetSingBox)
		opts.Preserve = false
		opts.NodeListOnly = true
		out, err := fidelityEngine(src).Convert(t.Context(), opts)
		if err != nil || strings.Count(string(out.Body), `"server": "n.example"`) != i+1 || strings.Contains(string(out.Body), `"ech"`) {
			t.Errorf("preserve=0: %v, %s", err, out.Body)
		}
	}
	for _, line := range []string{"trojan, n.example, 443, password=sample", "https, n.example, 443", "vmess, n.example, 443, username=" + r32ID + ", tls=true"} {
		src := r32Surge + "e = " + line + ", ech-config=AQID\n"
		rep := inspectFixture(t, src, ir.TargetSingBox)
		if rep.ECHInputNodes != 1 || rep.ECHOutputNodes != 1 || !strings.Contains(string(convertFixture(t, src, ir.TargetSingBox, true)), "BEGIN ECH CONFIGS") {
			t.Errorf("ECH lost for %s", line)
		}
	}
}

func TestSurgeSnellObfsR33(t *testing.T) {
	const base = r32Surge + "s = snell, n.example, 443, psk=sample-123456"
	for _, target := range []ir.Target{ir.TargetSurge4, ir.TargetSurge6} {
		for _, tc := range []struct {
			version int
			obfs    string
			warn    bool
		}{
			{1, "tls", false}, {2, "http", false}, {3, "tls", false},
			{4, "http", false}, {4, "tls", true}, {5, "http", false}, {5, "tls", true},
			{6, "", false}, {6, "http", true}, {6, "tls", true},
		} {
			src := fmt.Sprintf("%s, version=%d", base, tc.version)
			if tc.obfs != "" {
				src += ", obfs=" + tc.obfs + ", obfs-host=cdn.example"
			}
			e := fidelityEngine(src + "\n")
			if tc.warn {
				checkStrictOmission(t, e, target, fmt.Sprintf("Snell v%d 使用 obfs=%s", tc.version, tc.obfs))
			}
			opts := dnsOptions(target)
			opts.StrictDNS = !tc.warn
			out, err := e.Convert(t.Context(), opts)
			got := string(out.Body)
			if err != nil || !strings.Contains(got, fmt.Sprintf("version=%d", tc.version)) ||
				tc.obfs != "" && (!strings.Contains(got, "obfs="+tc.obfs) || !strings.Contains(got, "obfs-host=cdn.example")) {
				t.Errorf("%s %+v: obfs or version changed: %v", target, tc, err)
			}
		}
		checkStrictOmission(t, fidelityEngine(base+", obfs=tls\n"), target, "Snell v4 使用 obfs=tls")
	}
	for _, target := range []ir.Target{ir.TargetSurfboard, ir.TargetSingBox} {
		opts := dnsOptions(target)
		opts.StrictDNS = true
		out, err := fidelityEngine(base+", version=4, obfs=tls\n").Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), "n.example") {
			t.Errorf("%s rejected supported Snell v4 TLS obfs: %v", target, err)
		}
	}
}

func TestSnellSourceVersionR33(t *testing.T) {
	const mh = r32Clash + "  - {name: sn, type: snell, server: n.example, port: 443, psk: sample-123456"
	const ini = r32Surge + "sn = snell, n.example, 443, psk=sample-123456\n"
	for _, src := range []string{ini, ini + "sn2 = snell, n2.example, 8443, psk=sample-654321\n"} {
		out, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(ir.TargetSurge6))
		if err != nil {
			t.Fatal(err)
		}
		msg := strings.Join(out.Meta.Warnings, " ")
		if strings.Count(msg, "Snell") != 1 || !strings.Contains(msg, "v4") || !strings.Contains(msg, "Surge") || !strings.Contains(msg, "version") || strings.Contains(msg, "sample-") {
			t.Errorf("missing or repeated INI default guidance: %s", msg)
		}
	}
	for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard} {
		for v := 0; v <= 5; v++ {
			extra := ""
			if v > 0 {
				extra = fmt.Sprintf(", version: %d", v)
			}
			text := string(convertFixture(t, mh+extra+"}\n", target, true))
			if !strings.Contains(text, fmt.Sprintf("version=%d", max(1, v))) {
				t.Errorf("%s %s: %s", target, extra, text)
			}
		}
		if text := string(convertFixture(t, ini, target, true)); !strings.Contains(text, "version=4") {
			t.Errorf("INI default lost: %s", text)
		}
		for _, v := range []string{"-1", "7"} {
			checkStrictFilter(t, fidelityEngine(mh+", version: "+v+"}\n"), target, "Snell")
		}
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		if got := string(convertFixture(t, mh+"}\n", target, true)); strings.Contains(got, "version:") || !strings.Contains(got, "type: snell") {
			t.Errorf("unexpected native version: %s", got)
		}
		if got := string(convertFixture(t, mh+", version: 1}\n", target, true)); !strings.Contains(got, "version: 1") {
			t.Errorf("explicit v1 lost: %s", got)
		}
	}
}
