package ctl

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func initR47(dir string, output *bytes.Buffer) InitOptions {
	return InitOptions{WorkDir: dir, GatewayImage: imageR32, AppDomain: "app.example.com", APIDomain: "api.example.com", ShortDomain: "s.example.com", ShortLinksSet: true, PreserveTurnstile: true, Stdout: output, Stderr: output}
}

func TestR47InitTurnstileWithoutShortLinks(t *testing.T) {
	for _, mode := range []string{"stdin", "options", "keys-only", "interactive-stdin"} {
		t.Run(mode, func(t *testing.T) {
			var out bytes.Buffer
			o := initR47(t.TempDir(), &out)
			o.TurnstileSet = mode != "keys-only"
			o.TurnstileSiteKey = "fixture-site"
			if strings.Contains(mode, "stdin") {
				o.TurnstileSecretKeyStdin = true
				input := "fixture-secret\n"
				if mode == "interactive-stdin" {
					o.Interactive = true
					input = "\n\nno\nno\n\nyes\n" + input
				}
				o.Stdin = strings.NewReader(input)
			} else {
				o.TurnstileSecretKey = "fixture-secret"
			}
			r, err := RunInit(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			verify := func(short, enabled, secret string) {
				t.Helper()
				m, err := ParseEnvFile(r.EnvFile)
				if err != nil || m["SHORT_LINKS_ENABLED"] != short || m["TURNSTILE_ENABLED"] != enabled || m["TURNSTILE_SITE_KEY"] != "fixture-site" || m["TURNSTILE_SECRET_KEY"] != secret || strings.Contains(out.String(), secret) {
					t.Fatal("wrong settings, missing key pair or secret in console output")
				}
				if err := validateEnv(m, composeDefaultConcurrency); err != nil {
					t.Fatal(err)
				}
			}
			verify("false", "true", "fixture-secret")
			if !strings.Contains(out.String(), "Turnstile") {
				t.Error("missing saved preference message")
			}
			o = initR47(o.WorkDir, &out)
			o.TurnstileSet = true
			o.TurnstileDisabled = true
			if _, err := RunInit(t.Context(), o); err != nil {
				t.Fatal(err)
			}
			verify("false", "false", "fixture-secret")
			o.TurnstileDisabled = false
			if _, err := RunInit(t.Context(), o); err != nil {
				t.Fatal(err)
			}
			verify("false", "true", "fixture-secret")
			o.TurnstileSet = false
			o.TurnstileSecretKey = "updated-secret"
			if _, err := RunInit(t.Context(), o); err != nil {
				t.Fatal(err)
			}
			verify("false", "true", "updated-secret")
			o.TurnstileSecretKey = ""
			o.ShortLinksEnabled = true
			if _, err := RunInit(t.Context(), o); err != nil {
				t.Fatal(err)
			}
			verify("true", "true", "updated-secret")
			o.ShortLinksEnabled = false
			if _, err := RunInit(t.Context(), o); err != nil {
				t.Fatal(err)
			}
			verify("false", "true", "updated-secret")
			o.TurnstileSiteKey = "new-site"
			if _, err := RunInit(t.Context(), o); err == nil || !strings.Contains(err.Error(), "matching secret") {
				t.Errorf("missing replacement secret: %v", err)
			}
			verify("false", "true", "updated-secret")
		})
	}
}

func TestR47InitTurnstileRejectsIncompletePair(t *testing.T) {
	for _, tc := range []struct {
		name, site, secret string
		stdin              bool
	}{
		{"no-keys", "", "", false}, {"no-secret", "fixture-site", "", false}, {"no-site", "", "fixture-secret", false},
		{"space", "fixture-site", " fixture-secret", false}, {"empty-stdin", "fixture-site", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			o := initR47(t.TempDir(), &out)
			o.TurnstileSet = true
			o.TurnstileSiteKey = tc.site
			o.TurnstileSecretKey = tc.secret
			o.TurnstileSecretKeyStdin = tc.stdin
			o.Stdin = strings.NewReader(" \n")
			_, err := RunInit(t.Context(), o)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), "turnstile") || strings.Contains(out.String()+err.Error(), "fixture-secret") {
				t.Error("expected non-sensitive Turnstile error")
			}
			if _, err := os.Stat(filepath.Join(o.WorkDir, ".env")); !os.IsNotExist(err) {
				t.Error("wrote incomplete configuration")
			}
		})
	}
}

func TestR47InitTrustedProxy(t *testing.T) {
	var output bytes.Buffer
	o := initR47(t.TempDir(), &output)
	o.TrustedProxyCIDRSet = true
	o.TrustedProxyCIDR = "2001:db8::1/128"
	r, err := RunInit(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(r.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	o.TrustedProxyCIDR = "172.18.0.1/16"
	if _, err := RunInit(t.Context(), o); err == nil || !strings.Contains(err.Error(), "TRUSTED_PROXY_CIDR") {
		t.Errorf("expected CIDR error, got %v", err)
	}
	after, err := os.ReadFile(r.EnvFile)
	if err != nil || !bytes.Equal(before, after) {
		t.Error("invalid proxy setting changed existing file")
	}
}
