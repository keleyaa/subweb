package yamlcheck

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestKeyIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"tag", "{1: a, !!str 1: b}", ErrDuplicateKey},
		{"spelling", "{1: a, 01: b}", nil},
		{"escaped", `{a: 1, "\x61": 2}`, ErrDuplicateKey},
		{"empty", "{'': 1, '': 2}", ErrDuplicateKey},
		{"merge twice", "default: &d {a: 1}\nmap: {<<: *d, <<: *d}", ErrDuplicateKey},
		{"override", "default: &d {a: 1}\nmap: {<<: *d, a: 2}", nil},
		{"separate maps", "[{a: 1}, {a: 2}]", nil},
		{"scalar alias", "name: &key a\n*key : x\nkey: b", nil},
		{"alias twice", "name: &key a\n*key : x\n*key : y", ErrDuplicateKey},
		{"sequence", "? [a, b]\n: 1", ErrComplexKey},
		{"mapping", "? {a: b}\n: 1", ErrComplexKey},
		{"non-scalar alias", "key: &k [a]\n*k : 1", ErrComplexKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var root yaml.Node
			if err := yaml.Unmarshal([]byte(tc.body), &root); err != nil {
				t.Fatal(err)
			}
			if err := CheckKeys(t.Context(), &root); err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			// Compare the pinned decoder on tiny fixtures only.
			var out any
			err := root.Decode(&out)
			if (err == nil) != (tc.want == nil) || (tc.want == ErrDuplicateKey && !strings.Contains(err.Error(), "already defined")) {
				t.Fatalf("yaml.v3 disagrees with %v: %v", tc.want, err)
			}
		})
	}
}

type cancelOnCheck struct {
	context.Context
	cancel context.CancelFunc
	left   int
}

func (c *cancelOnCheck) Err() error {
	c.left--
	if c.left == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestKeyTraversal(t *testing.T) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte("a: &a [*a]\nb: ["+strings.Repeat("x,", 1024)+"]"), &root); err != nil {
		t.Fatal(err)
	}
	// Visiting an alias must not walk back to its target.
	if err := CheckKeys(t.Context(), &root); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := CheckKeys(&cancelOnCheck{ctx, cancel, 16}, &root); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation during traversal, got %v", err)
	}
}
