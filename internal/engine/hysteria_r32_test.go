package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func checkStrictOmission(t *testing.T, e *Engine, target ir.Target, field string) {
	t.Helper()
	opts := dnsOptions(target)
	out, err := e.Convert(t.Context(), opts)
	if err != nil || !strings.Contains(strings.Join(out.Meta.Warnings, " "), field) {
		t.Errorf("%s: missing %s warning (%v, %v)", target, field, out.Meta.Warnings, err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil || !strings.Contains(string(diag.Body), field) {
		t.Errorf("%s: diagnostic missing %s (%v)", target, field, err)
	}
	opts.StrictDNS = true
	for _, run := range []func() (Output, error){func() (Output, error) { return e.Convert(t.Context(), opts) }, func() (Output, error) { return e.Inspect(t.Context(), opts) }} {
		_, err = run()
		var ce Error
		if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" || !strings.Contains(ce.Detail, field) {
			t.Errorf("%s: strict %s: %v", target, field, err)
		}
	}
}

const (
	r32Hy     = r32SG + `{"type":"hysteria","tag":"hy","server":"n.example","auth_str":"sample","tls":{"enabled":true},"up_mbps":10,"down_mbps":30,`
	r32Hy2    = r32SG + `{"type":"hysteria2","tag":"hy","server":"n.example","password":"sample","tls":{"enabled":true},`
	r32HyYAML = "  - {name: hy, type: hysteria2, server: n.example, port: 443, password: sample, "
)

func TestR32HysteriaBandwidth(t *testing.T) {
	for _, key := range []string{"up", "down"} {
		e := fidelityEngine(r32Clash + r32HyYAML + key + ": 500 Kbps}\n")
		for _, target := range []ir.Target{ir.TargetMixed, ir.TargetLoon, ir.TargetSurge6, ir.TargetSurfboard, ir.TargetSingBox, ir.TargetShadowrocket} {
			checkStrictFilter(t, e, target, map[string]string{"up": "UpBandwidth", "down": "DownBandwidth"}[key])
		}
	}
	for value, want := range map[string]string{"10 mbps": "10 Mbps", "10mbps": "10 Mbps", "10.0 Mbps": "10 Mbps", "10.5 Mbps": "10500 Kbps", "10.5": "10500 Kbps", "0.125 MBps": "1 Mbps", "640 KBps": "640 KBps", "0.500001 Gbps": "500001 Kbps"} {
		e := fidelityEngine("proxies:\n" + r32HyYAML + "up: " + value + "}\n")
		opts := dnsOptions(ir.TargetClash)
		opts.StrictDNS = true
		out, err := e.Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), want) {
			t.Errorf("%s: need %s (%v)", value, want, err)
		}
	}
	if got := fixtureOutbounds(t, "hysteria://n.example:443?auth=sample&upmbps=10.5&downmbps=20#hy", true)["hy"]["up"]; got != "10500 Kbps" {
		t.Errorf("v1 URI up: %v", got)
	}
	v1 := strings.Replace(r32HyYAML, "type: hysteria2", "type: hysteria", 1)
	if got := fixtureOutbounds(t, "proxies:\n"+v1+"up: 10.5 Mbps, down: 30}\n", true)["hy"]["up"]; got != "10500 Kbps" {
		t.Errorf("v1 up: %v", got)
	}
}

