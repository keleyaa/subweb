package ir

import "strings"

// URLPath returns the path for URL-based WS consumers (Mihomo and
// share links). Escape delimiters only, so an existing %xx is never
// escaped twice. Explicit early data retains the R31 override contract.
func (t TransportConfig) URLPath() string {
	if t.Network != "ws" {
		return t.Path
	}
	path := t.Path
	if t.MaxEarlyData > 0 {
		path, _ = SplitPathEarlyData(path)
	}
	if !t.LiteralWSPath {
		return path
	}
	return strings.ReplaceAll(strings.ReplaceAll(path, "?", "%3F"), "#", "%23")
}

// SplitPathEarlyData removes only literal ed=<decimal> pairs. Return the
// first numeric setting and keep the other query bytes, order and fragment.
func SplitPathEarlyData(path string) (clean, size string) {
	beforeFragment, _, _ := strings.Cut(path, "#")
	base, query, _ := strings.Cut(beforeFragment, "?")
	if !strings.Contains(query, "ed=") {
		return path, ""
	}
	var kept strings.Builder
	for pair := range strings.SplitSeq(query, "&") {
		value, ed := strings.CutPrefix(pair, "ed=")
		if ed && value != "" && !strings.ContainsFunc(value, func(r rune) bool { return r < '0' || r > '9' }) {
			if size == "" {
				size = value
			}
			continue
		}
		if kept.Len() == 0 {
			kept.WriteByte('?')
		} else {
			kept.WriteByte('&')
		}
		kept.WriteString(pair)
	}
	if size == "" {
		return path, ""
	}
	return base + kept.String() + path[len(beforeFragment):], size
}
