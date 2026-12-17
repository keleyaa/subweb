package engine

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/renderer"
)

// TestKernelConfigsR35 always checks conversion and inspection. Set
// SUBWEB_R35_DUMP to a new directory to run the real kernels on these exact
// configurations outside the test process. Never download a core in CI.
func TestKernelConfigsR35(t *testing.T) {
	dir := os.Getenv("SUBWEB_R35_DUMP")
	if dir != "" {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const (
		mh     = "clash stash"
		both   = mh + " singbox"
		yaml   = mh + " clashr"
		via    = "custom_proxy_group=Proxy`select`.*\n"
		rules  = "ruleset=DIRECT,[]DOMAIN-SUFFIX,google.com\nruleset=Proxy,[]DOMAIN-SUFFIX,openai.com\n"
		dns    = "dns:\n  enable: true\n  nameserver: ['https://1.1.1.1/dns-query']\n"
		v      = "vless://" + r32ID + "@n.example:443?"
		vision = "flow=xtls-rprx-vision&"
		ws     = "  - {name: v, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, "
	)
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xfb, 0xff}, 16))
	dump := func(t *testing.T, id string, body, diag []byte) {
		t.Helper()
		if dir == "" {
			return
		}
		for suffix, data := range map[string][]byte{"": body, ".diag": diag} {
			if err := os.WriteFile(filepath.Join(dir, id+suffix), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Each end-to-end fixture keeps one node, including the fallback node
	// in ordinary conversions that filter an incompatible peer.
	check := func(name, targets, src, config string, preserve bool, contains string) {
		for _, target := range strings.Fields(targets) {
			id := name + "." + target
			t.Run(id, func(t *testing.T) {
				target := ir.Target(target)
				e, opts := fidelityEngine(src), dnsOptions(target)
				if config != "" {
					e, opts = r32Policy(src, config, target)
				}
				opts.Preserve = preserve
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				diag, err := e.Inspect(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				var report struct{ OutputNodes int }
				if err := json.Unmarshal(diag.Body, &report); err != nil || report.OutputNodes != 1 || !bytes.Contains(out.Body, []byte(contains)) {
					t.Fatalf("expected one node and %q, got %d nodes, warnings %v, err %v", contains, report.OutputNodes, out.Meta.Warnings, err)
				}
				dump(t, id, out.Body, diag.Body)
			})
		}
	}
	for _, mode := range []string{"default", "preserve"} {
		check("01-"+mode, "singbox", r32Clash+dns, via+rules+"ruleset=REJECT,[]FINAL\n", mode == "preserve", `"detour": "Proxy"`)
		check("01-group-"+mode, "singbox", r32Clash+dns, "custom_proxy_group=DenyList`select`[]REJECT\n"+via+rules+"ruleset=DenyList,[]MATCH\n", mode == "preserve", `"detour": "Proxy"`)
	}
	check("01-all-reject", "singbox", r32Clash+dns, via+"ruleset=REJECT,[]FINAL\n", false, `"action": "reject"`)
	check("01-direct", "singbox", r32Clash+dns, via+"ruleset=DIRECT,[]DOMAIN,direct.example\nruleset=REJECT,[]FINAL\n", true, `"detour": "Proxy"`)
	// A completely empty node list is only valid at the renderer boundary.
	const directID = "01-no-proxy.singbox"
	t.Run(directID, func(t *testing.T) {
		plan := ir.CompiledPlan{Target: ir.TargetSingBox, Rules: []ir.Rule{
			{Type: "DOMAIN", Payload: "bad.example", Target: "REJECT"},
			{Type: "DOMAIN-SUFFIX", Payload: "example", Target: "DIRECT"},
			{Type: "MATCH", Target: "REJECT"},
		}}
		body, _, err := renderer.Render(plan, ir.ConversionOptions{Target: ir.TargetSingBox})
		if err != nil {
			t.Fatal(err)
		}
		dump(t, directID, body, []byte(`{"source":"renderer-only","outputNodes":0}`))
	})
	check("02-native", yaml, r32Clash+dns+"  respect-rules: true\n", "", true, "1.1.1.1")
	check("02-default", yaml, r32Clash, "", false, "ok.example")
	check("02-synth", yaml, "[General]\ndns-server = 223.5.5.5\nencrypted-dns-server = https://1.1.1.1/dns-query\n"+r32Surge, "", true, "1.1.1.1")
	check("02-singbox", yaml, strings.TrimSuffix(r32SG, ",")+`],"dns":{"servers":[{"type":"https","tag":"remote","server":"1.1.1.1"}],"final":"remote"}}`, "", true, "1.1.1.1")
	check("03-tls", both, v+vision+"security=tls&type=tcp#V", "", true, "xtls-rprx-vision")
	check("03-reality", both, v+vision+"security=reality&pbk="+r32Key+"&sid=01&sni=public.example&fp=chrome#V", "", true, r32Key)
	for _, network := range []string{"ws", "grpc", "xhttp"} {
		check("03-filter-"+network, both, r32Clash+ws+"flow: xtls-rprx-vision, network: "+network+"}\n", "", true, "ok.example")
	}
	check("03-filter-mux", both, r32Clash+ws+"flow: xtls-rprx-vision, smux: {enabled: true}}\n", "", true, "ok.example")
	check("04-wg", both, "wg://"+key+"@n.example:51820?address=192.0.2.2%2F32&publickey="+key+"&presharedkey="+key+"#WG", "", true, key)
	check("04-ech", both, v+"security=tls&sni=public.example&ech="+echListR34+"#V", "", true, echListR34[:32])
	check("05-ws", both, "proxies:\n"+ws+"network: WS, ws-opts: {path: /ws, headers: {Host: ws.example}}}\n", "", true, "ws.example")
	check("05-fast", "clash", "proxies:\n"+ws+"network: WS, ws-opts: {path: /ws, v2ray-http-upgrade: true, v2ray-http-upgrade-fast-open: true}}\n", "", true, "v2ray-http-upgrade-fast-open: true")
	check("05-xhttp", "clash", "proxies:\n"+ws+"network: XHTTP, xhttp-opts: {path: /x, mode: auto}}\n", "", true, "path: /x")
	check("05-hysteria", "clash", "proxies:\n  - {name: h, type: hysteria, server: n.example, port: 443, auth-str: sample, up: 10, down: 20, protocol: ' WeChat-Video '}\n", "", true, "protocol: wechat-video")
	for label, mode := range map[string]string{"lower": "http", "upper": "HTTP"} {
		check("05-snell-"+label, both, "proxies:\n  - {name: S, type: snell, server: n.example, port: 443, psk: sample, version: 4, obfs-opts: "+mode+"}\n", "", true, "obfs")
	}
	check("06-ws", both, "[Proxy]\nT = trojan, n.example, 443, YWJjZA==, ws=TRUE, path=/ws, tls=TRUE, skip-cert-verify=TRUE\n", "", true, "/ws")
	check("06-snell", both, "[Proxy]\nS = snell, n.example, 443, YWJjZA==, version=4, obfs=HTTP\n", "", true, "YWJjZA==")
	check("06-xhttp", "clash", "[Proxy]\nV = vless, n.example, 443, username="+r32ID+", tls=true, transport=xhttp, xhttp-header=host:front.example\n", "", true, "front.example")
	check("06-ss", both, "[Proxy]\nS = ss, n.example, 443, aes-128-gcm, YWJjZA==, obfs=HTTP, obfs-host=host.example\n", "", true, "YWJjZA==")
	check("06-mieru", "clash", "[Proxy]\nM = mieru, n.example, 443, alpn=h2,h3,user,YWJjZA==\n", "", true, "YWJjZA==")
	const wg = `{"endpoints":[{"type":"wireguard","tag":"WG","address":["192.0.2.2/32"],"private_key":"` + wgPrivate + `",`
	const peer = `"allowed_ips":["0.0.0.0/0"]}]}]}`
	check("07-top", both, wg+`"server":"top.example","server_port":51820,"peer_public_key":"`+wgPublic+`","peers":[{`+peer, "", true, "top.example")
	check("07-peer", both, wg+`"peers":[{"server":"peer.example","server_port":51820,"public_key":"`+wgPublic+`",`+peer, "", true, "peer.example")
	check("07-invalid", both, r32SG+`{"type":"wireguard","tag":"bad","peers":[{"port":70000}]}]}`, "", true, "ok.example")
	vmess := func(network, tls string) string {
		data := `{"ps":"V","add":"n.example","port":443,"id":"` + r32ID + `","aid":0,"net":"` + network + `","tls":` + tls + `,"path":"/stream","alpn":["h2","http/1.1"]}`
		return "vmess://" + base64.StdEncoding.EncodeToString([]byte(data))
	}
	check("08-bool", both, vmess("WS", "true"), "", true, "http/1.1")
	check("08-splithttp", "clash", vmess("splithttp", `"TLS"`), "", true, "xhttp-opts")
	const h2 = r33VMess + "cipher: auto, tls: true, network: h2, h2-opts: {path: /stream, headers: {host: host.example"
	check("09-host", yaml, "proxies:\n"+h2+"}}}\n", "", true, "host.example")
	check("09-filter", yaml, r32Clash+h2+", X-Test: abc}}}\n", "", true, "ok.example")
	check("09-header", "singbox", "proxies:\n"+h2+", X-Test: abc}}}\n", "", true, "X-Test")
	check("09-snell-ech", "singbox", r32Surge+"S = snell, n.example, 443, psk=sample, version=4, ech-config="+echListR34+"\n", "", true, "ok.example")
	check("10-comment", both, "# see https://example.invalid\n"+base64.StdEncoding.EncodeToString([]byte("trojan://sample@n.example:443#T"))+"\n// end\n", "", true, "n.example")
	check("10-ecs", "singbox", r32Clash+"dns:\n  nameserver: ['https://1.1.1.1/dns-query#ECS=192.0.2.0/24&ECS-Override=TRUE']\n", "", true, "192.0.2.0/24")
	check("14-url-regex", both, r32Clash, via+"ruleset=Proxy,[]URL-REGEX,^https://example.com/path\nruleset=Proxy,[]FINAL\n", false, "ok.example")
}
