package ctl

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/config"
	"go.yaml.in/yaml/v3"
)

func TestDeployValidationR38(t *testing.T) {
	for _, file := range []string{"ci.yml", "release.yml"} {
		b, err := os.ReadFile(filepath.Join("../..", ".github/workflows", file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "bash scripts/verify-deployment.sh") {
			t.Errorf("%s does not execute deployment verification", file)
		}
	}
	if _, err := os.Stat("../../scripts/verify-deployment.sh"); err != nil {
		t.Error(err)
	}
}

func TestComposeEnvironmentR38(t *testing.T) {
	// Exercise conditional options as well as the default conversion service.
	fixture := map[string]string{
		"APP_DOMAIN": "app.example.test", "API_DOMAIN": "api.example.test", "SHORT_DOMAIN": "short.example.test",
		"SHORT_LINKS_ENABLED": "true", "IP_HASH_SECRET": strings.Repeat("ab", 32),
		"TURNSTILE_ENABLED": "true", "TURNSTILE_SITE_KEY": "fixture", "TURNSTILE_SECRET_KEY": "fixture",
		"MANAGED_SUBSCRIPTIONS_ENABLED": "true", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN": strings.Repeat("cd", 32),
	}
	keys := map[string]bool{}
	_, err := config.Load(func(key string) string {
		keys[key] = true
		return fixture[key]
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"compose.yaml", "compose.dev.yaml"} {
		b, err := os.ReadFile(filepath.Join("../..", f))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Services map[string]struct{ Environment []string }
		}
		if err := yaml.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		env := map[string]bool{}
		for _, v := range doc.Services["subweb"].Environment {
			k, _, _ := strings.Cut(v, "=")
			env[k] = true
		}
		for k := range keys {
			if !env[k] {
				t.Errorf("%s misses config.Load key %s", f, k)
			}
		}
		for k := range env {
			if !keys[k] {
				t.Errorf("%s passes unknown config.Load key %s", f, k)
			}
		}
	}
}

func TestReleaseTagsR38(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "scripts/release-tags.sh") || !strings.Contains(string(b), "prerelease: ${{ steps.tags.outputs.prerelease }}") {
		t.Error("release must classify prereleases before publishing")
	}
	script := "../../scripts/release-tags.sh"
	for _, tc := range []struct {
		tag         string
		pre, latest bool
	}{{"v4.1.0", false, true}, {"v4.1.0-rc1", true, false}, {"v4.1.0-beta.2", true, false}} {
		t.Run(tc.tag, func(t *testing.T) {
			out, err := exec.Command("bash", script, tc.tag, "owner/repo").CombinedOutput()
			if err != nil {
				t.Fatalf("%v %s", err, out)
			}
			s := string(out)
			if strings.Contains(s, "ghcr.io/owner/repo:latest") != tc.latest || strings.Contains(s, "prerelease=true") != tc.pre || !strings.Contains(s, "ghcr.io/owner/repo:"+tc.tag) {
				t.Errorf("unexpected output %s", s)
			}
		})
	}
}

func TestSystemdHardeningR38(t *testing.T) {
	for _, name := range []string{"subweb.service", "subweb-backup.service", "subweb-backup-verify.service"} {
		b, err := os.ReadFile(filepath.Join("../../deploy/systemd", name))
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{"NoNewPrivileges=yes", "PrivateTmp=yes", "ProtectHome=read-only", "ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectControlGroups=yes", "RestrictSUIDSGID=yes"} {
			if !strings.Contains(string(b), v) {
				t.Errorf("%s missing %s", name, v)
			}
		}
		for _, line := range []string{"WorkingDirectory=/opt/subweb", map[string]string{"subweb.service": "ExecStart=/opt/subweb/subweb up --no-pull", "subweb-backup.service": "ExecStart=/opt/subweb/subweb backup --retention 14", "subweb-backup-verify.service": "ExecStart=/opt/subweb/subweb verify-backup"}[name]} {
			if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(line) + `$`).Match(b) {
				t.Errorf("%s missing exact directive %s", name, line)
			}
		}
		if name == "subweb.service" && !regexp.MustCompile(`(?m)^ExecStop=/opt/subweb/subweb down$`).Match(b) {
			t.Errorf("%s missing exact ExecStop", name)
		}
		if name != "subweb.service" && (!strings.Contains(string(b), "ProtectSystem=strict") || !regexp.MustCompile(`(?m)^ReadWritePaths=/opt/subweb$`).Match(b)) {
			t.Errorf("%s missing writable workdir", name)
		}
	}
}
