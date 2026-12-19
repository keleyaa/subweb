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
