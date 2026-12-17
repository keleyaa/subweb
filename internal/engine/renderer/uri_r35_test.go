package renderer

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestR35ShareURIRoundTripLiteralPlusAndSpace(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xfb, 0xff}, 16))
	for _, raw := range []string{
		"wg://" + key + "@n.example:51820?publickey=" + key + "&presharedkey=" + key + "&address=192.0.2.2%2F32#WG",
		"vless://11111111-1111-4111-8111-111111111111@n.example:443?type=ws&security=tls&path=%2Fa%2Bb%20c#V",
		"ss://aes-128-gcm:sample@n.example:443/?plugin=v2ray-plugin%3Bpath%3D%2Fa%2Bb%20c#S",
	} {
		first, err := parser.ParseShareURI(raw)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		encoded, ok := EncodeShareURI(first)
		if !ok {
			t.Fatalf("failed to encode %s", first.Protocol)
		}
		if first.Transport.Path != "" && (!strings.Contains(encoded, "%20") || strings.Contains(encoded, "+")) {
			t.Errorf("space and plus must be escaped in %s", encoded)
		}
		second, err := parser.ParseShareURI(encoded)
		if err != nil {
			t.Fatalf("reparse: %v", err)
		}
		switch first.Protocol {
		case "wireguard":
			if second.PrivateKey != key || second.PublicKey != key || second.PreSharedKey != key {
				t.Error("WireGuard keys changed during round trip")
			}
		case "vless":
			if second.Transport.Path != "/a+b c" {
				t.Errorf("path changed: %q", second.Transport.Path)
			}
		case "ss":
			if second.PluginOpts["path"] != "/a+b c" {
				t.Errorf("plugin path changed: %q", second.PluginOpts["path"])
			}
		}
	}
}
