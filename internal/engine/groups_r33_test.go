package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestLiteralDuplicateMembersR33(t *testing.T) {
	for _, multi := range []bool{false, true} {
		for _, decorate := range []bool{false, true} {
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetSingBox} {
				o := dnsOptions(target)
				o.ConfigURL = "https://cfg.example/test.ini"
				o.Emoji, o.AppendType, o.Sort = decorate, decorate, true
				name := "HK"
				if multi {
					name = "JP1"
				}
				a := strings.Replace(r32Clash, "usable", name, 1)
				b := strings.Replace(a, "ok.example", "second.example", 1)
				f := dialerFetcher{o.ConfigURL: "[custom]\n" + strings.ReplaceAll(r32JPINI, "JP1", name)}
				if multi {
					o.SourceURLs = append(o.SourceURLs, "https://other.example/sub")
					f[o.SourceURLs[0]], f[o.SourceURLs[1]] = a, b
				} else {
					f[o.SourceURLs[0]] = a + strings.TrimPrefix(b, "proxies:\n")
				}
				e := New(f, ruleset.New(f, 8, 1<<20, 0))
				p, _, _, err := e.plan(t.Context(), o)
				if err != nil || len(p.Nodes) != 2 || len(p.Groups) < 2 {
					t.Fatalf("plan %s: %v", target, err)
				}
				want := []string{p.Nodes[0].Name, p.Nodes[1].Name}
				if got := p.Groups[1].Proxies; !slices.Equal(got, want) || want[0] == want[1] {
					t.Errorf("%s multi=%t decorate=%t got %v want %v", target, multi, decorate, got, want)
				}
				if _, err := e.Convert(t.Context(), o); err != nil {
					t.Errorf("render: %v", err)
				}
				o.StrictDNS = true
				var ce Error
				if _, err := e.Convert(t.Context(), o); !errors.As(err, &ce) || ce.Code != "config_invalid" || ce.Status != 422 || !strings.Contains(ce.Detail, "JP") {
					t.Errorf("missing strict rename diagnostic %v", err)
				}
			}
		}
	}
}

func TestLiteralOriginalBeatsGeneratedSuffixR33(t *testing.T) {
	src := strings.Replace(r32Clash, "usable", "HK", 1)
	line := strings.TrimPrefix(src, "proxies:\n")
	src += line + strings.Replace(line, "HK,", "HK 2,", 1)
	e, opt := r32Policy(src, strings.ReplaceAll(r32JPINI, "JP1", "HK 2"), ir.TargetClash)
	opt.Emoji, opt.AppendType, opt.Sort = false, false, false
	p, _, _, err := e.plan(t.Context(), opt)
	if err != nil || len(p.Nodes) != 3 || len(p.Groups) != 2 || !slices.Equal(p.Groups[1].Proxies, []string{p.Nodes[2].Name}) {
		t.Errorf("generated name shadowed original: %v %v", err, p.Groups)
	}
}
