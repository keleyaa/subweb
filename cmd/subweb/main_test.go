package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/keleyaa/subweb/internal/app"
	"github.com/keleyaa/subweb/internal/config"
	"github.com/keleyaa/subweb/internal/ctl"
	"github.com/keleyaa/subweb/internal/netguard"
	"github.com/keleyaa/subweb/internal/store"
)

func TestBackupAndRestoreExplicitTargetSelection(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{".env", "compose.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if target, err := backupTarget(dir, "local", ""); err != nil || target != "local" {
		t.Fatalf("explicit local selection = %q, %v", target, err)
	}
	if target, err := backupTarget(t.TempDir(), "container", ""); err != nil || target != "container" {
		t.Fatalf("explicit container selection = %q, %v", target, err)
	}
	if _, err := backupTarget(dir, "container", "/local/db"); err == nil {
		t.Fatal("ignored an explicit data directory when selecting the container")
	}
}

func TestReleaseProductVersions(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	type metadata struct {
		Version string `json:"version"`
	}
	var pkg metadata
	if err := json.Unmarshal(read("package.json"), &pkg); err != nil || pkg.Version == "" {
		t.Fatalf("missing package version: %v", err)
	}
	var lock struct {
		Version  string              `json:"version"`
		Packages map[string]metadata `json:"packages"`
	}
	if err := json.Unmarshal(read("package-lock.json"), &lock); err != nil {
		t.Fatal(err)
	}
	if lock.Version != pkg.Version || lock.Packages[""].Version != pkg.Version {
		t.Errorf("lockfile must match package version %s", pkg.Version)
	}
	for _, ua := range []string{netguard.UAMihomo, netguard.UASingBox} {
		if !strings.Contains(ua, "(Subweb/"+pkg.Version+";") && !strings.Contains(ua, "(Subweb/"+pkg.Version+")") {
			t.Errorf("user agent %q does not identify Subweb %s", ua, pkg.Version)
		}
	}
}

func TestMissingBuiltFrontendFailsReleaseStartup(t *testing.T) {
	empty := fstest.MapFS{".gitkeep": {}}
	if err := verifyFrontend(empty, nil, "v1.0.0"); err == nil || !strings.Contains(err.Error(), "run npm run build") || !strings.Contains(err.Error(), "complete release artifact") {
		t.Fatalf("release startup did not explain how to restore missing frontend assets: %v", err)
	}
	embedErr := errors.New("invalid frontend archive")
	if err := verifyFrontend(nil, embedErr, "v1.0.0"); !errors.Is(err, embedErr) {
		t.Fatalf("release startup lost the embedded frontend error: %v", err)
	}
	if err := verifyFrontend(empty, nil, "dev"); err != nil {
		t.Fatalf("backend-only development failed: %v", err)
	}
}

func TestRedisPasswordFilePreservesWhitespace(t *testing.T) {
	t.Setenv("REDIS_PASSWORD", "environment")
	if password, err := readRedisPassword(""); err != nil || password != "environment" {
		t.Fatalf("environment password lookup failed: %v", err)
	}
	path := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(path, []byte(" fixture \r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if password, err := readRedisPassword(path); err != nil || password != " fixture " {
		t.Fatalf("password file whitespace was changed: %v", err)
	}
}

func TestMigrateRedisExplicitMillisecondsDoesNotReviveExpiredLinks(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "links.tsv")
	data := filepath.Join(dir, "data")
	const input = "oldlink\thttps://example.test/old\t31536000000\nnewlink\thttps://example.test/new\t4102444800123\n"
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run("migrate-redis", []string{"--tsv", source, "--tsv-expiry-unit=milliseconds", "--target", "local", "--data-dir", data}); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(app.DBPath(data))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ResolveShortLink("oldlink"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("migration revived an expired link: %v", err)
	}
	link, err := db.ResolveShortLink("newlink")
	if err != nil || link.ExpiresAt.UnixMilli() != 4102444800123 {
		t.Fatalf("migration changed a live link's millisecond expiry: %+v, %v", link, err)
	}
}

