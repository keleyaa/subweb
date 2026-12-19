package parser

import (
	"errors"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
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
		doc := `{"` + section + `":{"metadata":[` + strings.Repeat("{},", 35000) + `{}]}}`
		if err := scanJSON(t.Context(), strings.NewReader(doc), &probe); !errors.Is(err, errJSONStructure) {
			t.Errorf("object in %s bypassed the decoded container budget: %v", section, err)
		}
	}
}

func TestR53NodeIsolation(t *testing.T) {
	badPrefix := `{"type":"trojan","tag":"bad","server":"proxy.example","server_port":443,"password":"test",`
	jsonCases := map[string]string{
		"alpn": badPrefix + `"tls":{"enabled":true,"alpn":[` + strings.TrimSuffix(strings.Repeat(`"h2",`, 33), ",") + `]}}`,
		"pins": badPrefix + `"tls":{"enabled":true,"certificate_public_key_sha256":[` + strings.TrimSuffix(strings.Repeat(`"pin",`, 33), ",") + `]}}`,
	}
	for name, bad := range jsonCases {
		t.Run(name, func(t *testing.T) {
			p, err := ParseSubscriptionContext(t.Context(), []byte(`{"outbounds":[`+r53GoodOutbound+","+bad+`]}`), ir.SourceMeta{})
			if err != nil || len(p.Nodes) != 1 || len(p.Rejected) != 1 || p.Rejected[0].Name != "bad" {
				t.Fatalf("nodes=%d rejected=%v error=%v", len(p.Nodes), p.Rejected, err)
			}
		})
	}
	for _, alpn := range []string{"[" + strings.Repeat("h2,", 33) + "]", "\n" + strings.Repeat("        - h2\n", 33)} {
		raw := "defaults: &defaults {name: bad}\nproxies: &proxies\n  - {name: good, type: trojan, server: p.example, port: 443, password: p}\n  - <<: *defaults\n    type: trojan\n    server: p.example\n    port: 443\n    password: p\n    alpn: " + alpn + "\nmirror: *proxies\n"
		p, err := ParseSubscriptionContext(t.Context(), []byte(raw), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || len(p.Rejected) != 1 || p.Rejected[0].Name != "bad" {
			t.Errorf("nodes=%d rejected=%v error=%v", len(p.Nodes), p.Rejected, err)
		}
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
