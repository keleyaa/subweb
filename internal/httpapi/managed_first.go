package httpapi

import (
	"container/list"
	"context"
	"strings"
	"sync"
	"time"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

const (
	managedFirstTTL        = time.Minute
	managedFirstMaxEntries = 64
	managedFirstMaxBytes   = 8 << 20
)

type managedFirstEntry struct {
	token string
	timer *time.Timer
	added time.Time
	size  int

	// Only retain delivery data. SourceMeta also owns a private warning log.
	body                  []byte
	contentType           string
	subscriptionUserinfo  string
	profileUpdateInterval string
	profileTitle          string
	contentDisposition    string
	dnsGroupApproximated  bool
	dnsPoolApproximated   bool
}

// managedFirstCache holds the result of creation-time validation briefly so a
// first refresh can use it. Entries are private to this process and one GET.
type managedFirstCache struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	order   list.List
	bytes   int
}

func (c *managedFirstCache) remove(e *list.Element) {
	entry := e.Value.(managedFirstEntry)
	entry.timer.Stop()
	delete(c.entries, entry.token)
	c.bytes -= entry.size
	c.order.Remove(e)
}

func (c *managedFirstCache) put(token string, output engine.Output) {
	// Charge all variable-length data. The entry limit bounds fixed overhead
	// (map, list, timer and struct). Copy slices and substrings to the billed size.
	size := len(token) + len(output.Body) + len(output.ContentType) + len(output.Meta.SubscriptionUserinfo) +
		len(output.Meta.ProfileUpdateInterval) + len(output.Meta.ProfileTitle) + len(output.Meta.ContentDisposition)
	if size > managedFirstMaxBytes {
		return
	}
	token = strings.Clone(token)
	entry := managedFirstEntry{
		token: token, size: size, body: make([]byte, len(output.Body)),
		contentType:           strings.Clone(output.ContentType),
		subscriptionUserinfo:  strings.Clone(output.Meta.SubscriptionUserinfo),
		profileUpdateInterval: strings.Clone(output.Meta.ProfileUpdateInterval),
		profileTitle:          strings.Clone(output.Meta.ProfileTitle),
		contentDisposition:    strings.Clone(output.Meta.ContentDisposition),
		dnsGroupApproximated:  output.DNSGroupApproximated,
		dnsPoolApproximated:   output.DNSPoolApproximated,
	}
	copy(entry.body, output.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*list.Element)
	}
	if e := c.entries[token]; e != nil {
		c.remove(e)
	}
	for c.order.Len() >= managedFirstMaxEntries || c.bytes+size > managedFirstMaxBytes {
		c.remove(c.order.Front())
	}
	// Bound retention even when a new link is never requested.
	var timer *time.Timer
	timer = time.AfterFunc(managedFirstTTL, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if e := c.entries[token]; e != nil && e.Value.(managedFirstEntry).timer == timer {
			c.remove(e)
		}
	})
	entry.added, entry.timer = time.Now(), timer
	c.entries[token] = c.order.PushBack(entry)
	c.bytes += size
}

// take consumes GET results after confirming the access token in the store.
// HEAD uses the same metadata but leaves the body available for the first GET.
func (c *managedFirstCache) take(ctx context.Context, token string, consume bool) (engine.Output, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil {
		return engine.Output{}, false
	}
	e := c.entries[token]
	if e == nil {
		return engine.Output{}, false
	}
	entry := e.Value.(managedFirstEntry)
	if time.Since(entry.added) >= managedFirstTTL {
		c.remove(e)
		return engine.Output{}, false
	}
	if consume {
		c.remove(e)
	}
	return engine.Output{
		Body:                 entry.body,
		ContentType:          entry.contentType,
		DNSGroupApproximated: entry.dnsGroupApproximated,
		DNSPoolApproximated:  entry.dnsPoolApproximated,
		Meta: ir.SourceMeta{
			SubscriptionUserinfo:  entry.subscriptionUserinfo,
			ProfileUpdateInterval: entry.profileUpdateInterval,
			ProfileTitle:          entry.profileTitle,
			ContentDisposition:    entry.contentDisposition,
		},
	}, true
}
