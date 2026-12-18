package ratelimit

import (
	"fmt"
	"testing"
)

func TestR50NetworkGate(t *testing.T) {
	g := NewInFlightGate(4, 3)
	var releases []func()
	for i := range 3 {
		r, _ := g.TryAcquireWithNetwork(fmt.Sprint(i), "net")
		if r == nil {
			t.Fatal("shared admission denied")
		}
		releases = append(releases, r)
	}
	if r, _ := g.TryAcquireWithNetwork("other-client", "net"); r != nil {
		r()
		t.Fatal("same network took reserved capacity")
	}
	r, _ := g.TryAcquireWithNetwork("independent", "different")
	if r == nil {
		t.Fatal("independent network denied")
	}
	r()
	for _, r := range releases {
		r()
	}
	if len(g.netCounts) != 0 {
		t.Fatal("network counts leaked")
	}
}
