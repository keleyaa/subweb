package ir

import "strings"

// WalkSIP003 visits decoded keys and values along with the exact token.
// Sharing the escape handling keeps parsing and re-encoding in agreement.
func WalkSIP003(raw string, visit func(key, value, token string)) bool {
	start := 0
	var key, value strings.Builder
	inValue, escaped := false, false
	add := func(end int) bool {
		if key.Len() == 0 {
			return false
		}
		option := "1"
		if inValue {
			option = value.String()
		}
		visit(key.String(), option, raw[start:end])
		start = end + 1
		key.Reset()
		value.Reset()
		inValue = false
		return true
	}
	for i, r := range raw {
		if escaped {
			if inValue {
				value.WriteRune(r)
			} else {
				key.WriteRune(r)
			}
			escaped = false
			continue
		}
		switch {
		case r == '\\':
			escaped = true
		case r == ';':
			if !add(i) {
				return false
			}
		case r == '=' && !inValue:
			inValue = true
		case inValue:
			value.WriteRune(r)
		default:
			key.WriteRune(r)
		}
	}
	if escaped {
		return false
	}
	if key.Len() != 0 || inValue {
		if !add(len(raw)) {
			return false
		}
	}
	return true
}
