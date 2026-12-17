package parser

import (
	"errors"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR35GeneralOnlyDNS(t *testing.T) {
	for _, line := range []string{
		"dns-server = 1.1.1.1",
		"encrypted-dns-server = https://dns.example/dns-query",
		"doh-server = https://dns.example/dns-query",
		"doq-server = quic://dns.example",
		"doh3-server = https://dns.example/dns-query",
	} {
		profile, err := ParseSubscription([]byte("[General]\n"+line+"\n"), ir.SourceMeta{})
		if err != nil || len(profile.DNS.DirectServers)+len(profile.DNS.RemoteServers) == 0 {
			t.Errorf("General-only DNS %q not recognized: %+v, %v", line, profile.DNS, err)
		}
	}
	_, err := ParseSubscription([]byte("[General]\nfoo = bar\n"), ir.SourceMeta{})
	if !errors.Is(err, ErrUnrecognizedFormat) {
		t.Errorf("unrelated General section accepted: %v", err)
	}
	for _, raw := range []string{
		"[General]\n# [Proxy]\n",
		"[General]\n; [Proxy]\n",
		"[General]\n// [Proxy]\n",
		"[General]\n# dns-server = 1.1.1.1\n",
	} {
		if isSurgeINI(t.Context(), raw) {
			t.Errorf("comment was recognized as a setting: %q", raw)
		}
	}
}

func TestR35MihomoECSCaseAndWhitespace(t *testing.T) {
	// Parser trims each fragment option before interpreting its key and value.
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"TRUE", true}, {" true ", true}, {"TrUe", true},
		{"FALSE", false}, {" FaLsE ", false},
	} {
		raw := "dns:\n  nameserver: ['https://dns.example/dns-query# ECS = 192.0.2.1/24 & ECS-OVERRIDE = " + tc.raw + "']\n"
		profile, err := ParseSubscription([]byte(raw), ir.SourceMeta{})
		if err != nil || len(profile.DNS.RemoteServers) != 1 {
			t.Fatalf("DNS parse failed: %v", err)
		}
		dns := profile.DNS.RemoteServers[0]
		if dns.ClientSubnet != "192.0.2.0/24" || dns.OverrideClientSubnet != tc.want || profile.DNS.InvalidMihomoECS {
			t.Errorf("%q: got subnet=%q override=%t, invalid=%t", tc.raw, dns.ClientSubnet, dns.OverrideClientSubnet, profile.DNS.InvalidMihomoECS)
		}
	}
	raw := "dns:\n  nameserver: ['https://dns.example/dns-query#ecs=192.0.2.1/24&ecs-override=MAYBE']\n"
	profile, err := ParseSubscription([]byte(raw), ir.SourceMeta{})
	if err != nil || !profile.DNS.InvalidMihomoECS || profile.DNS.RemoteServers[0].ClientSubnet != "" {
		t.Errorf("invalid override must remain rejected: %v", err)
	}
}
