package ctl

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func fileR39(t *testing.T, name string) string {
	t.Helper()
	b, e := os.ReadFile("../../" + name)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

func TestR39NginxComment(t *testing.T) {
	s := fileR39(t, "deploy/nginx/subweb.conf")
	if strings.Contains(s, "certificate/key paths (73-74)") {
		t.Fatal("stale certificate line number")
	}
	lines := strings.Split(s, "\n")
	if !strings.Contains(s, "# short-host route patterns (25-26), and the ssl_certificate and ssl_certificate_key directives in the HTTPS server.") ||
		len(lines) < 26 ||
		strings.TrimSpace(lines[24]) != `"~*^s\.example\.com:/(?:assets|conf|short-api|managed|managed-api)$" other;` ||
		strings.TrimSpace(lines[25]) != `"~^s\.example\.com:/[A-Za-z0-9_-]{4,32}$" short;` {
		t.Fatal("short-host comment must identify the reserved and short routes at lines 25-26")
	}
	// A certificate in a different server, a comment or an empty path is insufficient.
	for _, server := range regexp.MustCompile(`(?ms)^server \{\n.*?^\}`).FindAllString(s, -1) {
		if !regexp.MustCompile(`(?m)^[ \t]+listen[ \t]+443[ \t]+ssl;`).MatchString(server) {
			continue
		}
		for _, directive := range []string{"ssl_certificate", "ssl_certificate_key"} {
			if !regexp.MustCompile(`(?m)^[ \t]+` + directive + `[ \t]+/[^;\s]+;[ \t]*$`).MatchString(server) {
				t.Errorf("443 server missing %s", directive)
			}
		}
		return
	}
	t.Fatal("443 server not found")
}

func TestR39NginxBehaviorGate(t *testing.T) {
	s := fileR39(t, "scripts/verify-deployment.sh")
	for _, v := range []string{"--resolve", "curl", "unknown_host", "known_status", "unknown_status", "52"} {
		if !strings.Contains(s, v) {
			t.Errorf("behavior gate missing %s", v)
		}
	}
	for _, tc := range []struct{ name, from, to string }{
		{"known-guard", "$known_status == 502 ]] ||", "$known_status == 500 ]] ||"},
		{"unknown-status", "$unknown_status == 000", "$unknown_status == 999"},
		{"unknown-curl", "$unknown_rc == 52", "$unknown_rc == 0"},
		{"unknown-tls", "$unknown_rc == 56", "$unknown_rc == 35"},
		{"missing-log-read", `docker exec "$container_id" cat "$probe_log"`, `echo "no evidence"`},
		{"stale-log", "NR == before + 1", "NR >= before"},
		{"unknown-nginx", `$4 == "status=444"`, `$4 == "status=502"`},
		{"unknown-proxied", `$5 == "upstream_status=-"`, `$5 != "upstream_status=-"`},
		{"known-resolve", `--resolve "$known_host:$port:127.0.0.1" "https`, `--missing "https`},
		{"unknown-resolve", `--resolve "$known_host:$port:127.0.0.1" -H`, "-H"},
		{"unknown-host", `-H "Host: $unknown_host"`, ""},
		{"known-probe", "known_status=$(curl ", "known_status=$(echo "},
		{"unknown-probe", "unknown_status=$(curl ", "unknown_status=$(echo "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutant := strings.Replace(s, tc.from, tc.to, 1)
			if mutant == s {
				t.Fatalf("missing behavior check %q", tc.from)
			}
			path := filepath.Join(t.TempDir(), "verifier.sh")
			if err := os.WriteFile(path, []byte(mutant), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "bash", "../../scripts/verify-deployment-selftest.sh", "--static", path)
			if out, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(out, []byte("missing required check")) {
				t.Fatalf("broken probe escaped static checks: %v %s", err, out)
			}
		})
	}
}

func TestR39DeploymentSelftest(t *testing.T) {
	for _, f := range []string{"ci.yml", "release.yml"} {
		s := fileR39(t, ".github/workflows/"+f)
		if !strings.Contains(s, "bash scripts/verify-deployment-selftest.sh") {
			t.Errorf("%s missing selftest", f)
		}
	}
	s := fileR39(t, "scripts/verify-deployment-selftest.sh")
	for _, v := range []string{"--static", "docker compose", "systemd-analyze", "invalid_nginx_directive", "InvalidDirective", "SUBWEB_IMAGE"} {
		if !strings.Contains(s, v) {
			t.Errorf("selftest missing %s", v)
		}
	}
	script := fileR39(t, "scripts/verify-deployment.sh")
	fixture := filepath.Join(t.TempDir(), "verifier.sh")
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"valid", script, true},
		{"empty", "#!/bin/sh\nexit 0\n", false},
		{"no-compose", strings.ReplaceAll(script, "docker compose", "docker disabled-compose"), false},
		{"no-nginx", strings.ReplaceAll(script, "--entrypoint nginx", "--entrypoint missing"), false},
		{"no-systemd", strings.ReplaceAll(script, "systemd-analyze verify", "systemd-analyze missing"), false},
		{"host-units", strings.ReplaceAll(script, `SYSTEMD_UNIT_PATH="$check_dir/units"`, `SYSTEMD_UNIT_PATH="$check_dir/units:/etc/systemd/system"`), false},
		{"default-unit-fallback", strings.ReplaceAll(script, `SYSTEMD_UNIT_PATH="$check_dir/units"`, `SYSTEMD_UNIT_PATH="$check_dir/units:"`), false},
		{"ignore-unit-warnings", strings.ReplaceAll(script, `[[ -n $systemd_output ]]`, `[[ -z $systemd_output ]]`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(fixture, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			err := exec.Command("bash", "../../scripts/verify-deployment-selftest.sh", "--static", fixture).Run()
			if (err == nil) != tc.ok {
				t.Errorf("static gate err=%v", err)
			}
		})
	}
}