func TestInitPreservesCustomBackendUnlessExplicitlyChanged(t *testing.T) {
	t.Chdir(t.TempDir())
	args := []string{
		"--image", "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		"--app-domain", "app.example.com", "--api-domain", "api.example.com",
		"--custom-backend=false",
	}
	if err := run("init", args); err != nil {
		t.Fatal(err)
	}
	readSetting := func() string {
		t.Helper()
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		env, err := ctl.ParseEnvFile(filepath.Join(wd, ".env"))
		if err != nil {
			t.Fatal(err)
		}
		return env["CUSTOM_BACKEND_ENABLED"]
	}
	if got := readSetting(); got != "false" {
		t.Fatalf("explicitly disabled custom backend = %q", got)
	}
	if err := run("init", args[:len(args)-1]); err != nil {
		t.Fatal(err)
	}
	if got := readSetting(); got != "false" {
		t.Fatalf("reinitialization changed custom backend to %q", got)
	}
	if err := run("init", append(args[:len(args)-1], "--custom-backend=true")); err != nil {
		t.Fatal(err)
	}
	if got := readSetting(); got != "true" {
		t.Fatalf("explicitly enabled custom backend = %q", got)
	}
}

func TestInitPreservesExistingEnabledServicesUnlessOverridden(t *testing.T) {
	t.Chdir(t.TempDir())
	base := []string{
		"--image", "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		"--app-domain", "app.example.com", "--api-domain", "api.example.com",
	}
	initial := append(append([]string{}, base...), "--short-links", "--short-domain", "s.example.com", "--turnstile=false", "--managed", "--managed-snapshots")
	if err := run("init", initial); err != nil {
		t.Fatal(err)
	}
	read := func() map[string]string {
		t.Helper()
		env, err := ctl.ParseEnvFile(".env")
		if err != nil {
			t.Fatal(err)
		}
		return env
	}
	before := read()
	if err := run("init", base); err != nil {
		t.Fatal(err)
	}
	after := read()
	for _, key := range []string{"SHORT_LINKS_ENABLED", "SHORT_DOMAIN", "TURNSTILE_ENABLED", "IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ENABLED", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN", "MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"} {
		if after[key] != before[key] {
			t.Errorf("omitted %s changed from %q to %q", key, before[key], after[key])
		}
	}
	delete(after, "SHORT_LINKS_ENABLED")
	encoded, err := ctl.RenderEnv(after)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".env", encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run("init", base); err != nil || read()["SHORT_LINKS_ENABLED"] != "true" {
		t.Fatalf("the implicitly enabled short links were not preserved: %v", err)
	}
	if err := run("init", append(append([]string{}, base...), "--short-links=false", "--managed=false")); err != nil {
		t.Fatal(err)
	}
	disabled := read()
	if disabled["SHORT_LINKS_ENABLED"] != "false" || disabled["MANAGED_SUBSCRIPTIONS_ENABLED"] == "true" {
		t.Fatalf("explicitly disabled services remain enabled: %v", disabled)
	}
}

func TestInitPreservesConfiguredAPIURLForUnchangedDomain(t *testing.T) {
	t.Chdir(t.TempDir())
	base := []string{
		"--image", "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		"--app-domain", "app.example.com", "--api-domain", "api.example.com",
	}
	if err := run("init", append(append([]string{}, base...), "--api-url", "https://api.example.com:8443")); err != nil {
		t.Fatal(err)
	}
	if err := run("init", base); err != nil {
		t.Fatal(err)
	}
	env, err := ctl.ParseEnvFile(".env")
	if err != nil || env["API_URL"] != "https://api.example.com:8443" {
		t.Fatalf("public API URL was not preserved: %q, %v", env["API_URL"], err)
	}
	if err := run("init", append(append([]string{}, base...), "--api-url=https://api.example.com:9443")); err != nil {
		t.Fatal(err)
	}
	env, err = ctl.ParseEnvFile(".env")
	if err != nil || env["API_URL"] != "https://api.example.com:9443" {
		t.Fatalf("explicit public API URL was not applied: %q, %v", env["API_URL"], err)
	}
	changed := append(append([]string{}, base[:len(base)-1]...), "new-api.example.com")
	if err := run("init", changed); err != nil {
		t.Fatal(err)
	}
	env, err = ctl.ParseEnvFile(".env")
	if err != nil || env["API_URL"] != "https://new-api.example.com" {
		t.Fatalf("changed API domain retained the previous public API URL: %q, %v", env["API_URL"], err)
	}
}

