package engine

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestPacketEncodingTargets(t *testing.T) {
	targets := []ir.Target{
		ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox,
		ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX,
		ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG, ir.TargetQuan,
	}
	e := New(nil, nil)
	for _, proto := range []ir.Protocol{ir.ProtoVMess, ir.ProtoVLESS} {
		for _, target := range targets {
			t.Run(string(proto)+"/"+string(target), func(t *testing.T) {
				var baseline []byte
				for _, value := range []string{"", "xudp", "packetaddr", "garbage"} {
					link := string(proto) + "://11111111-1111-1111-1111-111111111111@proxy.example:443?type=tcp&packetEncoding=" + value + "#node"
					// Keep a supported node even where the target filters VLESS.
					opts := ir.ConversionOptions{Target: target, NodeListOnly: true, SourceURLs: []string{link, "ss://YWVzLTEyOC1nY206dGVzdA@fallback.example:443#fallback"}}
					out, err := e.Convert(t.Context(), opts)
					if err != nil {
						t.Fatal(err)
					}
					diag, err := e.Inspect(t.Context(), opts)
					var r inspect.Report
					if err != nil || json.Unmarshal(diag.Body, &r) != nil || !slices.Equal(r.Warnings, out.Meta.Warnings) ||
						strings.Contains(strings.Join(r.Warnings, " "), "packetEncoding") != (value == "garbage") {
						t.Errorf("value=%q warnings=%v err=%v", value, r.Warnings, err)
					}
					if value == "" {
						baseline = out.Body
					}
					supported, _ := ir.SupportsProtocol(target, proto)
					writable := supported && (target == ir.TargetClash || target == ir.TargetStash || target == ir.TargetSingBox || ir.IsURIListTarget(target))
					if !writable || value == "garbage" {
						if !bytes.Equal(out.Body, baseline) {
							t.Errorf("unexpected %q in output", value)
						}
						continue
					}
					p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
					if err != nil || len(p.Nodes) != 2 || p.Nodes[0].Protocol != proto || p.Nodes[0].PacketEncoding != value {
						t.Errorf("value=%q did not round trip: count=%d err=%v", value, len(p.Nodes), err)
					}
				}
			})
		}
	}
}

func TestPacketEncodingInputFormats(t *testing.T) {
	for _, src := range []string{
		`proxies: [{name: n, type: vmess, server: a.example, port: 443, uuid: test, packet-encoding: garbage}]`,
		`{"outbounds":[{"type":"vless","tag":"n","server":"a.example","server_port":443,"uuid":"test","packet_encoding":"garbage"}]}`,
		"vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"add":"a.example","port":"443","id":"test","packetEncoding":"garbage"}`)),
	} {
		p, err := parser.ParseSubscription([]byte(src), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || p.Nodes[0].PacketEncoding != "" || !strings.Contains(strings.Join(p.Meta.Warnings, " "), "packetEncoding") {
			t.Errorf("format=%s invalid encoding was not dropped with a warning: %v", p.Meta.Format, err)
		}
	}
}

func TestMihomoPacketAlias(t *testing.T) {
	const src = "proxies:\n  - {name: n, udp: true, type: vmess, server: a.example, port: 443, uuid: test, packet-encoding: packet}\n"
	e := New(stubFetcher{src}, nil)
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox, ir.TargetMixed} {
		out, err := e.Convert(t.Context(), ir.ConversionOptions{Target: target, NodeListOnly: true, SourceURLs: []string{"https://source.example/s"}})
		if err != nil {
			t.Fatal(err)
		}
		p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
		want := "packetaddr"
		if target == ir.TargetClash {
			want = "packet"
		}
		if err != nil || len(p.Nodes) != 1 || p.Nodes[0].PacketEncoding != want || len(out.Meta.Warnings) > 0 {
			t.Errorf("%s: packet alias lost: %v", target, err)
		}
	}
}

func TestSingBoxPacketEncodingPresence(t *testing.T) {
	for _, proto := range []string{"vless", "vmess"} {
		for _, value := range []string{"", `""`, "null", `"xudp"`, `"packetaddr"`, `"packet"`, `"garbage"`, "false"} {
			field := ""
			if value != "" {
				field = `,"packet_encoding":` + value
			}
			src := `{"outbounds":[{"type":"` + proto + `","tag":"node","server":"a.example","server_port":443,"uuid":"11111111-1111-1111-1111-111111111111"` + field + `}]}`
			e := dnsFixtureEngine(src)
			for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash, ir.TargetMixed} {
				t.Run(proto+"/"+string(target)+"/"+value, func(t *testing.T) {
					opts := dnsOptions(target)
					opts.NodeListOnly = true
					out, err := e.Convert(t.Context(), opts)
					if err != nil {
						t.Fatal(err)
					}
					diag, err := e.Inspect(t.Context(), opts)
					var r inspect.Report
					if err != nil || json.Unmarshal(diag.Body, &r) != nil || r.OutputNodes != 1 || !slices.Equal(r.Warnings, out.Meta.Warnings) {
						t.Fatalf("inspect: %s %v", diag.Body, err)
					}
					disabled := proto == "vless" && value == `""`
					warn := value == `"garbage"` || value == "false" || disabled && target != ir.TargetSingBox
					if strings.Contains(strings.Join(r.Warnings, " "), "packetEncoding") != warn {
						t.Errorf("warnings=%v", r.Warnings)
					}
					want := map[string]string{`"xudp"`: "xudp", `"packetaddr"`: "packetaddr", `"packet"`: "packet"}[value]
					if want == "packet" && (target == ir.TargetSingBox || target == ir.TargetMixed) {
						want = "packetaddr"
					}
					p, err := parser.ParseSubscription(out.Body, ir.SourceMeta{})
					if err != nil || len(p.Nodes) != 1 || p.Nodes[0].PacketEncoding != want || p.Nodes[0].PacketEncodingDisabled() != (disabled && target == ir.TargetSingBox) {
						t.Fatalf("readback: want %q, disabled=%v: %v", want, disabled, err)
					}
					if target == ir.TargetSingBox {
						var cfg struct{ Outbounds []map[string]json.RawMessage }
						if err := json.Unmarshal(out.Body, &cfg); err != nil || len(cfg.Outbounds) != 1 {
							t.Fatalf("sing-box output: %s", out.Body)
						}
						got, exists := cfg.Outbounds[0]["packet_encoding"]
						if exists != (want != "" || disabled) || (exists && string(got) != `"`+want+`"`) {
							t.Errorf("packet_encoding=%s, present=%v", got, exists)
						}
					}
				})
			}
		}
	}
}
