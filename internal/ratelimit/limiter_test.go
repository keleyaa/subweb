package ratelimit

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestIPHasherCanonicalizesAddresses(t *testing.T) {
	h := NewIPHasher([]byte("0123456789abcdef0123456789abcdef"))
	if h.Hash("203.0.113.5") != h.Hash("::ffff:203.0.113.5") {
		t.Fatal("IPv4 and IPv4-mapped IPv6 should hash identically")
	}
	if h.Hash("2001:db8:0:0::1") != h.Hash("2001:db8::1") {
		t.Fatal("equivalent IPv6 notations should hash identically")
	}
}

func TestLimiterWindowAndMaxKeys(t *testing.T) {
	lim := NewLimiter(2, 10*time.Second, 3)
	now := time.Unix(1700000000, 0)
	lim.now = func() time.Time { return now }

	if ok, _ := lim.Allow("k1"); !ok {
		t.Fatal("first call must pass")
	}
	if ok, _ := lim.Allow("k1"); !ok {
		t.Fatal("second call must pass")
	}
	if ok, retry := lim.Allow("k1"); ok || retry < 1 {
		t.Fatalf("third call should be rate limited, got ok=%v retry=%d", ok, retry)
	}

	// Fill remaining capacity
	_, _ = lim.Allow("k2")
	_, _ = lim.Allow("k3")
	if ok, retry := lim.Allow("k4"); !ok || retry != 0 {
		t.Fatalf("new client should have its own budget, got ok=%v retry=%d", ok, retry)
	}
	if len(lim.active.entries) != 3 || lim.active.expirations.Len() != 3 || lim.Evictions() != 1 {
		t.Fatal("active limiter table grew past its capacity")
	}

	// Advance past window
	now = now.Add(11 * time.Second)
	if ok, _ := lim.Allow("k1"); !ok {
		t.Fatal("k1 should pass after window expiration")
	}
}

func TestLimiterExpiresEntriesInOrder(t *testing.T) {
	lim := NewLimiter(1, 10*time.Second, 2)
	now := time.Unix(1700000000, 0)
	lim.now = func() time.Time { return now }
	if ok, _ := lim.Allow("first"); !ok {
		t.Fatal("first key denied")
	}
	now = now.Add(5 * time.Second)
	if ok, _ := lim.Allow("second"); !ok {
		t.Fatal("second key denied")
	}
	if ok, retry := lim.Allow("third"); !ok || retry != 0 {
		t.Fatalf("third key should be admitted, got ok=%v retry=%d", ok, retry)
	}
	if ok, retry := lim.Allow("first"); ok || retry != 5 {
		t.Fatalf("recently evicted client lost its existing limit: ok=%v retry=%d", ok, retry)
	}
	now = now.Add(5 * time.Second)
	if ok, _ := lim.Allow("first"); !ok {
		t.Fatal("expired client should recover its budget")
	}
	if ok, _ := lim.Allow("second"); ok {
		t.Fatal("unexpired key lost its count")
	}
	now = now.Add(5 * time.Second)
	if ok, _ := lim.Allow("second"); !ok {
		t.Fatal("second key did not expire")
	}
}

func TestInFlightGate(t *testing.T) {
	gate := NewInFlightGate(2, 2)
	r1, _ := gate.TryAcquire("ip1")
	if r1 == nil {
		t.Fatal("r1")
	}
	r2, _ := gate.TryAcquire("ip1")
	if r2 == nil {
		t.Fatal("r2")
	}
	if release, limited := gate.TryAcquire("ip1"); release != nil || !limited {
		t.Fatal("ip1 should be capped at 2")
	}
	if release, limited := gate.TryAcquire("ip2"); release != nil || limited {
		t.Fatal("expected the global cap for a different client")
	}
	r1()
	r1()
	r3, _ := gate.TryAcquire("ip2")
	if r3 == nil {
		t.Fatal("expected another client to acquire the released slot")
	}
	r2()
	r3()
	if gate.total != 0 || len(gate.counts) != 0 {
		t.Fatal("expected zero map entries after all releases")
	}
}

