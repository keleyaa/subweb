package ratelimit

import (
	"testing"
	"time"
)

func TestAllowAllLongestWaitR33(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		now := time.Unix(1700000000, 0)
		short := NewLimiter(1, time.Minute, 8)
		long := NewLimiter(1, 10*time.Minute, 8)
		free := NewLimiter(1, time.Hour, 8)
		for _, l := range []*Limiter{short, long, free} {
			l.now = func() time.Time { return now }
		}
		a, b := short.For("client"), long.For("client")
		if reverse {
			a, b = b, a
		}
		if denied, _ := AllowAll(a, b); denied != nil {
			t.Fatal("initial charge")
		}
		now = now.Add(1500 * time.Millisecond)
		denied, wait := AllowAll(a, Quota{}, free.For("free"), b)
		if denied != long || wait != 599 {
			t.Errorf("reverse=%t got longest=%t wait=%d, want 599", reverse, denied == long, wait)
		}
		if len(free.active.entries) != 0 {
			t.Fatal("a failed admission spent quota")
		}
		now = now.Add(time.Duration(wait) * time.Second)
		if denied, again := AllowAll(b, free.For("free"), a); denied != nil {
			t.Errorf("retry still limited for %d seconds", again)
		}
	}
}
