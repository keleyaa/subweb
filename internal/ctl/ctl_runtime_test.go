package ctl

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/config"
)

func TestOperationalCommandsAllowInvalidApplicationEnv(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SUBWEB_IMAGE=subweb:old\nAPP_DOMAIN=invalid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var commands []string
	rt := Runtime{WorkDir: dir, Runner: migrationTestRunner(func(_ context.Context, spec CommandSpec) error {
		commands = append(commands, spec.Args[5])
		return nil
	})}
	if err := rt.Down(t.Context()); err != nil {
		t.Error(err)
	}
	if err := rt.Status(t.Context()); err != nil {
		t.Error(err)
	}
	if err := rt.Logs(t.Context(), nil); err != nil {
		t.Error(err)
	}
	if err := rt.Up(t.Context(), true); err == nil {
		t.Error("up must reject an insecure application environment")
	}
	if strings.Join(commands, ",") != "down,ps,logs" {
		t.Errorf("expected only operational Compose commands, got %v", commands)
	}
}

func TestExampleEnvRequiresSecretBeforeStart(t *testing.T) {
	env, err := ParseEnvFile(filepath.Join("..", "..", ".env.example"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(func(key string) string { return env[key] }); err == nil || !strings.Contains(err.Error(), "IP_HASH_SECRET") {
		t.Fatalf("example must identify its placeholder: %v", err)
	}
	env["IP_HASH_SECRET"] = strings.Repeat("ab", 32)
	if _, err := config.Load(func(key string) string { return env[key] }); err != nil {
		t.Fatalf("configured .env.example: %v", err)
	}
}

func TestNormalizeImmutableImageWithRegistryPort(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	for _, image := range []string{"localhost:5100/subweb", "registry.example:5100/team/subweb"} {
		want := image + digest
		for _, ref := range []string{want, image + ":test" + digest} {
			if got, err := NormalizeImmutableImage(ref); err != nil || got != want {
				t.Errorf("NormalizeImmutableImage(%q) = %q, %v", ref, got, err)
			}
		}
	}
}

func TestVerifyRequiresDirectSubwebHealthAndReadinessResponses(t *testing.T) {
	const expectedImage = "example.com/subweb@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, tc := range []struct {
		name       string
		path       string
		status     int
		body       string
		wrongImage bool
		ok         bool
	}{
		{name: "healthy", ok: true},
		{name: "wrong image", wrongImage: true},
		{name: "different service", path: "/healthz", status: http.StatusOK, body: "other"},
		{name: "redirect", path: "/healthz", status: http.StatusFound},
		{name: "database unavailable", path: "/readyz", status: http.StatusServiceUnavailable},
		{name: "different readiness response", path: "/readyz", status: http.StatusOK, body: "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tc.path {
					w.Header().Set("Location", "/redirected")
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				switch r.URL.Path {
				case "/healthz":
					_, _ = io.WriteString(w, "ok\n")
				case "/readyz":
					_, _ = io.WriteString(w, "ready\n")
				default:
					t.Errorf("unexpected request path %q", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			port, err := strconv.Atoi(portStr)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			_, err = RunInit(t.Context(), InitOptions{
				WorkDir: dir, Port: port, AppDomain: "app.example.com", APIDomain: "api.example.com",
				GatewayImage: expectedImage,
			})
			if err != nil {
				t.Fatal(err)
			}
			rt := Runtime{WorkDir: dir, Stdout: io.Discard, Stderr: io.Discard, Runner: migrationTestRunner(func(_ context.Context, spec CommandSpec) error {
				switch {
				case spec.Args[0] == "compose" && spec.Args[5] == "ps":
					_, _ = io.WriteString(spec.Stdout, "fixture-container\n")
				case spec.Args[0] == "inspect":
					image := expectedImage
					if tc.wrongImage {
						image = "example.com/subweb:other"
					}
					_, _ = io.WriteString(spec.Stdout, image+"\n")
				}
				return nil
			})}
			if err := rt.Verify(t.Context()); (err == nil) != tc.ok {
				t.Fatalf("verify returned %v, success expected: %t", err, tc.ok)
			}
		})
	}
}

func TestComposeEnvParsingAndRendering(t *testing.T) {
	t.Setenv("EXAMPLE_TEST_SUFFIX", "inherited")
	t.Setenv("EXAMPLE_OVERRIDE", "from-shell")
	input := []byte("FIRST='literal $VALUE # comment'\n" +
		"SECOND=abc # comment\n" +
		"THIRD=\"${SECOND}-$EXAMPLE_TEST_SUFFIX\"\n" +
		"SECRET='a\\'b\\c$foo # x'\n" +
		"EXAMPLE_OVERRIDE=from-file\n")
	values, err := parseEnv(input)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"FIRST": "literal $VALUE # comment", "SECOND": "abc",
		"THIRD": "abc-inherited", "SECRET": "a'b\\c$foo # x", "EXAMPLE_OVERRIDE": "from-shell",
	}
	for key, value := range want {
		if values[key] != value {
			t.Errorf("%s = %q, want %q", key, values[key], value)
		}
	}
	rendered, err := RenderEnv(values)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseEnv(rendered)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range want {
		if parsed[key] != value {
			t.Errorf("round-trip %s = %q, want %q", key, parsed[key], value)
		}
	}
}

func TestReinitRejectsInvalidExistingSecrets(t *testing.T) {
	for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"} {
		t.Run(key, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ".env")
			original := "APP_DOMAIN=app.example.com\nAPI_DOMAIN=api.example.com\nSUBWEB_IMAGE=example.com/subweb@sha256:" + strings.Repeat("a", 64) + "\n" + key + "=invalid\n"
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			opts := InitOptions{WorkDir: dir, AppDomain: "app.example.com", APIDomain: "api.example.com", GatewayImage: "example.com/subweb@sha256:" + strings.Repeat("a", 64), ShortLinksEnabled: true, ShortDomain: "short.example.com", TurnstileDisabled: true, ManagedEnabled: true}
			if _, err := RunInit(t.Context(), opts); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("expected error for %s, got %v", key, err)
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != original {
				t.Fatalf("invalid existing configuration was modified: %v", err)
			}
		})
	}
}