func TestInitKeepsSnapshotPreferenceAcrossHostedDisable(t *testing.T) {
	t.Chdir(t.TempDir())
	base := []string{
		"--image", "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		"--app-domain", "app.example.com", "--api-domain", "api.example.com",
	}
	invoke := func(flags ...string) {
		t.Helper()
		args := append(append([]string{}, base...), flags...)
		if err := run("init", args); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		env, err := ctl.ParseEnvFile(".env")
		if err != nil || env["MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"] != want {
			t.Fatalf("snapshot preference = %q, want %q: %v", env["MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"], want, err)
		}
	}
	invoke("--managed", "--managed-snapshots")
	invoke("--managed=false")
	check("true")
	invoke("--managed")
	check("true")
	invoke("--managed=false", "--managed-snapshots=false")
	check("false")
	invoke("--managed")
	check("false")
}

func TestInitTurnstilePreferenceWhileShortLinksDisabled(t *testing.T) {
	t.Chdir(t.TempDir())
	base := []string{
		"--image", "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		"--app-domain", "app.example.com", "--api-domain", "api.example.com",
		"--short-domain", "s.example.com",
	}
	for _, tc := range []struct {
		flags        []string
		preference   string
		requiresKeys bool
	}{
		{[]string{"--short-links=false", "--turnstile=false"}, "false", false},
		{[]string{"--short-links=true"}, "false", false},
		{[]string{"--short-links=false"}, "false", false},
		{[]string{"--short-links=false", "--turnstile=true"}, "false", true},
		{[]string{"--short-links=true"}, "false", false},
	} {
		err := run("init", append(base, tc.flags...))
		if tc.requiresKeys {
			if err == nil || !strings.Contains(err.Error(), "TURNSTILE_SITE_KEY") {
				t.Errorf("%v: expected missing keys, got %v", tc.flags, err)
			}
		} else if err != nil {
			t.Errorf("%v: %v", tc.flags, err)
		}
		env, err := ctl.ParseEnvFile(".env")
		if err != nil || env["TURNSTILE_ENABLED"] != tc.preference {
			t.Errorf("%v: preference=%q, want %s, err=%v", tc.flags, env["TURNSTILE_ENABLED"], tc.preference, err)
		}
	}
}

func TestInitKeepsShortDomainAcrossDisableAndReenable(t *testing.T) {
	t.Chdir(t.TempDir())
	base := []string{
		"--image", "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64),
		"--app-domain", "app.example.com", "--api-domain", "api.example.com",
	}
	invoke := func(flags ...string) {
		t.Helper()
		if err := run("init", append(append([]string{}, base...), flags...)); err != nil {
			t.Fatal(err)
		}
	}
	invoke("--short-links", "--short-domain", "short.example.com", "--turnstile=false")
	invoke("--short-links=false")
	env, err := ctl.ParseEnvFile(".env")
	if err != nil || env["SHORT_DOMAIN"] != "short.example.com" {
		t.Fatalf("disabled configuration lost the short domain: %v, %v", env, err)
	}
	invoke("--short-links")
	env, err = ctl.ParseEnvFile(".env")
	if err != nil || env["SHORT_DOMAIN"] != "short.example.com" || env["SHORT_LINKS_ENABLED"] != "true" {
		t.Fatalf("short links were not reenabled with their previous domain: %v, %v", env, err)
	}
}