func TestInFlightGateReservesRoomForReturningClients(t *testing.T) {
	for _, expired := range []bool{false, true} {
		t.Run(fmt.Sprintf("cold/expired=%t", expired), func(t *testing.T) {
			gate := NewInFlightGate(8, 3)
			now := time.Unix(1700000000, 0)
			gate.now = func() time.Time { return now }
			if expired {
				gate.RecordSuccess("past")
				now = now.Add(recentSuccessTTL)
			}
			for i := range 8 {
				release, limited := gate.TryAcquire(fmt.Sprint(i))
				if release == nil || limited {
					t.Fatalf("new client %d denied", i+1)
				}
				t.Cleanup(release)
			}
			if release, limited := gate.TryAcquire("ninth"); release != nil || !limited {
				t.Fatal("expected the new-client budget to be exhausted")
			}
		})
	}

	gate := NewInFlightGate(8, 3)
	now := time.Unix(1700000000, 0)
	gate.now = func() time.Time { return now }
	gate.RecordSuccess("returning")
	now = now.Add(time.Minute)
	gate.RecordSuccess("returning")
	for _, key := range []string{"A", "B", "C"} {
		gate.RecordSuccess(key)
		gate.RecordSuccess(key)
		for range 3 {
			if release, _ := gate.TryAcquire(key); release != nil {
				t.Cleanup(release)
			}
		}
	}
	if gate.total != 6 {
		t.Fatalf("single success occupied reserved slots: %d", gate.total)
	}
	for _, key := range []string{"new", "returning"} {
		release, _ := gate.TryAcquire(key)
		if release == nil {
			t.Fatalf("no room for %s", key)
		}
		t.Cleanup(release)
		if extra, _ := gate.TryAcquire(key); extra != nil {
			t.Fatalf("second reserved slot for %s", key)
		}
	}
}

func TestInFlightGateUsesSharedCapacityForParallelRequests(t *testing.T) {
	gate := NewInFlightGate(8, 3)
	for _, key := range []string{"alpha", "beta"} {
		for slot := range 3 {
			release, limited := gate.TryAcquire(key)
			if release == nil || limited {
				t.Fatalf("client %s denied shared slot %d: clientLimited=%t", key, slot+1, limited)
			}
			t.Cleanup(release)
		}
		if release, limited := gate.TryAcquire(key); release != nil || !limited {
			t.Fatalf("client %s bypassed the per-client limit", key)
		}
	}
}

func TestLimiterKeepsUnexpiredWindowsWhenAllSlotsAreInUse(t *testing.T) {
	lim := NewLimiter(1, 24*time.Hour, 2)
	now := time.Unix(1700000000, 0)
	lim.now = func() time.Time { return now }
	for _, key := range []string{"a", "b", "c", "d"} {
		if ok, _ := lim.Allow(key); !ok {
			t.Fatalf("client %s was rejected before full capacity", key)
		}
	}
	if ok, retry := lim.Allow("new"); !ok || retry != 0 {
		t.Errorf("first untracked key did not receive overflow admission: allowed=%t retry=%d", ok, retry)
	}
	for range 20 {
		for _, key := range []string{"new", "another"} {
			ok, retry := lim.Allow(key)
			if !ok && retry != 86400 {
				t.Fatalf("unexpected retry %d", retry)
			}
			if key == "new" && ok {
				t.Fatal("duplicate overflow admission")
			}
		}
	}
	admitted := 0
	for i := range 100 {
		if ok, _ := lim.Allow(fmt.Sprintf("fresh-%d", i)); ok {
			admitted++
		}
	}
	if admitted == 0 {
		t.Fatal("all new clients share one overflow budget")
	}
	now = now.Add(5 * time.Second)
	if ok, retry := lim.Allow("new"); ok || retry != 86400-5 {
		t.Errorf("overflow window reset early: allowed=%t retry=%d", ok, retry)
	}
	if ok, retry := lim.Allow("a"); ok || retry != 86400-5 {
		t.Errorf("established client lost its window: allowed=%t retry=%d", ok, retry)
	}
	if got := len(lim.active.entries) + len(lim.evicted.entries); got != 4 {
		t.Fatalf("unexpected number of tracked windows: %d", got)
	}
	now = now.Add(24 * time.Hour)
	if ok, _ := lim.Allow("new"); !ok {
		t.Fatal("expired windows did not release capacity")
	}
}