func TestUpgradePreservesEnvironmentText(t *testing.T) {
	dir := t.TempDir()
	oldImage := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64)
	newImage := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("b", 64)
	original := "# operator notes\n" +
		"APP_DOMAIN=app.example.com\nAPI_DOMAIN=api.example.com\nSHORT_LINKS_ENABLED=false\n" +
		"SUBWEB_IMAGE='" + oldImage + "' # previous image\n" +
		"CUSTOM_VALUE='literal $VALUE # unchanged'"
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := Runtime{WorkDir: dir, Runner: &upgradeRunner{}, Stdout: io.Discard, Stderr: io.Discard}
	if err := rt.Upgrade(t.Context(), UpgradeOptions{Image: newImage}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := original + "\nSUBWEB_IMAGE=" + newImage + "\n"
	if !bytes.Equal(got, []byte(want)) {
		t.Fatalf("upgrade rewrote other values: %q", got)
	}
	parsed, err := ParseEnvFile(path)
	if err != nil || parsed["SUBWEB_IMAGE"] != newImage || parsed["CUSTOM_VALUE"] != "literal $VALUE # unchanged" {
		t.Fatalf("upgrade configuration is incorrect: %v, %v", parsed, err)
	}
}

func TestUpgradeRejectsConflictingTargetSources(t *testing.T) {
	for _, opts := range []UpgradeOptions{
		{Version: "v1.0.0", Image: "example.com/subweb@sha256:" + strings.Repeat("a", 64)},
		{Version: "v1.0.0", ImagesEnvFile: "images.env"},
		{Image: "example.com/subweb@sha256:" + strings.Repeat("a", 64), ImagesEnvFile: "images.env"},
	} {
		rt := Runtime{WorkDir: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard}
		if err := rt.Upgrade(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "exactly one") {
			t.Fatalf("upgrade with multiple target sources accepted: %v", err)
		}
	}
}

func TestMalformedEnvironmentDoesNotDiscloseSecret(t *testing.T) {
	_, err := parseEnv([]byte("SECRET='example-sensitive-value\n"))
	if err == nil || strings.Contains(err.Error(), "example-sensitive-value") {
		t.Fatalf("expected redacted parse error, got %v", err)
	}
}

