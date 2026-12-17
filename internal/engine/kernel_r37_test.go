package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

// TestKernelConfigsR37 exports the actual mixed-subscription outputs alongside
// their Inspect reports. Use a fresh directory to avoid testing stale files.
func TestKernelConfigsR37(t *testing.T) {
	dir := os.Getenv("SUBWEB_R37_DUMP")
	if dir != "" {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const (
		mh   = "clash stash"
		both = mh + " singbox"
		node = "proxies:\n  - {name: N, server: n.example, port: 443, "
		vl   = node + "type: vless, uuid: " + r32ID + ", tls: true, "
		mi   = node + "type: mieru, username: u, password: p"
	)
	check := func(id, targets, src, reason, warning, marker string) {
		for _, dst := range strings.Fields(targets) {
			name := id + "." + dst
			t.Run(name, func(t *testing.T) {
				input := r32Clash + strings.TrimPrefix(src, "proxies:\n")
				if strings.HasPrefix(src, "[General]") {
					input = src + "usable = trojan, ok.example, 443, password=sample\n"
				} else if !strings.HasPrefix(src, "proxies:\n") {
					input = "trojan://sample@ok.example:443#usable\n" + src
				}
				e, opts := fidelityEngine(input), dnsOptions(ir.Target(dst))
				out, err := e.Convert(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				diag, err := e.Inspect(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				var report inspect.Report
				if err := json.Unmarshal(diag.Body, &report); err != nil {
					t.Fatal(err)
				}
				if dir != "" && (dst == "clash" || dst == "stash" || dst == "singbox") {
					for suffix, data := range map[string][]byte{"": out.Body, ".diag": diag.Body} {
						f, err := os.OpenFile(filepath.Join(dir, name+suffix), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
						if err != nil {
							t.Fatal(err)
						}
						_, err = f.Write(data)
						if err := errors.Join(err, f.Close()); err != nil {
							t.Fatal(err)
						}
					}
				}
				if report.InputNodes != 2 || !bytes.Contains(out.Body, []byte("ok.example")) {
					t.Errorf("expected a candidate and a usable control, got %+v", report)
				}
				t.Logf("kept=%d warnings=%v", report.OutputNodes, out.Meta.Warnings)
				if reason != "" {
					if report.OutputNodes != 1 || len(report.FilteredNodes) != 1 ||
						!strings.Contains(report.FilteredNodes[0].Reason, reason) ||
						!strings.Contains(strings.Join(report.Warnings, " "), reason) ||
						bytes.Contains(out.Body, []byte("n.example")) {
						t.Errorf("expected rejection for %q, got %+v", reason, report)
					}
					checkStrictFilter(t, e, opts.Target, reason)
					_, err = fidelityEngine(src).Convert(t.Context(), opts)
					var ce Error
					if !errors.As(err, &ce) || ce.Code != "no_nodes" || ce.Status != 400 || !strings.Contains(ce.Detail, reason) {
						t.Errorf("single-node error for %q: %v", reason, err)
					}
					return
				}
				if report.OutputNodes != 2 || len(report.FilteredNodes) != 0 || !bytes.Contains(out.Body, []byte(marker)) {
					t.Errorf("expected two nodes and %q, got %+v", marker, report)
				}
				for _, warnings := range [][]string{out.Meta.Warnings, report.Warnings} {
					if warning == "" && len(warnings) != 0 || !strings.Contains(strings.Join(warnings, " "), warning) {
						t.Errorf("want warning %q, got %v", warning, warnings)
					}
				}
				opts.StrictDNS = true
				if strict, err := e.Convert(t.Context(), opts); err != nil || !bytes.Equal(strict.Body, out.Body) {
					t.Errorf("strict conversion changed usable output: %v", err)
				}
				if _, err := e.Inspect(t.Context(), opts); err != nil {
					t.Errorf("strict inspection: %v", err)
				}
				if strings.HasPrefix(id, "01-") {
					// Verify both the scalar value and its original YAML type.
					var before, after struct{ Proxies []map[string]any }
					if yaml.Unmarshal([]byte(src), &before) != nil || yaml.Unmarshal(out.Body, &after) != nil || len(after.Proxies) != 2 ||
						after.Proxies[1][marker] != before.Proxies[0][marker] {
						t.Errorf("AnyTLS %s changed during the round trip", marker)
					}
				}
			})
		}
	}
	reject := func(id, targets, src, reason string) { check(id, targets, src, reason, "", "") }
	keep := func(id, targets, src, marker string) { check(id, targets, src, "", "", marker) }

	for _, field := range []string{"idle-session-check-interval", "idle-session-timeout", "min-idle-session"} {
		prefix := node + "type: anytls, password: p, sni: n.example, " + field + ": "
		for i, v := range []string{"bogus", "30s", "'1.5'", "'08'", "''", "true", "'9223372036854775808'"} {
			reject(fmt.Sprintf("01-%s-invalid%d", field, i), "clash", prefix+v+"}\n", field)
		}
		for i, v := range []string{"30", "0", "-1", "'30'", "1.5", "'0x20'"} {
			keep(fmt.Sprintf("01-%s-valid%d", field, i), "clash", prefix+v+"}\n", field)
		}
	}
	const wg = node + "udp: true, type: wireguard, ip: 10.0.0.2, private-key: " + wgPrivate + ", public-key: " + wgPublic + ", mtu: "
	for _, mtu := range []string{"-1", "67", "65536", "70000"} {
		reject("02-invalid-"+mtu, mh, wg+mtu+"}\n", "mtu")
		if mtu != "-1" {
			keep("02-sing-"+mtu, "singbox", wg+mtu+"}\n", `"mtu": `+mtu)
		}
	}
	for _, mtu := range []string{"68", "1420", "65535"} {
		keep("02-valid-"+mtu, mh, wg+mtu+"}\n", "mtu: "+mtu)
	}
	keep("02-default", mh, wg+"0}\n", "n.example")
	const mux = mi + ", transport: TCP, multiplexing: "
	for _, level := range []string{"bogus", "OFF", "multiplexing_low"} {
		reject("03-invalid-"+level, "clash", mux+level+"}\n", "multiplexing")
	}
	for _, level := range strings.Fields("MULTIPLEXING_OFF MULTIPLEXING_LOW MULTIPLEXING_MIDDLE MULTIPLEXING_HIGH MULTIPLEXING_DEFAULT") {
		keep("03-valid-"+level, "clash", mux+level+"}\n", level)
	}
	keep("03-empty", "clash", mux+"''}\n", "n.example")
	for i, mode := range []string{"", "auto", "packet-up", "stream-up", "stream-one", "packet", "bogus", "AUTO", "Packet-Up"} {
		for kind, src := range map[string]string{
			"yaml": vl + "network: xhttp, xhttp-opts: {path: /x, mode: '" + mode + "'}}\n",
			"uri":  "vless://" + r32ID + "@n.example:443?security=tls&type=xhttp&path=/x&mode=" + mode + "#N",
		} {
			id := fmt.Sprintf("04-%s-%d-%s", kind, i, mode)
			switch mode {
			case "":
				keep(id, "clash", src, "network: xhttp")
			case "auto", "packet-up", "stream-up", "stream-one":
				keep(id, "clash", src, "mode: "+mode)
			default:
				reject(id, "clash", src, "xhttp mode")
			}
		}
	}

	for _, flow := range strings.Fields("vision vision-udp443 visionx vision-foo foo-vision bogus direct abcdefghijklmno") {
		src := vl + "flow: " + flow + "}\n"
		check("05-short-"+flow, mh, src, "", "忽略", "flow: "+flow)
		reject("05-exact-"+flow, "singbox", src, "flow")
	}
	for _, flow := range []string{"abcdefghijklmnop", "vision-udp443-extra", "xtls-rprx-direct", "中文中文中文"} {
		reject(fmt.Sprintf("05-long-%d", len(flow))+"-"+flow, both, vl+"flow: "+flow+"}\n", "flow")
	}
	keep("05-vision", both, vl+"flow: xtls-rprx-vision}\n", "xtls-rprx-vision")
	keep("05-canonical", mh, vl+"flow: XTLS-RPRX-VISION}\n", "flow: xtls-rprx-vision")
	keep("05-suffix", mh, vl+"flow: xtls-rprx-visionx}\n", "flow: xtls-rprx-visionx")
	for id, fields := range map[string]string{"ws": "network: ws", "mux": "smux: {enabled: true}", "plain": "tls: false"} {
		prefix := vl
		if id == "plain" {
			prefix = strings.Replace(vl, "tls: true, ", "", 1)
		}
		check("05-short-"+id, "clash", prefix+fields+", flow: vision}\n", "", "忽略", "flow: vision")
		reject("05-full-"+id, mh, prefix+fields+", flow: xtls-rprx-vision}\n", "flow")
	}
	for i, tr := range []string{"TCP", "tcp", "TcP", "UDP", "udp", "uDP"} {
		src := mi + ", transport: " + tr + "}\n"
		keep(fmt.Sprintf("06-single-%d-%s", i, tr), "clash", src, "transport: "+strings.ToUpper(tr))
		keep(fmt.Sprintf("06-range-%d-%s", i, tr), "clash", strings.Replace(src, "port: 443", "port-range: '1000-2000'", 1), "transport: "+strings.ToUpper(tr))
	}
	reject("06-invalid", "clash", mi+", transport: quic}\n", "transport")
	keep("06-loon-tcp", "loon", mi+", transport: TCP}\n", "mieru,n.example,443")
	reject("06-loon-udp", "loon", mi+", transport: UDP}\n", "TCP")
	const ssr = node + "type: ssr, password: p, protocol: origin, obfs: plain, cipher: aes-128-cfb}\n"
	reject("07-ssr", "singbox surge4", ssr, "ssr")
	reject("07-mieru", "singbox surge4 stash", mi+", transport: TCP}\n", "mieru")
	reject("07-xhttp", "singbox", vl+"network: xhttp, xhttp-opts: {mode: auto}}\n", "xhttp")
	keep("07-ssr-allowed", mh, ssr, "type: ssr")
	keep("07-ssr-allowed", "quanx", ssr, "n.example")
	keep("07-ws", "singbox", vl+"network: ws}\n", `"type": "ws"`)

	const plugin = node + "type: ss, cipher: aes-128-gcm, password: p, plugin: v2ray-plugin, plugin-opts: {mode: quic, tls: true}}\n"
	reject("08-yaml-quic", "singbox", plugin, "仅 SIP003")
	keep("08-sip003-quic", "singbox", "ss://YWVzLTEyOC1nY206cA@n.example:443?plugin=v2ray-plugin%3Bmode%3Dquic%3Btls#N", "mode=quic")
	const ini = "[Proxy]\nN = trojan, n.example, 443, password=p\n"
	keep("09-off", both, "[General]\ndoh3-server = off\n"+ini, "n.example")
	keep("09-mixed", both, "[General]\ndoh3-server = OFF\ndns-server = 223.5.5.5\n"+ini, "223.5.5.5")
	const trojan = node + "type: trojan, password: p}\n"
	check("11-implicit", both, trojan+"dns: {nameserver: [223.5.5.5]}\n", "", "未指定 dns.enable", "223.5.5.5")
	keep("11-enabled", both, trojan+"dns: {enable: true, nameserver: [223.5.5.5]}\n", "223.5.5.5")
	for i, host := range []string{"n .example", "n\u00a0.example", "n\u3000.example", "n\t.example", "n\n.example", "n\u007f.example", "n\u0085.example", " n.example"} {
		reject(fmt.Sprintf("12-invalid-%d", i), both, strings.Replace(trojan, "n.example", fmt.Sprintf("%q", host), 1), "server")
	}
	for i, host := range []string{"2001:db8::1", "例子.测试", "xn--fsqu00a.example"} {
		keep(fmt.Sprintf("12-host-%d", i), both, strings.Replace(trojan, "n.example", "'"+host+"'", 1), host)
	}
}

func TestR37NodeWarnings(t *testing.T) {
	const entry = "  - {name: bad, type: ssr, server: n.example, port: 443, password: p, cipher: aes-128-cfb, obfs: plain, protocol: origin}\n"
	e := fidelityEngine(r32Clash + strings.Repeat(entry, 3))
	opts := dnsOptions(ir.TargetSingBox)
	out, err := e.Convert(t.Context(), opts)
	if err != nil || len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], "共 3 次") {
		t.Errorf("expected a single counted protocol warning: %v %v", out.Meta.Warnings, err)
	}
	opts.StrictDNS, opts.Exclude = true, "^bad$"
	if out, err := e.Convert(t.Context(), opts); err != nil || len(out.Meta.Warnings) != 0 {
		t.Errorf("intentional exclusion: warnings %v error %v", out.Meta.Warnings, err)
	}
}

func TestR37DNSOverrides(t *testing.T) {
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
		opts := dnsOptions(target)
		opts.StrictDNS = true
		const src = r32Clash + "dns: {nameserver: [223.5.5.5]}\n"
		verifyDNSR33(t, src, target, "translated", "未指定 dns.enable")
		for _, flags := range [][2]bool{{true, true}, {false, false}} {
			opts.Preserve, opts.NodeListOnly = flags[0], flags[1]
			out, err := fidelityEngine(src).Convert(t.Context(), opts)
			if err != nil || strings.Contains(strings.Join(out.Meta.Warnings, " "), "dns.enable") {
				t.Errorf("%s: inactive preservation: %v %v", target, out.Meta.Warnings, err)
			}
		}
	}
}
