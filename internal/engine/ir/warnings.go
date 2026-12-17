package ir

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxWarnings     = 100
	maxWarningBytes = 1024
	// Count distinct omissions without retaining arbitrarily many messages.
	// Beyond this limit only the occurrence total remains exact.
	maxWarningKinds = 4096
)

type warningKey = [sha256.Size]byte

type warningEntry struct {
	text     string
	count    int
	sources  uint64
	priority bool
}

type warningLog struct {
	order           []warningKey
	entries         map[warningKey]*warningEntry
	priorities      int
	overflow        int
	overflowSources uint64
	published       int
}

func (m *SourceMeta) logWarnings() *warningLog {
	if m.warningLog == nil {
		m.warningLog = &warningLog{entries: make(map[warningKey]*warningEntry)}
	}
	return m.warningLog
}

func (m *SourceMeta) AddWarning(text string) {
	m.logWarnings().add(sha256.Sum256([]byte(text)), warningEntry{text: text, count: 1})
}

// AddEngineWarning gives conversion diagnostics precedence over parse noise.
func (m *SourceMeta) AddEngineWarning(text string) {
	m.logWarnings().add(sha256.Sum256([]byte(text)), warningEntry{text: text, count: 1, priority: true})
}

func warningText(text string, budget int) string {
	if len(text) <= budget {
		return text
	}
	end := budget - len("…")
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}

func (w *warningLog) add(key warningKey, incoming warningEntry) {
	e := w.entries[key]
	if e == nil {
		// Reserve capacity for critical diagnostics even after the key budget.
		if len(w.order) >= maxWarningKinds && (!incoming.priority || w.priorities >= maxWarnings) {
			w.overflow += incoming.count
			w.overflowSources |= incoming.sources
			return
		}
		e = &warningEntry{}
		w.entries[key] = e
		w.order = append(w.order, key)
		if len(w.order) <= maxWarnings {
			e.text = warningText(incoming.text, maxWarningBytes)
		}
	}
	e.count += incoming.count
	e.sources |= incoming.sources
	if incoming.priority && !e.priority && w.priorities < maxWarnings {
		e.priority = true
		w.priorities++
		e.text = warningText(incoming.text, maxWarningBytes)
	}
}

// MergeWarnings consumes raw counts even before the source has published its
// display list. Only unprocessed additions to that list need to be read.
func (m *SourceMeta) MergeWarnings(src SourceMeta, source int) {
	extra := src.Warnings
	var mask uint64
	if source > 0 {
		mask = 1 << source
	}
	if from := src.warningLog; from != nil {
		w := m.logWarnings()
		for _, key := range from.order {
			e := *from.entries[key]
			if mask != 0 {
				e.sources = mask
			}
			w.add(key, e)
		}
		if from.overflow > 0 {
			w.overflow += from.overflow
			w.overflowSources |= mask | from.overflowSources
		}
		extra = extra[min(from.published, len(extra)):]
	}
	for _, text := range extra {
		m.logWarnings().add(sha256.Sum256([]byte(text)), warningEntry{text: text, count: 1, sources: mask})
	}
}

func (m *SourceMeta) FinalizeWarnings() {
	extra := m.Warnings
	if w := m.warningLog; w != nil {
		extra = extra[min(w.published, len(extra)):]
	}
	for _, text := range extra {
		m.AddEngineWarning(text)
	}
	w := m.warningLog
	if w == nil {
		return
	}
	m.Warnings = make([]string, 0, min(len(w.order), maxWarnings+1))
	remaining := maxWarnings - w.priorities
	omitted, sources := w.overflow, w.overflowSources
	for _, key := range w.order {
		e := w.entries[key]
		if !e.priority {
			if remaining == 0 {
				omitted += e.count
				sources |= e.sources
				continue
			}
			remaining--
		}
		suffix := ""
		if e.count > 1 {
			suffix = fmt.Sprintf("（共 %d 次）", e.count)
		}
		m.Warnings = append(m.Warnings, warningText(e.text, maxWarningBytes-len(suffix))+suffix)
	}
	if omitted > 0 {
		kinds := "另有 " + strconv.Itoa(len(w.order)-len(m.Warnings))
		if w.overflow > 0 {
			kinds = "另有至少 " + strconv.Itoa(len(w.order)-len(m.Warnings))
		}
		summary := fmt.Sprintf("%s 种告警已省略（共 %d 次", kinds, omitted)
		if sources != 0 {
			var ids []string
			for i := 1; i < 64; i++ {
				if sources&(1<<i) != 0 {
					ids = append(ids, strconv.Itoa(i))
				}
			}
			summary += "，来源 " + strings.Join(ids, "、")
		}
		m.Warnings = append(m.Warnings, summary+"）")
	}
	w.published = len(m.Warnings)
}
