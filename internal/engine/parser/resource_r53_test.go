package parser

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
)

const r53GoodOutbound = `{"type":"trojan","tag":"good","server":"proxy.example","server_port":443,"password":"test"}`

func TestR53SingBoxSectionShapes(t *testing.T) {
	for _, dns := range []string{"[]", "false", "null", `"disabled"`} {
		raw := `{"outbounds":[` + r53GoodOutbound + `],"dns":` + dns + `}`
		p, err := parseSingBox(t.Context(), []byte(raw), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 {
			t.Errorf("dns=%s got nodes=%d, err=%v", dns, len(p.Nodes), err)
		}
	}
}

func TestR53SingBoxDecodedContainers(t *testing.T) {
	for _, section := range []string{"outbounds", "endpoints"} {
		var probe singBoxProbe
		doc := `{"` + section + `":{"metadata":[` + strings.Repeat(`{"a":1},`, 149899) + `{"a":1}]}}`
		if err := scanJSON(t.Context(), strings.NewReader(doc), &probe); !errors.Is(err, errJSONStructure) {
			t.Errorf("object in %s bypassed the decoded container budget: %v", section, err)
		}
	}
}

func TestR53NodeIsolation(t *testing.T) {
	badPrefix := `{"type":"trojan","tag":"bad","server":"proxy.example","server_port":443,"password":"test",`
	headers := make(map[string]string)
	for i := range 65 {
		headers[fmt.Sprintf("X-Test-%d", i)] = "value"
	}
	headerJSON, err := json.Marshal(headers)
	if err != nil {
		t.Fatal(err)
	}
	jsonCases := map[string]string{
		"headers": badPrefix + `"transport":{"type":"ws","headers":` + string(headerJSON) + `}}`,
		"alpn":    badPrefix + `"tls":{"enabled":true,"alpn":[` + strings.TrimSuffix(strings.Repeat(`"h2",`, 33), ",") + `]}}`,
		"pins":    badPrefix + `"tls":{"enabled":true,"certificate_public_key_sha256":[` + strings.TrimSuffix(strings.Repeat(`"pin",`, 33), ",") + `]}}`,
	}
	for name, bad := range jsonCases {
		t.Run(name, func(t *testing.T) {
			p, err := ParseSubscriptionContext(t.Context(), []byte(`{"outbounds":[`+strings.Repeat(r53GoodOutbound+",", 10)+bad+`]}`), ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 10 || len(p.Rejected) != 1 || p.Rejected[0].Name != "bad" {
				t.Fatalf("nodes=%d rejected=%v error=%v", len(p.Nodes), p.Rejected, err)
			}
		})
	}
	for _, alpn := range []string{"[" + strings.Repeat("h2,", 33) + "]", "\n" + strings.Repeat("        - h2\n", 33)} {
		raw := "defaults: &defaults {name: bad}\nproxies: &proxies\n" + strings.Repeat("  - {name: good, type: trojan, server: p.example, port: 443, password: p}\n", 10) + "  - <<: *defaults\n    type: trojan\n    server: p.example\n    port: 443\n    password: p\n    alpn: " + alpn + "\nmirror: *proxies\n"
		p, err := ParseSubscriptionContext(t.Context(), []byte(raw), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 10 || len(p.Rejected) != 1 || p.Rejected[0].Name != "bad" {
			t.Errorf("nodes=%d rejected=%v error=%v", len(p.Nodes), p.Rejected, err)
		}
	}
}

func TestR53RejectedDialerNameOverflow(t *testing.T) {
	var raw strings.Builder
	raw.WriteString("proxies:\n")
	for i := range ir.MaxNodeDiagnostics + 1 {
		fmt.Fprintf(&raw, "  - {name: bad%d, type: trojan, server: p.example, port: 443, password: p, alpn: [%s]}\n", i, strings.Repeat("h2,", 33))
	}
	p, err := ParseSubscriptionContext(t.Context(), []byte(raw.String()), ir.SourceMeta{})
	if err != nil || p.RejectedCount != ir.MaxNodeDiagnostics+1 || !slices.Contains(p.RejectedDialerNames, "bad100") {
		t.Fatalf("rejected=%d retained=%v err=%v", p.RejectedCount, p.RejectedDialerNames, err)
	}
}

func TestR53DNSHostEarlyBudget(t *testing.T) {
	var dns ir.SemanticDNS
	value := strings.Repeat("x", 16<<20)
	if err := addMihomoHosts(t.Context(), &dns, map[string]any{"large.example": value}); !errors.Is(err, ir.ErrTooManyDNSHosts) || len(dns.Hosts) != 0 {
		t.Fatalf("hosts=%d err=%v", len(dns.Hosts), err)
	}
}

func TestR53DirectNetworkTypeLimit(t *testing.T) {
	values := make([]any, 55001)
	for i := range values {
		values[i] = "wifi"
	}
	g := singBoxDialerGroup(map[string]any{"type": "direct", "tag": "test", "bind_interface": "eth0", "network_type": values}, "direct", nil)
	if g.SingBox.Invalid == "" || g.SingBox.Options["network_type"] != nil {
		t.Fatal("oversized incompatible network_type retained")
	}
}

func TestR53Base64WhitespaceResources(t *testing.T) {
	payload := strings.Repeat("A ", 2<<20)
	var workers sync.WaitGroup
	for range 16 {
		workers.Go(func() {
			out, ok := tryDecodeBase64String(payload)
			if !ok || len(out) != 3<<19 {
				t.Errorf("whitespace decode: bytes=%d valid=%t", len(out), ok)
			}
		})
	}
	workers.Wait()
}

func TestR53YAMLFieldTraversalBudget(t *testing.T) {
	for _, mode := range []string{"merge", "shared-proxies"} {
		t.Run(mode, func(t *testing.T) {
			var raw strings.Builder
			raw.WriteString("a0: &a0 {}\n")
			for i := 1; i <= 16; i++ {
				fmt.Fprintf(&raw, "a%d: &a%d {<<: [*a%d, *a%d, *a%d, *a%d]}\n", i, i, i-1, i-1, i-1, i-1)
			}
			raw.WriteString("proxies:\n")
			count := 1
			if mode == "shared-proxies" {
				count = 500
			}
			for range count {
				raw.WriteString("  - {<<: *a16, name: n, type: trojan, server: p.example, port: 443, password: p}\n")
			}
			start := time.Now()
			_, err := ParseSubscriptionContext(t.Context(), []byte(raw.String()), ir.SourceMeta{})
			if !errors.Is(err, yamlcheck.ErrComplexity) {
				t.Fatalf("unbounded field traversal returned %v", err)
			}
			elapsed := time.Since(start)
			t.Logf("input=%d elapsed=%s", raw.Len(), elapsed)
			t.Logf("r53_timing_ns=%d limit_ns=100000000", elapsed.Nanoseconds())

			var root yaml.Node
			if err := yaml.Unmarshal([]byte(raw.String()), &root); err != nil {
				t.Fatal(err)
			}
			work := &yamlFieldWork{stack: make(map[*yaml.Node]bool)}
			seq, throughAlias, err := yamlProxySequence(t.Context(), rootMap(&root), work, 0, false, false)
			if err != nil || seq == nil {
				t.Fatalf("proxies lookup: %v", err)
			}
			for _, node := range seq.Content {
				err = checkYAMLProxyFields(t.Context(), node, work, throughAlias)
				if err != nil {
					break
				}
			}
			if !errors.Is(err, yamlcheck.ErrComplexity) || work.steps > maxYAMLNodes+1 || work.aliasSteps != 16001 {
				t.Fatalf("field work err=%v steps=%d alias_steps=%d", err, work.steps, work.aliasSteps)
			}
		})
	}
}

func TestR53UnknownDNSTokenBudget(t *testing.T) {
	var raw strings.Builder
	raw.WriteString(`{"outbounds":[` + r53GoodOutbound + `],"dns":{`)
	for i := range 200000 {
		fmt.Fprintf(&raw, `"k%d":1,`, i)
	}
	raw.WriteString(`"last":1}}`)
	_, err := ParseSubscriptionContext(t.Context(), []byte(raw.String()), ir.SourceMeta{})
	if !errors.Is(err, errJSONStructure) {
		t.Fatal(err)
	}
}
