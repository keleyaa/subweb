package parser

import (
	"strings"
	"testing"
)

func TestSurgeR35PathAndCase(t *testing.T) {
	n, _, err := parseSurgeProxyLine(`N = trojan, node.example, 443, password=pw, ws=TRUE, path=/ws, tls=TRUE, skip-cert-verify=TRUE, tfo=TRUE`)
	if err != nil || n.Transport.Network != "ws" || n.Transport.Path != "/ws" || !n.TLS.SkipCertVerifySet || !n.TLS.SkipCertVerify || !n.TFO {
		t.Fatalf("path, boolean flags: %+v, %v", n, err)
	}
	n, _, err = parseSurgeProxyLine(`N = trojan, node.example, 443, password=pw, ws=true, path=/legacy, ws-path=/new`)
	if err != nil || n.Transport.Path != "/new" {
		t.Fatalf("ws-path precedence: %+v %v", n, err)
	}
	for _, typ := range []string{"ss", "snell"} {
		line := `N = ` + typ + `, node.example, 443, password=pw, psk=pw, encrypt-method=aes-128-gcm, obfs=HTTP`
		n, _, err := parseSurgeProxyLine(line)
		if err != nil || n.PluginOpts["mode"] != "http" {
			t.Errorf("%s uppercase obfs: %+v %v", typ, n, err)
		}
	}
}

func TestSurgeR35PositionalPaddingAndALPN(t *testing.T) {
	for _, field := range []string{"YWJjZA==", "YWJjZA+=", "YWJjZA/=", "a b=c", "a/b=cd"} {
		key, val, _ := strings.Cut(field, "=")
		if surgeKeyedField(key, val) {
			t.Errorf("positional field %q misidentified as an option", field)
		}
	}
	for _, tc := range []struct{ typ, fields, username, password, alpn string }{
		{"snell", "alpn=h2,h3,abc+def/ghi==,version=4", "", "abc+def/ghi==", "h2,h3"},
		{"snell", "abc+def/ghi==,alpn=h2,h3,version=4", "", "abc+def/ghi==", "h2,h3"},
		{"mieru", "alpn=h2,h3,user,abc+def/ghi==", "user", "abc+def/ghi==", "h2,h3"},
		{"ss", "aes-128-gcm,abc+def/ghi==", "", "abc+def/ghi==", ""},
		{"trojan", "abc+def/ghi==,password=", "", "abc+def/ghi==", ""},
	} {
		n, _, err := parseSurgeProxyLine("N = " + tc.typ + ", node.example, 443, " + tc.fields)
		if err != nil || n.Username != tc.username || n.Password != tc.password || strings.Join(n.TLS.ALPN, ",") != tc.alpn {
			t.Errorf("%s %s: user=%q password=%q alpn=%q err=%v", tc.typ, tc.fields, n.Username, n.Password, n.TLS.ALPN, err)
		}
	}
}

func TestSurgeR35XHTTPHost(t *testing.T) {
	for _, host := range []string{"Host", "host", "hOst"} {
		n, _, err := parseSurgeProxyLine(`N = vless, node.example, 443, username=11111111-1111-4111-8111-111111111111, tls=true, transport=xhttp, xhttp-header=` + host + `:front.example, xhttp-header=X-Test:value`)
		if err != nil || n.Transport.Host != "front.example" || n.Transport.Headers["Host"] != "front.example" || n.Transport.Headers["X-Test"] != "value" {
			t.Errorf("%s: %+v %v", host, n.Transport, err)
		}
	}
}
