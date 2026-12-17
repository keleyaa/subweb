package main

import (
	"os"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/ctl"
)

func TestInitEmptyAndInvalidInstallR33(t *testing.T) {
	pin := "example.com/subweb@sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, env, wantProxy string
		short                bool
	}{
		{"missing", "", "127.0.0.1/32", false},
		{"empty", "", "127.0.0.1/32", false},
		{"comments", "# only a comment\n\n", "127.0.0.1/32", false},
		{"mutable", "SUBWEB_IMAGE=subweb:v4.0.0\nSHORT_LINKS_ENABLED=false\n", "127.0.0.1/32", false},
		{"malformed", "SUBWEB_IMAGE=bad@sha256:no\nSHORT_LINKS_ENABLED=false\n", "127.0.0.1/32", false},
		{"placeholder", "SUBWEB_IMAGE=example.com/subweb@sha256:" + strings.Repeat("0", 64) + "\nSHORT_LINKS_ENABLED=false\n", "127.0.0.1/32", false},
		{"installed", "SUBWEB_IMAGE=" + pin + "\nSHORT_LINKS_ENABLED=false\n", "", false},
		{"legacy", "SUBWEB_IMAGE=" + pin + "\nSHORT_DOMAIN=s.example.com\nTURNSTILE_ENABLED=false\n", "", true},
		{"explicit proxy", "SUBWEB_IMAGE=bad\nSHORT_LINKS_ENABLED=false\nTRUSTED_PROXY_CIDR=192.0.2.1/32\n", "192.0.2.1/32", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if tc.name != "missing" {
				if err := os.WriteFile(".env", []byte(tc.env), 0600); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"--image", pin, "--app-domain", "app.example.com", "--api-domain", "api.example.com"}
			if tc.name == "comments" {
				args = append(args, "--short-domain", "s.example.com")
			}
			if err := run("init", args); err != nil {
				t.Fatal(err)
			}
			env, err := ctl.ParseEnvFile(".env")
			if err != nil {
				t.Fatal(err)
			}
			wantShort := "false"
			if tc.short {
				wantShort = "true"
			}
			if env["SHORT_LINKS_ENABLED"] != wantShort || (env["IP_HASH_SECRET"] != "") != tc.short || env["TRUSTED_PROXY_CIDR"] != tc.wantProxy || env["SUBWEB_IMAGE"] != pin {
				t.Errorf("short-links=%q secret present=%t trusted=%q correct image=%t", env["SHORT_LINKS_ENABLED"], env["IP_HASH_SECRET"] != "", env["TRUSTED_PROXY_CIDR"], env["SUBWEB_IMAGE"] == pin)
			}
		})
	}
}
