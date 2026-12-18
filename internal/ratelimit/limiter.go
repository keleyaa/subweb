// Package ratelimit provides keyed IP hashing, O(1) amortized bounded memory
// rate limiters, and global/per-client concurrency gates.
package ratelimit

import (
	"cmp"
	"container/list"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// IPHasher produces non-reversible HMAC-SHA256 client identifiers so raw IPs never enter memory maps or logs.
type IPHasher struct {
	secret []byte
}

// NewIPHasher initializes a keyed IP hasher, generating an ephemeral 32-byte key if secret is empty.
func NewIPHasher(secret []byte) *IPHasher {
	key := make([]byte, len(secret))
	copy(key, secret)
	if len(key) == 0 {
		key = make([]byte, 32)
		_, _ = rand.Read(key)
	}
	return &IPHasher{secret: key}
}

// Hash canonicalizes ipStr and returns a 32-char hex HMAC digest.
func (h *IPHasher) Hash(ipStr string) string {
	canonical := strings.TrimSpace(ipStr)
	if addr, err := netip.ParseAddr(canonical); err == nil {
		canonical = addr.Unmap().String()
	}
	mac := hmac.New(sha256.New, h.secret)
	_, _ = mac.Write([]byte(canonical))
	sum := mac.Sum(nil)
	return hex.EncodeToString(sum[:16])
}

// A window follows its key when moving between active, historical and
// overflow slots. Admissions use offsets from the limiter's monotonic clock.
type windowEntry struct {
	key   string
	last  time.Time
	count int
	times []time.Duration
}

// All slots are ordered by their last admission. Recently admitted history
// keys return to active, so evicted slots always precede active slots.
type windowTable struct {
	entries     map[string]*list.Element
	expirations list.List
}

func (t *windowTable) oldest() *windowEntry {
	if first := t.expirations.Front(); first != nil {
		return first.Value.(*windowEntry)
	}
	return nil
}

func (t *windowTable) remove(e *windowEntry) {
	t.expirations.Remove(t.entries[e.key])
	delete(t.entries, e.key)
}

func (t *windowTable) touch(e *windowEntry) {
	if elem := t.entries[e.key]; elem != nil {
		t.expirations.MoveToBack(elem)
		return
	}
	t.entries[e.key] = t.expirations.PushBack(e)
}

func (t *windowTable) expire(now time.Time, window time.Duration) {
	for e := t.oldest(); e != nil && now.Sub(e.last) >= window; e = t.oldest() {
		t.remove(e)
	}
}

const maxOverflowKeys = 1024

// Enough to retain every slot in 64 consecutive cooldown intervals.
const maxCooledKeys = maxOverflowKeys * 64

var nextLimiterID atomic.Uint64

const maxReleaseTimes = 128

// Limiter enforces a rolling quota. Large configured limits combine at most
// ceil(limit/128) consecutive admissions, released at the last one's expiry.
// This bounds history per key without ever returning quota early.
type Limiter struct {
	mu                                sync.Mutex
	limit, maxKeys, batch             int
	window, interval                  time.Duration
	active, evicted, overflow, cooled windowTable
	id                                uint64
	paceUntil                         time.Time
	evictions                         uint64
	now                               func() time.Time
	origin                            time.Time
	started                           bool
}

func NewLimiter(limit int, window time.Duration, maxKeys int) *Limiter {
	if maxKeys <= 0 {
		maxKeys = 16384
	}
	newTable := func() windowTable { return windowTable{entries: make(map[string]*list.Element)} }
	l := &Limiter{limit: limit, window: window, maxKeys: maxKeys, active: newTable(), evicted: newTable(), overflow: newTable(), cooled: newTable(), id: nextLimiterID.Add(1), now: time.Now}
	if limit > 0 && window > 0 {
		l.batch = 1 + (limit-1)/maxReleaseTimes
		pace := 1 + (window-1)/time.Duration(limit)
		l.interval = min(window, max(5*time.Second, pace))
	}
	return l
}

// Evictions returns the cumulative number of active windows moved to history.
func (l *Limiter) Evictions() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.evictions
}

