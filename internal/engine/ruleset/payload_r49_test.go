package ruleset

import (
	"bytes"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func checkInvalidClashPayload(t *testing.T, data []byte) {
	t.Helper()
	items, err := parseClashPayloadItems(t.Context(), data)
	if items != nil || err != (Error{http.StatusBadRequest, "config_invalid", "invalid Clash ruleset payload"}) {
		t.Errorf("items=%d err=%.100v", len(items), err)
	}
}

func TestR49ClashKeys(t *testing.T) {
	const payload = "payload: [x.example]\n"
	for _, tc := range []struct{ name, body string }{
		{"root", payload + "'payload': [other.example]"},
		{"metadata", payload + "metadata: [{inner: {private: a, 'private': b}}]"},
		{"mixed tags", payload + "metadata: {1: a, '1': b}"},
		{"merge", "default: &d {a: 1}\n<<: *d\n<<: *d\n" + payload},
		{"nested merge", payload + "default: &d {a: 1}\nmetadata: {<<: *d, <<: *d}"},
		{"complex", payload + "metadata: {[a, b]: c}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkInvalidClashPayload(t, []byte(tc.body))
		})
	}
}

func TestR49ClashDuplicateBudget(t *testing.T) {
	for _, tc := range []struct {
		name       string
		n, workers int
	}{
		{"n2000", 2000, 1},
		{"n2000-four", 2000, 4},
		{"n8000", 8000, 1},
		{"n8000-four", 8000, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(strings.Repeat("a: 1\n", tc.n) + "payload: [x.example]\n")
			start := make(chan struct{})
			var wg sync.WaitGroup
			for range tc.workers {
				input := bytes.Clone(data)
				wg.Go(func() {
					<-start
					checkInvalidClashPayload(t, input)
				})
			}
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			close(start)
			wg.Wait()
			runtime.ReadMemStats(&after)
			allocated := after.TotalAlloc - before.TotalAlloc
			t.Logf("workers=%d bytes=%d allocated=%.2f MiB", tc.workers, len(data), float64(allocated)/(1<<20))
			if allocated >= uint64(tc.workers)*(64<<20) {
				t.Errorf("allocated %d bytes, want less than 64 MiB per worker", allocated)
			}
		})
	}
}

func TestR49ClashMergeOverride(t *testing.T) {
	for _, body := range []string{
		"defaults: &d {payload: [other.example]}\n<<: *d\npayload: [x.example]",
		"defaults: &d {payload: [x.example]}\n<<: *d",
		"first: &a {payload: [x.example]}\nsecond: &b {note: valid}\n<<: [*a, *b]",
		"item: &i x.example\n? 'payload'\n: [*i]\nmetadata: [{a: 1}, {a: 2}]",
	} {
		items, err := parseClashPayloadItems(t.Context(), []byte(body))
		if err != nil || len(items) != 1 || items[0] != "x.example" {
			t.Errorf("merge or explicit key not preserved: items=%v err=%v", items, err)
		}
	}
}

func TestR49ClashValidBoundary(t *testing.T) {
	const header = "defaults: &d {payload: [other.example]}\n<<: *d\n? 'payload'\n: ["
	item := strings.Repeat("a", 58) + ".example"
	body := header + strings.Repeat(item+",", maxRuleListItems) + "]\n#"
	body += strings.Repeat("x", MaxRuleListBytes-len(body))
	items, err := parseClashPayloadItems(t.Context(), []byte(body))
	if err != nil || len(items) != maxRuleListItems || items[0] != item || items[len(items)-1] != item {
		t.Fatalf("at both limits: items=%d err=%.100v", len(items), err)
	}
}