func TestOverflowIntervalsAreIndependent(t *testing.T) {
	lim := NewLimiter(1, time.Minute, 1)
	now := time.Unix(1700000000, 0)
	lim.now = func() time.Time { return now }
	lim.Allow("history")
	lim.Allow("active")
	var wg sync.WaitGroup
	for i := range 500 {
		wg.Go(func() {
			key := fmt.Sprint(i)
			if ok, retry := lim.Allow(key); !ok || retry != 0 {
				t.Errorf("first request for %s: allowed=%t retry=%d", key, ok, retry)
			}
			if ok, retry := lim.Allow(key); ok || retry != 60 {
				t.Errorf("immediate retry for %s: allowed=%t retry=%d", key, ok, retry)
			}
		})
	}
	wg.Wait()
	now = now.Add(2 * time.Second)
	if ok, _ := lim.Allow("later"); !ok {
		t.Fatal("unrelated keys blocked new client")
	}
	for key, want := range map[string]int{"1": 58, "later": 60, "history": 58, "active": 58} {
		if ok, retry := lim.Allow(key); ok || retry != want {
			t.Errorf("%s: allowed=%t retry=%d, want %d", key, ok, retry, want)
		}
	}
}

func TestOverflowBoundAndExpiry(t *testing.T) {
	lim := NewLimiter(1, 6*time.Second, 1)
	now := time.Unix(1700000000, 0)
	lim.now = func() time.Time { return now }
	lim.Allow("a")
	lim.Allow("b")
	now = now.Add(4 * time.Second)
	for i := range 1024 {
		if ok, _ := lim.Allow(fmt.Sprint(i)); !ok {
			t.Fatal(i)
		}
	}
	if ok, retry := lim.Allow("late"); ok || retry != 2 {
		t.Fatalf("expected the first available regular slot in 2s, got %t/%d", ok, retry)
	}
	now = now.Add(2 * time.Second)
	if ok, _ := lim.Allow("late"); !ok {
		t.Fatal("regular slot still unavailable")
	}
	if ok, retry := lim.Allow("1"); ok || retry != 4 {
		t.Fatalf("cooldown lost when regular slots freed: %t/%d", ok, retry)
	}
	now = now.Add(4 * time.Second)
	if ok, _ := lim.Allow("1"); !ok || len(lim.overflow.entries) != 0 || lim.overflow.expirations.Len() != 0 {
		t.Fatal("expired overflow entries retained")
	}
}

func TestGateRecognizesSpacedRefreshes(t *testing.T) {
	for capacity := 1; capacity <= 8; capacity++ {
		g := NewInFlightGate(capacity, 3)
		if g.shared < g.maxPer || g.shared > g.max {
			t.Errorf("invalid budget for capacity %d", capacity)
		}
	}
	g := NewInFlightGate(8, 3)
	now := time.Unix(1700000000, 0)
	g.now = func() time.Time { return now }
	g.RecordSuccess("regular")
	now = now.Add(6 * time.Minute)
	g.RecordSuccess("regular")
	for _, key := range []string{"1", "2", "3", "4", "5", "6", "new", "regular"} {
		release, _ := g.TryAcquire(key)
		if release == nil {
			t.Fatalf("%s denied", key)
		}
		t.Cleanup(release)
	}
}

func TestInFlightGateReserveSurvivesCheapSuccessFlood(t *testing.T) {
	g := NewInFlightGate(8, 3)
	now := time.Unix(1700000000, 0)
	g.now = func() time.Time { return now }
	for i := range 8 {
		g.RecordSuccess(fmt.Sprint(i))
	}
	now = now.Add(6 * time.Minute)
	for i := range 8 {
		if release, _ := g.TryAcquire(fmt.Sprint(i)); release != nil {
			t.Cleanup(release)
		}
	}
	if g.total != 6 {
		t.Errorf("single successes occupied %d slots, want 6", g.total)
	}
	release, _ := g.TryAcquire("victim")
	if release == nil {
		t.Fatal("new client lost its slot")
	}
	t.Cleanup(release)
	if release, _ := g.TryAcquire("7"); release != nil {
		t.Fatal("one success qualified for a reserved slot")
	}
	last, limit := g.TryAcquireWithReason("another-newcomer")
	if last == nil || limit != Admitted {
		t.Fatalf("unused final slot withheld from a newcomer: %v", limit)
	}
	t.Cleanup(last)
	if release, limit := g.TryAcquireWithReason("next"); release != nil || limit != NewClientPoolFull {
		t.Errorf("full newcomer pool: release=%t limit=%v", release != nil, limit)
	}
}

