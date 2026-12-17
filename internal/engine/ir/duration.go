package ir

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

var errDayDuration = errors.New("invalid sing-box day duration")

// ParseSingBoxDuration supports sing-box's additional 24-hour day unit.
// Convert individual days to nanoseconds before using Go's parser so the
// leading sign, compound units and total overflow checks apply to the sum.
func ParseSingBoxDuration(raw string) (time.Duration, error) {
	if !strings.Contains(raw, "d") {
		return time.ParseDuration(raw)
	}
	const day = uint64(24 * time.Hour)
	var normalized strings.Builder
	for {
		left, rest, found := strings.Cut(raw, "d")
		if !found {
			normalized.WriteString(raw)
			break
		}
		start := len(left)
		for start > 0 && (left[start-1] == '.' || left[start-1] >= '0' && left[start-1] <= '9') {
			start--
		}
		whole, frac, _ := strings.Cut(left[start:], ".")
		if whole == "" && frac == "" {
			return 0, errDayDuration
		}
		if whole == "" {
			whole = "0"
		}
		n, err := strconv.ParseUint(whole, 10, 64)
		if err != nil || n > (1<<63)/day {
			return 0, errDayDuration
		}
		ns := n * day
		if frac != "" {
			if strings.Contains(frac, ".") {
				return 0, errDayDuration
			}
			// Accumulate decimal places from the right. The carry fits in
			// uint64, including for long sub-nanosecond fractions.
			var fraction uint64
			for i := len(frac) - 1; i >= 0; i-- {
				fraction = (uint64(frac[i]-'0')*day + fraction) / 10
			}
			ns += fraction
		}
		normalized.WriteString(left[:start])
		normalized.WriteString(strconv.FormatUint(ns, 10))
		normalized.WriteString("ns")
		raw = rest
	}
	return time.ParseDuration(normalized.String())
}
