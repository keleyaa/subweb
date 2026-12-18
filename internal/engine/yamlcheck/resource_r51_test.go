package yamlcheck

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestR51AliasContainers(t *testing.T) {
	raw := "a: &a {k: 1}\nb: &b [" + strings.Repeat("*a,", 19) + "*a]\nc: &c [" + strings.Repeat("*b,", 19) + "*b]\nd: &d [" + strings.Repeat("*c,", 19) + "*c]\ne: [" + strings.Repeat("*d,", 9) + "*d]\n"
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &root); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	start := time.Now()
	_, err := Decode(context.Background(), &root, Limits{})
	runtime.ReadMemStats(&b)
	if !errors.Is(err, ErrComplexity) {
		t.Fatalf("expected complexity, got %v", err)
	}
	t.Logf("elapsed=%s allocated=%d", time.Since(start), b.TotalAlloc-a.TotalAlloc)
	if b.TotalAlloc-a.TotalAlloc > 2<<20 {
		t.Fatal("alias rejection allocated over 2 MiB")
	}
}
