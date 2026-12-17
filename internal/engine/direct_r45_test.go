package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestR45WeakDirect(t *testing.T) {
	for i, tc := range []struct {
		fields, key string
		want        any
	}{
		{"interface-name: 123", "interface-name", "123"},
		{"interface-name: 12.5", "interface-name", "1.25E+01"},
		{"interface-name: '012'", "interface-name", "012"},
		{"ip-version: 1", "ip-version", "dual"},
		{"ip-version: '1'", "ip-version", "dual"},
		{"ip-version: private-value", "ip-version", "dual"},
		{"ip-version: IpV6-PreFer", "ip-version", "ipv6-prefer"},
		{"routing-mark: 12.5", "routing-mark", 12},
		{"interface-name: lo0, routing-mark: 1.5", "routing-mark", 1},
		{"routing-mark: '0x2a'", "routing-mark", 42},
		{"routing-mark: 4294967296", "routing-mark", int64(4294967296)},
		{"routing-mark: -1", "routing-mark", -1},
		{"tfo: 2", "tfo", true},
		{"mptcp: 0", "mptcp", false},
	} {
		id := fmt.Sprintf("04-value-%d", i)
		src := directSource44(tc.fields, true)
		input45(t, id, src, ir.TargetClash, true)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			t.Run(id+"/"+string(target), func(t *testing.T) {
				opts := dnsOptions(target)
				out := intact45(t, id, fidelityEngine(src), opts, 2)
				assertWeakDirect45(t, out, tc.key, tc.want)
			})
		}
	}
}

func TestR45DirectBounds(t *testing.T) {
	for i, field := range []string{"ip-version: [private-value]", "routing-mark: '12.5'", "tfo: 'true'", "mptcp: 1.5", "interface-name: true"} {
		id := fmt.Sprintf("04-invalid-%d", i)
		src := directSource44(field, true)
		input45(t, id, src, ir.TargetClash, false)
		opts := dnsOptions(ir.TargetClash)
		e := fidelityEngine(src)
		_, rep := convert45(t, id, e, opts)
		key, _, _ := strings.Cut(field, ":")
		if rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "Exit" || !strings.Contains(rep.FilteredNodes[0].Reason, key) || strings.Contains(fmt.Sprint(rep.Warnings), "private-value") {
			t.Errorf("wrong diagnosis: %v", rep.FilteredNodes)
		}
		checkR40Strict(t, e, opts, "node_incompatible", "Exit", key)
	}
	for _, value := range []string{"4294967296", "-1"} {
		e := fidelityEngine(directSource44("routing-mark: "+value, true))
		checkR40Strict(t, e, dnsOptions(ir.TargetSingBox), "node_incompatible", "Exit", "routing-mark")
	}
}

func assertWeakDirect45(t *testing.T, out Output, key string, want any) {
	t.Helper()
	var doc struct{ Proxies []map[string]any }
	if err := yaml.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	var local map[string]any
	var dialer any
	for _, n := range doc.Proxies {
		if n["type"] == "direct" {
			local = n
		}
		if n["server"] == "exit.example" {
			dialer = n["dialer-proxy"]
		}
	}
	if n, ok := want.(int64); ok {
		if got, ok := local[key].(int); ok {
			local[key] = int64(got)
		}
		want = n
	}
	if local["name"] != "local" || dialer != "local" || local[key] != want || strings.Contains(string(out.Body), "private-value") {
		t.Errorf("wrong %s or binding: %v via %v want %v", key, local, dialer, want)
	}
}
