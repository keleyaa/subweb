package ir

import (
	"strconv"
	"strings"
	"time"
)

// Keep each client's native spelling and scalar type for same-format
// round trips. In particular, min-idle-session: 0 is an explicit setting.
var anyTLSIdleKeys = [...]string{"idle-session-check-interval", "idle-session-timeout", "min-idle-session"}

type AnyTLSIdleOptions struct {
	source  Target
	values  [len(anyTLSIdleKeys)]any
	invalid string
}

func idleKey(key string, target Target) string {
	if target == TargetSingBox {
		return strings.ReplaceAll(key, "-", "_")
	}
	return key
}

func ReadAnyTLSIdle(fields map[string]any, source Target) *AnyTLSIdleOptions {
	var result *AnyTLSIdleOptions
	for i, key := range anyTLSIdleKeys {
		name := idleKey(key, source)
		value, set := fields[name]
		if !set || value == nil && (source != TargetSingBox || key == "min-idle-session") {
			continue
		}
		if result == nil {
			result = &AnyTLSIdleOptions{source: source}
		}
		if source == TargetSingBox && !validSingBoxIdle(key, value) {
			result.invalid = name
			return result
		}
		result.values[i] = value
	}
	return result
}

func (o *AnyTLSIdleOptions) incompatibility(target Target) string {
	if o == nil {
		return ""
	}
	if o.invalid != "" {
		return "sing-box AnyTLS 字段 " + o.invalid + " 的类型或值无效"
	}
	// Only a native Mihomo round trip emits these scalars verbatim.
	// Its weak int decoder casts numeric scalars and uses base 0 for strings.
	if target == TargetClash && o.source == TargetClash {
		for i, raw := range o.values {
			switch v := raw.(type) {
			case nil, int, int64, uint64, float64:
				continue
			case string:
				if _, err := strconv.ParseInt(v, 0, strconv.IntSize); err == nil {
					continue
				}
			}
			return "Mihomo 无法将 AnyTLS 的 " + anyTLSIdleKeys[i] + " 解析为整数"
		}
	}
	return ""
}

// sing-box accepts signed durations (short or negative intervals select
// the client's defaults). Preserve those spellings on a native round trip.
func validSingBoxIdle(key string, v any) bool {
	if key == "min-idle-session" {
		var count float64
		switch n := v.(type) {
		case int:
			count = float64(n)
		case int64:
			count = float64(n)
		case float64:
			count = n
		default:
			return false
		}
		// The JSON decoder normalizes numbers through float64. At the
		// negative endpoint -2^63 serializes as -9223372036854776000,
		// which sing-box cannot decode back into an int.
		return count > -1<<63 && count < 1<<63 && float64(int64(count)) == count
	}
	s, ok := v.(string)
	if !ok {
		return false
	}
	_, err := ParseSingBoxDuration(s)
	return err == nil
}

// Emit writes representable options in a stable order and names omissions.
// A nil callback allows inspection to use the exact same conversion checks.
func (o *AnyTLSIdleOptions) Emit(target Target, add func(string, any)) []string {
	if o == nil {
		return nil
	}
	var skipped []string
	for i, key := range anyTLSIdleKeys {
		v := o.values[i]
		if v == nil {
			continue
		}
		valid := target == TargetClash || target == TargetSingBox
		if valid && target != o.source {
			if key == "min-idle-session" {
				v, valid = idleCount(v)
				if valid && target == TargetSingBox {
					valid = validSingBoxIdle(key, v)
				}
			} else if target == TargetSingBox {
				secs, ok := idleCount(v)
				valid = ok && secs <= int64((1<<63-1)/time.Second)
				v = strconv.FormatInt(secs, 10) + "s"
			} else {
				text, _ := v.(string)
				duration, err := ParseSingBoxDuration(text)
				valid = err == nil && duration >= 0 && duration%time.Second == 0
				v = int64(duration / time.Second)
			}
		}
		if !valid {
			skipped = append(skipped, idleKey(key, o.source))
		} else if add != nil {
			add(idleKey(key, target), v)
		}
	}
	return skipped
}

func idleCount(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int:
		return int64(v), v >= 0
	case int64:
		return v, v >= 0
	case float64:
		return int64(v), v >= 0 && v == float64(int64(v))
	}
	return 0, false
}

// ScalarBytes includes native round-trip values hidden from reflection.
func (o *AnyTLSIdleOptions) ScalarBytes() int {
	if o == nil {
		return 0
	}
	size := len(o.source) + len(o.invalid)
	for _, v := range o.values {
		size += extraScalarBytes(v, 0)
	}
	return size
}
