package renderer

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestR51LargeYAMLBinary(t *testing.T) {
	root := anyToYAMLNode(map[string]any{"binary": string([]byte{0xff, 0xfe, 0}), "control": "\x00\u0085\u2028\u2029"})
	body, err := encodeLargeYAML(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := yaml.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got["binary"] != string([]byte{0xff, 0xfe, 0}) {
		t.Fatalf("binary mismatch %q", got["binary"])
	}
}
func TestR51RenderInputBudget(t *testing.T) {
	plan := ir.CompiledPlan{Rules: []ir.Rule{{Payload: strings.Repeat("a", 18<<20)}, {Payload: strings.Repeat("b", 18<<20)}}}
	if err := checkRenderBudget(context.Background(), &plan); err != nil {
		t.Fatal(err)
	}
}
func TestR51LargeYAMLThreshold(t *testing.T) {
	n := &yaml.Node{Kind: yaml.SequenceNode}
	for i := 0; i < 99000; i++ {
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "x"})
	}
	if !largeYAML(n) {
		t.Fatal("99000 nodes must use bounded encoder")
	}
	body, err := encodeLargeYAML(context.Background(), n)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(body, []byte("\n")) != 99000 {
		t.Fatal("incomplete output")
	}
}

func TestR51DeepYAML(t *testing.T) {
	var deep any = string([]byte{0xff, 0xfe})
	for range 60 {
		deep = map[string]any{"next": deep}
	}
	for _, padding := range []int{0, 21000} {
		t.Run(fmt.Sprint(padding), func(t *testing.T) {
			expected := map[string]any{"deep": deep, "control": "\x00\u0085\u2028\u2029"}
			if padding > 0 {
				expected["padding"] = strings.Repeat("x", 1)
				expected["items"] = make([]any, padding)
			}
			root := anyToYAMLNode(expected)
			if largeYAML(root) != (padding > 0) {
				t.Fatal("wrong encoder path")
			}
			var body []byte
			var err error
			if largeYAML(root) {
				body, err = encodeLargeYAML(t.Context(), root)
			} else {
				body, err = yaml.Marshal(root)
			}
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err = yaml.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, expected) {
				t.Fatal("deep binary or control scalar changed")
			}
			plan := ir.CompiledPlan{
				Target: ir.TargetClash, DNSPreserved: true,
				DNS:   ir.SemanticDNS{HasSourceDNS: true, RawMihomoDNS: expected},
				Nodes: []ir.ProxyNode{{Name: "node", Protocol: ir.ProtoTrojan, Server: "proxy.example", Port: 443, Password: "fixture"}},
			}
			body, _, err = RenderContext(t.Context(), &plan, ir.ConversionOptions{Preserve: true})
			if err != nil {
				t.Fatal(err)
			}
			if err = yaml.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			dns := got["dns"].(map[string]any)
			if !reflect.DeepEqual(dns["deep"], deep) || dns["control"] != expected["control"] {
				t.Fatal("rendered profile changed binary or control scalar")
			}
		})
	}
}
func TestR51WriterLimit(t *testing.T) {
	w := renderWriter{ctx: context.Background(), limit: 4}
	w.WriteString("1234")
	if _, err := w.WriteString("5"); err != ErrRenderLimit {
		t.Fatal(err)
	}
	if w.buf.Len() != 4 {
		t.Fatal("budget overflow")
	}
	if body, err := w.result(); body != nil || err != ErrRenderLimit {
		t.Fatal("partial result returned")
	}
}
func TestR51LargeLegalPlan(t *testing.T) {
	plan := ir.CompiledPlan{Target: ir.TargetSurge6}
	for i := range 200 {
		plan.Nodes = append(plan.Nodes, ir.ProxyNode{Name: fmt.Sprintf("%04d%s", i, strings.Repeat("n", 90)), Protocol: ir.ProtoTrojan, Server: "p.example", Port: 443, Password: "p"})
	}
	for i := range 1000 {
		g := ir.ProxyGroup{Name: fmt.Sprintf("g%d", i), Type: "select"}
		for _, n := range plan.Nodes {
			g.Proxies = append(g.Proxies, n.Name)
		}
		plan.Groups = append(plan.Groups, g)
	}
	for i := range 60000 {
		plan.Rules = append(plan.Rules, ir.Rule{Type: "DOMAIN", Payload: fmt.Sprintf("%d.%s.example", i, strings.Repeat("a", 300)), Target: "g0"})
	}
	body, _, err := RenderContext(context.Background(), &plan, ir.ConversionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) < 36<<20 {
		t.Fatalf("incomplete output %d", len(body))
	}
	t.Logf("legal output=%d", len(body))
}
