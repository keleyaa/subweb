package ir

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestR51RawDNSLimits(t *testing.T) {
	maps := make([]any, 40000)
	for i := range maps {
		maps[i] = map[string]any{"k": 1}
	}
	for name, v := range map[string]any{"containers": maps, "bytes": strings.Repeat("a", MaxRawMihomoDNSBytes+1), "nodes": make([]int, MaxRawMihomoDNSNodes), "depth": func() any {
		var x any = "x"
		for range 66 {
			x = map[string]any{"k": x}
		}
		return x
	}()} {
		t.Run(name, func(t *testing.T) {
			if err := CheckRawMihomoDNS(v); !errors.Is(err, ErrRawMihomoDNSLimit) {
				t.Fatalf("got %v", err)
			}
		})
	}
	filters := make([]string, 20000)
	for i := range filters {
		filters[i] = fmt.Sprintf("%d.example", i)
	}
	if err := CheckRawMihomoDNS(map[string]any{"fake-ip-filter": filters}); err != nil {
		t.Fatal(err)
	}
}