func TestR32HysteriaIntervals(t *testing.T) {
	for _, prefix := range []string{r32Hy, r32Hy2} {
		for _, interval := range []string{"500ms", "1.5s", "1500ms", "6.5s"} {
			src := prefix + `"server_port":443,"hop_interval":"` + interval + `"}]}`
			if got := fixtureOutbounds(t, src, true)["hy"]["hop_interval"]; got != interval {
				t.Errorf("%s: %v", interval, got)
			}
			checkStrictOmission(t, fidelityEngine(src), ir.TargetClash, "hop_interval")
		}
		src := prefix + `"server_ports":["441:449","500:500"],"hop_interval":"6.5s"}]}`
		ob := fixtureOutbounds(t, src, true)["hy"]
		if ports, ok := ob["server_ports"].([]any); !ok || len(ports) != 2 || ports[0] != "441:449" || ports[1] != "500:500" || ob["server_port"] != nil || ob["hop_interval"] != "6.5s" {
			t.Errorf("bad range %v", ob)
		}
		checkStrictFilter(t, fidelityEngine(strings.Replace(src, "6.5s", "1500ms", 1)), ir.TargetSingBox, "hop_interval")
		whole, err := fidelityEngine(strings.Replace(src, "6.5s", "6s", 1)).Convert(t.Context(), dnsOptions(ir.TargetClash))
		if err != nil || !strings.Contains(string(whole.Body), "hop-interval: 6") {
			t.Errorf("whole interval not preserved %v", err)
		}
	}
	for _, interval := range []string{"6.5", "6.5s"} {
		src := r32Surge + "hy = Hysteria2,n.example,443,password=sample,hop-interval=" + interval + "\n"
		if got := fixtureOutbounds(t, src, true)["hy"]["hop_interval"]; got != "6.5s" {
			t.Errorf("Surge hop %v", got)
		}
	}
}

func TestR32HysteriaGeckoAndMax(t *testing.T) {
	const prefix = r32Hy2 + `"server_ports":["444:450"],"hop_interval":"6s","hop_interval_max":"10s"`
	const src = prefix + `,"obfs":{"type":"gecko","password":"sample","min_packet_size":560,"max_packet_size":1300}}]}`
	ob := fixtureOutbounds(t, src, true)["hy"]
	g, _ := ob["obfs"].(map[string]any)
	if ob["hop_interval_max"] != "10s" || g["min_packet_size"] != float64(560) || g["max_packet_size"] != float64(1300) {
		t.Errorf("Gecko: %v", ob)
	}
	checkStrictOmission(t, fidelityEngine(src), ir.TargetClash, "min_packet_size")
	checkStrictOmission(t, fidelityEngine(src), ir.TargetMixed, "max_packet_size")
	checkStrictFilter(t, fidelityEngine(strings.Replace(src, "1300", "2400", 1)), ir.TargetSingBox, "max_packet_size")
	checkStrictFilter(t, fidelityEngine(strings.Replace(src, "10s", "5s", 1)), ir.TargetSingBox, "hop_interval_max")
	whole, err := fidelityEngine(prefix+`}]}`).Convert(t.Context(), dnsOptions(ir.TargetClash))
	if err != nil || !strings.Contains(string(whole.Body), "6-10") {
		t.Errorf("whole range not preserved %v", err)
	}
	ob = fixtureOutbounds(t, r32Clash+r32HyYAML+"ports: '444-450', hop-interval: '6-10'}\n", true)["hy"]
	if ob["hop_interval"] != "6s" || ob["hop_interval_max"] != "10s" {
		t.Errorf("bad range %v", ob)
	}
}

func TestR32GeckoSizeIsInteger(t *testing.T) {
	const prefix = r32Hy2 + `"server_port":443,"obfs":{"type":"gecko","password":"sample",`
	for _, field := range []string{"min_packet_size", "max_packet_size"} {
		for _, value := range []string{"true", "560.5", `"560"`, "[]", "{}"} {
			src := prefix + `"` + field + `":` + value + `}}]}`
			checkStrictFilter(t, fidelityEngine(src), ir.TargetSingBox, field)
		}
	}
}

func TestR32ZeroHopMaximumIsFixedInterval(t *testing.T) {
	const src = r32Hy2 + `"server_ports":["444:450"],"hop_interval":"6s","hop_interval_max":"0s"}]}`
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		opts := dnsOptions(target)
		opts.StrictDNS = true
		out, err := fidelityEngine(src).Convert(t.Context(), opts)
		if err != nil || !strings.Contains(string(out.Body), "hop-interval: 6\n") {
			t.Errorf("%s: expected a fixed six second interval, err %v", target, err)
		}
	}
	if got := fixtureOutbounds(t, src, true)["hy"]["hop_interval_max"]; got != "0s" {
		t.Errorf("sing-box lost explicit zero upper bound %v", got)
	}
}