func TestR39SystemdPathConsistency(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"subweb.service", "subweb-backup.service", "subweb-backup-verify.service"} {
		b, e := os.ReadFile(filepath.Join("../../deploy/systemd", name))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, "bash", "../../scripts/verify-deployment.sh", "--check-unit-paths", dir).Run()
	}
	if e := run(); e != nil {
		t.Fatalf("valid units: %v", e)
	}
	for _, unit := range []string{"subweb.service", "subweb-backup.service", "subweb-backup-verify.service"} {
		extra := "ReadWritePaths"
		if unit == "subweb.service" {
			extra = "ExecStop"
		}
		for _, directive := range []string{"WorkingDirectory", "ExecStart", extra} {
			t.Run(unit+"/"+directive, func(t *testing.T) {
				path := filepath.Join(dir, unit)
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				prefix := directive + "=/opt/subweb"
				if bytes.Count(b, []byte(prefix)) != 1 {
					t.Fatalf("expected one %s", prefix)
				}
				mutant := bytes.Replace(b, []byte(prefix), []byte(prefix+"-typo"), 1)
				if err := os.WriteFile(path, mutant, 0600); err != nil {
					t.Fatal(err)
				}
				err = run()
				if restore := os.WriteFile(path, b, 0600); restore != nil {
					t.Fatal(restore)
				}
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
					t.Errorf("incorrect %s: want exit 1, got %v", directive, err)
				}
			})
		}
	}
	if err := run(); err != nil {
		t.Fatalf("restored units: %v", err)
	}
}

func TestR39ReleaseBundleVerification(t *testing.T) {
	s := fileR39(t, ".github/workflows/release.yml")
	for _, v := range []string{"scripts/verify-deployment.sh", "scripts/verify-deployment-selftest.sh", "$bundle_dir/scripts/"} {
		if !strings.Contains(s, v) {
			t.Errorf("release missing %s", v)
		}
	}
	if !strings.Contains(fileR39(t, "docs/deployment.md"), "bash scripts/verify-deployment.sh") {
		t.Error("manual omits verifier")
	}

	// Run only the local packaging portion of the workflow with a dummy binary.
	// No checkout-wide copies, runner secrets, builds or publication steps.
	const marker = `bundle_dir="$(mktemp -d`
	_, rest, ok := strings.Cut(s, marker)
	block, _, end := strings.Cut(rest, "\n          done\n")
	if !ok || !end || !strings.Contains(block, `tar -C "$bundle_dir"`) {
		t.Fatal("release packaging step missing")
	}
	dir := t.TempDir()
	for _, d := range []string{"release-assets", "docs", "deploy/nginx", "deploy/systemd", "scripts", "unpacked"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"release-assets/subweb-linux-test", "release-assets/images.env", "deploy/nginx/fixture", "deploy/systemd/fixture", "README.md", "compose.yaml", ".env.example", "LICENSE", "docs/architecture.md", "docs/configuration.md", "docs/deployment.md", "docs/operations.md"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("fixture\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	scripts := []string{"verify-deployment.sh", "verify-deployment-selftest.sh", "verify-nginx-r50.sh", "release-tags.sh"}
	for _, script := range scripts {
		path := filepath.Join("scripts", script)
		info, err := os.Stat(filepath.Join("../..", path))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(fileR39(t, path)), info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", marker+block+"\ntar -xzf \"$archive\" -C unpacked")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "RUNNER_TEMP=" + dir, "arch=test", "RELEASE_VERSION=test", "COPYFILE_DISABLE=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bundle: %v %s", err, out)
	}
	for _, path := range releaseInventory {
		if path == "deploy/nginx" || path == "deploy/systemd" {
			path += "/fixture"
		}
		if !strings.HasPrefix(path, "scripts/") {
			body, err := os.ReadFile(filepath.Join(dir, "unpacked", path))
			if err != nil || string(body) != "fixture\n" {
				t.Errorf("missing or changed bundle file %s: %v", path, err)
			}
		}
	}
	for _, script := range scripts {
		path := filepath.Join("scripts", script)
		packed := filepath.Join(dir, "unpacked", path)
		info, err := os.Lstat(packed)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			t.Errorf("missing or non-executable %s: %v", script, err)
		}
		if body, err := os.ReadFile(packed); err != nil || len(body) == 0 || string(body) != fileR39(t, path) {
			t.Errorf("script content mismatch %s: %v", script, err)
		}
	}
}

func TestR39PinnedNginx(t *testing.T) {
	s := fileR39(t, "scripts/verify-deployment.sh")
	if strings.Contains(s, " nginx:alpine") || !strings.Contains(s, "nginx:1.29.4-alpine@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2") {
		t.Fatal("nginx verifier image is not pinned to the reviewed index")
	}
}
