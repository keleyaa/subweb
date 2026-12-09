package ctl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testDigestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testDigestB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testDigestC = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	testDigestD = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	testDigestE = "sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

type fakeRunner struct {
	calls []CommandSpec
	hook  func(spec CommandSpec) error
}

func (f *fakeRunner) Run(_ context.Context, spec CommandSpec) error {
	f.calls = append(f.calls, spec)
	if f.hook != nil {
		return f.hook(spec)
	}
	return nil
}

func writeTestImagesEnv(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "deploy", "images.env")
	content := strings.Join([]string{
		"SUBWEB_IMAGE=ghcr.io/keleyaa/subweb@" + testDigestA,
		"SUBCONVERTER_IMAGE=ghcr.io/keleyaa/subweb-subconverter@" + testDigestB,
		"LINKVIREL_IMAGE=docker.io/keleyaa/linkvirel@" + testDigestC,
		"REDIS_IMAGE=docker.io/library/redis@" + testDigestD,
	}, "\n") + "\n"
	if err := WriteFileAtomic(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestValidateImmutableImageAndSemver(t *testing.T) {
	if err := ValidateImmutableImage("ghcr.io/keleyaa/subweb@" + testDigestA); err != nil {
		t.Fatalf("expected valid digest image, got %v", err)
	}
	for _, bad := range []string{
		"ghcr.io/keleyaa/subweb:latest",
		"ghcr.io/keleyaa/subweb:v3.2.0",
		"ghcr.io/keleyaa/subweb:v3.2.0@" + testDigestA,
		"ghcr.io/keleyaa/subweb@sha256:short",
		"ghcr.io/keleyaa/subweb@" + testDigestA + "\nEXTRA=1",
	} {
		if err := ValidateImmutableImage(bad); err == nil {
			t.Fatalf("expected error for mutable/invalid image %q", bad)
		}
	}
	if err := ValidateSemverTag("v3.2.0"); err != nil {
		t.Fatalf("expected valid semver, got %v", err)
	}
	for _, bad := range []string{"latest", "3.2.0", "v1.2", "v1.2.3-rc1"} {
		if err := ValidateSemverTag(bad); err == nil {
			t.Fatalf("expected invalid semver for %q", bad)
		}
	}
}

func TestOCIResolverResolvesBothImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"anon-token"}`))
		case r.Method == http.MethodHead && r.URL.Path == "/v2/keleyaa/subweb/manifests/v3.2.0":
			if r.Header.Get("Authorization") != "Bearer anon-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Docker-Content-Digest", testDigestA)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodHead && r.URL.Path == "/v2/keleyaa/subweb-subconverter/manifests/v3.2.0":
			w.Header().Set("Docker-Content-Digest", testDigestB)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	resolver := &OCIResolver{
		BaseURL:          srv.URL,
		GatewayRepo:      DefaultGHCRGatewayRepo,
		SubConverterRepo: DefaultGHCRSubConverterRepo,
		HTTPClient:       srv.Client(),
	}
	gw, sc, err := resolver.ResolveRelease(context.Background(), "v3.2.0")
	if err != nil {
		t.Fatalf("ResolveRelease failed: %v", err)
	}
	if !strings.HasSuffix(gw, "/keleyaa/subweb@"+testDigestA) {
		t.Fatalf("unexpected gateway image: %s", gw)
	}
	if !strings.HasSuffix(sc, "/keleyaa/subweb-subconverter@"+testDigestB) {
		t.Fatalf("unexpected subconverter image: %s", sc)
	}
}

func TestRunInitConversionOnlyAndFullWithManaged(t *testing.T) {
	dir := t.TempDir()
	imagesEnv := writeTestImagesEnv(t, dir)

	// 1. Conversion-only two-service stack
	res, err := RunInit(context.Background(), InitOptions{
		WorkDir:           dir,
		ImagesEnvFile:     imagesEnv,
		AppDomain:         "app.example.com",
		APIDomain:         "api.example.com",
		ShortLinksEnabled: false,
	})
	if err != nil {
		t.Fatalf("conversion-only init failed: %v", err)
	}
	if strings.Join(res.ComposeFiles, ":") != "compose.yaml" {
		t.Fatalf("expected compose.yaml only, got %v", res.ComposeFiles)
	}
	if err := RequireSecureEnvFile(res.EnvFile); err != nil {
		t.Fatalf("expected 0600 regular .env: %v", err)
	}

	// 2. Full stack with short links + managed subscriptions, reading Turnstile secret from stdin
	resFull, err := RunInit(context.Background(), InitOptions{
		WorkDir:                 dir,
		ImagesEnvFile:           imagesEnv,
		AppDomain:               "app.example.com",
		APIDomain:               "api.example.com",
		ShortLinksEnabled:       true,
		ShortDomain:             "s.example.com",
		TurnstileSiteKey:        "site-key-123",
		TurnstileSecretKeyStdin: true,
		ManagedEnabled:          true,
		ManagedSnapshotsEnabled: false,
		Stdin:                   strings.NewReader("secret-from-stdin\n"),
	})
	if err != nil {
		t.Fatalf("full init failed: %v", err)
	}
	wantFiles := "compose.yaml:compose.shortlinks.yaml:compose.managed.yaml"
	if strings.Join(resFull.ComposeFiles, ":") != wantFiles {
		t.Fatalf("got compose files %v, want %s", resFull.ComposeFiles, wantFiles)
	}
	if !IsHex64(resFull.ManagedToken) {
		t.Fatalf("expected 64-hex managed token, got %q", resFull.ManagedToken)
	}
	envMap, err := ParseEnvFile(resFull.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	if envMap["TURNSTILE_SECRET_KEY"] != "secret-from-stdin" {
		t.Fatalf("unexpected Turnstile secret: %q", envMap["TURNSTILE_SECRET_KEY"])
	}
	lvMap, err := ParseEnvFile(resFull.LinkvirelFile)
	if err != nil {
		t.Fatal(err)
	}
	if lvMap["LINKVIREL_API_TOKEN"] != envMap["LINKVIREL_API_TOKEN"] {
		t.Fatal("linkvirel.env API token out of sync with .env")
	}

	// 3. Re-running init preserves existing 64-hex secrets by default
	resAgain, err := RunInit(context.Background(), InitOptions{
		WorkDir:                 dir,
		ImagesEnvFile:           imagesEnv,
		AppDomain:               "app.example.com",
		APIDomain:               "api.example.com",
		ShortLinksEnabled:       true,
		ShortDomain:             "s.example.com",
		TurnstileSiteKey:        "site-key-123",
		TurnstileSecretKeyStdin: true,
		ManagedEnabled:          true,
		Stdin:                   strings.NewReader("secret-from-stdin\n"),
	})
	if err != nil {
		t.Fatalf("re-init failed: %v", err)
	}
	envAgain, err := ParseEnvFile(resAgain.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	if envAgain["IP_HASH_SECRET"] != envMap["IP_HASH_SECRET"] || envAgain["LINKVIREL_API_TOKEN"] != envMap["LINKVIREL_API_TOKEN"] {
		t.Fatal("expected existing internal secrets to be preserved across re-init")
	}
}

func TestRuntimeLifecycleDownNeverDeletesVolumesAndUpgradeRollsBack(t *testing.T) {
	dir := t.TempDir()
	imagesEnv := writeTestImagesEnv(t, dir)
	for _, f := range []string{"compose.yaml", "compose.shortlinks.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("services: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, err := RunInit(context.Background(), InitOptions{
		WorkDir:                 dir,
		ImagesEnvFile:           imagesEnv,
		AppDomain:               "app.example.com",
		APIDomain:               "api.example.com",
		ShortLinksEnabled:       true,
		ShortDomain:             "s.example.com",
		TurnstileSiteKey:        "site-key",
		TurnstileSecretKeyStdin: true,
		Stdin:                   strings.NewReader("secret-key\n"),
	})
	if err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{}
	var stdout, stderr bytes.Buffer
	rt := &Runtime{
		WorkDir: dir,
		EnvFile: res.EnvFile,
		Runner:  runner,
		Stdout:  &stdout,
		Stderr:  &stderr,
	}

	// Reject insecure .env mode
	if err := os.Chmod(res.EnvFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rt.Up(context.Background(), false); err == nil {
		t.Fatal("expected mode 0644 .env to be rejected")
	}
	if err := os.Chmod(res.EnvFile, 0o600); err != nil {
		t.Fatal(err)
	}

	// Down must NEVER pass --volumes
	if err := rt.Down(context.Background()); err != nil {
		t.Fatalf("Down failed: %v", err)
	}
	for _, call := range runner.calls {
		for _, arg := range call.Args {
			if arg == "--volumes" || arg == "-v" {
				t.Fatalf("Down must never delete volumes: %v", call.Args)
			}
		}
	}

	// Upgrade rollback when staged `up` fails
	runner.calls = nil
	upAttempt := 0
	runner.hook = func(spec CommandSpec) error {
		joined := strings.Join(spec.Args, " ")
		if strings.Contains(joined, " up ") {
			upAttempt++
			if upAttempt == 1 {
				return errors.New("simulated unhealthy container")
			}
		}
		return nil
	}
	err = rt.Upgrade(context.Background(), UpgradeOptions{
		GatewayImage: "ghcr.io/keleyaa/subweb@" + testDigestE,
	})
	if err == nil || !strings.Contains(err.Error(), "restored") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	// Original .env must remain intact with testDigestA
	afterEnv, err := ParseEnvFile(res.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	if afterEnv["SUBWEB_IMAGE"] != "ghcr.io/keleyaa/subweb@"+testDigestA {
		t.Fatalf("expected .env to retain original image after rollback, got %s", afterEnv["SUBWEB_IMAGE"])
	}
}

func TestBackupAndRestoreContracts(t *testing.T) {
	dir := t.TempDir()
	imagesEnv := writeTestImagesEnv(t, dir)
	res, err := RunInit(context.Background(), InitOptions{
		WorkDir:                 dir,
		ImagesEnvFile:           imagesEnv,
		AppDomain:               "app.example.com",
		APIDomain:               "api.example.com",
		ShortLinksEnabled:       true,
		ShortDomain:             "s.example.com",
		TurnstileSiteKey:        "site-key",
		TurnstileSecretKeyStdin: true,
		Stdin:                   strings.NewReader("secret-key\n"),
	})
	if err != nil {
		t.Fatal(err)
	}

	sampleRDB := []byte("REDIS0011mock-rdb-payload")
	runner := &fakeRunner{
		hook: func(spec CommandSpec) error {
			joined := strings.Join(spec.Args, " ")
			if strings.Contains(joined, "--rdb -") && spec.Stdout != nil {
				_, _ = spec.Stdout.Write(sampleRDB)
			}
			return nil
		},
	}
	rt := &Runtime{
		WorkDir: dir,
		EnvFile: res.EnvFile,
		Runner:  runner,
		Stdout:  &bytes.Buffer{},
		Stderr:  &bytes.Buffer{},
	}

	backupPath := filepath.Join(dir, "backups", "links.rdb")
	if err := rt.Backup(context.Background(), backupPath); err != nil {
		t.Fatalf("Backup failed: %v", err)
	}
	shaBytes, err := os.ReadFile(backupPath + ".sha256")
	if err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(sampleRDB)
	if !strings.HasPrefix(string(shaBytes), hex.EncodeToString(wantSum[:])) {
		t.Fatalf("unexpected sha256 sidecar: %s", string(shaBytes))
	}

	// Restore refuses without --confirm-stop-writes
	if err := rt.Restore(context.Background(), backupPath, false); err == nil {
		t.Fatal("expected Restore to require --confirm-stop-writes")
	}
	// Restore succeeds with confirmation
	if err := rt.Restore(context.Background(), backupPath, true); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
}
