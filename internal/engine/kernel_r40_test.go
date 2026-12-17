package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func dumpR40(t *testing.T, id string, target ir.Target, out, diag Output) {
	t.Helper()
	dir := os.Getenv("SUBWEB_R40_DUMP")
	if dir == "" {
		return
	}
	switch target {
	case ir.TargetClash, ir.TargetStash, ir.TargetClashR, ir.TargetSingBox:
	default:
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for suffix, body := range map[string][]byte{"": out.Body, ".diag": diag.Body} {
		if err := os.WriteFile(filepath.Join(dir, id+"."+string(target)+suffix), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func checkR40Error(t *testing.T, err error, status int, code string, parts ...string) {
	t.Helper()
	var ce Error
	if !errors.As(err, &ce) || ce.Status != status || ce.Code != code {
		t.Errorf("want %d %s, got %v", status, code, err)
		return
	}
	for _, part := range parts {
		if !strings.Contains(ce.Detail, part) {
			t.Errorf("missing %q in %q", part, ce.Detail)
		}
	}
}

func checkR40Strict(t *testing.T, e *Engine, opts ir.ConversionOptions, code string, parts ...string) {
	t.Helper()
	opts.StrictDNS = true
	for _, run := range []func() (Output, error){func() (Output, error) { return e.Convert(t.Context(), opts) }, func() (Output, error) { return e.Inspect(t.Context(), opts) }} {
		_, err := run()
		if code == "" {
			if err != nil {
				t.Errorf("unexpected strict failure: %v", err)
			}
			continue
		}
		checkR40Error(t, err, 422, code, parts...)
	}
}

func convertR40(t *testing.T, id, source string, opts ir.ConversionOptions) (Output, inspect.Report) {
	t.Helper()
	e := fidelityEngine(source)
	out, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var report inspect.Report
	if err := json.Unmarshal(diag.Body, &report); err != nil {
		t.Fatal(err)
	}
	dumpR40(t, id, opts.Target, out, diag)
	return out, report
}

const baseSB40 = `{"type":"trojan","tag":"Entry","server":"entry.example","server_port":443,"password":"example","tls":{"enabled":true}}`

const controls40 = `{"outbounds":[` + baseSB40 + `,{"type":"direct"},{"type":"block"},{"type":"selector","outbounds":["Entry"]},{"type":"urltest","outbounds":["Entry"]}]}`

func TestR40SingBoxRejectedTypes(t *testing.T) {
	opts := dnsOptions(ir.TargetSingBox)
	for _, typ := range strings.Fields("ssh tor shadowtls shadowsocksr naive bridge tailscale openvpn openvpn-client openvpn-server openconnect unknown-private-value") {
		t.Run(typ, func(t *testing.T) {
			bad := `{"type":"` + typ + `","tag":"SshNode","server":"ssh.example","server_port":22,"user":"demo","password":"synthetic"}`
			src := `{"outbounds":[` + baseSB40 + `,` + bad + `]}`
			only := `{"outbounds":[` + bad + `]}`
			if strings.HasPrefix(typ, "open") || typ == "tailscale" {
				only = `{"endpoints":[` + bad + `]}`
				src = `{"outbounds":[` + baseSB40 + `],` + only[1:]
			}
			if typ == "ssh" {
				dumpR40(t, "01-input", opts.Target, Output{Body: []byte(src)}, Output{Body: []byte("{}")})
			}
			want := "暂不支持 sing-box 节点类型 " + typ
			if strings.HasPrefix(typ, "unknown") {
				want = "类型或值无效"
			}
			out, rep := convertR40(t, "01-"+typ, src, opts)
			warnings := strings.Join(out.Meta.Warnings, " ")
			if !strings.Contains(warnings, "SshNode") || !strings.Contains(warnings, want) || strings.Contains(warnings, "private-value") || strings.Contains(string(out.Body), "SshNode") || rep.InputNodes != 2 || rep.OutputNodes != 1 || len(rep.FilteredNodes) != 1 || rep.FilteredNodes[0].Name != "SshNode" || !strings.Contains(rep.FilteredNodes[0].Reason, want) {
				t.Errorf("warnings=%v counts=%d/%d rejected=%v", warnings, rep.InputNodes, rep.OutputNodes, rep.FilteredNodes)
			}
			checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "SshNode", want)
			_, err := fidelityEngine(only).Convert(t.Context(), opts)
			checkR40Error(t, err, 400, "no_nodes", "SshNode", want)
		})
	}
	src := controls40
	out, rep := convertR40(t, "01-control", src, opts)
	if len(out.Meta.Warnings) != 0 || rep.InputNodes != 1 || len(rep.FilteredNodes) != 0 {
		t.Errorf("unexpected control loss: %v", rep)
	}
	checkR40Strict(t, fidelityEngine(src), opts, "")
}

func TestR40OfflineFixtures(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join("testdata", "r40", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
		t.Run("dialer-policy/"+string(target), func(t *testing.T) {
			src := read("dialer-policy.yaml")
			opts := dnsOptions(target)
			out, rep := convertR40(t, "02-fixture", src, opts)
			g, entry := chainGroup40(t, out)
			if g["empty-fallback"] != entry || g["disable-udp"] != true || rep.OutputNodes != 2 || rep.DNSStatus != "dns_policy_dropped" {
				t.Fatalf("fixture: group=%v report=%+v", g, rep)
			}
			for _, missing := range []string{"missing-fake", "missing-main", "missing-proxy"} {
				if strings.Contains(string(out.Body), missing) || !strings.Contains(strings.Join(rep.Warnings, " "), missing) {
					t.Errorf("missing loss notice or unresolved reference: %s", missing)
				}
			}
			for _, keep := range []string{"+.a.example", "+.b.example", "+.local.example"} {
				if !strings.Contains(string(out.Body), keep) {
					t.Errorf("missing valid sibling %s", keep)
				}
			}
			checkR40Strict(t, fidelityEngine(src), opts, "dns_incompatible")
		})
	}
	opts := dnsOptions(ir.TargetSingBox)
	t.Run("detour", func(t *testing.T) {
		src := read("detour.json")
		dumpR40(t, "08-input-fixture", opts.Target, Output{Body: []byte(src)}, Output{Body: []byte("{}")})
		out, rep := convertR40(t, "08-fixture", src, opts)
		obs, tag, entry := inspectOutbound40(t, out.Body)
		if rep.OutputNodes != 2 || len(rep.Warnings) != 0 || obs[tag].Default != "Auto" || obs["Auto"].Interval != "2m" || len(obs["Auto"].Members) != 2 || obs["Auto"].Members[0] != entry {
			t.Fatalf("unexpected detour: %v %v", obs, rep)
		}
		checkR40Strict(t, fidelityEngine(src), opts, "")
	})
	t.Run("remote", func(t *testing.T) {
		src := read("remote.ini")
		out, rep := convertR40(t, "12-fixture", src, opts)
		var cfg dnsConfig40
		if err := json.Unmarshal(out.Body, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Route.Resolver.Server == "" || cfg.Route.Resolver.Server == "dns-bootstrap" || rep.DNSStatus != "dns_pool_approximated" || strings.Contains(string(out.Body)+strings.Join(rep.Warnings, " "), "omit-me") {
			t.Fatalf("unexpected resolver: %v %v", cfg.Route.Resolver, rep)
		}
		checkR40Strict(t, fidelityEngine(src), opts, "dns_incompatible")
	})
}
