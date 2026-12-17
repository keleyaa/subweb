package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"go.yaml.in/yaml/v3"
)

func TestR45RCodeURL(t *testing.T) {
	for i, raw := range []string{"rcode://refused#foo", "rcode://refused/", "rcode://refused?x=y", "RCODE://refused", "rcode://success#local", "rCoDe://format_error/a?b=c#Entry", "rcode://server_failure#RULES", "rcode://name_error?a=b", "rcode://not_implemented/#foo"} {
		code := strings.FieldsFunc(strings.SplitN(raw, "://", 2)[1], func(r rune) bool { return strings.ContainsRune("/?#", r) })[0]
		want := "rcode://" + code
		for _, only := range []bool{true, false} {
			id := fmt.Sprintf("05-%d-%t", i, only)
			ns := "'" + raw + "'"
			expected := []string{want}
			if !only {
				ns += ", 192.0.2.1"
				expected = append(expected, "192.0.2.1")
			}
			src := strings.Replace(base44, "type: trojan", "type: trojan, udp: true", 1) + "dns:\n  enable: true\n  nameserver: [" + ns + "]\n  nameserver-policy:\n    a.example: '" + raw + "'\n    b.example: ['" + raw + "']\n"
			input45(t, id, src, ir.TargetClash, true)
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash, ir.TargetSingBox, ir.TargetClashR, ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					e, opts := fidelityEngine(src), dnsOptions(target)
					if target != ir.TargetClash && target != ir.TargetStash {
						_, err := e.Convert(t.Context(), opts)
						checkR40Error(t, err, 422, "dns_incompatible")
						_, err = e.Inspect(t.Context(), opts)
						checkR40Error(t, err, 422, "dns_incompatible")
						checkR40Strict(t, e, opts, "dns_incompatible")
						return
					}
					out := intact45(t, id, e, opts, 1)
					var cfg struct {
						DNS struct {
							Nameserver []string
							Policy     map[string]any `yaml:"nameserver-policy"`
						}
					}
					if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
						t.Fatal(err)
					}
					if !slices.Equal(cfg.DNS.Nameserver, expected) || cfg.DNS.Policy["a.example"] != want || fmt.Sprint(cfg.DNS.Policy["b.example"]) != "["+want+"]" {
						t.Errorf("lost rcode %s: %+v", want, cfg.DNS)
					}
				})
			}
		}
	}
}

func TestR45RCodeInvalid(t *testing.T) {
	for i, raw := range []string{"rcode://wrong?x=y", "rcode://REFUSED#foo", "rcode://refused:123/", "rcode://success"} {
		id := fmt.Sprintf("05-invalid-%d", i)
		ns := "  nameserver: [192.0.2.1, '" + raw + "']\n"
		if i == 3 {
			ns = "  nameserver: [192.0.2.1]\n  default-nameserver: [192.0.2.2, '" + raw + "']\n"
		}
		src := base44 + "dns:\n  enable: true\n" + ns
		input45(t, id, src, ir.TargetClash, false)
		for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
			opts, e := dnsOptions(target), fidelityEngine(src)
			out, rep := convert45(t, id, e, opts)
			if strings.Contains(string(out.Body), "rcode://") || len(rep.Warnings) == 0 || len(out.Meta.Warnings) == 0 || !strings.Contains(string(out.Body), "192.0.2.1") {
				t.Errorf("invalid code passed: %d %v", i, rep.Warnings)
			}
			checkR40Strict(t, e, opts, "dns_incompatible")
		}
	}
}

func TestR45SystemDirect(t *testing.T) {
	for _, tc := range []struct{ id, name, extra string }{
		{"plain", "", ""},
		{"direct", "direct", `,{"type":"direct","tag":"direct"}`},
		{"named", "home", `,{"type":"direct","tag":"home"}`},
		{"proxy", "Entry", ""},
	} {
		for _, policy := range []bool{false, true} {
			id := fmt.Sprintf("06-%s-%t", tc.id, policy)
			src := local44(tc.name, tc.extra, policy)
			input45(t, id, src, ir.TargetSingBox, true)
			for _, target := range []ir.Target{ir.TargetClash, ir.TargetStash} {
				t.Run(id+"/"+string(target), func(t *testing.T) {
					opts, e := dnsOptions(target), fidelityEngine(src)
					out, rep := convert45(t, id, e, opts)
					var cfg struct {
						DNS struct {
							Nameserver []string
							Proxy      []string            `yaml:"proxy-server-nameserver"`
							Policy     map[string][]string `yaml:"nameserver-policy"`
						}
					}
					if err := yaml.Unmarshal(out.Body, &cfg); err != nil {
						t.Fatal(err)
					}
					want := "system"
					if tc.id == "proxy" {
						want = "rcode://refused"
						if !out.DNSPoolApproximated || len(rep.Warnings) != 1 {
							t.Errorf("missing refusal %v", rep.Warnings)
						}
						checkR40Strict(t, e, opts, "dns_incompatible")
					} else {
						if out.DNSPoolApproximated || out.DNSGroupApproximated || len(rep.Warnings)+len(out.Meta.Warnings) != 0 {
							t.Errorf("direct reported lossy %v", rep.Warnings)
						}
						checkR40Strict(t, e, opts, "")
					}
					d := cfg.DNS
					if strings.Contains(string(out.Body), "system://#") || policy && !slices.Equal(d.Policy["private.example"], []string{want}) || !policy && (!slices.Equal(d.Nameserver, []string{want}) || !slices.Equal(d.Proxy, []string{want})) {
						t.Errorf("unexpected resolver or marker: %+v", d)
					}
				})
			}
		}
	}
}
