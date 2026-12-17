package renderer

import (
	"fmt"
	"sort"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

var escapePluginOption = strings.NewReplacer(`\`, `\\`, ";", `\;`, "=", `\=`)

// Native sing-box treats even tls=0 as enabled. Use the effective flags
// for links while retaining all other tokens (including escaped values).
func sharePlugin(n ir.ProxyNode) (string, string) {
	if !n.PluginFromSingBox || n.Plugin != "v2ray-plugin" {
		return sip003Plugin(n)
	}
	var parts []string
	raw := strings.TrimPrefix(n.PluginRawOptions, "v2ray-plugin;")
	ir.WalkSIP003(raw, func(key, _, token string) {
		if key != "tls" && key != "mux" {
			parts = append(parts, token)
		}
	})
	if n.PluginOpts["tls"] == true {
		parts = append(parts, "tls")
	}
	if n.PluginOpts["mode"] == "websocket" {
		flag := "mux=0"
		if n.PluginOpts["mux"] == true {
			flag = "mux=1"
		}
		parts = append(parts, flag)
	}
	return n.Plugin, strings.Join(parts, ";")
}

// sip003Plugin is shared by native sing-box outbounds and SS share links.
func sip003Plugin(n ir.ProxyNode) (string, string) {
	plugin := n.Plugin
	if plugin == "obfs" {
		plugin = "obfs-local"
	}
	if n.PluginFromSingBox || n.PluginFromSIP003 {
		raw := n.PluginRawOptions
		if plugin == "v2ray-plugin" && n.PluginFromSIP003 {
			raw = normalizeSIP003Flags(raw)
		}
		return plugin, raw
	}
	var parts []string
	for k, v := range n.PluginOpts {
		if v == nil {
			continue
		}
		value := fmt.Sprint(v)
		if plugin == "obfs-local" {
			switch k {
			case "mode":
				k = "obfs"
			case "host":
				k = "obfs-host"
			}
		}
		if plugin == "v2ray-plugin" && k == "tls" {
			if value == "1" || strings.EqualFold(value, "true") {
				parts = append(parts, "tls")
			}
			continue
		}
		if plugin == "v2ray-plugin" && k == "mux" {
			switch strings.ToLower(value) {
			case "true":
				value = "1"
			case "false":
				value = "0"
			}
		}
		parts = append(parts, escapePluginOption.Replace(k)+"="+escapePluginOption.Replace(value))
	}
	if _, set := n.PluginOpts["host"]; !set {
		switch plugin {
		case "obfs-local":
			parts = append(parts, "obfs-host=bing.com")
		case "v2ray-plugin":
			parts = append(parts, "host=bing.com")
		}
	}
	sort.Strings(parts)
	return plugin, strings.Join(parts, ";")
}

// Match the parser's first-value rule. A disabled TLS flag is absent,
// whereas omitting mux would turn it back on in sing-box.
func normalizeSIP003Flags(raw string) string {
	var parts []string
	var tlsSeen, muxSeen bool
	ok := ir.WalkSIP003(raw, func(key, value, token string) {
		switch key {
		case "tls":
			if tlsSeen {
				return
			}
			tlsSeen = true
			switch strings.ToLower(value) {
			case "1", "true":
				token = "tls"
			case "0", "false":
				return
			}
		case "mux":
			if muxSeen {
				return
			}
			muxSeen = true
			switch strings.ToLower(value) {
			case "1", "true":
				token = "mux=1"
			case "0", "false":
				token = "mux=0"
			}
		}
		parts = append(parts, token)
	})
	if !ok {
		return raw
	}
	return strings.Join(parts, ";")
}
