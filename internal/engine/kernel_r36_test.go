package engine

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

// TestKernelConfigsR36 checks the same output and diagnostics that can be
// exported to a fresh SUBWEB_R36_DUMP directory for offline kernel checks.
func TestKernelConfigsR36(t *testing.T) {
	dir := os.Getenv("SUBWEB_R36_DUMP")
	if dir != "" {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const (
		mh      = "clash stash"
		yaml    = mh + " clashr"
		both    = mh + " singbox"
		goodURI = "trojan://sample@ok.example:443#good" + "\n"
	)
	check := func(name, targets, src, reason, marker string) {
		for _, dst := range strings.Fields(targets) {
			id := name + "." + dst
			t.Run(id, func(t *testing.T) {
				target := ir.Target(dst)
				input := src
				if reason != "" {
					switch {
					case strings.HasPrefix(src, "proxies:\n"):
						input = r32Clash + strings.TrimPrefix(src, "proxies:\n")
					case strings.HasPrefix(src, "[Proxy]\n"):
						input = r32Surge + strings.TrimPrefix(src, "[Proxy]\n")
					default:
						input = goodURI + src
					}
				}
				e, opts := fidelityEngine(input), dnsOptions(target)
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				diag, err := e.Inspect(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				if dir != "" {
					for suffix, data := range map[string][]byte{"": out.Body, ".diag": diag.Body} {
						if err := os.WriteFile(filepath.Join(dir, id+suffix), data, 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
				var report struct{ OutputNodes int }
				if err := json.Unmarshal(diag.Body, &report); err != nil || report.OutputNodes != 1 || !bytes.Contains(out.Body, []byte(marker)) {
					t.Errorf("want one node and %q, got %d nodes, warnings %v, err %v", marker, report.OutputNodes, out.Meta.Warnings, err)
				}
				if reason == "" {
					if strings.HasPrefix(name, "01-") || strings.HasPrefix(name, "02-") || strings.HasPrefix(name, "03-") {
						opts.StrictDNS = true
						short := name == "01-short" || name == "01-variant-vision" || name == "01-variant-vision-udp443"
						if _, err := e.Convert(t.Context(), opts); err != nil || !short && len(out.Meta.Warnings) != 0 ||
							short && (len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], "忽略")) {
							t.Errorf("valid node: warnings %v, strict error %v", out.Meta.Warnings, err)
						}
						if _, err := e.Inspect(t.Context(), opts); err != nil {
							t.Errorf("valid node: strict inspection error %v", err)
						}
					}
					return
				}
				if bytes.Contains(out.Body, []byte("n.example")) {
					t.Error("incompatible node survived")
				}
				checkStrictFilter(t, e, target, reason)
				single := fidelityEngine(src)
				_, err = single.Convert(t.Context(), opts)
				var ce Error
				if !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "no_nodes" || !strings.Contains(ce.Detail, reason) {
					t.Errorf("missing %q from single-node error: %v", reason, err)
				}
				opts.StrictDNS = true
				if _, err := single.Convert(t.Context(), opts); !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" || !strings.Contains(ce.Detail, reason) {
					t.Errorf("single-node strict error for %q: %v", reason, err)
				}
			})
		}
	}
	reject := func(name, targets, src, reason string) { check(name, targets, src, reason, "ok.example") }
	keep := func(name, targets, src, marker string) { check(name, targets, src, "", marker) }
	const v = "vless://" + r32ID + "@n.example:443?security=tls&type=tcp&sni=leaf.example&flow="
	const node = "proxies:\n  - {name: N, server: n.example, port: 443, "
	const vl = node + "type: vless, uuid: " + r32ID + ", tls: true, flow: "
	reject("01-uri", both, v+"xtls-rprx-direct#V", "flow")
	reject("01-yaml", both, vl+"xtls-rprx-direct}\n", "flow")
	reject("01-spaces", mh, vl+"'xtls rprx vision'}\n", "flow")
	keep("01-short", mh, v+"bogus#V", "flow: bogus")
	reject("01-long", mh, v+"vision-udp443-extra#V", "flow")
	keep("01-vision", both, v+"xtls-rprx-vision#V", "xtls-rprx-vision")
	keep("01-upper", mh, vl+"' XTLS-RPRX-Vision-UDP443 '}\n", "xtls-rprx-vision-udp443")
	reject("01-upper", "singbox", vl+"xtls-rprx-VISION}\n", "flow")
	reject("01-variant-ws", mh, vl+"xtls-rprx-vision, network: ws}\n", "network")
	reject("01-variant-mux", mh, vl+"xtls-rprx-vision-udp443, smux: {enabled: true}}\n", "smux")
	reject("01-variant-cleartext", mh, strings.Replace(vl, "tls: true", "tls: false", 1)+"xtls-rprx-vision}\n", "TLS")
	for _, flow := range []string{"vision", "vision-udp443", "xtls-rprx-visionx", "xtls-rprx-vision-udp443-extra"} {
		keep("01-variant-"+flow, mh, v+flow+"#V", flow)
		reject("01-exact-"+flow, "singbox", v+flow+"#V", "flow")
	}
	const ssr = node + "type: ssr, password: p, "
	for _, field := range []string{"protocol", "cipher", "obfs"} {
		values := map[string]string{"protocol": "origin", "cipher": "aes-128-cfb", "obfs": "plain"}
		values[field] = "bogus"
		p, c, o := values["protocol"], values["cipher"], values["obfs"]
		link := "ssr://" + base64.RawURLEncoding.EncodeToString([]byte("n.example:443:"+p+":"+c+":"+o+":cA/?remarks=Tg"))
		reject("02-uri-"+field, yaml, link, "SSR "+field)
		reject("02-yaml-"+field, yaml, ssr+"protocol: "+p+", cipher: "+c+", obfs: "+o+"}\n", "SSR "+field)
	}
	keep("02-valid", yaml, ssr+"protocol: origin, cipher: aes-128-cfb, obfs: plain}\n", "origin")
	keep("02-upper", yaml, ssr+"protocol: ORIGIN, cipher: AES-128-CFB, obfs: PLAIN}\n", "plain")
	keep("02-chain", yaml, ssr+"protocol: auth_chain_b, cipher: xchacha20, obfs: tls1.2_ticket_fastauth}\n", "auth_chain_b")
	protocols := strings.Fields("origin auth_sha1_v4 auth_aes128_md5 auth_aes128_sha1 auth_chain_a auth_chain_b")
	obfs := strings.Fields("plain http_simple http_post random_head tls1.2_ticket_auth tls1.2_ticket_fastauth")
	for i, cipher := range strings.Fields("none dummy rc4-md5 aes-128-cfb aes-192-cfb aes-256-cfb aes-128-ctr aes-192-ctr aes-256-ctr chacha20 chacha20-ietf xchacha20") {
		raw := "n.example:443:" + protocols[i%len(protocols)] + ":" + cipher + ":" + obfs[i%len(obfs)] + ":cA/?remarks=Tg"
		keep("02-set-"+cipher, "clash", "ssr://"+base64.RawURLEncoding.EncodeToString([]byte(raw)), cipher)
	}
	reject("02-unsupported", yaml, ssr+"protocol: origin, cipher: xchacha20-ietf, obfs: plain}\n", "SSR cipher")

	plugin := func(raw string) string {
		return "ss://YWVzLTEyOC1nY206cA@n.example:443?plugin=" + url.QueryEscape(raw) + "#S"
	}
	ss := func(plugin, mode string) string {
		return node + "type: ss, cipher: aes-128-gcm, password: p, plugin: " + plugin + ", plugin-opts: {mode: " + mode + ", host: h.example}}\n"
	}
	const all = yaml + " singbox"
	reject("03-uri-obfs", all, plugin("obfs-local;obfs=BOGUS;obfs-host=h.example"), "mode")
	reject("03-uri-ws", all, plugin("v2ray-plugin;mode=bogus;host=h.example"), "mode")
	reject("03-yaml-obfs", all, ss("obfs", "bogus"), "mode")
	reject("03-yaml-ws", all, ss("v2ray-plugin", "bogus"), "mode")
	reject("03-ini", all, "[Proxy]\nS = ss, n.example, 443, encrypt-method=aes-128-gcm, password=p, obfs=bogus\n", "mode")
	reject("03-quic-no-tls", "singbox", plugin("v2ray-plugin;mode=quic;tls=false"), "mode")
	reject("03-quic-yaml", mh, plugin("v2ray-plugin;mode=quic;tls"), "mode")
	keep("03-quic-tls", "singbox", plugin("v2ray-plugin;mode=quic;tls"), "mode=quic")
	for _, mode := range []string{"http", "tls"} {
		keep("03-upper-"+mode, all, ss("obfs", strings.ToUpper(mode)), "h.example")
		keep("03-uri-"+mode, both, plugin("obfs-local;obfs="+mode+";obfs-host=h.example"), "h.example")
	}
	keep("03-websocket", all, ss("v2ray-plugin", "websocket"), "websocket")
	keep("03-uri-websocket", both, plugin("v2ray-plugin;mode=websocket;host=h.example;mux=0"), "websocket")
	keep("03-default-obfs", both, plugin("obfs-local;obfs-host=h.example"), "h.example")
	keep("03-default-ws", both, plugin("v2ray-plugin;host=h.example"), "h.example")
	reject("03-invalid-mux", "singbox", plugin("v2ray-plugin;mux=bad"), "MUX")
	reject("03-case-raw", "singbox", plugin("obfs-local;obfs=HTTP"), "mode")
	reject("03-first", "singbox", plugin("v2ray-plugin;mode=bogus;mode=websocket"), "mode")
	keep("03-first-valid", "singbox", plugin("v2ray-plugin;mode=websocket;mode=bogus"), "mode=websocket")
	for _, scheme := range []string{"https", "h3"} {
		src := r36DoH3(scheme)
		keep("04-"+scheme, mh, src, "dns.google/dns-query#h3=true")
		keep("04-"+scheme, "clashr", src, "https://dns.google/dns-query")
		keep("04-"+scheme, "singbox", src, `"type": "h3"`)
	}
	keep("04-doh", both, strings.Replace(r36DoH3("https"), "doh3-server", "doh-server", 1), "dns.google")
	keep("05-disabled", "singbox", r36Disabled, "dns.alidns.com")
	keep("05-disabled", mh, r36Disabled, "fake-ip")
	keep("05-enabled", "singbox", strings.Replace(r36Disabled, "enable: false", "enable: true", 1), "dns-fakeip")
	keep("05-policy", "singbox", r36Disabled+r36Policy, "dns.alidns.com")

	const mieru = node + "type: mieru, username: u, password: p"
	reject("06-conflict", mh, mieru+", port-range: '1000-2000', transport: TCP}\n", "port-range")
	reject("06-transport", mh, mieru+", transport: grpc}\n", "transport")
	keep("06-udp", "clash", mieru+", transport: UDP}\n", "transport: UDP")
	reject("06-udp", "stash", mieru+", transport: UDP}\n", "mieru")
	keep("06-udp-lower", "clash", mieru+", transport: udp}\n", "transport: UDP")
	keep("06-tcp", "clash", mieru+", transport: TCP}\n", "transport: TCP")
	keep("06-lower", "clash", mieru+", transport: tcp}\n", "transport: TCP")
	keep("06-default", "clash", mieru+"}\n", "transport: TCP")
	keep("06-range", "clash", strings.Replace(mieru, "port: 443", "port-range: '1000-2000'", 1)+", transport: TCP}\n", "1000-2000")
	for id, ports := range map[string]string{"list": "443,8443", "single": "443", "space": "443 - 445", "ranges": "443-445,8443-8444"} {
		reject("06-range-"+id, "clash", strings.Replace(mieru, "port: 443", "port-range: '"+ports+"'", 1)+", transport: TCP}\n", "port-range")
	}
	const ini = "[Proxy]\nAL1 = trojan, n.example, 443, password=pw, alpn=h2,h3,"
	keep("07-malformed", both, ini+"abc+def/ghi==\n", "h3")
	keep("07-http", both, ini+"http/1.1\n", "http/1.1")
}

func TestInvalidFlowTextR36(t *testing.T) {
	e := fidelityEngine(r32Clash + "  - {name: v, type: vless, server: n.example, port: 443, uuid: " + r32ID + ", tls: true, flow: xtls-rprx-direct}\n")
	for _, target := range []ir.Target{ir.TargetSurge4, ir.TargetSurge6, ir.TargetSurfboard, ir.TargetQuanX, ir.TargetLoon, ir.TargetClashR} {
		checkStrictFilter(t, e, target, "flow")
	}
}