func TestReinitPreservesNetworkSettingsUnlessOverridden(t *testing.T) {
	opts := InitOptions{
		WorkDir: t.TempDir(), GatewayImage: "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		AppDomain: "app.example.com", APIDomain: "api.example.com", Port: 19080, TrustedProxyCIDR: "192.0.2.1/32",
	}
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	opts.Port = 0
	opts.TrustedProxyCIDR = ""
	init, err := RunInit(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	env, err := ParseEnvFile(init.EnvFile)
	if err != nil || env["SUBWEB_PORT"] != "19080" || env["TRUSTED_PROXY_CIDR"] != "192.0.2.1/32" {
		t.Fatalf("omitted flags changed network settings: %v", err)
	}
	opts.Port = 19081
	opts.TrustedProxyCIDRSet = true
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	env, err = ParseEnvFile(init.EnvFile)
	if err != nil || env["SUBWEB_PORT"] != "19081" || env["TRUSTED_PROXY_CIDR"] != "" {
		t.Fatalf("explicit network settings were ignored: %v", err)
	}
	opts.TrustedProxyCIDRSet = false
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	if env, err := ParseEnvFile(init.EnvFile); err != nil || env["TRUSTED_PROXY_CIDR"] != "" {
		t.Fatalf("reinitialization restored an intentionally cleared proxy: %v", err)
	}
	opts.WorkDir = t.TempDir()
	init, err = RunInit(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if env, err := ParseEnvFile(init.EnvFile); err != nil || env["TRUSTED_PROXY_CIDR"] != "127.0.0.1/32" {
		t.Fatalf("non-Compose installation lost the loopback proxy default: %v", err)
	}
}

func TestInteractiveReinitPreservesHostedSnapshots(t *testing.T) {
	dir := t.TempDir()
	initial := InitOptions{
		WorkDir: dir, GatewayImage: "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		AppDomain: "app.example.com", APIDomain: "api.example.com",
		ManagedEnabled: true, ManagedSnapshotsEnabled: true,
	}
	if _, err := RunInit(t.Context(), initial); err != nil {
		t.Fatal(err)
	}
	reinit := InitOptions{
		WorkDir: dir, Interactive: true, PreserveSnapshots: true,
		Stdin:  strings.NewReader("app.example.com\napi.example.com\nno\nyes\n\nyes\n"),
		Stdout: io.Discard,
	}
	if _, err := RunInit(t.Context(), reinit); err != nil {
		t.Fatal(err)
	}
	env, err := ParseEnvFile(filepath.Join(dir, ".env"))
	if err != nil || env["MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"] != "true" {
		t.Fatalf("interactive reinitialization changed snapshots: %v, %v", env, err)
	}
	reinit.PreserveSnapshots = false
	reinit.Stdin = strings.NewReader("app.example.com\napi.example.com\nno\nyes\n\nyes\n")
	if _, err := RunInit(t.Context(), reinit); err != nil {
		t.Fatal(err)
	}
	env, err = ParseEnvFile(filepath.Join(dir, ".env"))
	if err != nil || env["MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"] != "false" {
		t.Fatalf("explicitly disabled snapshots were not applied: %v, %v", env, err)
	}
}

func TestInitDisablingShortLinksPreservesTurnstile(t *testing.T) {
	var output bytes.Buffer
	opts := InitOptions{
		WorkDir: t.TempDir(), GatewayImage: "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		AppDomain: "app.example.com", APIDomain: "api.example.com", Stdout: &output,
		ShortLinksEnabled: true, ShortDomain: "short.example.com", TurnstileDisabled: true,
	}
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	opts.ShortLinksEnabled = false
	opts.TurnstileDisabled = false
	res, err := RunInit(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	env, err := ParseEnvFile(res.EnvFile)
	if err != nil || env["TURNSTILE_ENABLED"] != "false" || strings.Contains(output.String(), "Turnstile") {
		t.Errorf("omitted setting: preference=%q output=%q err=%v", env["TURNSTILE_ENABLED"], output.String(), err)
	}

	opts.TurnstileSet = true
	opts.TurnstileSiteKey = "fixture-site"
	opts.TurnstileSecretKey = "fixture-secret"
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	env, err = ParseEnvFile(res.EnvFile)
	if err != nil || env["TURNSTILE_ENABLED"] != "true" || !strings.Contains(output.String(), "Turnstile 设置将在启用短链后生效") {
		t.Errorf("explicit setting: preference=%q output=%q err=%v", env["TURNSTILE_ENABLED"], output.String(), err)
	}
}

func TestInitPreservesExistingShortLinkTTL(t *testing.T) {
	dir := t.TempDir()
	opts := InitOptions{
		WorkDir: dir, GatewayImage: "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		AppDomain: "app.example.com", APIDomain: "api.example.com",
		ShortLinksEnabled: true, ShortDomain: "short.example.com", TurnstileDisabled: true,
		ShortLinkTTLSeconds: 3600,
	}
	if _, err := RunInit(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	opts.ShortLinkTTLSeconds = 0
	if _, err := RunInit(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	env, err := ParseEnvFile(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if env["SHORT_LINK_TTL_SECONDS"] != "3600" {
		t.Fatalf("TTL was changed during reinitialization: %q", env["SHORT_LINK_TTL_SECONDS"])
	}
}

func TestInitReplacesExampleImageDigest(t *testing.T) {
	dir := t.TempDir()
	example, err := os.ReadFile(filepath.Join("..", "..", ".env.example"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, example, 0o600); err != nil {
		t.Fatal(err)
	}
	opts := InitOptions{WorkDir: dir, AppDomain: "app.example.com", APIDomain: "api.example.com"}
	if _, err := RunInit(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "--image") {
		t.Errorf("missing image should require a real digest: %v", err)
	}
	if current, err := os.ReadFile(path); err != nil || !bytes.Equal(current, example) {
		t.Error("missing image changed .env")
	}
	if err := os.Mkdir(filepath.Join(dir, "deploy"), 0o700); err != nil {
		t.Fatal(err)
	}
	image := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("b", 64)
	if err := os.WriteFile(filepath.Join(dir, "deploy", "images.env"), []byte("SUBWEB_IMAGE="+image+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := RunInit(t.Context(), opts)
	if err != nil || result.Image != image {
		t.Fatalf("failed to select bundled image: %q %v", result.Image, err)
	}
	env, err := ParseEnvFile(path)
	if err != nil || env["SUBWEB_IMAGE"] != image {
		t.Errorf("bundled image was not persisted: %v", err)
	}
	if _, err := NormalizeImmutableImage("ghcr.io/keleyaa/subweb:example@sha256:" + strings.Repeat("0", 64)); err == nil {
		t.Error("accepted explicit placeholder digest")
	}
}

func TestInitKeepsUpgradedImageOverBundledImage(t *testing.T) {
	dir := t.TempDir()
	oldImage := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64)
	upgradedImage := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("b", 64)
	if err := os.MkdirAll(filepath.Join(dir, "deploy"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deploy", "images.env"), []byte("SUBWEB_IMAGE="+oldImage+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := InitOptions{WorkDir: dir, GatewayImage: upgradedImage, AppDomain: "app.example.com", APIDomain: "api.example.com"}
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	opts.GatewayImage = ""
	result, err := RunInit(t.Context(), opts)
	if err != nil || result.Image != upgradedImage {
		t.Fatalf("reinitialization changed the selected image: %q, %v", result.Image, err)
	}
	env, err := ParseEnvFile(result.EnvFile)
	if err != nil || env["SUBWEB_IMAGE"] != upgradedImage {
		t.Fatalf("persisted image changed: %q, %v", env["SUBWEB_IMAGE"], err)
	}
	resolved, err := resolveTargetImage(t.Context(), InitOptions{WorkDir: dir, ImagesEnvFile: filepath.Join(dir, "deploy", "images.env")}, upgradedImage)
	if err != nil || resolved != oldImage {
		t.Fatalf("explicit images.env was not selected: %q, %v", resolved, err)
	}
	resolved, err = resolveTargetImage(t.Context(), InitOptions{WorkDir: dir}, "")
	if err != nil || resolved != oldImage {
		t.Fatalf("new installation did not select bundled image: %q, %v", resolved, err)
	}
}

func TestInitPreservesCredentialsWhenFeaturesAreDisabledAndReenabled(t *testing.T) {
	dir := t.TempDir()
	opts := InitOptions{
		WorkDir: dir, GatewayImage: "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		AppDomain: "app.example.com", APIDomain: "api.example.com", ShortDomain: "short.example.com",
		ShortLinksEnabled: true, ShortLinkTTLSeconds: 3600, TurnstileSiteKey: "site-key", TurnstileSecretKey: "secret-key", ManagedEnabled: true,
	}
	first, err := RunInit(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	before, err := ParseEnvFile(first.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	opts.ShortLinksEnabled = false
	opts.ManagedEnabled = false
	opts.ShortLinkTTLSeconds = 0
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	disabled, err := ParseEnvFile(first.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN", "TURNSTILE_SITE_KEY", "TURNSTILE_SECRET_KEY", "SHORT_LINK_TTL_SECONDS"} {
		if disabled[key] != before[key] {
			t.Errorf("disabled feature lost %s", key)
		}
	}
	opts.ShortLinksEnabled = true
	opts.ManagedEnabled = true
	opts.TurnstileSiteKey = ""
	opts.TurnstileSecretKey = ""
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	after, err := ParseEnvFile(first.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN", "TURNSTILE_SITE_KEY", "TURNSTILE_SECRET_KEY", "SHORT_LINK_TTL_SECONDS"} {
		if after[key] != before[key] {
			t.Errorf("re-enabled feature changed %s without rotation", key)
		}
	}
	opts.RotateSecrets = true
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	rotated, err := ParseEnvFile(first.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"} {
		if rotated[key] == before[key] {
			t.Errorf("explicit rotation did not replace %s", key)
		}
	}
	beforeBytes, err := os.ReadFile(first.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	opts.TurnstileSiteKey = "new-site-key"
	if _, err := RunInit(t.Context(), opts); err == nil {
		t.Fatal("changing site key reused an unrelated old secret")
	}
	afterBytes, err := os.ReadFile(first.EnvFile)
	if err != nil || !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("rejected Turnstile update changed configuration")
	}
	opts.TurnstileSecretKey = "new-secret-key"
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatalf("valid replacement Turnstile pair rejected: %v", err)
	}
}

func TestInitDoesNotReplaceUnreadableConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	original := "CUSTOM_VALUE=" + strings.Repeat("x", 70000) + "\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := RunInit(context.Background(), InitOptions{
		WorkDir: dir, GatewayImage: "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		AppDomain: "app.example.com", APIDomain: "api.example.com",
	})
	if err == nil || !strings.Contains(err.Error(), "read existing .env") {
		t.Fatalf("expected read error, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != original {
		t.Fatalf("existing configuration changed, read error: %v", err)
	}
}

type upgradeRunner struct {
	runs          []CommandSpec
	failUpgrade   bool
	failRollback  bool
	removeStaging bool
	upCalls       int
	liveImages    []string
}

func (r *upgradeRunner) Run(_ context.Context, spec CommandSpec) error {
	r.runs = append(r.runs, spec)
	if spec.Args[5] == "pull" && r.removeStaging {
		return os.Remove(spec.Args[2])
	}
	if spec.Args[5] != "up" {
		return nil
	}
	r.upCalls++
	current, err := ParseEnvFile(filepath.Join(spec.Dir, ".env"))
	if err != nil {
		return err
	}
	r.liveImages = append(r.liveImages, current["SUBWEB_IMAGE"])
	if r.upCalls == 1 && r.failUpgrade {
		return errors.New("new container failed")
	}
	if r.upCalls > 1 && r.failRollback {
		return errors.New("previous container failed")
	}
	return nil
}

func TestUpgradePreservesExistingTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	oldImage := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64)
	newImage := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("b", 64)
	if _, err := RunInit(t.Context(), InitOptions{
		WorkDir: dir, GatewayImage: oldImage, AppDomain: "app.example.com", APIDomain: "api.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(dir, ".env.upgrade.tmp")
	if err := os.WriteFile(legacyPath, []byte("retained operator data"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := Runtime{WorkDir: dir, Runner: &upgradeRunner{}, Stdout: io.Discard, Stderr: io.Discard}
	if err := rt.Upgrade(t.Context(), UpgradeOptions{Image: newImage}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(legacyPath)
	if err != nil || string(data) != "retained operator data" {
		t.Fatalf("existing temporary file changed: %q, %v", data, err)
	}
	staged, err := filepath.Glob(filepath.Join(dir, ".env.upgrade-*"))
	if err != nil || len(staged) != 0 {
		t.Fatalf("upgrade left temporary files: %v, %v", staged, err)
	}
}

func TestUpgradeReportsRollbackAndRevertsFailedPublish(t *testing.T) {
	for _, tc := range []struct {
		name      string
		runner    upgradeRunner
		wantError string
	}{
		{name: "failed start and successful rollback", runner: upgradeRunner{failUpgrade: true}, wantError: "previous container was restored"},
		{name: "failed start and failed rollback", runner: upgradeRunner{failUpgrade: true, failRollback: true}, wantError: "rollback also failed: previous container failed"},
		{name: "failed publish before startup", runner: upgradeRunner{removeStaging: true}, wantError: "save upgraded configuration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			oldImage := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64)
			newImage := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("b", 64)
			if _, err := RunInit(context.Background(), InitOptions{
				WorkDir: dir, GatewayImage: oldImage, AppDomain: "app.example.com", APIDomain: "api.example.com",
			}); err != nil {
				t.Fatal(err)
			}
			rt := Runtime{WorkDir: dir, Runner: &tc.runner, Stdout: io.Discard, Stderr: io.Discard}
			err := rt.Upgrade(context.Background(), UpgradeOptions{Image: newImage})
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("expected %q, got %v", tc.wantError, err)
			}
			if tc.runner.removeStaging {
				if tc.runner.upCalls != 0 {
					t.Fatal("Compose started despite publication failure")
				}
			} else if len(tc.runner.liveImages) != 2 || tc.runner.liveImages[0] != newImage || tc.runner.liveImages[1] != oldImage {
				t.Fatalf("config must match the image at each start: %v", tc.runner.liveImages)
			}
			env, err := ParseEnvFile(filepath.Join(dir, ".env"))
			if err != nil || env["SUBWEB_IMAGE"] != oldImage {
				t.Fatalf("previous image configuration lost: %q, %v", env["SUBWEB_IMAGE"], err)
			}
		})
	}
}

func TestReinitPreservesNumericFlags(t *testing.T) {
	for _, key := range []string{"SHORT_LINKS_ENABLED", "MANAGED_SUBSCRIPTIONS_ENABLED", "TURNSTILE_ENABLED", "MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"} {
		for _, value := range []string{"0", "1"} {
			t.Run(key+"="+value, func(t *testing.T) {
				dir := t.TempDir()
				opts := InitOptions{WorkDir: dir, AppDomain: "app.example.test", APIDomain: "api.example.test",
					PreserveShortLinks: true, PreserveManaged: true, PreserveTurnstile: true, PreserveSnapshots: true}
				flags := map[string]string{"SHORT_LINKS_ENABLED": "true", "MANAGED_SUBSCRIPTIONS_ENABLED": "true", "TURNSTILE_ENABLED": "false", "MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS": "false"}
				flags[key] = value
				body := "SUBWEB_IMAGE=example.com/subweb@sha256:" + strings.Repeat("a", 64) + "\nSHORT_DOMAIN=short.example.test\nTURNSTILE_SITE_KEY=site\nTURNSTILE_SECRET_KEY=fixture\n"
				for k, v := range flags {
					body += k + "=" + v + "\n"
				}
				if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				res, err := RunInit(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				env, err := ParseEnvFile(res.EnvFile)
				if err != nil {
					t.Fatal(err)
				}
				cfg, err := config.Load(func(name string) string { return env[name] })
				if err != nil {
					t.Fatal(err)
				}
				actual := map[string]bool{"SHORT_LINKS_ENABLED": cfg.ShortLinksEnabled, "MANAGED_SUBSCRIPTIONS_ENABLED": cfg.ManagedLinksEnabled, "TURNSTILE_ENABLED": cfg.TurnstileEnabled, "MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS": cfg.ManagedSnapshotsEnabled}
				if actual[key] != (value == "1") {
					t.Errorf("lost %s=%s", key, value)
				}
			})
		}
	}
}

func TestInitComposeProxyGateway(t *testing.T) {
	for _, tc := range []struct {
		name, output, want string
		interactive        bool
	}{
		{"v4", `bridge subweb default [{"Gateway":"172.30.0.1","Subnet":"172.30.0.0/16"}]`, "172.30.0.1/32", false},
		{"interactive v6", `bridge subweb default [{"Gateway":"fd00::1","Subnet":"fd00::/64"}]`, "fd00::1/128", true},
		{"dual stack", `bridge subweb default [{"Gateway":"fd00::1","Subnet":"fd00::/64"},{"Gateway":"172.20.0.1","Subnet":"172.20.0.0/16"}]`, "172.20.0.1/32", false},
		{"missing network", "", "", false},
		{"ambiguous", `bridge subweb default [{"Gateway":"172.18.0.1","Subnet":"172.18.0.0/16"},{"Gateway":"172.19.0.1","Subnet":"172.19.0.0/16"}]`, "", false},
		{"invalid subnet", `bridge subweb default [{"Gateway":"172.20.0.1","Subnet":"172.30.0.0/16"}]`, "", false},
		{"unrelated", `bridge other default [{"Gateway":"172.20.0.1","Subnet":"172.20.0.0/16"}]`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services: {}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			opts := InitOptions{WorkDir: dir, AppDomain: "app.example.com", APIDomain: "api.example.com", GatewayImage: "example.com/subweb@sha256:" + strings.Repeat("a", 64), Interactive: tc.interactive, Stdout: &output, Stderr: &output, Stdin: strings.NewReader("\n\nno\nno\n\nyes\n")}
			opts.Runner = migrationTestRunner(func(_ context.Context, spec CommandSpec) error {
				if spec.Name == "docker" && spec.Args[0] == "ps" {
					_, err := io.WriteString(spec.Stdout, dir+"\n")
					return err
				}
				if spec.Name != "docker" || !strings.HasPrefix(strings.Join(spec.Args, " "), "network inspect ") || spec.Args[len(spec.Args)-1] != "subweb_default" {
					t.Fatal(spec.Args)
				}
				if tc.output == "" {
					return errors.New("missing network")
				}
				_, err := io.WriteString(spec.Stdout, tc.output)
				return err
			})
			result, err := RunInit(t.Context(), opts)
			if tc.want == "" {
				if err == nil || !strings.Contains(err.Error(), "--trusted-proxy-cidr") {
					t.Errorf("expected explicit CIDR request: %v", err)
				}
				if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
					t.Error("unexpected .env")
				}
				opts.TrustedProxyCIDRSet = true
				opts.TrustedProxyCIDR = "192.0.2.2/32"
				if _, err := RunInit(t.Context(), opts); err != nil {
					t.Fatalf("explicit setting failed: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			env, err := ParseEnvFile(result.EnvFile)
			if err != nil || env["TRUSTED_PROXY_CIDR"] != tc.want || !strings.Contains(output.String(), tc.want) {
				t.Errorf("CIDR %q, expected %s with notice: %v", env["TRUSTED_PROXY_CIDR"], tc.want, err)
			}
			if tc.interactive && !strings.Contains(output.String(), "["+tc.want+"]") {
				t.Error("missing prompt default")
			}
		})
	}
}

func TestRunningProxyTrustDiagnostic(t *testing.T) {
	const image = "example.com/subweb@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, trusted := range []string{"0", "1", ""} {
		t.Run("peer "+trusted, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/readyz" {
					if r.Header.Get("X-Subweb-Proxy-Check") != "1" {
						t.Error("no live check requested")
					}
					if trusted != "" {
						w.Header().Set("X-Subweb-Proxy-Trusted", trusted)
					}
					io.WriteString(w, "ready\n")
				} else {
					io.WriteString(w, "ok\n")
				}
			}))
			defer srv.Close()
			port := srv.Listener.Addr().(*net.TCPAddr).Port
			dir := t.TempDir()
			if _, err := RunInit(t.Context(), InitOptions{WorkDir: dir, AppDomain: "app.example.com", APIDomain: "api.example.com", Port: port, GatewayImage: image, TrustedProxyCIDR: "127.0.0.1/32"}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services: {}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			var notes bytes.Buffer
			rt := Runtime{WorkDir: dir, Stderr: &notes, Stdout: io.Discard, Runner: migrationTestRunner(func(_ context.Context, s CommandSpec) error {
				if s.Args[0] == "inspect" {
					io.WriteString(s.Stdout, image)
				}
				if len(s.Args) > 5 && s.Args[5] == "ps" {
					io.WriteString(s.Stdout, "fixture\n")
				}
				return nil
			})}
			for _, check := range []func(context.Context) error{rt.Doctor, rt.Verify} {
				notes.Reset()
				if err := check(t.Context()); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(notes.String(), "TRUSTED_PROXY_CIDR") != (trusted != "1") {
					t.Errorf("wrong diagnostic %q", notes.String())
				}
			}
		})
	}
}
