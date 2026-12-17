package ctl

import (
	"os"
	"strings"
	"testing"
)

func TestR38HTTPSUnknownHostGuard(t *testing.T) {
	b, err := os.ReadFile("../../deploy/nginx/subweb.conf")
	if err != nil {
		t.Fatal(err)
	}
	config := string(b)
	pos := strings.Index(config, "listen 443 ssl;")
	if pos < 0 || !strings.Contains(config[pos:], `if ($subweb_https_origin = "") { return 444; }`) {
		t.Fatal("HTTPS server does not guard unknown Host")
	}
}

func TestR38SmokeExercisesPersistentStore(t *testing.T) {
	b, err := os.ReadFile("../../scripts/smoke-container.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	for _, want := range []string{"--tmpfs /data:", "SHORT_LINKS_ENABLED=true", "MANAGED_SUBSCRIPTIONS_ENABLED=true", "/short-api/links", "/managed-api/links", ".State.Health.Status", ".Config.User"} {
		if !strings.Contains(script, want) {
			t.Errorf("persistent-store smoke missing %q", want)
		}
	}
}
