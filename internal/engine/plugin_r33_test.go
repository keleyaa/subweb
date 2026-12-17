package engine

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestSingBoxPluginLinksR33(t *testing.T) {
	clash := func(src string) map[string]any {
		t.Helper()
		var cfg struct {
			Proxies []struct {
				Opts map[string]any `yaml:"plugin-opts"`
			} `yaml:"proxies"`
		}
		if err := yaml.Unmarshal(convertFixture(t, src, ir.TargetClash, true), &cfg); err != nil || len(cfg.Proxies) != 1 {
			t.Fatalf("plugin readback: %v", err)
		}
		return cfg.Proxies[0].Opts
	}
	for _, tls := range []string{"tls=false;", "tls=0;", "tls=true;", "tls;", "tls=0;tls=1;", "v2ray-plugin;tls=false;", "", "tls;host=front.example;path=/app\\;data;"} {
		for _, mux := range []string{"", "mux=0;", "mux=1;", "mux=0;mux=1;", "mux=2;"} {
			t.Run(tls+mux, func(t *testing.T) {
				src := fmt.Sprintf(`{"outbounds":[{"type":"shadowsocks","tag":"ss","server":"ss.example","server_port":443,"method":"aes-128-gcm","password":"sample","plugin":"v2ray-plugin","plugin_opts":%q}]}`, tls+mux)
				want := clash(src)
				wantMux := !strings.HasPrefix(mux, "mux=0")
				if want["tls"] != (tls != "") || want["mux"] != wantMux {
					t.Fatalf("incorrect source flags %v", want)
				}
				if got := fixtureOutbounds(t, src, true)["ss"]["plugin_opts"]; got != tls+mux {
					t.Errorf("changed native options %v", got)
				}
				for _, target := range []ir.Target{ir.TargetMixed, ir.TargetShadowrocket, ir.TargetV2RayN, ir.TargetV2RayNG} {
					opts := dnsOptions(target)
					opts.StrictDNS = true
					out, err := fidelityEngine(src).Convert(t.Context(), opts)
					if err != nil {
						t.Fatal(err)
					}
					data, err := base64.StdEncoding.DecodeString(string(out.Body))
					if err != nil {
						t.Fatal(err)
					}
					link := strings.TrimSpace(string(data))
					if strings.HasPrefix(link, "STATUS=") {
						_, link, _ = strings.Cut(link, "\n")
					}
					u, err := url.Parse(link)
					if err != nil {
						t.Fatal(err)
					}
					raw := ";" + u.Query().Get("plugin") + ";"
					if strings.Count(raw, ";tls;") != map[bool]int{true: 1}[tls != ""] || strings.Contains(raw, ";tls=") || strings.Count(raw, ";mux=") != 1 {
						t.Errorf("%s flags: %s", target, raw)
					}
					if got := clash(link); !reflect.DeepEqual(got, want) {
						t.Errorf("%s: %v != %v", target, got, want)
					}
				}
			})
		}
	}
}
