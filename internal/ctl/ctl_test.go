package ctl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/app"
	"github.com/keleyaa/subweb/internal/store"
)

func TestAcquireLockRejectsSymlinksAndTightensPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "env")
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path+".lock"); err != nil {
		t.Fatal(err)
	}
	if lock, err := AcquireLock(path); err == nil {
		lock.Release()
		t.Fatal("accepted symlink lock")
	}
	if err := os.Remove(path + ".lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".lock", nil, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path+".lock", 0o666); err != nil {
		t.Fatal(err)
	}
	lock, err := AcquireLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	info, err := os.Stat(path + ".lock")
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("lock permissions: %v, %v", info, err)
	}
}

func TestInitAndBackupRestoreSingleContainer(t *testing.T) {
	dir := t.TempDir()
	digest := strings.Repeat("a", 64)
	res, err := RunInit(context.Background(), InitOptions{
		WorkDir:                 dir,
		GatewayImage:            "ghcr.io/keleyaa/subweb:v1.0.0@sha256:" + digest,
		AppDomain:               "sub.example.com",
		APIDomain:               "api.example.com",
		ShortLinksEnabled:       true,
		ShortDomain:             "s.example.com",
		TurnstileSiteKey:        "site-key",
		TurnstileSecretKeyStdin: true,
		ManagedEnabled:          true,
		Stdin:                   strings.NewReader("secret-key\n"),
		Stdout:                  &bytes.Buffer{},
		Stderr:                  &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("RunInit failed: %v", err)
	}
	if res.Image != "ghcr.io/keleyaa/subweb@sha256:"+digest {
		t.Fatalf("unexpected normalized image: %s", res.Image)
	}
	envMap, err := ParseEnvFile(res.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	if envMap["COMPOSE_FILE"] != "compose.yaml" {
		t.Fatalf("COMPOSE_FILE = %q, want compose.yaml", envMap["COMPOSE_FILE"])
	}

	dbPath := filepath.Join(dir, "subweb.db")
	snapPath := filepath.Join(dir, "backups", "subweb-data-1.db")
	if err := BackupLocalDB(dbPath, snapPath, 5, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup of missing database returned %v", err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ImportLegacyLinks([]store.LegacyLinkEntry{{Code: "example", URL: "https://example.com/sub"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := BackupLocalDB(dbPath, snapPath, 5, 0); err != nil {
		t.Fatalf("BackupLocalDB failed: %v", err)
	}
	if err := BackupLocalDB(dbPath, snapPath, 5, 0); !errors.Is(err, os.ErrExist) {
		t.Fatalf("backup over existing snapshot returned %v", err)
	}
	restoredPath := filepath.Join(dir, "restored.db")
	if err := RestoreLocalDB(snapPath, restoredPath); err != nil {
		t.Fatalf("RestoreLocalDB failed: %v", err)
	}
	if err := os.Remove(snapPath + ".sha256"); err != nil {
		t.Fatal(err)
	}
	if err := RestoreLocalDB(snapPath, restoredPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore without checksum returned %v", err)
	}
}

func TestMigrateContainerEmptyDatabaseOptIn(t *testing.T) {
	dir := t.TempDir()
	_, err := RunInit(t.Context(), InitOptions{WorkDir: dir, AppDomain: "app.example.com", APIDomain: "api.example.com", GatewayImage: "example.com/subweb@sha256:" + strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "false", "true", "1", "invalid"} {
		t.Setenv("SUBWEB_ALLOW_EMPTY_DB", value)
		invoked := false
		rt := Runtime{WorkDir: dir, Stdout: io.Discard, Stderr: io.Discard, Runner: migrationTestRunner(func(_ context.Context, spec CommandSpec) error {
			if value == "invalid" {
				t.Fatal("invalid option reached Compose")
			}
			if spec.Args[5] == "run" {
				invoked = true
				opted := strings.Contains(strings.Join(spec.Args, " "), "-e SUBWEB_ALLOW_EMPTY_DB=1 subweb __import-legacy-links")
				if opted != (value == "1" || value == "true") {
					t.Errorf("wrong opt-in for %q", value)
				}
			}
			return nil
		})}
		err := rt.MigrateContainer(t.Context(), []store.LegacyLinkEntry{{Code: "valid", URL: "https://example.com"}})
		if (err != nil) != (value == "invalid") || invoked != (err == nil) {
			t.Errorf("value %q: %v", value, err)
		}
	}
}

func TestMigrateContainerPreservesStoppedState(t *testing.T) {
	dir := t.TempDir()
	_, err := RunInit(t.Context(), InitOptions{WorkDir: dir, AppDomain: "app.example.com", APIDomain: "api.example.com", GatewayImage: "example.com/subweb@sha256:" + strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	rt := Runtime{WorkDir: dir, Stdout: io.Discard, Stderr: io.Discard, Runner: migrationTestRunner(func(_ context.Context, spec CommandSpec) error {
		actions = append(actions, spec.Args[5])
		return nil
	})}
	if err := rt.MigrateContainer(t.Context(), []store.LegacyLinkEntry{{Code: "valid", URL: "https://example.com"}}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(actions, " "); got != "ps run" {
		t.Errorf("stopped service changed state: %s", got)
	}
}

func TestMigrateContainerImportsInPlaceAndRestartsOnFailure(t *testing.T) {
	dir := t.TempDir()
	_, err := RunInit(t.Context(), InitOptions{
		WorkDir: dir, AppDomain: "app.example.com", APIDomain: "api.example.com",
		GatewayImage: "example.com/subweb@sha256:" + strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var actions []string
	writeFailure := errors.New("import conflict")
	restartFailure := errors.New("restart failed")
	rt := &Runtime{WorkDir: dir, Stdout: io.Discard, Stderr: io.Discard}
	rt.Runner = migrationTestRunner(func(ctx context.Context, spec CommandSpec) error {
		action := spec.Args[0]
		if action == "compose" {
			action = spec.Args[5]
		}
		actions = append(actions, action)
		switch action {
		case "ps":
			_, _ = io.WriteString(spec.Stdout, "running\n")
		case "run":
			if spec.Args[len(spec.Args)-1] != "__import-legacy-links" {
				t.Fatalf("expected in-volume import, got %v", spec.Args)
			}
			var entries []store.LegacyLinkEntry
			if err := json.NewDecoder(spec.Stdin).Decode(&entries); err != nil || len(entries) != 1 || entries[0].Code != "migrated" {
				t.Fatalf("invalid migration input: %v, %v", entries, err)
			}
			cancel()
			return writeFailure
		case "up":
			if ctx.Err() != nil {
				t.Fatal("service restart reused canceled migration context")
			}
			return restartFailure
		}
		return nil
	})
	err = rt.MigrateContainer(ctx, []store.LegacyLinkEntry{{Code: "migrated", URL: "https://example.com/sub"}})
	if !errors.Is(err, writeFailure) || !errors.Is(err, restartFailure) {
		t.Fatalf("must report both failures, got %v", err)
	}
	if got := strings.Join(actions, " "); got != "ps stop run rm up" {
		t.Fatalf("unexpected Compose operations: %s", got)
	}
}

func TestMigrateContainerRejectsLossyInputBeforeStopping(t *testing.T) {
	rt := &Runtime{Runner: migrationTestRunner(func(context.Context, CommandSpec) error {
		t.Fatal("invalid input must be rejected before invoking Compose")
		return nil
	})}
	for _, entry := range []store.LegacyLinkEntry{
		{Code: "validcode", URL: "https://example.com/\xff"},
		{Code: " badcode ", URL: "https://example.com"},
		{Code: "validcode", URL: "  "},
		{Code: "validcode", URL: "https://example.com", ExpiresAtMS: -2},
		{Code: "validcode", URL: "https://example.com", ExpiresAtMS: 1 << 62},
	} {
		if err := rt.MigrateContainer(t.Context(), []store.LegacyLinkEntry{entry}); err == nil {
			t.Error("invalid legacy record was accepted")
		}
	}
}

func TestMigrateContainerRecoversAfterStopFailure(t *testing.T) {
	dir := t.TempDir()
	_, err := RunInit(t.Context(), InitOptions{
		WorkDir: dir, AppDomain: "app.example.com", APIDomain: "api.example.com",
		GatewayImage: "example.com/subweb@sha256:" + strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopFailure := errors.New("stop failed")
	restartFailure := errors.New("restart failed")
	var actions []string
	rt := &Runtime{WorkDir: dir, Stdout: io.Discard, Stderr: io.Discard}
	rt.Runner = migrationTestRunner(func(ctx context.Context, spec CommandSpec) error {
		action := spec.Args[5]
		actions = append(actions, action)
		switch action {
		case "ps":
			_, _ = io.WriteString(spec.Stdout, "running\n")
		case "stop":
			cancel()
			return stopFailure
		case "up":
			if ctx.Err() != nil {
				t.Fatal("service recovery reused canceled context")
			}
			return restartFailure
		}
		return nil
	})
	err = rt.MigrateContainer(ctx, []store.LegacyLinkEntry{{Code: "migrated", URL: "https://example.com/sub"}})
	if !errors.Is(err, stopFailure) || !errors.Is(err, restartFailure) {
		t.Fatalf("must report stop and recovery failures, got %v", err)
	}
	if got := strings.Join(actions, " "); got != "ps stop up" {
		t.Fatalf("database update ran after failed stop: %s", got)
	}
}

func TestBackupRecoversMatchingOrphanChecksum(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.db")
	db, err := store.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if _, err := db.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "snapshot.db")
	sum := sha256.Sum256(snapshot.Bytes())
	checksum := hex.EncodeToString(sum[:]) + "  snapshot.db\n"
	if err := os.WriteFile(output+".sha256", []byte(checksum), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishBackup(output, 0, 0, func(w io.Writer) error { _, err := w.Write(snapshot.Bytes()); return err }); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupFile(output); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(output + ".sha256")
	if err != nil || string(data) != checksum {
		t.Fatal("orphan checksum was modified")
	}
}

func TestBackupRefusesExistingChecksumBeforeOpeningSource(t *testing.T) {
	output := filepath.Join(t.TempDir(), "snapshot.db")
	const original = "existing checksum"
	if err := os.WriteFile(output+".sha256", []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	err := publishBackup(output, 0, 0, func(io.Writer) error {
		t.Error("source opened for a backup with a conflicting sidecar")
		return errors.New("unexpected stream call")
	})
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if data, err := os.ReadFile(output + ".sha256"); err != nil || string(data) != original {
		t.Fatalf("existing sidecar changed: %q, %v", data, err)
	}
}

func TestBackupRetentionQuarantinesIncompleteTimestampedPairs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "backups[1]")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	old := filepath.Join(dir, DefaultBackupName(now.Add(-time.Hour)))
	latest := filepath.Join(dir, DefaultBackupName(now))
	orphan := filepath.Join(dir, DefaultBackupName(now.Add(-2*time.Hour)))
	manual := filepath.Join(dir, "subweb-data-manual.db")
	db, err := store.Open(filepath.Join(t.TempDir(), "subweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for path, mode := range map[string]bool{old: true, manual: true, orphan: false} {
		if err := os.WriteFile(path, []byte("existing file"), 0o600); err != nil {
			t.Fatal(err)
		}
		if mode {
			if err := os.WriteFile(path+".sha256", []byte("existing sidecar"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := publishBackup(latest, 1, 0, func(w io.Writer) error {
		_, err := db.BackupTo(w)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{latest, latest + ".sha256", manual, manual + ".sha256"} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("expected retention to preserve %s: %v", path, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	archived := 0
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), ".subweb-incomplete-backup-") {
			content, err := os.ReadFile(filepath.Join(dir, entry.Name(), filepath.Base(orphan)))
			if err != nil || string(content) != "existing file" {
				t.Fatalf("original incomplete backup was not preserved: %v", err)
			}
			archived++
		}
	}
	if archived != 1 {
		t.Errorf("incomplete backup was not quarantined: %d matching directories", archived)
	}
	for _, path := range []string{old, old + ".sha256", orphan} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("expected retention to prune %s: %v", path, err)
		}
	}
	for i := 1; i <= 3; i++ {
		next := filepath.Join(dir, DefaultBackupName(now.Add(time.Duration(i)*time.Hour)))
		if err := os.WriteFile(next, []byte("interrupted"), 0o600); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(dir, DefaultBackupName(now.Add(time.Duration(i+4)*time.Hour)))
		err := publishBackup(dest, 1, 0, func(w io.Writer) error {
			_, err := db.BackupTo(w)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "quarantine") {
			t.Fatalf("expected a full quarantine error, got %v", err)
		}
		if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("new snapshot was created with a full quarantine: %v", err)
		}
		if contents, err := os.ReadFile(next); err != nil || string(contents) != "interrupted" {
			t.Fatalf("interrupted snapshot changed: %v", err)
		}
	}
}

func TestContainerRestoresTheVerifiedSnapshot(t *testing.T) {
	dir := t.TempDir()
	_, err := RunInit(t.Context(), InitOptions{
		WorkDir: dir, AppDomain: "app.example.com", APIDomain: "api.example.com",
		GatewayImage: "example.com/subweb@sha256:" + strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	path := filepath.Join(dir, "test.db")
	if err := publishBackup(path, 0, 0, func(w io.Writer) error {
		_, err := db.BackupTo(w)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var installed bool
	rt := &Runtime{WorkDir: dir, Stdout: io.Discard, Stderr: io.Discard}
	rt.Runner = migrationTestRunner(func(_ context.Context, spec CommandSpec) error {
		switch spec.Args[5] {
		case "ps":
			_, _ = io.WriteString(spec.Stdout, "running\n")
		case "stop":
			return os.WriteFile(path, []byte("input changed after verification"), 0o600)
		case "run":
			got, err := io.ReadAll(spec.Stdin)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("container did not receive verified bytes: %v", err)
			}
			installed = true
		}
		return nil
	})
	if err := rt.RestoreContainer(t.Context(), path); err != nil || !installed {
		t.Fatalf("verified snapshot was not installed: %v", err)
	}
	installed = false
	if err := rt.RestoreContainer(t.Context(), path); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") || installed {
		t.Fatalf("modified snapshot accepted: %v", err)
	}
}

func TestBackupLocalDirectoryLive(t *testing.T) {
	if os.Getenv("SUBWEB_TEST_BACKUP_SERVER") == "1" {
		if err := app.Serve(nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	dataDir := t.TempDir()
	db, err := store.Open(app.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateShortLink("https://example.com/sub", "backup01", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	server := exec.Command(os.Args[0], "-test.run=^TestBackupLocalDirectoryLive$")
	server.Env = []string{
		"SUBWEB_TEST_BACKUP_SERVER=1", "APP_DOMAIN=app.example.com", "API_DOMAIN=api.example.com",
		"SHORT_LINKS_ENABLED=true", "SHORT_DOMAIN=short.example.com", "TURNSTILE_ENABLED=false",
		"IP_HASH_SECRET=" + strings.Repeat("a", 64), "DATA_DIR=" + dataDir, "LISTEN_ADDR=" + address,
	}
	var logs bytes.Buffer
	server.Stdout, server.Stderr = &logs, &logs
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = server.Process.Signal(syscall.SIGTERM)
		if err := server.Wait(); err != nil {
			t.Errorf("server exit: %v; output: %s", err, logs.String())
		}
	})
	client := &http.Client{Timeout: 200 * time.Millisecond}
	deadline := time.Now().Add(5 * time.Second)
	for {
		req, err := http.NewRequest(http.MethodGet, "http://"+address+"/healthz", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "app.example.com"
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("local server did not become ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	backup := filepath.Join(t.TempDir(), "snapshot.db")
	if err := BackupLocalDir(dataDir, backup, 0, 0); err != nil {
		t.Fatalf("backup of live local server: %v", err)
	}
	restored := filepath.Join(t.TempDir(), "restored.db")
	if err := RestoreLocalDB(backup, restored); err != nil {
		t.Fatal(err)
	}
	copy, err := store.Open(restored)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	if link, err := copy.ResolveShortLink("backup01"); err != nil || link.URL != "https://example.com/sub" {
		t.Fatalf("restored short link = %+v, %v", link, err)
	}
}

type unknownBackupType struct{ os.DirEntry }

func (unknownBackupType) Type() os.FileMode { return 0 }

func TestRetentionPreservesDirectoryWithUnknownEntryType(t *testing.T) {
	dir := t.TempDir()
	name := "subweb-data-20261211T100000Z.db"
	snapshot := filepath.Join(dir, name)
	if err := os.Mkdir(snapshot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snapshot+".sha256", []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, entry := range entries {
		if entry.Name() == name {
			entries[i] = unknownBackupType{entry}
		}
	}
	if err := pruneBackupEntries(dir, "subweb-data-20261212T100000Z.db", 1, entries); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(snapshot); err != nil || !info.IsDir() {
		t.Fatalf("retention removed an unrelated directory: %v", err)
	}
}

func TestBackupPublishesWithoutFilesystemRenameSupport(t *testing.T) {
	dir := t.TempDir()
	stage, destination := filepath.Join(dir, "stage"), filepath.Join(dir, "snapshot.db")
	if err := os.WriteFile(stage, []byte("verified snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	unsupported := func(string, string) error { return syscall.ENOTSUP }
	if err := publishBackupFile(stage, destination, unsupported); err != nil {
		t.Fatal(err)
	}
	if err := publishBackupFile(stage, destination, unsupported); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second publication must not replace existing file: %v", err)
	}
	data, err := os.ReadFile(destination)
	if err != nil || string(data) != "verified snapshot" {
		t.Fatalf("destination changed: %q, %v", data, err)
	}
}

func TestVerifyBackupNameFormats(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "source.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 11, 11, 15, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	const example = "subweb-data-20261211T031500Z.db"
	if DefaultBackupName(at) != example {
		t.Fatalf("automatic UTC name = %q", DefaultBackupName(at))
	}
	for _, tc := range []struct {
		name  string
		valid bool
	}{
		{example, true},
		{DefaultBackupName(at.Add(time.Second)), true},
		{"subweb-data-20261211.db", false},
		{"subweb-data-20261211T031500z.db", false},
		{"subweb-data-20261211T111500+0800.db", false},
		{"subweb-data-20261211031500Z.db", false},
		{"subweb-data-20260230T031500Z.db", false},
		{"manual.db", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tc.name)
			if err := BackupLocalDB(dbPath, path, 0, 0); err != nil {
				t.Fatal(err)
			}
			got, err := VerifyLatestBackup(dir, io.Discard)
			if tc.valid {
				if err != nil || got != path {
					t.Fatalf("expected a verified snapshot: %q, %v", got, err)
				}
			} else if err == nil || got != "" || !strings.Contains(err.Error(), "no backup snapshots found") {
				t.Fatalf("unexpected selection: %q, %v", got, err)
			}
		})
	}
}

func TestVerifyLatestBackupUsesTimestampInAutomaticName(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "source.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	manual := filepath.Join(dir, "subweb-data-manual.db")
	latest := filepath.Join(dir, "subweb-data-20261211T100000Z.db")
	older := filepath.Join(dir, "subweb-data-20261210T100000Z.db")
	for _, path := range []string{manual, latest, older} {
		if err := BackupLocalDB(dbPath, path, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	newer := time.Now().Add(time.Hour)
	if err := os.Chtimes(manual, newer, newer); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(older, newer, newer); err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	stale := filepath.Join(dir, "old-output.db.subweb-stale.sha256")
	if err := os.WriteFile(stale, []byte("retained for manual review"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := VerifyLatestBackup(dir, &diagnostics)
	if err != nil || got != latest {
		t.Fatalf("latest backup = %q, %v", got, err)
	}
	if !strings.Contains(diagnostics.String(), stale) {
		t.Fatalf("missing stale checksum diagnostic: %s", &diagnostics)
	}
	if err := os.Remove(latest + ".sha256"); err != nil {
		t.Fatal(err)
	}
	if got, err := VerifyLatestBackup(dir, &diagnostics); got != older || err != nil || !strings.Contains(diagnostics.String(), latest) {
		t.Fatalf("missing checksum of latest backup did not trigger a reported fallback: %q, %v, %q", got, err, &diagnostics)
	}
	if err := os.Remove(older + ".sha256"); err != nil {
		t.Fatal(err)
	}
	if got, err := VerifyLatestBackup(dir, &diagnostics); got != latest || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected a missing checksum failure without complete backups: %q, %v", got, err)
	}
}

type migrationTestRunner func(context.Context, CommandSpec) error

func (f migrationTestRunner) Run(ctx context.Context, spec CommandSpec) error { return f(ctx, spec) }

func TestBackupResumesVerifiedSnapshotLeftBeforeSidecar(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var snapshot bytes.Buffer
	if _, err := db.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "backup.db")
	digest := sha256.Sum256(snapshot.Bytes())
	pending := output + ".subweb-pending.sha256"
	for path, data := range map[string][]byte{
		output: snapshot.Bytes(), pending: []byte(hex.EncodeToString(digest[:]) + "  backup.db\n"),
	} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := publishBackup(output, 0, 0, func(io.Writer) error {
		t.Error("a verified interrupted snapshot must not be replaced")
		return errors.New("unexpected source read")
	}); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupFile(output); err != nil {
		t.Fatal(err)
	}
}

func TestBackupCleansStaleOrphanChecksumAfterPublication(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := t.TempDir()
	output := filepath.Join(dir, "backup.db")
	stale := strings.Repeat("0", 64) + "  backup.db\n"
	if err := os.WriteFile(output+".sha256", []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishBackup(output, 0, 0, func(w io.Writer) error { _, err := db.BackupTo(w); return err }); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupFile(output); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(dir, "second.db")
	if err := os.WriteFile(second+".sha256", []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishBackup(second, 0, 0, func(w io.Writer) error { _, err := db.BackupTo(w); return err }); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "orphan-checksum") || strings.Contains(entry.Name(), "subweb-stale") {
			t.Errorf("orphan checksum leftover: %s", entry.Name())
		}
	}
}

func TestBackupQuarantineCapacityCheckedBeforeStreaming(t *testing.T) {
	dir := t.TempDir()
	path := func(hour int) string {
		return filepath.Join(dir, DefaultBackupName(time.Date(2026, 12, 14, hour, 0, 0, 0, time.UTC)))
	}
	if err := os.Mkdir(path(0), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if err := os.WriteFile(path(i), []byte("interrupted"), 0o600); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for j, e := range entries {
			entries[j] = unknownBackupType{e}
		}
		if err = checkIncompleteBackupEntries(dir, entries); (err != nil) != (i > 1) {
			t.Fatalf("DT_UNKNOWN with %d snapshots: %v", i, err)
		}
	}
	err := publishBackup(path(3), 2, 0, func(io.Writer) error { t.Fatal("read snapshot before checking quarantine"); return nil })
	if err == nil || !strings.Contains(err.Error(), "2 incomplete") {
		t.Fatalf("expected a quarantine failure: %v", err)
	}
	for _, suffix := range []string{"", ".sha256", ".subweb-pending.sha256"} {
		if _, err := os.Lstat(path(3) + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected publication %q: %v", suffix, err)
		}
	}
	for i := 1; i <= 2; i++ {
		if data, err := os.ReadFile(path(i)); err != nil || string(data) != "interrupted" {
			t.Errorf("snapshot %d changed: %v", i, err)
		}
	}
}

func TestBackupResumesAfterSidecarPublication(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []string{"hard-link", "copy", "mismatch", "damaged"} {
		t.Run(tc, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "backup.db")
			if err := publishBackup(output, 0, 0, func(w io.Writer) error { _, err := db.BackupTo(w); return err }); err != nil {
				t.Fatal(err)
			}
			pending := output + ".subweb-pending.sha256"
			sum, err := store.ReadSnapshotChecksum(output)
			if err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "hard-link":
				err = os.Link(output+".sha256", pending)
			case "copy":
				err = os.WriteFile(pending, []byte(strings.ToUpper(sum)), 0o600)
			case "mismatch":
				err = os.WriteFile(pending, []byte(strings.Repeat("0", 64)), 0o600)
			case "damaged":
				if err := os.WriteFile(output, []byte("corrupt"), 0o600); err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(pending, []byte(sum), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			retry := func() error {
				return publishBackup(output, 0, 0, func(io.Writer) error { t.Fatal("unexpected stream"); return nil })
			}
			err = retry()
			_, statErr := os.Lstat(pending)
			if tc == "mismatch" || tc == "damaged" {
				if err == nil || statErr != nil {
					t.Fatalf("invalid retry: %v pending: %v", err, statErr)
				}
				return
			}
			if err != nil || !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("retry: %v pending: %v", err, statErr)
			}
			if err := store.VerifySnapshotFile(output); err != nil {
				t.Fatal(err)
			}
			if err := retry(); !errors.Is(err, os.ErrExist) {
				t.Fatalf("complete pair should not be overwritten: %v", err)
			}
		})
	}
}

func TestOCITagValidationBeforeLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tag := range []string{"", "-1", ".v", "a/b", "a?x", "x#end", "x\n", " a", "v1:2", strings.Repeat("a", 129)} {
		if _, err := resolveGHCRTagDigest(ctx, "example/test", tag); err == nil || !strings.Contains(err.Error(), "invalid OCI image tag") {
			t.Errorf("tag %q: %v", tag, err)
		}
	}
	for _, tag := range []string{"v1.2.3-rc1", "_Release", strings.Repeat("a", 128)} {
		if !imageTagRe.MatchString(tag) {
			t.Errorf("valid tag %q rejected", tag)
		}
	}
}

func TestVerifyLatestBackupCoordinatesWithPublisher(t *testing.T) {
	dir := t.TempDir()
	lockBase := filepath.Join(dir, backupLockName)
	if _, err := VerifyLatestBackup(dir, io.Discard); err == nil {
		t.Fatal("unexpected snapshot")
	}
	if _, err := os.Lstat(lockBase + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verifier created lock: %v", err)
	}
	lock, err := AcquireLock(lockBase)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lock != nil {
			lock.Release()
		}
	}()
	path := filepath.Join(dir, DefaultBackupName(time.Now()))
	db, err := store.Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var snapshot bytes.Buffer
	if _, err := db.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, snapshot.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockBase+".lock", 0o400); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		close(started)
		var warnings bytes.Buffer
		got, err := VerifyLatestBackup(dir, &warnings)
		if err == nil && (got != path || warnings.Len() != 0) {
			err = fmt.Errorf("path=%q warnings=%s", got, &warnings)
		}
		result <- err
	}()
	<-started
	select {
	case err := <-result:
		t.Fatalf("verification passed an active publisher: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	digest := sha256.Sum256(snapshot.Bytes())
	if err := os.WriteFile(path+".sha256", []byte(hex.EncodeToString(digest[:])), 0o600); err != nil {
		t.Fatal(err)
	}
	lock.Release()
	lock = nil
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("verification still waiting")
	}
	if info, err := os.Stat(lockBase + ".lock"); err != nil || info.Mode().Perm() != 0o400 {
		t.Fatalf("modified lock permissions: %v", err)
	}
}

func TestVerifyLatestBackupRejectsSymlinkLock(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, backupLockName+".lock")); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyLatestBackup(dir, io.Discard); !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("symlink: %v", err)
	}
}

func TestInitReplacesZeroPlaceholdersOnly(t *testing.T) {
	dir := t.TempDir()
	example, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	zero := strings.Repeat("0", 64)
	data := strings.Replace(string(example), "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN=\n", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN="+zero+"\n", 1)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	opts := InitOptions{WorkDir: dir, GatewayImage: "example.test/subweb@sha256:" + strings.Repeat("a", 64), ShortLinksEnabled: true, TurnstileDisabled: true, ManagedEnabled: true}
	init := func() map[string]string {
		t.Helper()
		res, err := RunInit(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		settings, err := ParseEnvFile(res.EnvFile)
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}
	first, second := init(), init()
	for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"} {
		v, err := hex.DecodeString(first[key])
		if err != nil || len(v) != 32 || first[key] == zero || second[key] != first[key] {
			t.Errorf("%s was not generated once and preserved", key)
		}
	}
	if first["IP_HASH_SECRET"] == first["MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"] {
		t.Error("generated values must be independent")
	}
}

func round30InitOptions(dir string) InitOptions {
	return InitOptions{
		WorkDir: dir, GatewayImage: "example.com/subweb@sha256:" + strings.Repeat("a", 64),
		AppDomain: "app.example.com", APIDomain: "api.example.com",
		APIURL: "https://api.example.com:8443", Port: 24123,
		ShortLinksEnabled: true, ShortDomain: "short.example.com", ShortLinkTTLSeconds: 3600,
		TrustedProxyCIDR: "192.0.2.1/32", ManagedEnabled: true, ManagedSnapshotsEnabled: true,
		TurnstileSiteKey: "fixture-site", TurnstileSecretKey: "fixture-secret", Stdout: io.Discard,
	}
}

func TestInteractiveInitKeepsExistingDefaults(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		short, turnstile, managed bool
		prompts                   int
	}{
		{"all", true, true, true, 8}, {"no verification", true, false, true, 7}, {"no short links", false, false, false, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			opts := round30InitOptions(dir)
			opts.ShortLinksEnabled, opts.TurnstileDisabled, opts.ManagedEnabled = tc.short, !tc.turnstile, tc.managed
			first, err := RunInit(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			before, err := ParseEnvFile(first.EnvFile)
			if err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			again := InitOptions{WorkDir: dir, Interactive: true, PreserveAPIURL: true, PreserveShortLinks: true, PreserveManaged: true, PreserveSnapshots: true, PreserveTurnstile: true, PreserveCustomBackend: true,
				Stdout: &output, Stdin: strings.NewReader(strings.Repeat("\n", tc.prompts) + "yes\n")}
			_, err = RunInit(t.Context(), again)
			if err != nil {
				t.Errorf("reinit: %v", err)
			}
			for _, key := range []string{"APP_DOMAIN", "API_DOMAIN", "TRUSTED_PROXY_CIDR", "SHORT_DOMAIN", "TURNSTILE_SITE_KEY"} {
				if (key == "SHORT_DOMAIN" && !tc.short) || (key == "TURNSTILE_SITE_KEY" && !tc.turnstile) {
					continue
				}
				if !strings.Contains(output.String(), "["+before[key]+"]") {
					t.Errorf("missing %s default", key)
				}
			}
			for _, key := range []string{"TURNSTILE_SECRET_KEY", "IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"} {
				if before[key] != "" && strings.Contains(output.String(), before[key]) {
					t.Errorf("printed %s", key)
				}
			}
			after, err := ParseEnvFile(first.EnvFile)
			if err != nil {
				t.Fatal(err)
			}
			for key, value := range before {
				if after[key] != value {
					t.Errorf("changed %s", key)
				}
			}
		})
	}
}

func TestInitNormalizesDomainsAndExistingTTL(t *testing.T) {
	dir := t.TempDir()
	opts := round30InitOptions(dir)
	opts.AppDomain = " APP.Example.COM "
	opts.APIDomain = " API.Example.COM "
	opts.ShortDomain = " SHORT.Example.COM "
	opts.APIURL = ""
	first, err := RunInit(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	env, err := ParseEnvFile(first.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"APP_DOMAIN": "app.example.com", "API_DOMAIN": "api.example.com", "API_URL": "https://api.example.com", "SHORT_DOMAIN": "short.example.com"} {
		if env[k] != want {
			t.Errorf("unexpected %s", k)
		}
	}
	env["SHORT_LINK_TTL_SECONDS"] = " 3600 "
	raw, err := RenderEnv(env)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(first.EnvFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	opts = round30InitOptions(dir)
	opts.ShortLinkTTLSeconds = 0
	if _, err = RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	updated, err := ParseEnvFile(first.EnvFile)
	if err != nil || updated["SHORT_LINK_TTL_SECONDS"] != "3600" {
		t.Errorf("failed to normalize TTL: %v", err)
	}
}

type initInputFunc func([]byte) (int, error)

func (f initInputFunc) Read(data []byte) (int, error) { return f(data) }

func TestInteractiveInitDetectsConcurrentChange(t *testing.T) {
	dir := t.TempDir()
	initial := round30InitOptions(dir)
	initial.ShortLinksEnabled = false
	first, err := RunInit(t.Context(), initial)
	if err != nil {
		t.Fatal(err)
	}
	written := false
	input := initInputFunc(func(data []byte) (int, error) {
		if written {
			return 0, io.EOF
		}
		written = true
		lock, err := AcquireLock(first.EnvFile)
		if err != nil {
			t.Fatalf("prompt held lock: %v", err)
		}
		defer lock.Release()
		if err := os.WriteFile(first.EnvFile, []byte("OTHER_SETTING=concurrent\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return copy(data, "app.example.com\napi.example.com\nno\nno\n\nyes\n"), nil
	})
	_, err = RunInit(t.Context(), InitOptions{WorkDir: dir, GatewayImage: initial.GatewayImage, Interactive: true, Stdin: input, Stdout: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("expected changed file error, got %v", err)
	}
	raw, err := os.ReadFile(first.EnvFile)
	if err != nil || string(raw) != "OTHER_SETTING=concurrent\n" {
		t.Errorf("concurrent write lost: %v", err)
	}
}

func TestInteractiveInitRejectsSymlink(t *testing.T) {
	for _, when := range []string{"before prompt", "during prompt"} {
		t.Run(when, func(t *testing.T) {
			dir := t.TempDir()
			first, err := RunInit(t.Context(), round30InitOptions(dir))
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(first.EnvFile)
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, "saved.env")
			replace := func() {
				t.Helper()
				if err := os.Rename(first.EnvFile, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, first.EnvFile); err != nil {
					t.Fatal(err)
				}
			}
			if when == "before prompt" {
				replace()
			}
			var output bytes.Buffer
			input := initInputFunc(func(data []byte) (int, error) {
				if when == "before prompt" {
					t.Fatal("prompted with a symlink")
				}
				replace()
				return copy(data, strings.Repeat("\n", 8)+"yes\n"), nil
			})
			_, err = RunInit(t.Context(), InitOptions{WorkDir: dir, Interactive: true, Stdin: input, Stdout: &output})
			if err == nil || !strings.Contains(err.Error(), "regular non-symlink file") {
				t.Fatalf("expected symlink error, got %v", err)
			}
			if when == "before prompt" && output.Len() != 0 {
				t.Error("displayed defaults from symlink")
			}
			if link, err := os.Readlink(first.EnvFile); err != nil || link != target {
				t.Error("replaced symlink")
			}
			if after, err := os.ReadFile(target); err != nil || !bytes.Equal(before, after) {
				t.Error("modified symlink target")
			}
		})
	}
}

func TestInteractiveInitDefaultsWithoutCLI(t *testing.T) {
	dir := t.TempDir()
	opts := round30InitOptions(dir)
	opts.TurnstileDisabled = true
	if _, err := RunInit(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	again := InitOptions{WorkDir: dir, Interactive: true, Stdin: strings.NewReader(strings.Repeat("\n", 7) + "yes\n"), Stdout: io.Discard}
	res, err := RunInit(t.Context(), again)
	if err != nil {
		t.Fatal(err)
	}
	env, err := ParseEnvFile(res.EnvFile)
	if err != nil || env["SHORT_LINKS_ENABLED"] != "true" || env["TURNSTILE_ENABLED"] != "false" || env["MANAGED_SUBSCRIPTIONS_ENABLED"] != "true" {
		t.Errorf("lost saved prompts: %v", err)
	}
}

func TestInitRejectsExplicitZeroPortAndEmptyShortDomain(t *testing.T) {
	opts := round30InitOptions(t.TempDir())
	first, err := RunInit(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(first.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key                string
		portSet, domainSet bool
	}{
		{"SUBWEB_PORT", true, false}, {"SHORT_DOMAIN", false, true},
	} {
		again := InitOptions{WorkDir: opts.WorkDir, PortSet: tc.portSet, ShortDomainSet: tc.domainSet, PreserveShortLinks: true, PreserveTurnstile: true}
		if _, err := RunInit(t.Context(), again); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("expected %s validation: %v", tc.key, err)
		}
		after, err := os.ReadFile(first.EnvFile)
		if err != nil || !bytes.Equal(before, after) {
			t.Errorf("invalid %s changed .env: %v", tc.key, err)
		}
	}
}

func TestInteractiveInitHonorsExplicitDefaults(t *testing.T) {
	dir := t.TempDir()
	if _, err := RunInit(t.Context(), round30InitOptions(dir)); err != nil {
		t.Fatal(err)
	}
	opts := InitOptions{WorkDir: dir, Interactive: true, AppDomain: " New.Example.Com ", AppDomainSet: true,
		APIDomain: "API.EXAMPLE.COM ", APIDomainSet: true, PreserveAPIURL: true, ShortLinksSet: true, ManagedSet: true,
		TrustedProxyCIDRSet: true, Stdout: io.Discard, Stdin: strings.NewReader("\n\n\n\n\nyes\n")}
	res, err := RunInit(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	values, err := ParseEnvFile(res.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	if values["APP_DOMAIN"] != "new.example.com" || values["API_DOMAIN"] != "api.example.com" || values["API_URL"] != "https://api.example.com:8443" ||
		values["SHORT_LINKS_ENABLED"] != "false" || values["MANAGED_SUBSCRIPTIONS_ENABLED"] == "true" || values["TRUSTED_PROXY_CIDR"] != "" {
		t.Error("an explicit interactive default was overridden")
	}
}
