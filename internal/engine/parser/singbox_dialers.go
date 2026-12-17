package parser

import (
	"slices"
	"strconv"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

// Keep control outbounds separate from subscription nodes. Dialer resolution will
// emit only the groups actually reached from surviving nodes in this source.
func singBoxDialerGroup(m map[string]any, kind string, counts map[string]int) ir.ProxyGroup {
	sb := &ir.SingBoxDialerOptions{Options: make(map[string]any)}
	g := ir.ProxyGroup{Name: scalarText(m["tag"]), Type: kind, SingBox: sb}
	if kind == "block" {
		if len(m) != 2 {
			sb.Invalid = "sing-box block 控制出站包含不支持的选项"
		}
		return g
	}
	if kind == "direct" {
		parseDirectOptions(sb, m)
		return g
	}
	members, _ := m["outbounds"].([]any)
	if len(members) == 0 {
		sb.Invalid = "sing-box 组缺少静态成员"
		return g
	}
	for _, raw := range members {
		name, ok := raw.(string)
		if !ok || name == "" || counts[name] != 1 {
			sb.Invalid = "sing-box 组成员不存在或重名"
			return g
		}
		g.Proxies = append(g.Proxies, name)
	}
	g.Type = "select"
	if kind == "urltest" {
		g.Type = "url-test"
	}
	for key, v := range m {
		switch key {
		case "type", "tag", "outbounds":
		case "interrupt_exist_connections":
			if v == nil {
				continue
			}
			if _, ok := v.(bool); !ok {
				sb.Invalid = "sing-box 组的 interrupt_exist_connections 选项无效"
				return g
			}
			sb.Options[key] = v
		case "default":
			if kind == "selector" && v == nil {
				continue
			}
			name, ok := v.(string)
			if kind != "selector" || !ok || name != "" && !slices.Contains(g.Proxies, name) {
				sb.Invalid = "sing-box 组的 default 未指向有效成员"
				return g
			}
			g.Default = name
		case "url", "interval", "idle_timeout", "tolerance":
			if kind != "urltest" {
				sb.Invalid = "sing-box selector 不支持选项 " + key
				return g
			}
		default:
			sb.Invalid = "sing-box 组包含无法保留的选项"
			return g
		}
	}
	if sb.Options["interrupt_exist_connections"] == true {
		sb.MihomoLoss = "目标不支持 sing-box 组的 interrupt_exist_connections"
	}
	if kind == "urltest" {
		parseDialerURLTest(&g, m)
	}
	return g
}

func parseDialerURLTest(g *ir.ProxyGroup, m map[string]any) {
	sb := g.SingBox
	// Defaults used by sing-box 1.14.9, not the generated Mihomo policy defaults.
	interval, idle := 3*time.Minute, 30*time.Minute
	for _, item := range []struct {
		key string
		dst *time.Duration
	}{{"interval", &interval}, {"idle_timeout", &idle}} {
		if raw, set := m[item.key]; set {
			s, ok := raw.(string)
			d, err := ir.ParseSingBoxDuration(s)
			if !ok || err != nil || d < 0 {
				sb.Invalid = "sing-box urltest 的 " + item.key + " 选项无效"
				return
			}
			if d != 0 {
				*item.dst = d
			}
			sb.Options[item.key] = s
		}
	}
	if idle < interval {
		sb.Invalid = "sing-box urltest 的 idle_timeout 小于 interval"
		return
	}
	if idle != 30*time.Minute {
		sb.MihomoLoss = "目标不支持 sing-box urltest 的 idle_timeout"
	}
	if interval%time.Second != 0 {
		sb.MihomoLoss = "目标无法保留 sing-box urltest 的非整秒 interval"
	}
	g.Interval = int(interval / time.Second)
	g.URL = "https://www.gstatic.com/generate_204"
	if raw := m["url"]; raw != nil {
		s, ok := raw.(string)
		if !ok {
			sb.Invalid = "sing-box urltest 的 URL 选项无效"
			return
		}
		if s != "" {
			g.URL = s
		}
		sb.Options["url"] = s
	}
	g.Tolerance = 50
	if raw := m["tolerance"]; raw != nil {
		n, err := strconv.ParseUint(scalarText(raw), 10, 16)
		if _, ok := raw.(float64); !ok || err != nil {
			sb.Invalid = "sing-box urltest 的 tolerance 选项无效"
			return
		}
		if n != 0 {
			g.Tolerance = int(n)
		}
		sb.Options["tolerance"] = int(n)
	}
}
