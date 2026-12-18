package parser

import (
	"net/textproto"
	"strconv"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

// A comma in a scalar header belongs to that value. Preserve the original
// boundaries separately for clients that accept repeated fields.
func parseRequestHeaders(tr *ir.TransportConfig, raw any) bool {
	if raw == nil {
		return true
	}
	fields := asMap(raw)
	if fields == nil || len(fields) > ir.MaxNodeHeaders {
		return false
	}
	tr.Headers = make(map[string]string, len(fields))
	tr.HTTPHeaders = make(map[string][]string, len(fields))
	for key, value := range fields {
		key = textproto.CanonicalMIMEHeaderKey(key)
		if _, duplicate := tr.HTTPHeaders[key]; duplicate || key == "" {
			return false
		}
		items, list := value.([]any)
		if !list {
			items = []any{value}
		}
		if len(items) > ir.MaxNodeALPN {
			return false
		}
		values := make([]string, 0, len(items))
		for _, item := range items {
			v := scalarText(item)
			if _, isString := item.(string); !isString && v == "" {
				return false
			}
			values = append(values, v)
		}
		if key == "Host" {
			hosts := values[:0]
			for _, h := range values {
				if h = strings.TrimSpace(h); h != "" {
					hosts = append(hosts, h)
				}
			}
			values = hosts
			if len(values) > 0 {
				tr.Host = values[0]
			}
		}
		tr.HTTPHeaders[key] = values
		if len(values) > 0 {
			tr.Headers[key] = strings.Join(values, ", ")
		}
	}
	return true
}

func parseEarlyData(tr *ir.TransportConfig, size, name any) bool {
	if size != nil {
		n, err := strconv.ParseUint(scalarText(size), 10, 32)
		if err != nil {
			return false
		}
		tr.MaxEarlyData = uint32(n)
	}
	if name != nil {
		var ok bool
		tr.EarlyDataHeaderName, ok = name.(string)
		if !ok {
			return false
		}
	}
	if tr.MaxEarlyData == 0 {
		tr.EarlyDataHeaderName = ""
	}
	return true
}

// Both Mihomo and share links can encode early data in the WS path.
func parsePathEarlyData(tr *ir.TransportConfig, opts map[string]any) bool {
	if clean, value := ir.SplitPathEarlyData(tr.Path); value != "" {
		if !parseEarlyData(tr, value, "Sec-WebSocket-Protocol") {
			return false
		}
		tr.Path = clean
		return true
	}
	return parseEarlyData(tr, opts["max-early-data"], opts["early-data-header-name"])
}

// sing-box defaults to version 2, Mihomo to version 1. Version zero
// selects the source default, it does not turn on UDP over TCP by itself.
func parseUDPOverTCP(enabled, version any, defaultVersion uint8) (uint8, bool) {
	if enabled == nil {
		return 0, true
	}
	active, ok := flexibleBool(enabled)
	if !ok || !active {
		return 0, ok
	}
	if version == nil {
		return defaultVersion, true
	}
	switch scalarText(version) {
	case "0":
		return defaultVersion, true
	case "1":
		return 1, true
	case "2":
		return 2, true
	default:
		return 0, false
	}
}
