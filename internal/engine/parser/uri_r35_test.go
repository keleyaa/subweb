package parser

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR35WireGuardShareKeys(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xfb, 0xff}, 16))
	if !strings.Contains(key, "+") || !strings.Contains(key, "/") || !strings.HasSuffix(key, "=") {
		t.Fatal("fixture must contain the relevant Base64 characters")
	}
	for _, private := range []string{key, url.PathEscape(key)} {
		for _, public := range []string{key, strings.ReplaceAll(key, "+", "%2B")} {
			raw := "wg://" + private + "@[2001:db8::1]:51820?address=192.0.2.2%2F32&publickey=" + public + "&presharedkey=" + key + "#WG"
			node, err := ParseShareURI(raw)
			if err != nil || node.PrivateKey != key || node.PublicKey != key || node.PreSharedKey != key ||
				node.Server != "2001:db8::1" || node.Port != 51820 || node.Name != "WG" {
				t.Fatalf("wireguard key not preserved: %+v, err=%v", node, err)
			}
			if why := ir.WireGuardEndpointIncompatibility(node); why != "" {
				t.Errorf("valid key rejected: %s", why)
			}
		}
	}
	if node, err := ParseShareURI("wireguard://" + key + "@[2001:db8::1]:51820/?publickey=" + key); err != nil || node.PrivateKey != key || node.PublicKey != key {
		t.Errorf("trailing slash dropped a valid WireGuard endpoint: %v", err)
	}
	for _, raw := range []string{
		"wg://host.example:51820", "wg://broken%zz@host.example:51820",
		"wg://private@evil@host.example:51820", "wg://private@host.example:51820/extra",
		"wg://private@host.example:bad", "wg://private@host.example:51820?publickey=%zz",
		"wg://private@host.example:51820%2f.evil", "wg://private@[2001:db8::1]:51820//",
	} {
		if _, err := ParseShareURI(raw); err == nil {
			t.Errorf("accepted malformed WireGuard URI: %q", raw)
		}
	}
}

func TestR35VMessJSONTypedTLSAndNetwork(t *testing.T) {
	if _, err := ParseShareURI("vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"add":true,"port":443,"id":"11111111-1111-4111-8111-111111111111"}`))); err == nil {
		t.Error("boolean server must not turn into the hostname true")
	}
	for _, tls := range []any{true, "TLS", "true", "1"} {
		m := map[string]any{
			"ps": "typed", "add": "n.example", "port": "443",
			"id":  "11111111-1111-4111-8111-111111111111",
			"net": "SPLITHTTP", "path": "/stream", "tls": tls,
			"alpn": []string{"h2", "http/1.1"},
		}
		body, _ := json.Marshal(m)
		node, err := ParseShareURI("vmess://" + base64.StdEncoding.EncodeToString(body))
		if err != nil || !node.TLS.Enabled || node.Transport.Network != "xhttp" ||
			!reflect.DeepEqual(node.TLS.ALPN, []string{"h2", "http/1.1"}) {
			t.Errorf("VMess typed fields changed for TLS=%v: %+v, err=%v", tls, node, err)
		}
	}
}

func TestR35AnnotatedBase64Subscription(t *testing.T) {
	const link = "trojan://sample@n.example:443#Node"
	body := base64.StdEncoding.EncodeToString([]byte(link))
	for _, raw := range []string{
		"# comment https://other.example\n" + body,
		"// comment\n" + body + "\n# trailing comment https://other.example",
		"# header\n" + body[:len(body)/2] + "\n" + body[len(body)/2:] + "\n// trailing comment",
	} {
		profile, err := ParseSubscription([]byte(raw), ir.SourceMeta{})
		if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Server != "n.example" {
			t.Errorf("annotated Base64 rejected: %+v, %v", profile.Nodes, err)
		}
	}
	withTitle, err := ParseSubscription([]byte("# profile-title: Example\n"+body), ir.SourceMeta{})
	if err != nil || withTitle.Meta.ProfileTitle != "Example" {
		t.Errorf("outer profile metadata lost: %q, %v", withTitle.Meta.ProfileTitle, err)
	}
	inner := base64.StdEncoding.EncodeToString([]byte("# profile-title: Inner\n" + link))
	withTitle, err = ParseSubscription([]byte("// comment\n"+inner), ir.SourceMeta{})
	if err != nil || withTitle.Meta.ProfileTitle != "Inner" {
		t.Errorf("inner profile metadata lost: %q, %v", withTitle.Meta.ProfileTitle, err)
	}
	for _, raw := range []string{"# comment https://other.example\n!!!", "// comment\n!!!!", "# only comment"} {
		_, err := ParseSubscription([]byte(raw), ir.SourceMeta{})
		if !errors.Is(err, ErrUnrecognizedFormat) {
			t.Errorf("malformed Base64 accepted: %v", err)
		}
	}
	profile, err := ParseSubscription([]byte("#!MANAGED-CONFIG https://example.invalid\n[General]\ndns-server=1.1.1.1\n"), ir.SourceMeta{})
	if err != nil || !profile.DNS.HasSourceDNS {
		t.Errorf("managed INI must not be consumed as a comment: %v", err)
	}
}

func TestR35ShareQueryPreservesPlus(t *testing.T) {
	const pem = "-----BEGIN ECH CONFIGS-----\n+/8=\n-----END ECH CONFIGS-----"
	for _, sep := range []string{"+", "%20"} {
		raw := strings.ReplaceAll(strings.ReplaceAll(url.QueryEscape(pem), "+", sep), "%2B", "+")
		node, err := ParseShareURI("trojan://sample@n.example:443?echconfig=" + raw)
		if err != nil || node.TLS.ECH.Config != pem {
			t.Errorf("ECH PEM boundary or body changed: %v", err)
		}
	}
	const id = "11111111-1111-4111-8111-111111111111"
	for _, scheme := range []string{"vless", "vmess"} {
		node, err := ParseShareURI(scheme + "://" + id + "@n.example:443?security=tls&ech=+/8=&type=ws&path=%2Fa%2Bb%20c")
		if err != nil || node.TLS.ECH.Config != "+/8=" || node.Transport.Path != "/a+b c" {
			t.Errorf("%s query changed: %+v, err=%v", scheme, node, err)
		}
		encoded, err := ParseShareURI(scheme + "://" + id + "@n.example:443?security=tls&echconfig=%2B%2F8%3D")
		if err != nil || encoded.TLS.ECH.Config != "+/8=" {
			t.Errorf("%s encoded ECH plus changed: %+v, err=%v", scheme, encoded.TLS.ECH, err)
		}
	}
	for _, query := range []string{"v2ray-plugin%3Bpath%3D%2F%2B%20c", "v2ray-plugin;path=/+%20c"} {
		node, err := ParseShareURI("ss://aes-128-gcm:sample@n.example:443/?plugin=" + query)
		if err != nil || node.PluginOpts["path"] != "/+ c" {
			t.Errorf("SIP003 plus/space changed: %+v, err=%v", node, err)
		}
	}
	option := base64.StdEncoding.EncodeToString([]byte("࠾"))
	ssr := base64.RawURLEncoding.EncodeToString([]byte("n.example:443:origin:aes-128-cfb:plain:cHc/?obfsparam=" + option + "&protoparam=" + option))
	node, err := ParseShareURI("ssr://" + ssr)
	if err != nil || node.SSRObfsParam != "࠾" || node.SSRProtocolParam != node.SSRObfsParam {
		t.Errorf("SSR base64 plus was not decoded: %+v, err=%v", node, err)
	}
}
