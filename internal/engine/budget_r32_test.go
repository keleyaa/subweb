package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/pipeline"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func TestConversionRegexBudget(t *testing.T) {
	const pattern = "^(a+)+$"
	name := strings.Repeat("a", 17) + "!"
	nodes := make([]ir.ProxyNode, 300)
	for i := range nodes {
		nodes[i] = ir.ProxyNode{Name: name, Protocol: ir.ProtoTrojan, Server: "n.example", Port: 443}
	}
	src := strings.Repeat("trojan://fixture@n.example:443#"+name+"\n", len(nodes))
	for _, field := range []string{"include", "exclude"} {
		t.Run(field, func(t *testing.T) {
			opts := dnsOptions(ir.TargetClash)
			if field == "include" {
				opts.Include = pattern
			} else {
				opts.Exclude = pattern
			}
			for _, convert := range []bool{false, true} {
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				start := time.Now()
				if convert {
					_, err := New(stubFetcher{src}, nil).Convert(ctx, opts)
					var e Error
					if !errors.As(err, &e) || e.Code != "regex_timeout" || e.Status != 400 {
						t.Errorf("Convert error: %v", err)
					}
				} else {
					_, _, err := pipeline.ProcessNodes(ctx, nodes, opts)
					var e pipeline.Error
					if !errors.As(err, &e) || e.Code != "regex_timeout" {
						t.Errorf("ProcessNodes error: %v", err)
					}
				}
				cancel()
				if elapsed := time.Since(start); elapsed > time.Second {
					t.Errorf("regex checks took %v", elapsed)
				}
			}
		})
	}
	for _, tc := range []struct {
		groups, nodes int
		limit         time.Duration
	}{{1024, 10, 2 * time.Second}, {200, 1, 500 * time.Millisecond}} {
		t.Run(fmt.Sprint(tc.groups), func(t *testing.T) {
			var ini strings.Builder
			ini.WriteString("[custom]\n")
			for i := range tc.groups {
				fmt.Fprintf(&ini, "custom_proxy_group=g%d`select`%s`[]DIRECT\n", i, pattern)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			start := time.Now()
			p, err := ruleset.New(stubFetcher{ini.String()}, 1, 1<<20, 0).Compile(ctx, ir.ConversionOptions{ConfigURL: "https://cfg.example/a.ini"}, nodes[:tc.nodes])
			if err != nil {
				var e ruleset.Error
				if !errors.As(err, &e) || e.Status != http.StatusBadRequest || e.Code != "config_invalid" || !strings.Contains(e.Detail, "regex budget") || time.Since(start) > time.Second {
					t.Errorf("budget: %v", err)
				}
			} else if len(p.Groups) != tc.groups || len(p.Groups[tc.groups-1].Proxies) != 1 || p.Groups[tc.groups-1].Proxies[0] != "DIRECT" {
				t.Error("changed group members")
			}
			if elapsed := time.Since(start); elapsed > tc.limit {
				t.Errorf("%d groups took %v", tc.groups, elapsed)
			}
		})
	}
}