func TestInFlightGateFourSourcesCannotLockOutNewcomers(t *testing.T) {
	for _, history := range []bool{false, true} {
		for _, interleaved := range []bool{false, true} {
			t.Run(fmt.Sprintf("history=%t/interleaved=%t", history, interleaved), func(t *testing.T) {
				g := NewInFlightGate(8, 3)
				if history {
					g.RecordSuccess("one-success")
				}
				for i := range 8 {
					source := i / 2
					if interleaved {
						source = i % 4
					}
					if release, _ := g.TryAcquire(fmt.Sprint(source)); release != nil {
						t.Cleanup(release)
					}
				}
				if g.total < g.shared {
					t.Fatalf("unused shared slots: %d/%d", g.total, g.shared)
				}
				release, limit := g.TryAcquireWithReason("victim")
				if release == nil || limit != Admitted {
					t.Fatalf("newcomer denied with %d slots held: %v", g.total, limit)
				}
				t.Cleanup(release)
			})
		}
	}
}

func TestGateRequiresTwoRecentSuccesses(t *testing.T) {
	g := NewInFlightGate(8, 3)
	now := time.Unix(1700000000, 0)
	g.now = func() time.Time { return now }
	g.RecordSuccess("old")
	now = now.Add(9 * time.Minute)
	g.RecordSuccess("old")
	now = now.Add(time.Minute)
	for i := range 7 {
		release, _ := g.TryAcquire(fmt.Sprint(i))
		if release == nil {
			t.Fatal(i)
		}
		t.Cleanup(release)
	}
	if release, _ := g.TryAcquire("old"); release != nil {
		t.Fatal("expired success still counted")
	}
}

func TestReturningAdmissionBudget(t *testing.T) {
	for _, tc := range []struct{ capacity, shared, returning int }{
		{4, 3, 1},
		{8, 6, 1},
		{12, 8, 3},
		{16, 11, 4},
	} {
		t.Run(fmt.Sprint(tc.capacity), func(t *testing.T) {
			g := NewInFlightGate(tc.capacity, 3)
			now := time.Unix(1700000000, 0)
			g.now = func() time.Time { return now }
			for range 2 {
				for i := range tc.capacity {
					g.RecordSuccess(fmt.Sprintf("return-%d", i))
				}
				now = now.Add(time.Minute)
			}
			for i := range tc.shared {
				release, _ := g.TryAcquire(fmt.Sprint(i))
				if release == nil {
					t.Fatalf("shared slot %d denied", i)
				}
				t.Cleanup(release)
			}
			for i := range tc.capacity {
				if release, _ := g.TryAcquire(fmt.Sprintf("return-%d", i)); release != nil {
					t.Cleanup(release)
				}
			}
			if g.shared != tc.shared || g.returning != tc.returning || g.total != tc.shared+tc.returning {
				t.Fatalf("shared=%d returning=%d total=%d, want %d+%d", g.shared, g.returning, g.total, tc.shared, tc.returning)
			}
			for i := g.total; i < tc.capacity; i++ {
				release, _ := g.TryAcquire(fmt.Sprintf("new-%d", i))
				if release == nil {
					t.Fatalf("remaining slot %d denied to newcomer", i)
				}
				t.Cleanup(release)
			}
		})
	}
}

func TestOverflowPaceByQuota(t *testing.T) {
	for _, tc := range []struct {
		limit        int
		window, pace time.Duration
	}{
		{20, time.Minute, 5 * time.Second},
		{10, 10 * time.Minute, time.Minute},
		{50, 24 * time.Hour, 1728 * time.Second},
		{1, 24 * time.Hour, 24 * time.Hour},
		{10, 3 * time.Second, 3 * time.Second},
		{3, 16 * time.Second, 5333333334 * time.Nanosecond},
	} {
		lim := NewLimiter(tc.limit, tc.window, 1)
		now := time.Unix(1700000000, 0)
		lim.now = func() time.Time { return now }
		for _, key := range []string{"history", "active", "overflow"} {
			if ok, _ := lim.Allow(key); !ok {
				t.Fatal("first admission denied")
			}
		}
		if ok, retry := lim.Allow("overflow"); ok || retry != retrySeconds(tc.pace) {
			t.Errorf("%+v: initial retry %d", tc, retry)
		}
		now = now.Add(tc.pace - time.Nanosecond)
		if ok, retry := lim.Allow("overflow"); ok || retry != 1 {
			t.Errorf("%+v: early admission", tc)
		}
		now = now.Add(time.Nanosecond)
		if ok, _ := lim.Allow("overflow"); !ok {
			t.Errorf("%+v: denied after cooldown", tc)
		}
	}
}

