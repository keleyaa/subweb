package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSingBoxMihomoECS(t *testing.T) {
	for _, tc := range []struct {
		name, servers, extra, tag, action, subnet string
		override, pool                            bool
	}{
		{"single", `"https://dns.example/dns-query#ecs=192.0.2.0/24"`, "", "dns-remote", "route", "192.0.2.0/24", false, false},
		{"first", `"https://dns.example/dns-query#ecs=192.0.2.4", "https://other.example/dns-query"`, "", "dns-remote-1", "evaluate", "192.0.2.4/32", false, true},
		{"last", `"https://other.example/dns-query", "https://dns.example/dns-query#ecs=2001:db8::1%2F64&ecs-override=true"`, "", "dns-remote-2", "route", "2001:db8::/64", true, true},
		{"same address", `"https://dns.example/dns-query", "https://dns.example/dns-query#ecs=192.0.2.0/24"`, "", "dns-remote-2", "route", "192.0.2.0/24", false, true},
		{"direct only", `"192.0.2.53#DIRECT&ecs=2001:db8::1"`, "", "dns-direct", "route", "2001:db8::1/128", false, false},
		{"direct split", `"192.0.2.53#ecs=192.0.2.0/24", "https://other.example/dns-query"`, "", "dns-direct", "route", "192.0.2.0/24", false, true},
		{"direct split with proxy DNS", `"192.0.2.53#ecs=192.0.2.0/24", "https://other.example/dns-query"`, "  proxy-server-nameserver: [223.5.5.5]\n", "dns-direct", "route", "192.0.2.0/24", false, false},
		{"policy", `"192.0.2.53"`, "  nameserver-policy:\n    '+.corp.example': ['https://dns.example/dns-query#ecs=192.0.2.0/24']\n", "dns-policy-0", "route", "192.0.2.0/24", false, false},
		{"policy pool", `"192.0.2.53"`, "  nameserver-policy:\n    '+.corp.example': ['192.0.2.54#ecs=192.0.2.0/24', '192.0.2.55']\n", "dns-policy-0-1", "evaluate", "192.0.2.0/24", false, true},
		{"detour and h3", `"https://dns.example/dns-query#My Node&ecs=192.0.2.0/24&h3=true"`, "", "dns-remote", "route", "192.0.2.0/24", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := fmt.Sprintf(dnsFragmentSource, tc.servers) + tc.extra
			if tc.name == "detour and h3" {
				source = isolateProxyDNS(source)
			}
			e := dnsFixtureEngine(source)
			opts := dnsOptions(ir.TargetSingBox)
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct {
				DNS struct {
					Subnet string `json:"client_subnet"`
					Rules  []map[string]any
				}
			}
			if err := json.Unmarshal(out.Body, &cfg); err != nil {
				t.Fatal(err)
			}
			hasPolicy := strings.HasPrefix(tc.name, "policy")
			if cfg.DNS.Subnet != "" || out.DNSGroupApproximated || (len(out.Meta.Warnings) > 0) != (tc.pool || hasPolicy) {
				t.Errorf("global subnet=%q warnings=%v", cfg.DNS.Subnet, out.Meta.Warnings)
			}
			found := 0
			for _, rule := range cfg.DNS.Rules {
				subnet, ok := rule["client_subnet"]
				if !ok {
					continue
				}
				found++
				if subnet != tc.subnet || rule["server"] != tc.tag || rule["action"] != tc.action {
					t.Errorf("wrong ECS scope: %v", rule)
				}
				encoded, _ := json.Marshal(rule)
				if !tc.override && (!strings.Contains(string(encoded), "query_client_subnet") || !strings.Contains(string(encoded), `"invert":true`)) {
					t.Errorf("missing existing subnet guard: %v", rule)
				}
				if tc.override && strings.Contains(string(encoded), "query_client_subnet") {
					t.Errorf("explicit override incorrectly restricted: %v", rule)
				}
				if strings.HasPrefix(tc.name, "policy") && !strings.Contains(string(encoded), "corp.example") {
					t.Errorf("lost domain scope: %v", rule)
				}
			}
			if found != 1 {
				t.Errorf("got %d ECS rules for %s, want one", found, tc.tag)
			}
			if tc.name == "detour and h3" {
				tag, _ := renderedDNSGroup(t, out.Body, ir.TargetSingBox, "dns.example")
				if tag != "My Node" || !strings.Contains(string(out.Body), `"type": "h3"`) {
					t.Errorf("lost detour or h3, detour=%q", tag)
				}
			}
			if hasPolicy {
				if !out.DNSPoolApproximated || !strings.Contains(strings.Join(out.Meta.Warnings, " "), "nameserver-policy") {
					t.Errorf("missing direct policy loss warning: %v", out.Meta.Warnings)
				}
				strict := opts
				strict.StrictDNS = true
				_, strictErr := e.Convert(t.Context(), strict)
				var classified Error
				if !errors.As(strictErr, &classified) || classified.Status != http.StatusUnprocessableEntity || classified.Code != "dns_incompatible" {
					t.Errorf("strict policy loss: %v", strictErr)
				}
			} else if !tc.pool {
				checkDNSApproximation(t, e, opts, false)
			} else if !strings.Contains(strings.Join(out.Meta.Warnings, " "), "解析器") {
				t.Errorf("expected pool warning: %v", out.Meta.Warnings)
			}
		})
	}
}

