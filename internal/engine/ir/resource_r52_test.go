package ir

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestR52NodeBudgets(t *testing.T) {
	n := ProxyNode{Password: strings.Repeat("a", 1<<20)}
	nodes := make([]ProxyNode, 17)
	for i := range nodes {
		nodes[i] = n
	}
	if !errors.Is(CheckNodesBudget(nodes), ErrNodeFieldLimit) {
		t.Fatal("scalar aggregation unbounded")
	}
	n = ProxyNode{Peers: make([]WireGuardPeer, 5)}
	for i := range n.Peers {
		n.Peers[i].AllowedIPs = make([]string, 256)
	}
	if n.CheckFieldLimits() == nil {
		t.Fatal("peer multiplier accepted")
	}
	n = ProxyNode{Transport: TransportConfig{HTTPHeaders: map[string][]string{}}}
	for i := range 9 {
		n.Transport.HTTPHeaders[strings.Repeat("x", i+1)] = make([]string, 32)
	}
	if n.CheckFieldLimits() == nil {
		t.Fatal("header multiplier accepted")
	}
	n = ProxyNode{TLS: TLSConfig{CertPublicKeySHA256: make([]string, 33)}}
	if n.CheckFieldLimits() == nil {
		t.Fatal("pins unbounded")
	}
}
func TestR52PrivateOptionsBudget(t *testing.T) {
	for _, o := range []*SingBoxOptions{
		{outbound: map[string]any{"client_metadata": strings.Repeat("a", 1025)}},
		{tls: map[string]any{"cipher_suites": make([]string, 65)}},
	} {
		if o.CheckLimits() == nil || o.ScalarBytes() == 0 && len(o.tls) == 0 {
			t.Fatal("private options escaped budget")
		}
	}
}
func TestR52DNSBytes(t *testing.T) {
	d := SemanticDNS{Hosts: map[string]string{"x": strings.Repeat("x", MaxDNSHostBytes)}}
	if d.CheckLimits() == nil {
		t.Fatal("hosts bytes unbounded")
	}
	d = SemanticDNS{Policies: []DNSPolicyRule{{Servers: []DNSServer{{Raw: strings.Repeat("x", MaxDNSPolicyBytes+1)}}}}}
	if d.CheckLimits() == nil {
		t.Fatal("raw resolver bytes unbounded")
	}
}

func TestR52NestedCollectionBudget(t *testing.T) {
	// Repeated values are charged, even when their byte length is zero.
	n := ProxyNode{Transport: TransportConfig{XHTTPExtra: map[string]any{"v": make([]any, 400)}}}
	nodes := make([]ProxyNode, 1000)
	for i := range nodes {
		nodes[i] = n
	}
	if CheckNodesBudget(nodes) == nil {
		t.Fatal("nested extra collection items were not charged")
	}
}

func TestR52AllNodeScalarFields(t *testing.T) {
	var n ProxyNode
	var seed func(reflect.Value) int
	seed = func(v reflect.Value) int {
		if !v.CanSet() {
			return 0
		}
		size := 0
		switch v.Kind() {
		case reflect.String:
			v.SetString("abc")
			return 3
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				size += seed(v.Field(i))
			}
		case reflect.Pointer:
			v.Set(reflect.New(v.Type().Elem()))
			size += seed(v.Elem())
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			size += seed(v.Index(0))
		case reflect.Map:
			v.Set(reflect.MakeMap(v.Type()))
			k := reflect.New(v.Type().Key()).Elem()
			size += seed(k)
			value := reflect.New(v.Type().Elem()).Elem()
			size += seed(value)
			v.SetMapIndex(k, value)
		case reflect.Interface:
			v.Set(reflect.ValueOf(map[string][]string{"abc": {"def", "ghi"}}))
			return 9
		}
		return size
	}
	want := seed(reflect.ValueOf(&n).Elem())
	if got := NodeScalarBytes(n); got != want {
		t.Fatalf("all fields scalar bytes got=%d want=%d", got, want)
	}
}

func TestR52AnyTLSPrivateScalars(t *testing.T) {
	o := &AnyTLSIdleOptions{source: TargetClash, values: [3]any{strings.Repeat("a", MaxNodeExtraBytes+1)}}
	n := ProxyNode{AnyTLSIdle: o}
	if NodeScalarBytes(n) < MaxNodeExtraBytes || n.CheckFieldLimits() == nil {
		t.Fatal("private native idle values escaped the budget")
	}
}