func TestOverflowPromotionKeepsAllAdmissions(t *testing.T) {
	for _, tc := range []struct {
		name        string
		limit, keys int
		window      time.Duration
	}{
		{"small", 2, 1, 10 * time.Second},
		{"shortCreate", 10, 16384, 10 * time.Minute},
		{"shortDaily", 50, 65536, 24 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lim := NewLimiter(tc.limit, tc.window, tc.keys)
			start := time.Unix(1700000000, 0)
			step := tc.window / time.Duration(tc.limit)
			now := start.Add(-step)
			lim.now = func() time.Time { return now }
			for i := range 2 * tc.keys {
				if ok, _ := lim.Allow(fmt.Sprint(i)); !ok {
					t.Fatal("table not filled")
				}
			}
			hits := 0
			for i := range tc.limit - 1 {
				now = start.Add(time.Duration(i) * step)
				if ok, _ := lim.Allow("C"); ok {
					hits++
				} else {
					t.Errorf("denied paced request %d", i)
				}
			}
			now = start.Add(tc.window - step)
			for range tc.limit + 1 {
				if ok, _ := lim.Allow("C"); ok {
					hits++
				}
			}
			if hits != tc.limit {
				t.Errorf("%d admissions in one %s, want %d", hits, tc.window, tc.limit)
			}
			if ok, retry := lim.Allow("C"); ok || retry != retrySeconds(step) {
				t.Errorf("retry %v/%d", ok, retry)
			}
			now = start.Add(tc.window)
			if ok, _ := lim.Allow("C"); !ok {
				t.Error("first expired admission still counted")
			}
			if ok, _ := lim.Allow("C"); ok {
				t.Error("unexpired admissions lost")
			}
		})
	}
}

func TestRollingQuotaRetainsLateHitsAcrossWindows(t *testing.T) {
	lim := NewLimiter(2, 10*time.Second, 1)
	start := time.Unix(1700000000, 0)
	now := start
	lim.now = func() time.Time { return now }
	for _, sec := range []int{0, 9, 10} {
		now = start.Add(time.Duration(sec) * time.Second)
		if ok, _ := lim.Allow("A"); !ok {
			t.Fatalf("expected A at %d", sec)
		}
		if sec == 9 {
			lim.Allow("B")
		}
	}
	if ok, retry := lim.Allow("A"); ok || retry != 9 {
		t.Errorf("late admission discarded: %v retry %d", ok, retry)
	}
	now = start.Add(19 * time.Second)
	if ok, _ := lim.Allow("A"); !ok {
		t.Error("expected recovery after second hit expires")
	}
}

func TestRollingQuotaUnderTableChurn(t *testing.T) {
	const period = 17 * time.Second
	for _, limit := range []int{2, 7, 130, 10000} {
		lim := NewLimiter(limit, period, 2)
		now := time.Unix(1700000000, 0)
		lim.now = func() time.Time { return now }
		active := map[string][]time.Time{}
		for i := range 12000 {
			if i%31 == 0 {
				now = now.Add(125 * time.Millisecond)
			}
			key := fmt.Sprintf("client%d", (i*23+i/11)%13)
			ok, retry := lim.Allow(key)
			if !ok {
				if retry < 1 || retry > 17 {
					t.Fatalf("invalid retry %d", retry)
				}
				continue
			}
			recent := active[key]
			for len(recent) > 0 && now.Sub(recent[0]) >= period {
				recent = recent[1:]
			}
			if len(recent) >= limit {
				t.Fatalf("exceeded %d for %s at step %d", limit, key, i)
			}
			active[key] = append(recent, now)
		}
	}
}

func TestHighQuotaReleasesAtLastAdmissionOfEachBatch(t *testing.T) {
	const limit = 129
	const window = 10 * time.Second
	lim := NewLimiter(limit, window, 1)
	var now time.Time
	lim.now = func() time.Time { return now }
	if ok, _ := lim.Allow("key"); !ok {
		t.Fatal("first request denied")
	}
	now = now.Add(time.Second)
	for range limit - 1 {
		if ok, _ := lim.Allow("key"); !ok {
			t.Fatal("quota truncated")
		}
	}
	e := lim.active.oldest()
	if len(e.times) > maxReleaseTimes {
		t.Fatalf("unbounded history %d", len(e.times))
	}
	now = now.Add(window - time.Second)
	if ok, retry := lim.Allow("key"); ok || retry != 1 {
		t.Fatalf("batched quota released early: %v %d", ok, retry)
	}
	now = now.Add(time.Second)
	if ok, _ := lim.Allow("key"); !ok {
		t.Fatal("no credit after complete expiry")
	}
}
