package renderer

import (
	"net/url"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestR32ShareEarlyDataQuery(t *testing.T) {
	for _, proto := range []ir.Protocol{ir.ProtoVLESS, ir.ProtoVMess, ir.ProtoTrojan} {
		for _, path := range []string{"/ws?token=?", "/ws?x=a?", "/ws??", "/ws?foo=bar&", "/ws?token=?#frag", "/ws?&", "/ws?a=1&&#f?x", "/ws?ed=word&token=%20&", "/ws?", "/ws"} {
			n := ir.ProxyNode{Name: "sample", Protocol: proto, Server: "n.example", Port: 443, Password: "sample", UUID: "11111111-1111-4111-8111-111111111111", TLS: ir.TLSConfig{Enabled: true}, Transport: ir.TransportConfig{Network: "ws", Path: path, MaxEarlyData: 2048}}
			for round := 0; round < 2; round++ {
				link, ok := EncodeShareURI(n)
				got, err := parser.ParseShareURI(link)
				want := path
				if path == "/ws?" {
					want = "/ws"
				}
				if !ok || err != nil || got.Transport.MaxEarlyData != 2048 || got.Transport.Path != want {
					t.Errorf("%s %q: read back %q, ed=%d (%v)", proto, path, got.Transport.Path, got.Transport.MaxEarlyData, err)
					break
				}
				n = got
			}
		}
	}
}

func TestR32ShareZone(t *testing.T) {
	for _, proto := range []ir.Protocol{ir.ProtoVLESS, ir.ProtoTrojan, ir.ProtoSS, ir.ProtoHysteria2, ir.ProtoHysteria, ir.ProtoTUIC, ir.ProtoAnyTLS, ir.ProtoSOCKS5, ir.ProtoHTTP, ir.ProtoWireGuard} {
		for _, host := range []string{"fe80::1%en0", "[fe80::1%en0]", "fe80::1%25eth0"} {
			n := ir.ProxyNode{Protocol: proto, Name: "local", Server: host, Port: 443, Cipher: "aes-128-gcm", Password: "sample", AuthString: "sample", UUID: "11111111-1111-4111-8111-111111111111", TLS: ir.TLSConfig{Enabled: proto.RequiresTLS()}, PrivateKey: wgPrivate, PublicKey: wgPublic, LocalAddresses: []string{"10.0.0.2/32"}}
			raw, ok := EncodeShareURI(n)
			u, err := url.Parse(raw)
			got, readErr := parser.ParseShareURI(raw)
			want := strings.Trim(host, "[]")
			if !ok || err != nil || u.Hostname() != want || readErr != nil || got.Server != want || !strings.Contains(raw, "["+strings.ReplaceAll(want, "%", "%25")+"]:443") {
				t.Errorf("%s host %q: ok=%v server=%q parse=%v read=%v", proto, host, ok, got.Server, err, readErr)
			}
		}
	}
}

func TestR32SIP003FirstFlagWins(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
		tls, mux  bool
	}{
		{`tls=false;tls=1;mux=false;mux=1`, "mux=0", false, false},
		{`tls=0;tls;path=/p\;tls=true;mux=0;mux`, `path=/p\;tls=true;mux=0`, false, false},
		{`tls;host=a.example;tls=0;mux=true;mux=false`, `tls;host=a.example;mux=1`, true, true},
		{`tls=1;tls=false;mux=1;mux=0`, "tls;mux=1", true, true},
		{`mux;mux=0;tls;tls`, "mux=1;tls", true, true},
	} {
		raw := "ss://aes-128-gcm:sample@n.example:443/?plugin=" + url.QueryEscape("v2ray-plugin;"+tc.raw)
		n, err := parser.ParseShareURI(raw)
		if err != nil {
			t.Fatal(err)
		}
		link, ok := EncodeShareURI(n)
		got, err := parser.ParseShareURI(link)
		if !ok || err != nil || got.PluginRawOptions != tc.want || (got.PluginOpts["tls"] == true) != tc.tls || got.PluginOpts["mux"] != tc.mux {
			t.Errorf("share %q => %q (%v)", tc.raw, got.PluginRawOptions, err)
		}
		ob, ok := singboxOutbound(n)
		if !ok || ob["plugin_opts"] != tc.want {
			t.Errorf("sing-box %q => %v", tc.raw, ob["plugin_opts"])
		}
	}
}

func TestR32InvalidFirstSIP003Flag(t *testing.T) {
	for _, key := range []string{"tls", "mux"} {
		raw := "ss://aes-128-gcm:sample@n.example:443/?plugin=" + url.QueryEscape("v2ray-plugin;"+key+"=invalid;"+key+"=1")
		n, err := parser.ParseShareURI(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range []ir.Target{ir.TargetSingBox, ir.TargetClash, ir.TargetStash, ir.TargetMixed} {
			if ok, why := ir.SupportsNode(target, n); ok || !strings.Contains(strings.ToLower(why), key) {
				t.Errorf("%s: expected %s, got %v %s", target, key, ok, why)
			}
		}
	}
}