func TestBackupAndUpgradeHelp(t *testing.T) {
	for _, text := range []string{"subweb-data-YYYYMMDDTHHMMSSZ.db", "--data-dir", "--images-env", "restore --input", "[--output"} {
		if !strings.Contains(usage, text) {
			t.Errorf("usage is missing %q", text)
		}
	}
	var help bytes.Buffer
	fs := upgradeFlags(&ctl.UpgradeOptions{})
	fs.SetOutput(&help)
	if err := parseFlags(fs, []string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatal(err)
	}
	for _, name := range []string{"version", "image", "images-env"} {
		f := fs.Lookup(name)
		if f == nil || strings.TrimSpace(f.Usage) == "" || !strings.Contains(help.String(), f.Usage) {
			t.Errorf("missing description for --%s in %q", name, help.String())
		}
	}
}

func TestOperationalCommandsRejectExtraArgumentsBeforeRunning(t *testing.T) {
	for _, cmd := range []string{"down", "status", "verify", "doctor", "__write-db", "__dump-db", "__import-legacy-links"} {
		if err := run(cmd, []string{"--unexpected"}); err == nil || !strings.Contains(err.Error(), "does not accept arguments") {
			t.Errorf("%s accepted an unexpected argument: %v", cmd, err)
		}
	}
	for _, cmd := range []string{"init", "up", "upgrade", "backup", "verify-backup", "restore", "migrate-redis"} {
		if err := run(cmd, []string{"unexpected"}); err == nil || !strings.Contains(err.Error(), "positional arguments") {
			t.Errorf("%s accepted positional arguments: %v", cmd, err)
		}
		if err := run(cmd, []string{"--help"}); !errors.Is(err, flag.ErrHelp) {
			t.Errorf("%s --help returned %v", cmd, err)
		}
	}
}

func TestServeRequiresAnExplicitlyRecognizedInvocation(t *testing.T) {
	if cmd, args := parseCommand(nil); cmd != "serve" || len(args) != 0 {
		t.Fatalf("empty invocation = %q %v", cmd, args)
	}
	for _, argv := range [][]string{{"--unexpected"}, {"serve", "--unexpected"}, {"serve", "unexpected"}} {
		cmd, args := parseCommand(argv)
		if argv[0] != "serve" && cmd == "serve" {
			t.Fatalf("unrecognized option %q entered serve", argv[0])
		}
		if err := run(cmd, args); err == nil {
			t.Fatalf("expected %v to be rejected", argv)
		}
	}
}

func TestReadMigrationEntriesRejectsOversizeInput(t *testing.T) {
	if entries, err := readMigrationEntriesWithLimits(strings.NewReader("[{},{}]"), 1024, 1); err == nil || entries != nil {
		t.Fatal("migration accepted too many records")
	}
	if entries, err := readMigrationEntriesWithLimits(strings.NewReader("[]"+strings.Repeat(" ", 64)), 32, 10); err == nil || entries != nil {
		t.Fatal("migration accepted too many bytes after the JSON array")
	}
}

func TestReadMigrationEntriesValidatesEntireInput(t *testing.T) {
	for _, input := range []string{
		`[{"Code":"code","URL":"https://example.com/\ud800"}]`,
		`[{"Code":"code","URL":"https://example.com/\udfff"}]`,
		`[{"Code":"code","URL":"https://example.com/\ud800\u0041"}]`,
		"[{\"Code\":\"code\",\"URL\":\"https://example.com/\xff\"}]",
		`[{"Code":"code","URL":"https://example.com","Expiry":123}]`,
		`[{"Code":"code","URL":"https://example.com"}] []`,
		`[{"Code":"code","URL":"https://example.com"}] {`,
	} {
		if entries, err := readMigrationEntries(strings.NewReader(input)); entries != nil || err == nil {
			t.Errorf("expected invalid input to fail, got %v, %v", entries, err)
		}
	}
	entries, err := readMigrationEntries(strings.NewReader("[{\"Code\":\"code\",\"URL\":\"https://example.com\",\"ExpiresAtMS\":4102444800000}]\n"))
	if err != nil || len(entries) != 1 || entries[0].Code != "code" || entries[0].ExpiresAtMS != 4102444800000 {
		t.Fatalf("valid migration entries: %v, %v", entries, err)
	}
	for _, input := range []string{
		`[{"Code":"code","URL":"https://example.com/\ud83d\ude00"}]`,
		`[{"Code":"code","URL":"https://example.com/\\ud800"}]`,
	} {
		if _, err := readMigrationEntries(strings.NewReader(input)); err != nil {
			t.Errorf("valid Unicode rejected: %v", err)
		}
	}
}

