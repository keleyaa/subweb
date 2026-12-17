package ir

import (
	"testing"
	"time"
)

func TestSingBoxDurationsR33(t *testing.T) {
	for s, want := range map[string]time.Duration{
		"1d": 24 * time.Hour, "-1d2h": -26 * time.Hour, "+.5d": 12 * time.Hour,
		"1h2d1.25d": 79 * time.Hour, "1.5d5us": 36*time.Hour + 5*time.Microsecond,
		"0.00000000000002d": time.Nanosecond, "0": 0, "-0d": 0,
		"106751d23h47m16.854775807s":  time.Duration(1<<63 - 1),
		"-106751d23h47m16.854775808s": time.Duration(-1 << 63),
	} {
		if got, err := ParseSingBoxDuration(s); err != nil || got != want {
			t.Errorf("%q: %s, %v, want %s", s, got, err, want)
		}
	}
	for _, s := range []string{"d", ".d", "0..1d", "1.d.2.3d", "2days", "1d-1d", "106752d", "106751d23h47m16.854775808s", "1d1", "1d d", "1d+"} {
		if _, err := ParseSingBoxDuration(s); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}
