package config

import (
	"strings"
	"testing"
)

func TestR47TrustedProxySingleAddress(t *testing.T) {
	for _, tc := range []struct {
		raw, normalized string
		bits            int
	}{
		{"", "", 0}, {"192.0.2.1/32", "192.0.2.1/32", 32}, {"2001:db8::1/128", "2001:db8::1/128", 128},
		{"::ffff:172.18.0.1/128", "172.18.0.1/32", 32}, {"::ffff:c000:201/128", "192.0.2.1/32", 32},
		{"10.0.0.0/8", "", 0}, {"172.18.0.0/16", "", 0}, {"0.0.0.0/0", "", 0}, {"::/0", "", 0},
		{"192.0.2.1/31", "", 0}, {"2001:db8::1/127", "", 0}, {"::ffff:172.18.0.1/120", "", 0},
		{"192.0.2.1", "", 0}, {"bad/32", "", 0},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			env := map[string]string{"APP_DOMAIN": "app.example.com", "API_DOMAIN": "api.example.com", "SHORT_LINKS_ENABLED": "false", "TRUSTED_PROXY_CIDR": tc.raw}
			cfg, err := Load(func(k string) string { return env[k] })
			if tc.raw != "" && tc.normalized == "" {
				if err == nil || !strings.Contains(err.Error(), "TRUSTED_PROXY_CIDR") || !strings.Contains(err.Error(), "/32") || !strings.Contains(err.Error(), "/128") {
					t.Errorf("expected single address error for %s, got %v", tc.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.raw == "" {
				if cfg.TrustedProxyCIDR != nil {
					t.Error("forwarding enabled by default")
				}
				return
			}
			p := cfg.TrustedProxyCIDR
			if p == nil || p.String() != tc.normalized {
				t.Fatalf("normalized CIDR=%v, want %s", p, tc.normalized)
			}
			if ones, bits := p.Mask.Size(); ones != tc.bits || bits != tc.bits {
				t.Errorf("mask=%d/%d", ones, bits)
			}
		})
	}
}