func TestMigrationRejectsConflictingTargetsBeforeReadingInput(t *testing.T) {
	err := run("migrate-redis", []string{"--tsv", filepath.Join(t.TempDir(), "absent"),
		"--target", "container", "--data-dir", t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "--data-dir cannot be combined with --target container") {
		t.Fatalf("missing target conflict: %v", err)
	}
}

func TestBackupAndRestoreRequireAnExplicitLocalTargetOutsideCompose(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := filepath.Join(t.TempDir(), "local data")
	t.Setenv("DATA_DIR", "  "+dir+"  ")
	for _, cmd := range []string{"backup", "restore", "migration"} {
		mode, gotDir, err := resolveBackupLocation(cmd, ".", "", "")
		if err != nil || mode != "local" || gotDir != dir {
			t.Errorf("%s: explicit DATA_DIR did not select the local database: %q, %q, %v", cmd, mode, gotDir, err)
		}
	}
	t.Setenv("DATA_DIR", "  ")
	for _, cmd := range []string{"backup", "restore", "migrate-redis"} {
		var args []string
		switch cmd {
		case "restore":
			args = []string{"--input", filepath.Join(t.TempDir(), "missing.db")}
		case "migrate-redis":
			args = []string{"--tsv", filepath.Join(t.TempDir(), "missing.tsv")}
		}
		err := run(cmd, args)
		if err == nil || !strings.Contains(err.Error(), "--target local") || !strings.Contains(err.Error(), app.DBPath(config.DefaultDataDir)) {
			t.Errorf("%s: missing explicit target or resolved path: %v", cmd, err)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ambiguous operation touched the local target: %v", err)
	}
}

func TestImportLegacyLinksRequiresExplicitEmptyDatabaseOptIn(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		wantError   bool
	}{
		{"unset", "", true},
		{"disabled", "0", true},
		{"enabled", "1", false},
		{"invalid", "yes", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SUBWEB_ALLOW_EMPTY_DB", tc.value)
			dir := t.TempDir()
			path := app.DBPath(dir)
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			entries := []store.LegacyLinkEntry{{Code: "entry", URL: "https://example.test"}}
			err := importLegacyLinks(dir, entries)
			if (err != nil) != tc.wantError {
				t.Fatalf("import failed expectation: %v", err)
			}
			if tc.wantError {
				info, err := os.Stat(path)
				if err != nil || info.Size() != 0 {
					t.Fatalf("database changed after rejected import: %v", err)
				}
				return
			}
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			link, err := db.ResolveShortLink("entry")
			if err != nil || link.URL != entries[0].URL {
				t.Fatalf("imported link = %+v, %v", link, err)
			}
		})
	}
}

func TestBackupRejectsNegativeRetentionBeforeSelectingTarget(t *testing.T) {
	t.Chdir(t.TempDir())
	err := run("backup", []string{"--retention=-1", "--target", "local", "--data-dir", t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "--retention") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat("backups"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created output directory: %v", err)
	}
}

func TestInitPartialDomainUpdates(t *testing.T) {
	t.Chdir(t.TempDir())
	image := "ghcr.io/keleyaa/subweb@sha256:" + strings.Repeat("a", 64)
	for _, arg := range []string{"--app-domain=app.example.com", "--api-domain=api.example.com"} {
		if err := run("init", []string{"--image", image, arg}); err == nil {
			t.Fatalf("first init with only %s succeeded", arg)
		}
		if _, err := os.Stat(".env"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected config after failed init: %v", err)
		}
	}
	if err := run("init", []string{"--image", image, "--app-domain=app.example.com", "--api-domain=api.example.com", "--api-url=https://api.example.com:8443"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ arg, app, api, base string }{
		{"--port=24000", "app.example.com", "api.example.com", "https://api.example.com:8443"},
		{"--app-domain=new.example.com", "new.example.com", "api.example.com", "https://api.example.com:8443"},
		{"--api-domain=next.example.com", "new.example.com", "next.example.com", "https://next.example.com"},
		{"--api-url=https://next.example.com:9443", "new.example.com", "next.example.com", "https://next.example.com:9443"},
	} {
		if err := run("init", []string{tc.arg}); err != nil {
			t.Fatalf("partial reinit %s: %v", tc.arg, err)
		}
		env, err := ctl.ParseEnvFile(".env")
		if err != nil {
			t.Fatal(err)
		}
		for k, want := range map[string]string{"APP_DOMAIN": tc.app, "API_DOMAIN": tc.api, "API_URL": tc.base, "SUBWEB_PORT": "24000", "SUBWEB_IMAGE": image} {
			if env[k] != want {
				t.Errorf("%s: %s = %q, want %q", tc.arg, k, env[k], want)
			}
		}
	}
	before, err := os.ReadFile(".env")
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"--app-domain=", "--api-domain=", "--app-domain=next.example.com"} {
		if err := run("init", []string{arg}); err == nil {
			t.Fatalf("invalid %q was accepted", arg)
		}
		after, err := os.ReadFile(".env")
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("failed reinit changed configuration: %v", err)
		}
	}
}

