package ir

import (
	"crypto/tls"
	"maps"
	"slices"
	"strings"
)

// SingBoxOptions carries only known, validated outbound fields. Do not copy
// an arbitrary source object into the target (in particular, local file paths).
// Keep explicit false values and avoid exposing metadata in diagnostics.
type SingBoxOptions struct {
	outbound, tls, transport map[string]any
	invalid                  string
	omitted                  []string // Field names only, never paths or certificate/key data.
}

func (o *SingBoxOptions) read(dst *map[string]any, src map[string]any, keys ...string) {
	for _, key := range keys {
		v, present := src[key]
		// A present null handshake_timeout is an invalid duration on 1.14.9.
		if !present || v == nil && key != "handshake_timeout" {
			continue
		}
		if !validSingBoxOption(key, v) {
			if o.invalid == "" {
				o.invalid = key
			}
			continue
		}
		if *dst == nil {
			*dst = make(map[string]any)
		}
		(*dst)[key] = v
	}
}

func validSingBoxOption(key string, value any) bool {
	switch key {
	case "min_version", "max_version":
		switch value {
		case "", "1.0", "1.1", "1.2", "1.3":
			return true
		}
	case "idle_timeout", "ping_timeout", "fragment_fallback_delay", "handshake_timeout":
		raw, ok := value.(string)
		if !ok {
			return false
		}
		_, err := ParseSingBoxDuration(raw)
		return err == nil
	case "client_metadata":
		v, ok := value.(string)
		return ok && len(v) <= 1024
	case "cipher_suites", "curve_preferences":
		valid := func(v any) bool {
			name, ok := v.(string)
			if !ok {
				return false
			}
			if key == "curve_preferences" {
				switch strings.ToUpper(name) {
				case "P256", "P384", "P521", "X25519", "X25519MLKEM768":
					return true
				}
				return false
			}
			for _, cs := range tls.CipherSuites() {
				if cs.Name == name {
					return true
				}
			}
			return false
		}
		if values, ok := value.([]any); ok {
			if len(values) > 64 {
				return false
			}
			for _, v := range values {
				if !valid(v) {
					return false
				}
			}
			return true
		}
		return valid(value)
	default:
		_, ok := value.(bool)
		return ok
	}
	return false
}

// ReadSingBoxOptions applies a separate allowlist to each outbound schema.
func ReadSingBoxOptions(n ProxyNode, ob, tlsOpts, tr map[string]any) *SingBoxOptions {
	var o SingBoxOptions
	switch n.Protocol {
	case ProtoVMess:
		o.read(&o.outbound, ob, "global_padding", "authenticated_length")
	case ProtoAnyTLS:
		o.read(&o.outbound, ob, "client_metadata")
	case ProtoTUIC:
		o.read(&o.outbound, ob, "udp_over_stream")
	}
	if n.TLS.Enabled {
		o.read(&o.tls, tlsOpts, "min_version", "max_version", "cipher_suites", "curve_preferences", "disable_sni", "fragment", "fragment_fallback_delay", "record_fragment", "handshake_timeout")
		switch tlsOpts["engine"] {
		case nil, "", "go":
		default:
			o.omitted = append(o.omitted, "engine")
		}
		for _, field := range []string{"client_certificate_path", "client_key_path", "client_certificate", "client_key"} {
			value := tlsOpts[field]
			if value == nil || value == "" {
				continue
			}
			if list, ok := value.([]any); ok && len(list) == 0 {
				continue
			}
			o.omitted = append(o.omitted, field)
		}
	}
	switch n.Transport.Network {
	case "grpc":
		o.read(&o.transport, tr, "idle_timeout", "ping_timeout", "permit_without_stream")
	case "http", "h2":
		o.read(&o.transport, tr, "idle_timeout", "ping_timeout")
	}
	if o.invalid == "" && len(o.omitted) == 0 && o.tls == nil && o.transport == nil && o.outbound == nil {
		return nil
	}
	return &o
}

// ApplyTo restores only fields previously validated for the destination blocks.
func (o *SingBoxOptions) ApplyTo(ob map[string]any) {
	if o == nil {
		return
	}
	maps.Copy(ob, o.outbound)
	if t, ok := ob["tls"].(map[string]any); ok {
		maps.Copy(t, o.tls)
		if t["ech"] != nil {
			t["min_version"] = "1.3"
		}
	}
	if tr, ok := ob["transport"].(map[string]any); ok {
		maps.Copy(tr, o.transport)
	}
}

