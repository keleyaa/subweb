package ctl

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitR35PreseededComposeName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("COMPOSE_PROJECT_NAME=subweb-new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "deploy"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deploy", "images.env"), []byte("SUBWEB_IMAGE="+imageR32+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	opts := InitOptions{WorkDir: dir, AppDomain: "app.example", APIDomain: "api.example", PreserveShortLinks: true}
	res, err := RunInit(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	env, err := ParseEnvFile(res.EnvFile)
	if err != nil || env["COMPOSE_PROJECT_NAME"] != "subweb-new" || env["SHORT_LINKS_ENABLED"] != "false" {
		t.Fatalf("env=%v err=%v", env, err)
	}
}

func TestInitR35PreseedDetection(t *testing.T) {
	preset := InitOptions{PreserveShortLinks: true, PreserveManaged: true, PreserveTurnstile: true}
	if err := preset.fillDefaults(t.Context(), map[string]string{"MANAGED_SUBSCRIPTIONS_ENABLED": "true", "TURNSTILE_ENABLED": "false"}); err != nil || preset.ShortLinksEnabled || !preset.ManagedEnabled || !preset.TurnstileDisabled {
		t.Errorf("unrelated explicit settings must survive: %v", err)
	}
	for _, tc := range []struct {
		name     string
		existing map[string]string
		want     bool
	}{
		{"compose", map[string]string{"COMPOSE_PROJECT_NAME": "subweb-new"}, false},
		{"unrelated", map[string]string{"SUBWEB_PORT": "9000"}, false},
		{"bad image", map[string]string{"SUBWEB_IMAGE": "ghcr.io/example:latest"}, false},
		{"valid image", map[string]string{"SUBWEB_IMAGE": imageR32}, true},
		{"domain", map[string]string{"APP_DOMAIN": "app.example"}, true},
		{"saved false", map[string]string{"SHORT_LINKS_ENABLED": "false"}, false},
		{"saved true", map[string]string{"SHORT_LINKS_ENABLED": "true"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := InitOptions{PreserveShortLinks: true}
			if err := o.fillDefaults(t.Context(), tc.existing); err != nil || o.ShortLinksEnabled != tc.want {
				t.Errorf("got %t err=%v want=%t", o.ShortLinksEnabled, err, tc.want)
			}
		})
	}
}

func TestInitR35PreservesExistingShortLinks(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		t.Run(value, func(t *testing.T) {
			dir := t.TempDir()
			data := "COMPOSE_PROJECT_NAME=subweb-new\nAPP_DOMAIN=app.example\nAPI_DOMAIN=api.example\nSHORT_DOMAIN=short.example\nSHORT_LINKS_ENABLED=" + value + "\nTURNSTILE_ENABLED=false\nSUBWEB_IMAGE=" + imageR32 + "\n"
			if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			res, err := RunInit(t.Context(), InitOptions{WorkDir: dir, AppDomain: "app.example", APIDomain: "api.example", GatewayImage: imageR32, PreserveShortLinks: true, PreserveTurnstile: true})
			if err != nil {
				t.Fatal(err)
			}
			env, err := ParseEnvFile(res.EnvFile)
			if err != nil || env["SHORT_LINKS_ENABLED"] != value || env["COMPOSE_PROJECT_NAME"] != "subweb-new" {
				t.Fatalf("short links %q: %v %v", env["SHORT_LINKS_ENABLED"], env, err)
			}
		})
	}
}