func TestNoArgumentCommandsHelp(t *testing.T) {
	for _, cmd := range []string{"serve", "down", "status", "verify", "doctor", "healthcheck", "version"} {
		for _, option := range []string{"-h", "--help"} {
			out, err := os.CreateTemp(t.TempDir(), "help")
			if err != nil {
				t.Fatal(err)
			}
			previous := os.Stdout
			os.Stdout = out
			err = run(cmd, []string{option})
			os.Stdout = previous
			_ = out.Close()
			content, readErr := os.ReadFile(out.Name())
			if err != nil || readErr != nil || !bytes.Contains(content, []byte("Usage: subweb")) {
				t.Errorf("%s %s: missing help, %v %v", cmd, option, err, readErr)
			}
		}
		if err := run(cmd, []string{"--help", "extra"}); err == nil {
			t.Errorf("%s ignored extra argument", cmd)
		}
	}
}

func TestInitRejectsExplicitEmptyOverrides(t *testing.T) {
	t.Chdir(t.TempDir())
	args := []string{"--image", "example.com/subweb@sha256:" + strings.Repeat("a", 64), "--app-domain=app.example.com", "--api-domain=api.example.com", "--short-links", "--short-domain=short.example.com", "--port=24680", "--turnstile=false"}
	if err := run("init", args); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(".env")
	if err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{{"--port", "0"}, {"--short-domain", ""}, {"--short-domain=  "}} {
		if err := run("init", flags); err == nil {
			t.Errorf("accepted %q", flags)
		}
		if after, err := os.ReadFile(".env"); err != nil || !bytes.Equal(before, after) {
			t.Fatalf("invalid flags wrote .env: %v", err)
		}
	}
	if err := run("init", nil); err != nil {
		t.Fatal(err)
	}
}

func TestR47InitPreconfigureTurnstileCLI(t *testing.T) {
	t.Chdir(t.TempDir())
	stdin, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if _, err := writer.WriteString("fixture-secret\n"); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	original := os.Stdin
	os.Stdin = stdin
	defer func() { os.Stdin = original }()
	args := []string{"--image", "example.com/subweb@sha256:" + strings.Repeat("a", 64), "--app-domain=app.example.com", "--api-domain=api.example.com", "--short-domain=s.example.com", "--short-links=false", "--turnstile=true", "--turnstile-site-key=fixture-site", "--turnstile-secret-stdin"}
	if err := run("init", args); err != nil {
		t.Fatal(err)
	}
	m, err := ctl.ParseEnvFile(".env")
	if err != nil || m["TURNSTILE_ENABLED"] != "true" || m["TURNSTILE_SITE_KEY"] != "fixture-site" || m["TURNSTILE_SECRET_KEY"] != "fixture-secret" || m["SHORT_LINKS_ENABLED"] != "false" {
		t.Fatal("missing preconfigured Turnstile settings")
	}
	if err := run("init", []string{"--short-links=true"}); err != nil {
		t.Fatal(err)
	}
}
