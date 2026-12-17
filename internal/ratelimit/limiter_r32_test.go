package ratelimit

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestR32FullOverflowReleasesAdmissionNotHistory(t *testing.T) {
	l := NewLimiter(20, time.Minute, 16384)
	now := time.Unix(1700000000, 0)
	l.now = func() time.Time { return now }
	for i := range 2*l.maxKeys + maxOverflowKeys {
		if ok, _ := l.Allow(fmt.Sprint(i)); !ok {
			t.Fatal("initial slot", i)
		}
	}
	if ok, wait := l.Allow("next"); ok || wait != 5 {
		t.Errorf("saturated retry=%v/%d", ok, wait)
	}
	now = now.Add(5 * time.Second)
	if ok, wait := l.Allow("next"); !ok {
		t.Fatalf("admission still blocked retry=%d", wait)
	}
	// The first overflow slot is now reusable. Its original key still has
	// a full-window history when a regular slot becomes available.
	key := fmt.Sprint(2 * l.maxKeys)
	if ok, _ := l.Allow(key); !ok {
		t.Fatal("paced client denied")
	}
	now = now.Add(55 * time.Second)
	for i := range 19 {
		if ok, _ := l.Allow(key); !ok {
			t.Fatal("promoted too few", i)
		}
	}
	if ok, wait := l.Allow(key); ok || wait != 5 {
		t.Errorf("lost paced admission: %v/%d", ok, wait)
	}
}

func TestR32CooledKeyRetainsItsFirstAdmission(t *testing.T) {
	l := NewLimiter(20, time.Minute, 1)
	start := time.Unix(1700000000, 0)
	now := start
	l.now = func() time.Time { return now }
	l.Allow("a")
	l.Allow("b")
	// The first overflow client arrives one second after the main tables fill.
	now = start.Add(time.Second)
	for i := range maxOverflowKeys {
		if ok, _ := l.Allow(fmt.Sprint(i)); !ok {
			t.Fatal("initial overflow", i)
		}
	}
	now = start.Add(6 * time.Second)
	if ok, _ := l.Allow("new"); !ok || l.cooled.entries["0"] == nil {
		t.Fatal("the first overflow slot was not recycled")
	}
	// At 60 s, the regular slots are free. Client 0 still has a hit aged 59 s.
	now = start.Add(time.Minute)
	for i := range 19 {
		if ok, _ := l.Allow("0"); !ok {
			t.Fatal("premature denial", i)
		}
	}
	if ok, retry := l.Allow("0"); ok || retry != 1 {
		t.Errorf("lost cooled admission: %t/%d", ok, retry)
	}
	now = now.Add(time.Second)
	if ok, _ := l.Allow("0"); !ok {
		t.Fatal("first admission did not expire")
	}
	if ok, retry := l.Allow("0"); ok || retry != 59 {
		t.Errorf("lost promoted history: %t/%d", ok, retry)
	}
}

func TestAllowAllAtomicBothOrders(t *testing.T) {
	network := NewLimiter(60, time.Hour, 8)
	client := NewLimiter(30, time.Hour, 8)
	global := NewLimiter(60, time.Hour, 1)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			quotas := []Quota{network.For("net"), client.For("first"), global.For("all")}
			if i%2 == 1 {
				quotas[0], quotas[2] = quotas[2], quotas[0]
			}
			if denied, _ := AllowAll(quotas...); denied == nil {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 30 {
		t.Fatal(ok.Load())
	}
	for i := range 30 {
		if denied, _ := AllowAll(network.For("net"), client.For("second"), global.For("all")); denied != nil {
			t.Fatal("charged shared quota", i)
		}
	}
	for i := range 512 {
		key := fmt.Sprint(i)
		if denied, wait := AllowAll(network.For("net"), client.For(key)); denied != network || wait == 0 {
			t.Fatal("missing aggregate refusal")
		}
		if denied, _ := AllowAll(client.For(key), network.For("net")); denied != network {
			t.Fatal("missing aggregate refusal in reverse order")
		}
	}
	if len(client.active.entries) != 2 || len(client.evicted.entries) != 0 || len(client.overflow.entries) != 0 {
		t.Fatal("aggregate rejection allocated client history")
	}
	if denied, _ := AllowAll(Quota{}, client.For("ipv4")); denied != nil {
		t.Fatal("optional quota denied")
	}
}

func TestCooledHistoryBoundAndPacing(t *testing.T) {
	now := time.Unix(1700000000, 0)
	l := NewLimiter(100, 500*time.Second, 1)
	l.now = func() time.Time { return now }
	l.Allow("a")
	l.Allow("b")
	for group := range maxCooledKeys/maxOverflowKeys + 3 {
		for i := range maxOverflowKeys {
			if ok, _ := l.Allow(fmt.Sprint(i + group*maxOverflowKeys)); !ok {
				t.Fatal("not admitted", group, i)
			}
		}
		now = now.Add(l.interval)
	}
	if len(l.cooled.entries) != maxCooledKeys || len(l.overflow.entries) != maxOverflowKeys || l.paceUntil.IsZero() {
		t.Fatal("history not bounded")
	}
	// When the regular tables free up while early history is compacted,
	// unknown clients are still paced. They cannot burst into a fresh slot.
	now = time.Unix(1700000000, 0).Add(l.window)
	key := fmt.Sprint(maxOverflowKeys) // admitted 5 seconds after the regular tables
	if ok, _ := l.Allow(key); !ok {
		t.Fatal("cooled client denied")
	}
	if ok, wait := l.Allow(key); ok || wait != 5 {
		t.Fatalf("untracked burst %v/%d", ok, wait)
	}
	now = now.Add(l.window)
	if ok, _ := l.Allow(key); !ok || len(l.cooled.entries) != 0 {
		t.Fatal("stale overflow history")
	}
}
