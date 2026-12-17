package engine

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR40RejectedLinks(t *testing.T) {
	const control = "trojan://sample@ok.example:443#usable\n"
	long := strings.Repeat("名", 1100)
	cert := "vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"add":"n.example","port":"443","tls":"tls","pcs":"DO_NOT_REPORT","ps":"DO_NOT_REPORT"}`))
	for _, tc := range []struct {
		id, bad, name, why string
		proto              ir.Protocol
	}{
		{"ini-unknown", "BadNode = DO_NOT_REPORT, host.example, 443, password=DO_NOT_REPORT", "BadNode", "暂不支持", ""},
		{"ini-port", long + " = trojan, n.example, DO_NOT_REPORT, password=DO_NOT_REPORT", long[:64*3], "端口", ir.ProtoTrojan},
		{"ini-pin", "InvalidPin = trojan, n.example, 443, password=p, tls-cert-sha256=DO_NOT_REPORT", "InvalidPin", "TLS", ir.ProtoTrojan},
		{"ini-short", "Incomplete = ss, DO_NOT_REPORT", "Incomplete", "字段不足", ir.ProtoSS},
		{"uri-short", "ssr://notvalid", "URI #2", "ssr", ir.ProtoSSR},
		{"uri-query", "trojan://DO_NOT_REPORT@invalid.example:bad?token=DO_NOT_REPORT#DO_NOT_REPORT", "URI #2", "trojan", ir.ProtoTrojan},
		{"uri-cert", cert, "URI #2", "pcs", ir.ProtoVMess},
		{"base64", "ssr://notvalid", "URI #2", "ssr", ir.ProtoSSR},
	} {
		t.Run(tc.id, func(t *testing.T) {
			src := "# comment\n" + control + tc.bad
			only := tc.bad
			single := strings.Replace(tc.name, "URI #2", "URI #1", 1)
			if strings.HasPrefix(tc.id, "ini-") {
				src = r32Surge + "local = direct\n" + tc.bad
				only = "[Proxy]\n" + tc.bad
			}
			if tc.id == "base64" {
				src = base64.StdEncoding.EncodeToString([]byte(src))
				only = base64.StdEncoding.EncodeToString([]byte(only))
			}
			opts := dnsOptions(ir.TargetClash)
			out, report := convertR40(t, "07-"+tc.id, src, opts)
			if report.InputNodes != 2 || report.OutputNodes != 1 || len(report.FilteredNodes) != 1 || !strings.Contains(report.FilteredNodes[0].Name, tc.name) || report.FilteredNodes[0].Protocol != tc.proto || !strings.Contains(report.FilteredNodes[0].Reason, tc.why) {
				t.Errorf("node accounting %d/%d rejected %v", report.InputNodes, report.OutputNodes, report.FilteredNodes)
			}
			for _, msgs := range [][]string{out.Meta.Warnings, report.Warnings} {
				s := strings.Join(msgs, " ")
				if !strings.Contains(s, tc.name) || !strings.Contains(s, tc.why) || len(s) > 512 || strings.Contains(s, "DO_NOT_REPORT") {
					t.Errorf("invalid diagnostic %.100q", s)
				}
			}
			checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", tc.name, tc.why)
			e := fidelityEngine(only)
			_, err := e.Convert(t.Context(), opts)
			checkR40Error(t, err, 400, "no_nodes", single, tc.why)
			diag, inspectErr := e.Inspect(t.Context(), opts)
			var rep inspect.Report
			if inspectErr != nil || json.Unmarshal(diag.Body, &rep) != nil || rep.InputNodes != 1 || rep.OutputNodes != 0 || len(rep.FilteredNodes) != 1 || strings.Contains(string(diag.Body), "DO_NOT_REPORT") || err != nil && strings.Contains(err.Error(), "DO_NOT_REPORT") {
				t.Error("invalid all-lost diagnostics")
			}
			checkR40Strict(t, e, opts, "node_incompatible", single, tc.why)
		})
	}
}

func TestR40RepeatedBadLines(t *testing.T) {
	for _, src := range []string{r32Surge + strings.Repeat("Bad = trojan, n.example, bad\n", 120), "trojan://sample@ok.example:443#usable\n" + strings.Repeat("ssr://notvalid\n", 120)} {
		diag, err := fidelityEngine(src).Inspect(t.Context(), dnsOptions(ir.TargetClash))
		var r inspect.Report
		if err != nil || json.Unmarshal(diag.Body, &r) != nil || r.InputNodes != 121 || len(r.FilteredNodes) != 100 || r.OutputNodes != 1 || len(r.Warnings) > 103 {
			t.Errorf("bounds: %d/%d, %d examples, %d warnings, err=%v", r.InputNodes, r.OutputNodes, len(r.FilteredNodes), len(r.Warnings), err)
		}
	}
}

func TestR40MihomoRegistration(t *testing.T) {
	for _, typ := range strings.Fields("direct reject dns rematch easytier restls jls tlsmirror unknown-private-value") {
		t.Run(typ, func(t *testing.T) {
			node := "  - {name: Registered40, type: " + typ + "}\n"
			src := r32Clash + node
			opts := dnsOptions(ir.TargetClash)
			want := "暂不支持 Mihomo 节点类型 " + typ
			switch typ {
			case "restls", "jls", "tlsmirror", "unknown-private-value":
				want = "类型或值无效"
			case "direct", "reject", "dns":
				dumpR40(t, "10-input-"+typ, opts.Target, Output{Body: []byte(src)}, Output{Body: []byte("{}")})
			}
			out, rep := convertR40(t, "10-"+typ, src, opts)
			w := strings.Join(out.Meta.Warnings, " ")
			if !strings.Contains(w, "Registered40") || !strings.Contains(w, want) || strings.Contains(w, "private-value") || rep.InputNodes != 2 || len(rep.FilteredNodes) != 1 || !strings.Contains(rep.FilteredNodes[0].Reason, want) {
				t.Errorf("incorrect classification: %s", w)
			}
			checkR40Strict(t, fidelityEngine(src), opts, "node_incompatible", "Registered40", want)
			_, err := fidelityEngine("proxies:\n"+node).Convert(t.Context(), opts)
			checkR40Error(t, err, 400, "no_nodes", "Registered40", want)
		})
	}
}