// Allow increments key and returns (allowed, retryAfterSeconds).
func (l *Limiter) Allow(key string) (bool, int) {
	if !l.enabled() {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	a, retry := l.prepare(key)
	if retry != 0 {
		return false, retry
	}
	a.commit()
	return true, 0
}

func (l *Limiter) enabled() bool { return l != nil && l.limit > 0 && l.window > 0 }

// Quota identifies one key in an admission. A zero quota is disabled.
type Quota struct {
	limiter *Limiter
	key     string
}

func (l *Limiter) For(key string) Quota { return Quota{l, key} }

// AllowAll charges one request to each distinct limiter, or none. Locks
// follow creation order regardless of the caller's preferred check order.
// Return the longest retry delay, breaking ties in the caller's order.
func AllowAll(quotas ...Quota) (denied *Limiter, retry int) {
	var local [4]*Limiter
	locks := local[:0]
	for _, q := range quotas {
		if q.limiter.enabled() {
			locks = append(locks, q.limiter)
		}
	}
	slices.SortFunc(locks, func(a, b *Limiter) int { return cmp.Compare(a.id, b.id) })
	for i, l := range locks {
		if i > 0 && locks[i-1] == l {
			return l, 1
		}
		l.mu.Lock()
		defer l.mu.Unlock()
	}
	var pending [4]admission
	admissions := pending[:0]
	for _, q := range quotas {
		if !q.limiter.enabled() {
			continue
		}
		a, wait := q.limiter.prepare(q.key)
		if wait > 0 {
			if wait > retry {
				denied, retry = q.limiter, wait
			}
			continue
		}
		admissions = append(admissions, a)
	}
	if denied != nil {
		return denied, retry
	}
	for _, a := range admissions {
		a.commit()
	}
	return nil, 0
}

type admission struct {
	l          *Limiter
	key        string
	now        time.Time
	entry      *windowEntry
	from, dest *windowTable
}

// prepare only expires old records. It never assigns a new key, moves a
// live slot or spends quota. Caller holds the lock through commit.
func (l *Limiter) prepare(key string) (admission, int) {
	now := l.now()
	a := admission{l: l, key: key, now: now, dest: &l.active}
	if !l.started {
		l.started = true
		l.origin = now
	}
	elapsed := now.Sub(l.origin)
	for _, table := range []*windowTable{&l.active, &l.evicted, &l.overflow, &l.cooled} {
		table.expire(now, l.window)
		if elem := table.entries[key]; elem != nil {
			a.entry = elem.Value.(*windowEntry)
			a.from = table
		}
	}
	e := a.entry
	if e != nil {
		for len(e.times) > 0 && elapsed-e.times[0] >= l.window {
			e.times = e.times[1:]
			e.count -= l.batch
		}
		var wait time.Duration
		if a.from == &l.overflow {
			wait = l.interval - now.Sub(e.last)
		}
		if e.count >= l.limit {
			wait = max(wait, l.window-(elapsed-e.times[0]))
		}
		if wait > 0 {
			return admission{}, retrySeconds(wait)
		}
	}
	if a.from == &l.active || a.from == &l.evicted {
		return a, 0
	}
	full := len(l.active.entries) >= l.maxKeys && len(l.evicted.entries) >= l.maxKeys
	if !full && !now.Before(l.paceUntil) {
		return a, 0
	}
	a.dest = &l.overflow
	if a.from != a.dest && len(l.overflow.entries) >= maxOverflowKeys {
		wait := l.interval - now.Sub(l.overflow.oldest().last)
		if full && !now.Before(l.paceUntil) {
			wait = min(wait, l.window-now.Sub(l.evicted.oldest().last))
		}
		if wait > 0 {
			return admission{}, retrySeconds(wait)
		}
	}
	return a, 0
}

func (a admission) commit() {
	l, e := a.l, a.entry
	if e == nil {
		e = &windowEntry{key: a.key}
	}
	if a.from != nil && a.from != a.dest {
		a.from.remove(e)
	}
	if a.dest == &l.active && a.from != a.dest && len(l.active.entries) >= l.maxKeys {
		oldest := l.active.oldest()
		l.active.remove(oldest)
		l.evicted.touch(oldest)
		l.evictions++
	}
	if a.dest == &l.overflow && a.from != a.dest && len(l.overflow.entries) >= maxOverflowKeys {
		// A cooled slot is immediately reusable. Its old occupant may
		// later be promoted, so keep its rolling admissions independently.
		oldest := l.overflow.oldest()
		l.overflow.remove(oldest)
		if len(l.cooled.entries) >= maxCooledKeys {
			// Extreme configured windows can exceed the exact history
			// bound. Until this record expires, keep untracked keys paced
			// at >= window/limit, never grant them a fresh full burst.
			expiring := l.cooled.oldest()
			l.cooled.remove(expiring)
			l.paceUntil = expiring.last.Add(l.window)
		}
		l.cooled.touch(oldest)
	}
	elapsed := a.now.Sub(l.origin)
	if e.count%l.batch == 0 {
		e.times = append(e.times, elapsed)
	} else {
		e.times[len(e.times)-1] = elapsed
	}
	e.count++
	e.last = a.now
	a.dest.touch(e)
}

func retrySeconds(remaining time.Duration) int {
	if remaining <= 0 {
		return 1
	}
	return int((remaining-1)/time.Second) + 1
}

// InFlightGate bounds conversion work and reserves capacity for recent successful clients.
type InFlightGate struct {
	mu        sync.Mutex
	max       int
	maxPer    int
	shared    int
	total     int
	returning int
	counts    map[string]int
	netCounts map[string]int
	recent    map[string]*list.Element
	success   list.List
	now       func() time.Time
}

const (
	recentSuccessTTL = 10 * time.Minute
	recentSuccessCap = 4096
)

func NewInFlightGate(capacity, maxPerClient int) *InFlightGate {
	capacity = max(1, capacity)
	maxPerClient = min(capacity, max(1, maxPerClient))
	shared := capacity
	if capacity > 2 {
		shared = max(maxPerClient, capacity-max(2, capacity/3))
	}
	return &InFlightGate{
		max: capacity, maxPer: maxPerClient, shared: shared,
		counts: make(map[string]int), netCounts: make(map[string]int), recent: make(map[string]*list.Element), now: time.Now,
	}
}

type successHistory struct {
	key              string
	previous, latest time.Time
}

// RecordSuccess counts completed responses, coalescing parallel refreshes.
func (g *InFlightGate) RecordSuccess(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	history := successHistory{key: key, latest: now}
	if prev := g.recent[key]; prev != nil {
		history.previous = prev.Value.(successHistory).latest
		if now.Sub(history.previous) < time.Minute {
			return
		}
		g.success.Remove(prev)
	} else if len(g.recent) == recentSuccessCap {
		oldest := g.success.Front()
		delete(g.recent, oldest.Value.(successHistory).key)
		g.success.Remove(oldest)
	}
	g.recent[key] = g.success.PushBack(history)
}

// Beyond shared capacity, accept only the first in-flight request from a
// newcomer or a qualified returning client. Newcomers can fill any free slot.
func (g *InFlightGate) admitReserved(key string) (allow, returning bool) {
	if g.counts[key] != 0 {
		return false, false
	}
	entry := g.recent[key]
	if entry == nil {
		return true, false
	}
	h := entry.Value.(successHistory)
	if h.previous.IsZero() || g.now().Sub(h.previous) >= recentSuccessTTL {
		return false, false
	}
	return g.returning < max(1, g.max/4) && g.returning < max(1, g.max-g.shared-1), true
}

func (g *InFlightGate) expireSuccesses(now time.Time) {
	for first := g.success.Front(); first != nil; first = g.success.Front() {
		h := first.Value.(successHistory)
		if now.Sub(h.latest) < recentSuccessTTL {
			return
		}
		delete(g.recent, h.key)
		g.success.Remove(first)
	}
}

type GateLimit uint8

const (
	Admitted GateLimit = iota
	ClientLimit
	NewClientPoolFull
	GlobalLimit
)

// TryAcquire reports whether the client or the new-client pool hit its limit.
func (g *InFlightGate) TryAcquire(key string) (release func(), clientLimited bool) {
	release, limit := g.TryAcquireWithReason(key)
	return release, limit == ClientLimit || limit == NewClientPoolFull
}

// TryAcquireWithReason lets HTTP handlers distinguish per-client throttling
// from exhaustion of shared capacity, including slots lent to newcomers.
func (g *InFlightGate) TryAcquireWithReason(key string) (release func(), limit GateLimit) {
	return g.TryAcquireWithNetwork(key, "")
}
func (g *InFlightGate) TryAcquireWithNetwork(key, network string) (release func(), limit GateLimit) {
	g.mu.Lock()
	defer g.mu.Unlock()

	count := g.counts[key]
	if count >= g.maxPer || network != "" && g.netCounts[network] >= g.maxPer {
		return nil, ClientLimit
	}
	if g.total >= g.shared {
		g.expireSuccesses(g.now())
	}
	if g.total >= g.max {
		if g.shared < g.max && g.returning == 0 && g.recent[key] == nil {
			return nil, NewClientPoolFull
		}
		return nil, GlobalLimit
	}
	var returning bool
	if g.total >= g.shared {
		if network != "" && g.netCounts[network] > 0 {
			return nil, GlobalLimit
		}
		var allow bool
		allow, returning = g.admitReserved(key)
		if !allow {
			return nil, GlobalLimit
		}
		if returning {
			g.returning++
		}
	}
	g.total++
	g.counts[key] = count + 1
	if network != "" {
		g.netCounts[network]++
	}
	return sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.total--
		if network != "" {
			g.netCounts[network]--
			if g.netCounts[network] == 0 {
				delete(g.netCounts, network)
			}
		}
		if returning {
			g.returning--
		}
		g.counts[key]--
		if g.counts[key] == 0 {
			delete(g.counts, key)
		}
	}), Admitted
}