func (o *SingBoxOptions) incompatible(n ProxyNode) string {
	if n.TLS.Reality.Enabled && (n.ExtraMihomo["disable-sni"] == true || o != nil && o.tls["disable_sni"] == true) {
		return "sing-box 的 disable_sni 与 REALITY 冲突"
	}
	if o == nil {
		return ""
	}
	if o.invalid != "" {
		return "sing-box 字段 " + o.invalid + " 的值无效"
	}
	if o.outbound["udp_over_stream"] == true && n.UDPRelayMode != "" {
		return "sing-box 的 TUIC udp_over_stream 不能与 udp_relay_mode 同时使用"
	}
	low, _ := o.tls["min_version"].(string)
	high, _ := o.tls["max_version"].(string)
	if high != "" && n.TLS.ECH.Enabled && high != "1.3" {
		return "sing-box ECH 需要 TLS 1.3，与 max_version 冲突"
	}
	if high != "" && low > high {
		return "sing-box TLS min_version 不能高于 max_version"
	}
	return ""
}

func singBoxOmissions(target Target, n ProxyNode) string {
	var fields []string
	if target == TargetSingBox {
		if n.TLS.SingBoxFingerprint() != "" && (!n.SingBoxTLS() || n.SingBoxQUIC()) {
			fields = append(fields, "client-fingerprint")
		}
		// Legacy domain_strategy requires an opt-in on 1.14. routing_mark
		// is Linux-only, and the converter does not know the client OS.
		if n.IPVersion != "" {
			fields = append(fields, "ip-version")
		}
		for key, value := range n.ExtraMihomo {
			switch key {
			case "interface-name":
				if _, ok := value.(string); ok {
					continue
				}
			case "disable-sni":
				if _, ok := value.(bool); ok && n.SingBoxTLS() {
					continue
				}
			}
			fields = append(fields, key)
		}
	}
	if n.TLS.Reality.SpiderX != "" && target != TargetClash && !(IsURIListTarget(target) && (n.Protocol == ProtoVLESS || n.Protocol == ProtoTrojan)) {
		fields = append(fields, "reality-opts.spider-x")
	}
	if o := n.SingBox; o != nil {
		fields = append(fields, o.omitted...)
		if target == TargetSingBox {
			if low, _ := o.tls["min_version"].(string); n.TLS.ECH.Enabled && low != "" && low != "1.3" {
				fields = append(fields, "TLS min_version（ECH 要求升至 1.3）")
			}
		} else {
			if o.invalid != "" {
				fields = append(fields, o.invalid)
			}
			for _, options := range []map[string]any{o.outbound, o.tls, o.transport} {
				for key := range options {
					fields = append(fields, key)
				}
			}
		}
	}
	if len(fields) == 0 {
		return ""
	}
	slices.Sort(fields)
	return string(target) + " 无法原样保留 " + strings.Join(slices.Compact(fields), "、")
}

func (o *SingBoxOptions) ScalarBytes() int {
	if o == nil {
		return 0
	}
	return extraScalarBytes(o.outbound, 0) + extraScalarBytes(o.tls, 0) + extraScalarBytes(o.transport, 0) + len(o.invalid) + extraScalarBytes(o.omitted, 0)
}
func (o *SingBoxOptions) CheckLimits() error {
	if o == nil {
		return nil
	}
	if o.ScalarBytes() > MaxNodeExtraBytes {
		return ErrNodeFieldLimit
	}
	for _, m := range []map[string]any{o.outbound, o.tls, o.transport} {
		for k, v := range m {
			switch k {
			case "client_metadata":
				if s, ok := v.(string); ok && len(s) > 1024 {
					return ErrNodeFieldLimit
				}
			case "cipher_suites", "curve_preferences":
				switch x := v.(type) {
				case []any:
					if len(x) > 64 {
						return ErrNodeFieldLimit
					}
				case []string:
					if len(x) > 64 {
						return ErrNodeFieldLimit
					}
				}
			}
		}
	}
	return nil
}
