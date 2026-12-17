package engine

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestHysteria2PasswordOnlyR34(t *testing.T) {
	const hy = r32HyYAML + "obfs-password: orphan}\n"
	const link = "hysteria2://sample@n.example:443?obfs-password=orphan#hy\n"
	const other = "trojan://sample@ok.example:443#ok\n"
	for _, tc := range []struct{ single, mixed string }{
		{"proxies:\n" + hy, r32Clash + hy},
		{link, other + link},
	} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG} {
			for _, strict := range []bool{false, true} {
				for i, src := range []string{tc.single, tc.mixed} {
					opts := dnsOptions(target)
					opts.StrictDNS = strict
					out, err := fidelityEngine(src).Convert(t.Context(), opts)
					if err != nil {
						t.Errorf("%s strict=%t: %v", target, strict, err)
						continue
					}
					body, want := out.Body, "obfs-password: orphan"
					if ir.IsURIListTarget(target) {
						body, err = base64.StdEncoding.DecodeString(string(body))
						want = "obfs-password=orphan"
					}
					if err != nil || !strings.Contains(string(body), want) || strings.Contains(string(body), "ok.example") != (i == 1) {
						t.Errorf("%s strict=%t: lost node or obfs-password", target, strict)
					}
				}
			}
		}
		checkStrictFilter(t, fidelityEngine(tc.mixed), ir.TargetSingBox, "obfs")
		_, err := fidelityEngine(tc.single).Convert(t.Context(), dnsOptions(ir.TargetSingBox))
		var ce Error
		if !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "no_nodes" || !strings.Contains(ce.Detail, "obfs") || strings.Contains(ce.Detail, "orphan") {
			t.Errorf("missing or unsafe field diagnostic: %v", err)
		}
		for _, target := range []ir.Target{ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon} {
			if r := inspectFixture(t, tc.mixed, target); r.OutputNodes != 1 {
				t.Errorf("%s unexpectedly kept Hysteria2 obfs", target)
			}
		}
	}
	for _, bad := range []string{"obfs: salamander", "obfs: bogus, obfs-password: sample"} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetMixed, ir.TargetSingBox} {
			checkStrictFilter(t, fidelityEngine(r32Clash+r32HyYAML+bad+"}\n"), target, "obfs")
		}
	}
}

func TestHysteria2HopMaxR34(t *testing.T) {
	for _, ports := range []string{`"server_ports":["20000:30000"]`, `"server_port":443`} {
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			for upper, want := range map[string]string{"-1s": "", "-500ms": "", "10s": "5-10", "0s": "5"} {
				src := r32Hy2 + fmt.Sprintf(`%s,"hop_interval":"5s","hop_interval_max":%q}]}`, ports, upper)
				body := string(convertFixture(t, src, target, false))
				if !strings.Contains(body, "name: hy") || strings.Contains(body, "hop-interval: 5--") {
					t.Errorf("%s %s: missing node or invalid range", target, upper)
				}
				if want == "" {
					if strings.Contains(body, "hop-interval:") {
						t.Errorf("%s %s: negative maximum must omit the interval", target, upper)
					}
					checkStrictOmission(t, fidelityEngine(src), target, "hop-interval")
				} else if !strings.Contains(body, "hop-interval: "+want+"\n") {
					t.Errorf("%s %s: expected interval %s", target, upper, want)
				}
			}
		}
	}
}
