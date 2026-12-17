package parser

import (
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestGeneralDNSKeyR36(t *testing.T) {
	for _, scheme := range []string{"https", "h3"} {
		p, err := ParseSubscription([]byte("[General]\nDoH3-Server = "+scheme+"://dns.example:8443/a%20b#DIRECT\n"), ir.SourceMeta{})
		if err != nil || len(p.DNS.DirectServers) != 1 {
			t.Fatalf("missing %s resolver: %v", scheme, err)
		}
		s := p.DNS.DirectServers[0]
		if s.Type != "h3" || s.Port != 8443 || s.Path != "/a%20b" || s.Host != "dns.example" || s.Detour != "direct" {
			t.Errorf("wrong HTTP/3 address: %+v", s)
		}
	}
	p, err := ParseSubscription([]byte("[General]\nencrypted-dns-server = off\n[Proxy]\nN = trojan, n.example, 443, password=p\n"), ir.SourceMeta{})
	if err != nil || p.DNS.HasSourceDNS {
		t.Errorf("off enabled DNS: %v", err)
	}
}
