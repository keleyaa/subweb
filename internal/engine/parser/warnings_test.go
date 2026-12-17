package parser

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestBoundedSourceWarnings(t *testing.T) {
	const valid = "ok = trojan, n.example, 443, password=test\n"
	var body strings.Builder
	body.WriteString("[Proxy]\n" + valid)
	for i := 0; i < 110; i++ {
		fmt.Fprintf(&body, "p%d=\n", i)
	}
	body.WriteString("p0=\n[General]\ndns-server=192.0.2.53\n")
	p, err := ParseSubscription([]byte(body.String()), ir.SourceMeta{})
	if err != nil || len(p.Nodes) != 1 || !p.DNS.HasSourceDNS {
		t.Fatalf("lost valid profile data: %v", err)
	}
	w := p.Meta.Warnings
	if p.RejectedCount != 111 || len(p.Rejected) != 100 || len(w) != 101 || w[0] != `已跳过节点 "p0"，INI 节点字段不足（共 2 次）` || w[100] != "另有 10 种告警已省略（共 10 次）" {
		t.Fatalf("source warning count=%d, want 100 distinct warnings and an omission total", len(w))
	}
	for i := 1; i < 100; i++ {
		if w[i] != fmt.Sprintf(`已跳过节点 "p%d"，INI 节点字段不足`, i) {
			t.Errorf("warning %d changed: %s", i, w[i])
		}
	}
	merged := MergeProfiles([]ir.Profile{p, p})
	got := merged.Meta.Warnings
	if len(got) != 101 || got[0] != `已跳过节点 "p0"，INI 节点字段不足（共 4 次）` ||
		!strings.Contains(got[100], "另有 10 种告警已省略（共 20 次") || !strings.Contains(got[100], "来源 1、2") {
		t.Errorf("incorrect merged warning counts: %d entries", len(got))
	}
	long := "[Proxy]\n" + valid + strings.Repeat("名", 4096) + "=\n"
	p, err = ParseSubscription([]byte(long), ir.SourceMeta{})
	if err != nil || len(p.Meta.Warnings) != 1 || len(p.Meta.Warnings[0]) > 1024 || !utf8.ValidString(p.Meta.Warnings[0]) || !strings.HasSuffix(p.Meta.Warnings[0], "INI 节点字段不足") || strings.Count(p.Meta.Warnings[0], "名") != 64 {
		t.Error("oversized warning must be shortened on a UTF-8 boundary")
	}
}

func TestRepeatedParserWarnings(t *testing.T) {
	for _, src := range []string{
		"proxies:\n  - {name: ok, type: trojan, server: n.example, port: 443, password: p}\n" + strings.Repeat("  - {name: bad, type: trojan}\n", 120),
		`{"outbounds":[` + strings.Repeat(`{"type":"trojan"},`, 120) + `{"type":"trojan","tag":"n","server":"n.example","server_port":443,"password":"p"}]}`,
		`{"outbounds":[{"type":"trojan","tag":"n","server":"n.example","server_port":443,"password":"p"}],"dns":{"rules":[` + strings.Repeat(`{},`, 119) + `{}]}}`,
	} {
		p, err := ParseSubscription([]byte(src), ir.SourceMeta{})
		if err != nil || len(p.Meta.Warnings) != 1 || !strings.Contains(p.Meta.Warnings[0], "共 120 次") {
			t.Errorf("format=%s warning count=%d err=%v", p.Meta.Format, len(p.Meta.Warnings), err)
		}
	}
}
