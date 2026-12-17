package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestFlagEmojiRecognizesBracketedFlags(t *testing.T) {
	for _, name := range []string{"[🇭🇰] Hong Kong", "[ 🇭🇰 ] 香港", "[SS] 🇭🇰 Hong Kong", "[🇭🇰 香港 01 | 增] 香港", "[SS] [🇭🇰] 香港", "[[Premium] 🇭🇰] 香港"} {
		if got := addFlagEmoji(name); got != name {
			t.Errorf("duplicate flag in %q, want %q", got, name)
		}
	}
}

func TestNegativeLookaheadEmojiDisambiguationAndAnyTLSGuard(t *testing.T) {
	nodes := []ir.ProxyNode{
		{Name: "香港 01", Protocol: ir.ProtoAnyTLS, Server: "a.com", Port: 443, TLS: ir.TLSConfig{Enabled: true, Reality: ir.RealityConfig{Enabled: true, PublicKey: "k"}}},
		{Name: "香港 01", Protocol: ir.ProtoTrojan, Server: "b.com", Port: 443},
		{Name: "剩余流量 100GB", Protocol: ir.ProtoTrojan, Server: "c.com", Port: 443},
	}
	out, filtered, err := ProcessNodes(t.Context(), nodes, ir.ConversionOptions{
		Target:     ir.TargetClash,
		Include:    `^(?!.*剩余流量).*$`,
		Emoji:      true,
		AppendType: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Protocol != ir.ProtoTrojan {
		t.Fatalf("expected only Trojan after filtering, got %+v", out)
	}
	if len(filtered) != 2 || filtered[0].Protocol != ir.ProtoAnyTLS || !strings.Contains(filtered[0].Reason, "REALITY") {
		t.Fatalf("expected AnyTLS REALITY incompatibility, got %+v", filtered)
	}
	if !strings.Contains(out[0].Name, "🇭🇰") {
		t.Fatalf("expected HK flag emoji in %q", out[0].Name)
	}
	// Idempotent emoji check
	out2, _, err := ProcessNodes(t.Context(), out, ir.ConversionOptions{Target: ir.TargetClash, Emoji: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out2[0].Name, "🇭🇰") != 1 {
		t.Fatalf("duplicate flag emoji injected: %q", out2[0].Name)
	}
}

func TestDialerReferencesFollowSourceAndRenames(t *testing.T) {
	profiles := []ir.Profile{
		{Nodes: []ir.ProxyNode{
			{Name: "exit", Protocol: ir.ProtoSS, Cipher: "none", DialerProxy: "香港"},
			{Name: "香港", Protocol: ir.ProtoSS, Cipher: "none"},
		}},
		{Nodes: []ir.ProxyNode{
			{Name: "exit", Protocol: ir.ProtoSS, Cipher: "none", DialerProxy: "香港"},
			{Name: "香港", Protocol: ir.ProtoSS, Cipher: "none"},
		}},
	}
	merged := parser.MergeProfiles(profiles)
	out, filtered, err := ProcessNodes(t.Context(), merged.Nodes, ir.ConversionOptions{
		Target: ir.TargetClash, Emoji: true, AppendType: true, Sort: true,
	})
	if err != nil || len(filtered) != 0 || len(out) != 4 {
		t.Fatalf("unexpected output or filtered nodes: %+v, %+v, %v", out, filtered, err)
	}
	for _, node := range out {
		if node.DialerProxy == "" {
			continue
		}
		found := false
		for _, dependency := range out {
			if dependency.Name == node.DialerProxy {
				found = true
				if dependency.SourceIndex != node.SourceIndex {
					t.Fatalf("node %q points at a different subscription: %+v", node.Name, dependency)
				}
				if !strings.Contains(dependency.Name, "🇭🇰") || !strings.HasPrefix(dependency.Name, "[SS]") {
					t.Fatalf("reference did not follow transformed name: %+v", dependency)
				}
			}
		}
		if !found {
			t.Fatalf("no renamed dialer for %+v", node)
		}
	}
}

func TestSingBoxDetoursPreserveSourceAndNeverBecomeDirect(t *testing.T) {
	body := `{"outbounds":[
		{"type":"direct","tag":"plain"},
		{"type":"shadowsocks","tag":"DIRECT","server":"entry.example","server_port":443,"method":"aes-128-gcm","password":"sample"},
		{"type":"shadowsocks","tag":"exit","server":"exit.example","server_port":443,"method":"aes-128-gcm","password":"sample","detour":"DIRECT"},
		{"type":"shadowsocks","tag":"plain-exit","server":"plain.example","server_port":443,"method":"aes-128-gcm","password":"sample","detour":"plain"},
		{"type":"shadowsocks","tag":"missing","server":"missing.example","server_port":443,"method":"aes-128-gcm","password":"sample","detour":"REJECT"}
	]}`
	profile, err := parser.ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	nodes := parser.MergeProfiles([]ir.Profile{profile}).Nodes
	out, filtered, err := ProcessNodes(t.Context(), nodes, ir.ConversionOptions{Target: ir.TargetClash})
	if err != nil || len(filtered) != 1 || len(out) != 3 {
		t.Fatalf("unexpected nodes or filtering: %+v, %+v, %v", out, filtered, err)
	}
	if out[1].DialerProxy != out[0].Name || out[1].DialerProxy == "DIRECT" || out[2].DialerProxy != "" {
		t.Fatalf("detour did not follow renamed source node or plain direct outbound: %+v", out)
	}
	out, filtered, err = ProcessNodes(t.Context(), nodes, ir.ConversionOptions{Target: ir.TargetSingBox})
	if err != nil || len(filtered) != 1 || len(out) != 3 || out[1].DialerProxy != out[0].Name {
		t.Fatalf("sing-box chain did not retain its renamed dependency: %+v, %+v, %v", out, filtered, err)
	}
}

func TestSingBoxAmbiguousDetourDoesNotSelectSupportedNode(t *testing.T) {
	body := `{"outbounds":[
		{"type":"selector","tag":"shared","outbounds":["DIRECT"]},
		{"type":"shadowsocks","tag":"shared","server":"entry.example","server_port":443},
		{"type":"shadowsocks","tag":"exit","server":"exit.example","server_port":443,"detour":"shared"}
	]}`
	profile, err := parser.ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Name != "shared" || len(profile.Meta.Warnings) == 0 {
		t.Fatalf("ambiguous detour was not reported: %+v, %v", profile, err)
	}
}

func TestDialerDependenciesFailClosed(t *testing.T) {
	nodes := []ir.ProxyNode{
		{Name: "missing", Protocol: ir.ProtoSS, DialerProxy: "absent"},
		{Name: "transitive", Protocol: ir.ProtoSS, DialerProxy: "missing"},
		{Name: "cycle-a", Protocol: ir.ProtoSS, DialerProxy: "cycle-b"},
		{Name: "cycle-b", Protocol: ir.ProtoSS, DialerProxy: "cycle-a"},
		{Name: "ambiguous", Protocol: ir.ProtoSS, DialerProxy: "duplicate"},
		{Name: "duplicate", Protocol: ir.ProtoSS},
		{Name: "duplicate", Protocol: ir.ProtoSS},
		{Name: "filtered", Protocol: ir.ProtoSS, DialerProxy: "exclude-me"},
		{Name: "exclude-me", Protocol: ir.ProtoSS},
		{Name: "builtin", Protocol: ir.ProtoSS, DialerProxy: "DIRECT"},
	}
	for i := range nodes {
		nodes[i].Cipher, nodes[i].Password = "aes-128-gcm", "fixture"
	}
	out, filtered, err := ProcessNodes(t.Context(), nodes, ir.ConversionOptions{Target: ir.TargetClash, Exclude: "^exclude-me$"})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 7 || len(out) != 3 {
		t.Fatalf("expected only unambiguous nodes, got %+v and %+v", out, filtered)
	}
	for _, n := range out {
		if n.Name == "builtin" && n.DialerProxy != "DIRECT" {
			t.Fatalf("builtin dialer changed: %+v", n)
		}
	}

	out, filtered, err = ProcessNodes(t.Context(), nodes, ir.ConversionOptions{Target: ir.TargetSingBox})
	if err != nil || len(out) != 5 || len(filtered) != 5 {
		t.Fatalf("sing-box dependency resolution returned unexpected nodes: %+v, %+v, %v", out, filtered, err)
	}
}

func TestSingBoxDropsChainsToIncompleteWireGuard(t *testing.T) {
	nodes := []ir.ProxyNode{
		{Name: "entry", Protocol: ir.ProtoWireGuard, PrivateKey: "AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=", PublicKey: "AgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fICE="},
		{Name: "exit", Protocol: ir.ProtoSS, Cipher: "aes-128-gcm", Password: "fixture", DialerProxy: "entry"},
		{Name: "other", Protocol: ir.ProtoSS, Cipher: "aes-128-gcm", Password: "fixture"},
	}
	out, filtered, err := ProcessNodes(t.Context(), nodes, ir.ConversionOptions{Target: ir.TargetSingBox})
	if err != nil || len(out) != 1 || out[0].Name != "other" || len(filtered) != 2 {
		t.Fatalf("incomplete dependency was retained: %+v, %+v, %v", out, filtered, err)
	}
}

func TestNodeNamesAvoidBuiltinsAndGeneratedGroups(t *testing.T) {
	nodes := []ir.ProxyNode{
		{Name: "DIRECT", Protocol: ir.ProtoSS, Cipher: "none"},
		{Name: "🚀 节点选择", Protocol: ir.ProtoSS, Cipher: "none"},
		{Name: "uses-group-name", Protocol: ir.ProtoSS, Cipher: "none", DialerProxy: "🚀 节点选择"},
	}
	out, filtered, err := ProcessNodes(t.Context(), nodes, ir.ConversionOptions{Target: ir.TargetClash})
	if err != nil || len(filtered) != 0 || len(out) != 3 {
		t.Fatalf("unexpected output: %+v, %+v, %v", out, filtered, err)
	}
	if out[0].Name == "DIRECT" || out[1].Name == "🚀 节点选择" || out[2].DialerProxy != out[1].Name {
		t.Fatalf("reserved names or reference were not updated: %+v", out)
	}
}

func TestProcessNodesReportsBothUserFilters(t *testing.T) {
	nodes := []ir.ProxyNode{
		{Name: "HK 1", Protocol: ir.ProtoSS},
		{Name: "JP 1", Protocol: ir.ProtoSS},
		{Name: "JP 2", Protocol: ir.ProtoSS},
	}
	out, filtered, err := ProcessNodes(t.Context(), nodes, ir.ConversionOptions{Include: "^JP", Exclude: "2$"})
	if err != nil || len(out) != 1 || out[0].Name != "JP 1" || len(filtered) != 2 {
		t.Fatalf("unexpected selection: %+v, %+v, %v", out, filtered, err)
	}
	if filtered[0].Name != "HK 1" || filtered[1].Name != "JP 2" || filtered[0].Reason == filtered[1].Reason {
		t.Fatalf("missing distinct include and exclude reasons: %+v", filtered)
	}
}

func TestProcessNodesHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err := ProcessNodes(ctx, []ir.ProxyNode{{Name: "Regular node"}}, ir.ConversionOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
}

func TestReDoSTimeoutProtection(t *testing.T) {
	evil := strings.Repeat("a", 60) + "!"
	_, _, err := ProcessNodes(t.Context(), []ir.ProxyNode{{Name: evil, Protocol: ir.ProtoSS, Server: "a.com", Port: 443}}, ir.ConversionOptions{
		Include: `^(a+)+$`,
	})
	if err == nil {
		t.Fatal("expected catastrophic backtracking regex to time out")
	}
}

func TestFlagCodesRequireUppercase(t *testing.T) {
	for _, input := range []string{"My Server 01", "Join in Premium", "Free for us 02", "Line 4th", "Can't Stop 03", "Id Node", "us-west", "jp01", "hk01", "hKg", "tw", "can"} {
		if got := addFlagEmoji(input); got != input || ir.IsHKName(input) {
			t.Errorf("ordinary name changed %q to %q", input, got)
		}
	}
	for input, want := range map[string]string{"MY 01": "🇲🇾", "IN 01": "🇮🇳", "US 02": "🇺🇸", "HK01": "🇭🇰", "CAN-01": "🇨🇦", "HKG-02": "🇭🇰", "hong kong": "🇭🇰", "jApAn": "🇯🇵", "tOkYo": "🇯🇵", "TW": "🇹🇼"} {
		if got := addFlagEmoji(input); got != want+" "+input || ir.IsHKName(input) != (want == "🇭🇰") {
			t.Errorf("region recognition %q: %q", input, got)
		}
	}
}
