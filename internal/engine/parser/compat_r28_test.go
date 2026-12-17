package parser

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSurgeShadowsocksNamedFieldsAndObfs(t *testing.T) {
	src := `[Proxy]
named = ShadowsocksR, n.example, 443, encrypt-method=aes-256-cfb, password=secret, protocol=origin, obfs=plain
pos = ShadowsocksR, n.example, 443, aes-128-cfb, pospw, encrypt-method=ignored, password=ignored
none = ss, n.example, 443, encrypt-method=aes-128-gcm, password=test, obfs=NoNe
http = Shadowsocks, n.example, 443, aes-128-gcm, test, obfs=http
tls = ss, n.example, 443, encrypt-method=aes-128-gcm, password=test, obfs=tls, obfs-host=cdn.example
`
	p, err := ParseSubscription([]byte(src), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 5 {
		t.Fatalf("nodes=%d, %v", len(p.Nodes), err)
	}
	got := p.Nodes
	if got[0].Cipher != "aes-256-cfb" || got[0].Password != "secret" || got[1].Cipher != "aes-128-cfb" || got[1].Password != "pospw" {
		t.Errorf("SSR fields: %+v", got[:2])
	}
	if got[2].Plugin != "" || len(got[2].PluginOpts) > 0 {
		t.Error("obfs=none retained")
	}
	if _, ok := got[3].PluginOpts["host"]; ok || got[3].PluginOpts["mode"] != "http" || got[4].PluginOpts["host"] != "cdn.example" {
		t.Error("unexpected obfs options")
	}
}

func TestSSRRequiresServer(t *testing.T) {
	for _, server := range []string{"", "  ", "\t"} {
		s := server + ":443:origin:aes-128-cfb:plain:cHc"
		if _, err := ParseShareURI("ssr://" + base64.RawURLEncoding.EncodeToString([]byte(s))); err == nil {
			t.Errorf("accepted %q server", server)
		}
	}
}

func TestSingBoxHysteriaListablePorts(t *testing.T) {
	const base = `{"outbounds":[{"type":"hysteria2","tag":"n","server":"n.example","tls":{"enabled":true},"server_ports":`
	for ports, want := range map[string]string{`"5000:6000"`: "5000-6000", `["5000:5000","7000","9000:9100"]`: "5000,7000,9000-9100", `"5000"`: "5000", `["5000-6000"]`: "5000-6000"} {
		p, err := ParseSubscription([]byte(base+ports+`}]}`), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Ports != want || p.Nodes[0].Port != 5000 {
			t.Errorf("%s: %+v %v", ports, p.Nodes, err)
		}
	}
	for _, ports := range []string{`"5000:6000,7000"`, `["5000:6000,7000"]`, `["5000","0"]`, `["5000",null]`, `"5:3"`, `"5:65536"`, `" :6"`, `"3:"`, `"1:2:3"`, `[5]`, `false`} {
		p, err := ParseSubscription([]byte(base+ports+`,"server_port":443}]}`), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 0 || p.RejectedCount != 1 || len(p.Rejected) != 1 || !strings.Contains(p.Rejected[0].Reason, "server_ports") {
			t.Errorf("invalid server_ports %s must be rejected with a reason: %v %+v", ports, err, p.Rejected)
		}
	}
}

func TestShareALPNAndVMessFirstHost(t *testing.T) {
	const raw = `{"v":"2","add":"node.example","port":"443","net":"h2","host":" a.example , b.example ","tls":"tls","alpn":" h2 , ,http/1.1, "}`
	for _, uri := range []string{
		"vmess://" + base64.StdEncoding.EncodeToString([]byte(raw)),
		"trojan://pw@node.example:443?alpn=h2%20,%20,http/1.1,",
	} {
		n, err := ParseShareURI(uri)
		if err != nil || !slices.Equal(n.TLS.ALPN, []string{"h2", "http/1.1"}) {
			t.Errorf("ALPN: %q, %v", n.TLS.ALPN, err)
		}
		if n.Protocol == ir.ProtoVMess && (n.TLS.SNI != "a.example" || !strings.Contains(n.Transport.Host, "b.example")) {
			t.Errorf("VMess SNI=%q host=%q", n.TLS.SNI, n.Transport.Host)
		}
	}
}

func TestIndentedSubscriptionDocuments(t *testing.T) {
	const yaml = "  proxies:\n    - {name: edge, type: trojan, server: n.example, port: 443, password: pw}\n  dns:\n    enable: true\n    nameserver: [192.0.2.53]\n"
	for _, body := range []string{yaml, "\r\n\uFEFF" + yaml, "\t\uFEFF" + yaml, " \t" + `{"outbounds":[{"type":"trojan","tag":"edge","server":"n.example","server_port":443,"password":"pw"}]}`} {
		for _, input := range []string{body, base64.StdEncoding.EncodeToString([]byte(body))} {
			p, err := ParseSubscription([]byte(input), ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Name != "edge" {
				t.Errorf("indented document: %v nodes=%d", err, len(p.Nodes))
			}
			if strings.Contains(body, "proxies:") && !p.DNS.HasSourceDNS {
				t.Error("lost sibling DNS section")
			}
		}
	}
}
