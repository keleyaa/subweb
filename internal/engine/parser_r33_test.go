package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestMihomoNodeErrorsR33(t *testing.T) {
	const wg = "type: wireguard, server: wg.example, port: 443, "
	const tr = "type: trojan, server: t.example, password: sample, "
	const ws = tr + "port: 443, network: ws, ws-opts: "
	for _, tc := range []struct{ options, path string }{
		{wg + "reserved: true", "reserved"},
		{wg + "reserved: bad", "reserved"},
		{wg + "peers: [{server: p.example, port: 70000, public-key: ccc}]", "peers[0].port"},
		{wg + "peers: [{server: p.example, port: 443, reserved: [0, -1, 0]}]", "peers[0].reserved"},
		{tr + "port: 70000", "port"},
		{tr + "port: 0", "port"},
		{tr + "port: 443.5", "port"},
		{ws + "{max-early-data: -1}", "ws-opts.max-early-data"},
		{ws + "{max-early-data: 4294967296}", "ws-opts.max-early-data"},
		{ws + "{early-data-header-name: 1}", "ws-opts.early-data-header-name"},
		{ws + "{headers: {Host: true}}", "ws-opts.headers"},
		{"type: hysteria, server: n.example, port: 443, auth: bad", "auth"},
		{"type: mieru, server: n.example, port-range: '1-70000'", "port-range"},
		{"type: hysteria2, password: test, server: n.example, port: 443, ports: '1-70000'", "ports"},
		{"type: ss, server: n.example, port: 443, password: sample, cipher: aes-128-gcm, udp-over-tcp: true, udp-over-tcp-version: 3", "udp-over-tcp-version"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			node := "  - {name: usable, " + tc.options + "}\n"
			src := "proxies:\n" + node
			opt := dnsOptions(ir.TargetClash)
			var ce Error
			if _, err := fidelityEngine(src).Convert(t.Context(), opt); !errors.As(err, &ce) || ce.Code != "no_nodes" || ce.Status != 400 || !strings.Contains(ce.Detail, tc.path) {
				t.Errorf("single node: %v", err)
			}
			r := inspectFixture(t, src, ir.TargetClash)
			if r.InputNodes != 1 || r.OutputNodes != 0 || !strings.Contains(strings.Join(r.Warnings, " "), tc.path) {
				t.Errorf("diagnostic: %+v", r)
			}
			checkStrictFilter(t, fidelityEngine(r32Clash+node), ir.TargetClash, tc.path)
		})
	}
	for _, port := range []string{"1", "65535", "'443'", "443.0"} {
		src := "proxies:\n  - {name: valid, " + tr + "port: " + port + "}\n"
		if !strings.Contains(string(convertFixture(t, src, ir.TargetClash, true)), "t.example") {
			t.Errorf("lost valid port %s", port)
		}
	}
	for _, src := range []string{"proxies: []\n", "proxies: [false]\n"} {
		var ce Error
		if _, err := fidelityEngine(src).Convert(t.Context(), dnsOptions(ir.TargetClash)); !errors.As(err, &ce) || ce.Code != "no_nodes" {
			t.Errorf("recognized list: %v", err)
		}
	}
}

func TestMihomoPasswordsR33(t *testing.T) {
	for _, value := range []string{`""`, "null"} {
		for _, typ := range []string{"trojan", "ss, cipher: none", "ss, cipher: aes-128-gcm"} {
			src := "proxies:\n  - {name: empty, server: n.example, port: 443, type: " + typ + ", password: " + value + "}\n"
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox} {
				report := inspectFixture(t, src, target)
				bad := typ == "ss, cipher: aes-128-gcm"
				if (report.OutputNodes == 0) != bad || strings.Contains(strings.Join(report.Warnings, " "), "password") != bad {
					t.Errorf("%s %s/%s: %+v", target, typ, value, report)
				}
				if !bad && report.OutputNodes == 1 {
					opts := dnsOptions(target)
					opts.StrictDNS = true
					if out, err := fidelityEngine(src).Convert(t.Context(), opts); err != nil || !strings.Contains(string(out.Body), "n.example") {
						t.Errorf("wrong output %s: %v", target, err)
					}
				}
			}
		}
	}
	for _, typ := range []string{"trojan", "ss, cipher: none", "ss, cipher: aes-128-gcm"} {
		src := "proxies:\n  - {name: absent, type: " + typ + ", server: n.example, port: 443}\n"
		if r := inspectFixture(t, src, ir.TargetClash); r.OutputNodes != 0 || !strings.Contains(strings.Join(r.Warnings, " "), "password") {
			t.Errorf("missing key %s: %+v", typ, r)
		}
	}
}