func TestSingBoxMihomoUnmappedOptions(t *testing.T) {
	for _, tc := range []struct{ name, servers, extra, warning string }{
		{"invalid ECS", `"https://dns.example/dns-query#ecs=private-value"`, "", "ECS"},
		{"unsupported", `"https://dns.example/dns-query#skip-cert-verify=true"`, "", "地址参数"},
		{"same resolver", `"https://dns.example/dns-query", "https://dns.example/dns-query#custom=private-value"`, "", "地址参数"},
		{"bootstrap", `"https://dns.example/dns-query"`, "  default-nameserver: ['192.0.2.53#ecs=192.0.2.0/24']\n", "ECS"},
		{"policy only", "", "  default-nameserver: ['192.0.2.53#ecs=192.0.2.0/24']\n  nameserver-policy:\n    '+.corp.example': ['192.0.2.54']\n", "ECS"},
		{"native direct", `"https://dns.example/dns-query"`, "  direct-nameserver: ['192.0.2.53#ecs=192.0.2.0/24']\n", "ECS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := dnsFixtureEngine(fmt.Sprintf(dnsFragmentSource, tc.servers) + tc.extra)
			opts := dnsOptions(ir.TargetSingBox)
			out, err := e.Convert(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			if !out.DNSGroupApproximated || !strings.Contains(strings.Join(out.Meta.Warnings, " "), tc.warning) ||
				strings.Contains(string(out.Body), "client_subnet") || strings.Contains(string(out.Body), "private-value") {
				t.Errorf("unexpected mapping or warning: %v", out.Meta.Warnings)
			}
			result, err := e.Inspect(t.Context(), opts)
			var report inspect.Report
			if err != nil || json.Unmarshal(result.Body, &report) != nil || report.DNSStatus != "dns_group_approximated" || strings.Contains(string(result.Body), "private-value") {
				t.Errorf("diagnosis=%s err=%v", report.DNSStatus, err)
			}
			opts.StrictDNS = true
			_, err = e.Convert(t.Context(), opts)
			_, diagErr := e.Inspect(t.Context(), opts)
			for _, got := range []error{err, diagErr} {
				var failure Error
				if !errors.As(got, &failure) || failure.Status != http.StatusUnprocessableEntity || failure.Code != "dns_incompatible" {
					t.Errorf("expected strict DNS rejection: %v", got)
				}
			}
			opts.Preserve = false
			if _, err := e.Convert(t.Context(), opts); err != nil {
				t.Errorf("disabled preservation: %v", err)
			}
		})
	}
}
