package engine

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
)

func dnsLeafSource42(tag, control string, share bool) string {
	nodes := detour40(tag, control)
	if !share {
		nodes = strings.Replace(nodes, `,"detour":"`+tag+`"`, "", 1)
	}
	return `{"dns":{"servers":[{"type":"udp","tag":"m","server":"192.0.2.1","detour":"` + tag + `"}],"final":"m"},` + nodes[1:]
}

func assertDNSLeaf42(t *testing.T, out Output, kind, bind string, share, renamed bool) {
	t.Helper()
	var body struct {
		DNS struct {
			Final   string
			Servers []struct{ Tag, Detour, Server string }
		}
		Route struct {
			Default struct{ Server string } `json:"default_domain_resolver"`
		}
		Outbounds []struct {
			Tag, Type, Server, Detour string
			Bind                      string `json:"bind_interface"`
		}
	}
	if err := json.Unmarshal(out.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Route.Default.Server != body.DNS.Final {
		t.Errorf("default resolver bypassed source DNS: %v", body.Route.Default)
	}
	var name string
	for _, s := range body.DNS.Servers {
		if s.Tag == body.DNS.Final && s.Server == "192.0.2.1" {
			name = s.Detour
		}
	}
	if name == "" || renamed && ir.ReservedPolicyName(name) {
		t.Fatalf("unbound DNS detour %q", name)
	}
	found := 0
	for _, ob := range body.Outbounds {
		if ob.Tag == name {
			found++
			if ob.Type != kind || ob.Bind != bind {
				t.Errorf("wrong DNS control %+v", ob)
			}
		}
		if ob.Server == "exit.example" && (ob.Detour == name) != share {
			t.Errorf("wrong shared tag %v", ob)
		}
		if bind != "" && ob.Bind == bind && ob.Tag != name {
			t.Errorf("duplicate control %v", ob)
		}
	}
	if found != 1 {
		t.Errorf("found %d targets for %s", found, name)
	}
}

func TestR42DNSLeaf(t *testing.T) {
	for _, tc := range []struct {
		id, tag, kind, extra, bind string
		share, renamed             bool
	}{
		{"direct", "local", "direct", `,"bind_interface":"lo0"`, "lo0", false, false},
		{"block", "blk", "block", "", "", false, false},
		{"shared", "direct", "direct", `,"bind_interface":"lo0"`, "lo0", true, true},
		{"shared-block", "REJECT", "block", "", "", true, true},
		{"rename", "DIRECT", "direct", `,"bind_interface":"lo0"`, "lo0", false, true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			id := "04-" + tc.id
			src := dnsLeafSource42(tc.tag, `{"type":"`+tc.kind+`","tag":"`+tc.tag+`"`+tc.extra+`}`, tc.share)
			inputR42(t, id, src, ir.TargetSingBox)
			opts := dnsOptions(ir.TargetSingBox)
			opts.AppendType = true
			out := intactR42(t, id, src, opts)
			assertDNSLeaf42(t, out, tc.kind, tc.bind, tc.share, tc.renamed)
			opts.Preserve = false
			plain := intactR42(t, id+"-no-dns", src, opts)
			if !tc.share && strings.Contains(string(plain.Body), `"bind_interface"`) {
				t.Error("unreferenced control emitted")
			}
		})
	}
}

func TestR42DNSLeafSource(t *testing.T) {
	a, b := "https://first.example/sub", "https://second.example/sub"
	f := dialerFetcher{
		a: strings.ReplaceAll(detour40("local", `{"type":"direct","tag":"local","bind_interface":"lo1"}`), ".example", ".example.net"),
		b: dnsLeafSource42("local", `{"type":"direct","tag":"local","bind_interface":"lo0"}`, false),
	}
	e := New(f, ruleset.New(f, 8, 1<<20, 0))
	opts := dnsOptions(ir.TargetSingBox)
	opts.SourceURLs = []string{a, b}
	opts.Sort = true
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	var rep inspect.Report
	if err != nil || json.Unmarshal(diag.Body, &rep) != nil || rep.InputNodes != 4 || rep.OutputNodes != 4 || len(rep.FilteredNodes) != 0 || len(rep.Warnings) != 0 {
		t.Fatalf("multi-source %v: %v", err, rep.Warnings)
	}
	checkR40Strict(t, e, opts, "")
	assertDNSLeaf42(t, out, "direct", "lo0", false, false)
	dumpKernelFixture(t, os.Getenv("SUBWEB_R42_DUMP"), "04-multi", opts.Target, out.Body, rep)
}

func TestR42DNSLeafReject(t *testing.T) {
	for _, tc := range []struct{ extra, reason string }{
		{`"connect_timeout":null`, "connect_timeout"},
		{`"domain_resolver":"m"`, "无法重绑"},
		{`"netns":"do-not-print"`, "暂不支持"},
		{`"bind_interface":"lo0"},{"type":"block","tag":"local"`, "重名"},
	} {
		src := dnsLeafSource42("local", `{"type":"direct","tag":"local",`+tc.extra+`}`, false)
		e := fidelityEngine(src)
		opts := dnsOptions(ir.TargetSingBox)
		_, err := e.Convert(t.Context(), opts)
		checkR40Error(t, err, 422, "dns_incompatible", "detour", tc.reason)
		if err != nil && strings.Contains(err.Error(), "do-not-print") {
			t.Errorf("leaked field value")
		}
		checkR40Strict(t, e, opts, "dns_incompatible", "detour", tc.reason)
	}
}
