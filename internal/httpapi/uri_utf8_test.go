package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
)

func TestInvalidUTF8AcrossSubscriptionFormats(t *testing.T) {
	const bad = "bad\xff\xff节点"
	const want = "bad�节点"
	singbox := func(name string) string {
		return `{"outbounds":[{"type":"shadowsocks","tag":"` + name + `","server":"n.example","server_port":443,"method":"aes-256-gcm","password":"test"}]}`
	}
	for _, src := range []struct {
		format string
		build  func(string) string
	}{
		{"ini", func(name string) string {
			return "[Proxy]\n" + name + " = ss, n.example, 443, encrypt-method=aes-256-gcm, password=test"
		}},
		{"yaml", func(name string) string {
			return "proxies:\n  - {name: '" + name + "', udp: true, type: ss, server: n.example, port: 443, cipher: aes-256-gcm, password: test}"
		}},
		{"singbox", singbox},
		{"singbox-base64", func(name string) string {
			return base64.StdEncoding.EncodeToString([]byte(singbox(name)))
		}},
		{"vmess", func(name string) string {
			body := `{"v":"2","ps":"` + name + `","add":"n.example","port":"443","id":"93aa9411-d9da-4ef5-b643-fce0b2ce67fc","net":"tcp"}`
			return "vmess://" + base64.StdEncoding.EncodeToString([]byte(body))
		}},
	} {
		body := src.build(bad)
		t.Run(src.format+"/parse", func(t *testing.T) {
			wrapped := body
			if src.format != "singbox-base64" {
				wrapped = base64.StdEncoding.EncodeToString([]byte(body))
			}
			p, err := parser.ParseSubscription([]byte(wrapped), ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Name != want {
				t.Errorf("wrapped source: nodes=%d err=%v, want normalized name", len(p.Nodes), err)
			}
		})
		for _, target := range []string{"clash", "stash", "clashr", "singbox", "surge6", "surge4", "surfboard",
			"loon", "quanx", "quan", "shadowrocket", "v2rayn", "v2rayng", "mixed"} {
			t.Run(src.format+"/"+target, func(t *testing.T) {
				get := sourceDNSRequest(t, target, body)
				out := get("")
				expected := sourceDNSRequest(t, target, src.build(want))("")
				if out.Code != http.StatusOK || expected.Code != http.StatusOK || !utf8.Valid(out.Body.Bytes()) ||
					!bytes.Equal(out.Body.Bytes(), expected.Body.Bytes()) {
					t.Errorf("conversion status=%d, expected normalized output (status=%d)", out.Code, expected.Code)
				}
				diag := get("&inspect=1")
				var report inspect.Report
				if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil ||
					report.InputNodes != 1 || report.OutputNodes != 1 || len(report.Warnings) != 0 {
					t.Errorf("inspection status=%d nodes=%d -> %d warnings=%v", diag.Code, report.InputNodes, report.OutputNodes, report.Warnings)
				}
			})
		}
	}
}

func TestSingBoxInvalidUTF8InMixedSources(t *testing.T) {
	const one, two = "https://one.example/sub", "https://two.example/sub"
	const source = `{"outbounds":[{"type":"trojan","tag":"NAME","server":"n.example","server_port":443,"password":"test"}]}`
	s := newTestServer(t)
	s.eng = engine.New(dnsSources{
		one: dnsFixture(strings.Replace(source, "NAME", "good", 1)),
		two: dnsFixture(strings.Replace(source, "NAME", "bad\xff\xff名", 1)),
	}, nil)
	out := do(s, http.MethodGet, "api.example.com", "/sub?target=clash&url="+url.QueryEscape(one+"|"+two), "", nil)
	if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), "bad�名") || !strings.Contains(out.Body.String(), "good") {
		t.Errorf("expected both sources, status=%d", out.Code)
	}
	for _, broken := range []string{source[:len(source)-1], strings.Replace(source, `"tag":"NAME"`, `"tag":"a","tag":"b"`, 1)} {
		rr := sourceDNSRequest(t, "clash", broken)("")
		if rr.Code != http.StatusBadGateway || !strings.Contains(rr.Body.String(), "parse_failed") {
			t.Errorf("malformed source returned %d", rr.Code)
		}
	}
}

func TestShareURIInvalidUTF8(t *testing.T) {
	const gbk = "trojan://p@1.2.3.4:443#%C4%E3%BA%C3"
	links := []string{
		gbk,
		"trojan://p%FF@password.example:443#password",
		"vmess://id%FF@uuid.example:443#uuid",
		"trojan://p@path.example:443?type=ws&path=%2Fa%FFb#path",
		"trojan://p@host.example:443?type=ws&host=caf%E9.example#host",
		"trojan://p@sni.example:443?sni=s%FF.example#sni",
		"trojan://p@valid.example:443#你好",
	}
	source := strings.Join(links, "\n")
	for _, target := range []string{"clash", "stash", "clashr"} {
		for format, body := range map[string]string{"plain": source, "base64": base64.StdEncoding.EncodeToString([]byte(source))} {
			t.Run(target+"/"+format, func(t *testing.T) {
				get := sourceDNSRequest(t, target, body)
				out, diag := get(""), get("&inspect=1")
				var report inspect.Report
				if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil ||
					report.InputNodes != len(links) || report.OutputNodes != len(links) {
					t.Errorf("inspection = %d, nodes = %d -> %d", diag.Code, report.InputNodes, report.OutputNodes)
				}
				if out.Code != http.StatusOK || !utf8.Valid(out.Body.Bytes()) {
					t.Fatalf("expected valid UTF-8 YAML, status = %d", out.Code)
				}
				profile, err := parser.ParseSubscription(out.Body.Bytes(), ir.SourceMeta{})
				nodes := profile.Nodes
				if err != nil || len(nodes) != len(links) {
					t.Fatalf("parsed %d nodes, err = %v", len(nodes), err)
				}
				if nodes[0].Name != "�" || nodes[1].Password != "p�" || nodes[2].UUID != "id�" ||
					nodes[3].Transport.Path != "/a�b" || nodes[4].Transport.Host != "caf�.example" ||
					nodes[5].TLS.SNI != "s�.example" || nodes[6].Name != "你好" {
					t.Error("decoded fields did not survive YAML round trip with replacement characters")
				}
			})
		}
		t.Run(target+"/inline", func(t *testing.T) {
			s := newTestServer(t)
			for _, params := range []string{"", "&inspect=1"} {
				out := do(s, http.MethodGet, "api.example.com", "/sub?url="+url.QueryEscape(gbk)+"&target="+target+params, "", nil)
				if out.Code != http.StatusOK || !utf8.Valid(out.Body.Bytes()) {
					t.Errorf("inline conversion %q = %d", params, out.Code)
				}
			}
		})
	}
}
