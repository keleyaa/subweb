package parser

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
)

func TestR56BOMPrefixedSubscription(t *testing.T) {
	flow := "{\"proxies\":[], " + strings.Repeat("a,", 130000) + "a}\n"
	for _, separator := range []string{"\n", "\r", "\u0085", "\u2028", "\u2029", "\r\n"} {
		for _, prefix := range []string{"a", "0", "#", "|", "-", ";"} {
			for _, encoded := range []bool{false, true} {
				t.Run(fmt.Sprintf("%X/%s/base64=%t", []byte(separator), prefix, encoded), func(t *testing.T) {
					input := []byte("\uFEFF\uFEFF" + separator + prefix + flow)
					if encoded {
						input = []byte(base64.StdEncoding.EncodeToString(input))
					}
					runtime.GC()
					var before, after runtime.MemStats
					runtime.ReadMemStats(&before)
					start := time.Now()
					profile, err := ParseSubscriptionContext(t.Context(), input, ir.SourceMeta{})
					elapsed := time.Since(start)
					runtime.ReadMemStats(&after)
					allocated := after.TotalAlloc - before.TotalAlloc
					if err == nil || len(profile.Nodes) != 0 || errors.Is(err, yamlcheck.ErrDuplicateKey) || allocated >= 8<<20 {
						t.Fatalf("subscription rejection err=%v nodes=%d allocated=%d", err, len(profile.Nodes), allocated)
					}
					t.Logf("input=%d allocated=%d elapsed=%s", len(input), allocated, elapsed)
				})
			}
		}
	}
}

func TestR56YAMLStreamNormalization(t *testing.T) {
	raw := []byte("\uFEFF\uFEFF\na{\"proxies\":[], " + strings.Repeat("a,", 130000) + "a}\n")
	cleaned := cleanSubscriptionBody(raw)
	want := strings.TrimSpace(string(yamlcheck.TrimStreamBOMs(raw)))
	for _, name := range []string{"subscription", "validate", "decode"} {
		t.Run(name, func(t *testing.T) {
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			var root *yaml.Node
			var err error
			switch name {
			case "subscription":
				root, err = subscriptionYAML(t.Context(), raw, cleaned)
			case "validate":
				root, err = validateYAMLAST(t.Context(), raw)
			case "decode":
				root, err = decodeYAMLAST(t.Context(), raw)
			}
			runtime.ReadMemStats(&after)
			if err != nil || root == nil || len(root.Content) != 1 || root.Content[0].Kind != yaml.ScalarNode || root.Content[0].Value != want {
				t.Fatalf("normalized scalar changed, err=%v", err)
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 8<<20 {
				t.Fatalf("normalized decode allocated %d bytes", allocated)
			}
		})
	}
	if !bytes.HasPrefix(raw, []byte("\uFEFF\uFEFF\n")) {
		t.Fatal("normalization mutated the input buffer")
	}
}

func TestR56StreamBOMCompatibility(t *testing.T) {
	const proxy = "proxies: [{name: example, type: trojan, server: proxy.example, port: 443, password: test}]\n"
	for count := range 4 {
		input := []byte(strings.Repeat("\uFEFF", count) + proxy + "note: |-\n  \uFEFFtext\n")
		root, err := subscriptionYAML(t.Context(), input, cleanSubscriptionBody(input))
		var document struct{ Note string }
		if err != nil || root.Decode(&document) != nil || document.Note != "\uFEFFtext" {
			t.Fatalf("BOM count %d changed block content, err=%v", count, err)
		}
		for _, body := range [][]byte{input, []byte(base64.StdEncoding.EncodeToString(input))} {
			profile, err := ParseSubscriptionContext(t.Context(), body, ir.SourceMeta{})
			if err != nil || len(profile.Nodes) != 1 || profile.Nodes[0].Name != "example" {
				t.Fatalf("BOM count %d changed valid subscription, err=%v", count, err)
			}
		}
	}
	if _, err := subscriptionYAML(t.Context(), []byte("\uFEFF\uFEFF{proxies: []}\n"), []byte("{proxies: []}")); err != nil {
		t.Fatalf("valid multi-BOM flow rejected: %v", err)
	}
}
