package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR39NamedRejection(t *testing.T) {
	for _, typ := range strings.Fields("ssh gost-relay restls shadowquic masque openvpn tailscale zerotier jls sudoku trusttunnel tlsmirror unknown-protocol trojan") {
		t.Run(typ, func(t *testing.T) {
			node := "  - {name: Named39, type: " + typ + ", server: example.test, port: 443, username: u, password: p}\n"
			want := "暂不支持"
			if typ == "unknown-protocol" || typ == "restls" || typ == "jls" || typ == "tlsmirror" {
				want = "type 类型或值无效"
			}
			if typ == "trojan" {
				node = strings.Replace(node, "example.test", "a=b", 1)
				want = "服务器地址包含等号"
			}
			opts := dnsOptions(ir.TargetLoon)
			e := fidelityEngine(r32Clash + node)
			out, err := e.Convert(t.Context(), opts)
			if err != nil || !strings.Contains(string(out.Body), "ok.example") {
				t.Fatal(err)
			}
			s := strings.Join(out.Meta.Warnings, " ")
			if !strings.Contains(s, "已跳过节点 \"Named39\"，") || !strings.Contains(s, want) || strings.Contains(s, "a=b") {
				t.Errorf("bad warning %s", s)
			}
			opts.StrictDNS = true
			for _, run := range []func() (Output, error){func() (Output, error) { return e.Convert(t.Context(), opts) }, func() (Output, error) { return e.Inspect(t.Context(), opts) }} {
				_, err = run()
				var ce Error
				if !errors.As(err, &ce) || ce.Code != "node_incompatible" || ce.Status != 422 || !strings.Contains(ce.Detail, want) {
					t.Errorf("strict %v", err)
				}
			}
			opts.StrictDNS = false
			_, err = fidelityEngine("proxies:\n"+node).Convert(t.Context(), opts)
			var ce Error
			if !errors.As(err, &ce) || !strings.Contains(ce.Detail, "Named39") || !strings.Contains(ce.Detail, want) {
				t.Errorf("missing loss detail: %v", err)
			}
			if typ == "trojan" {
				if ce.Status != 422 || ce.Code != "text_field_invalid" {
					t.Errorf("ordinary text error: %v", err)
				}
				opts.StrictDNS = true
				_, err = fidelityEngine("proxies:\n"+node).Convert(t.Context(), opts)
				if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "node_incompatible" || !strings.Contains(ce.Detail, want) {
					t.Errorf("strict text error: %v", err)
				}
			}
		})
	}
}
