package parser

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestMihomoScalarTypes(t *testing.T) {
	const good = "  - {name: good, type: trojan, server: valid.example, password: 0123456, port: 443, skip-cert-verify: true, udp: false}\n"
	for _, field := range []string{
		"password: true", "uuid: false", "username: true", "cipher: false", "server: true", "sni: true", "servername: false", `tfo: "true"`, "udp: no", "tls: off", "skip-cert-verify: yes", `udp: "true"`, "smux: {enabled: no}", "ech-opts: {enable: yes}", "password: [a,b]",
	} {
		t.Run(field, func(t *testing.T) {
			prefix := "proxies:\n  - {name: bad, type: trojan, port: 443, "
			if !strings.HasPrefix(field, "server:") {
				prefix += "server: bad.example, "
			}
			if !strings.HasPrefix(field, "password:") {
				prefix += "password: fixture, "
			}
			bad := prefix + field + "}\n"
			for _, withGood := range []bool{false, true} {
				body := bad
				if withGood {
					body += good
				}
				profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
				if err != nil || len(profile.Meta.Warnings) == 0 || !strings.Contains(profile.Meta.Warnings[0], strings.Split(field, ":")[0]) {
					t.Errorf("expected field warning, got %v %v", profile.Meta.Warnings, err)
					continue
				}
				if !withGood {
					if len(profile.Nodes) != 0 {
						t.Error("invalid node survived")
					}
					continue
				}
				if len(profile.Nodes) != 1 {
					t.Fatalf("got %d nodes", len(profile.Nodes))
				}
				n := profile.Nodes[0]
				if n.Name != "good" || n.Password == "" || !n.TLS.SkipCertVerify || n.UDP || !n.UDPSet {
					t.Error("correctly typed values changed")
				}
			}
		})
	}
}
