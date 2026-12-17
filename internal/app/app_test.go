package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/config"
	"github.com/keleyaa/subweb/internal/httpapi"
	"github.com/keleyaa/subweb/internal/store"
)

func TestServeReportsBindFailureBeforeLoggingReady(t *testing.T) {
	if os.Getenv("SUBWEB_TEST_BIND_FAILURE") == "1" {
		if err := Serve(nil); err == nil {
			t.Fatal("expected bind failure")
		}
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestServeReportsBindFailureBeforeLoggingReady$")
	cmd.Env = append(os.Environ(),
		"SUBWEB_TEST_BIND_FAILURE=1",
		"LISTEN_ADDR="+ln.Addr().String(),
		"APP_DOMAIN=app.example.com",
		"API_DOMAIN=api.example.com",
		"API_URL=",
		"SHORT_LINKS_ENABLED=false",
		"MANAGED_SUBSCRIPTIONS_ENABLED=false",
		"IP_HASH_SECRET=",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child test failed: %v, %s", err, output)
	}
	if bytes.Contains(output, []byte("subweb listening")) {
		t.Fatalf("service reported listening although the port was occupied: %s", output)
	}
}

func TestUpstreamTimeoutFitsWithinConversionAndTransportDeadlines(t *testing.T) {
	for _, tc := range []struct {
		upstream, total, write time.Duration
	}{{12 * time.Second, 30 * time.Second, 45 * time.Second}, {60 * time.Second, 65 * time.Second, 80 * time.Second}} {
		cfg := config.Config{ConversionRequestTimeout: tc.upstream}
		if got := conversionTimeout(cfg); got != tc.total {
			t.Errorf("upstream %s got conversion deadline %s, want %s", tc.upstream, got, tc.total)
		}
		if got := newHTTPServer(cfg, nil).WriteTimeout; got != tc.write {
			t.Errorf("upstream %s got write deadline %s, want %s", tc.upstream, got, tc.write)
		}
	}
}

func TestConversionQueryLimitSurvivesHTTPTransport(t *testing.T) {
	const queryLimit = 64 << 10
	cfg := config.Config{APIDomain: "api.example.com", ConversionMaxRequestBytes: queryLimit}
	handler := httpapi.New(httpapi.Deps{Config: cfg})
	srv := httptest.NewUnstartedServer(handler)
	srv.Config = newHTTPServer(cfg, handler)
	srv.Start()
	defer srv.Close()
	for _, tc := range []struct {
		length int
		status int
		code   string
	}{
		{queryLimit, http.StatusBadRequest, "invalid_target"},
		{queryLimit + 1, http.StatusRequestURITooLong, "request_too_large"},
	} {
		const prefix = "target=invalid&pad="
		query := prefix + strings.Repeat("x", tc.length-len(prefix))
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/sub?"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = cfg.APIDomain
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != tc.status || !bytes.Contains(body, []byte(tc.code)) {
			t.Fatalf("query size %d returned %d %q (%v); want %d %q", tc.length, resp.StatusCode, body, err, tc.status, tc.code)
		}
	}
}

func TestLiveAdminSocketDumpAndWriteDBRoundTrip(t *testing.T) {
	srcDir := t.TempDir()
	db, err := store.Open(DBPath(srcDir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.CreateShortLink("https://api.example.com/sub?target=clash&url=x", "live01", time.Hour); err != nil {
		t.Fatal(err)
	}

	// Keep sun_path short (<104 bytes on macOS/BSD) inside /tmp.
	sockDir, err := os.MkdirTemp("/tmp", "swtest-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })

	sockPath := filepath.Join(sockDir, "admin.sock")
	ln, err := startAdminBackupSocket(sockPath, db)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	conn, err := net.DialTimeout("unix", sockPath, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if err := readLiveBackup(conn, &snapshot); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	_ = conn.Close()

	dstDir := t.TempDir()
	if err := WriteDB(dstDir, &snapshot); err != nil {
		t.Fatalf("WriteDB failed: %v", err)
	}

	restored, err := store.Open(DBPath(dstDir))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()

	link, err := restored.ResolveShortLink("live01")
	if err != nil || link.Code != "live01" {
		t.Fatalf("restored link missing: %v %+v", err, link)
	}
}

func TestAdminBackupPublishesUniqueDiscoverableSocket(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var previous string
	for range 2 {
		closeBackup, err := startDiscoverableBackup(dir, db)
		if err != nil {
			t.Fatal(err)
		}
		socket, err := adminSocketPath(dir)
		if err != nil || socket == previous || len(socket) > 103 {
			t.Fatalf("unique socket was not discoverable: %q, %v", socket, err)
		}
		if err := DumpDB(dir, io.Discard); err != nil {
			t.Fatal(err)
		}
		closeBackup()
		if _, err := os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("socket still accessible after shutdown: %v", err)
		}
		previous = socket
	}
}

func TestDumpDBSelectsTheRequestedDatabase(t *testing.T) {
	dirs := []string{t.TempDir(), t.TempDir()}
	for i, dir := range dirs {
		db, err := store.Open(DBPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		code := []string{"first01", "second01"}[i]
		if _, err := db.CreateShortLink("https://example.com/"+code, code, time.Hour); err != nil {
			t.Fatal(err)
		}
		closeBackup, err := startDiscoverableBackup(dir, db)
		if err != nil {
			t.Fatal(err)
		}
		defer closeBackup()
	}
	var snapshot bytes.Buffer
	if err := DumpDB(dirs[1], &snapshot); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := WriteDB(dst, &snapshot); err != nil {
		t.Fatal(err)
	}
	result, err := store.Open(DBPath(dst))
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	if _, err := result.ResolveShortLink("second01"); err != nil {
		t.Fatalf("second database link missing: %v", err)
	}
	if _, err := result.ResolveShortLink("first01"); err == nil {
		t.Fatal("snapshot contains link from another database")
	}
}

func TestAdminBackupSocketLimitsConcurrentSnapshots(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "subweb-admin-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "backup.sock")
	started := make(chan struct{})
	release := make(chan struct{})
	ln, err := serveAdminBackupSocket(socket, func(w io.Writer) (int64, error) {
		close(started)
		<-release
		n, err := w.Write([]byte("fixture"))
		return int64(n), err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	defer close(release)
	first, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("backup did not start")
	}
	second, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := second.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var data [1]byte
	if n, err := second.Read(data[:]); n != 0 || err != io.EOF {
		t.Fatalf("second backup not rejected: %d, %v", n, err)
	}
}

func TestDumpDBReportsInvalidLiveSocket(t *testing.T) {
	dataDir := t.TempDir()
	db, err := store.Open(DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	socketDir, err := os.MkdirTemp("/tmp", backupSocketDirPrefix)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	socket := filepath.Join(socketDir, "db.sock")
	if err := os.Symlink(socket, filepath.Join(dataDir, backupLocator)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(socket)
	if err := DumpDB(dataDir, io.Discard); err == nil || !strings.Contains(err.Error(), "Unix socket") {
		t.Fatalf("expected invalid live socket error, got %v", err)
	}
}

func TestBackupClientRequiresPrivateSocketPermissions(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "admin")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A restrictive umask would otherwise make this negative fixture private.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "backup.sock")
	if _, err := dialAdminBackup(socket); err == nil || !strings.Contains(err.Error(), "mode-0700") {
		t.Fatalf("expected a private directory requirement, got %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dialAdminBackup(socket); err == nil || !strings.Contains(err.Error(), "Unix socket") {
		t.Fatalf("expected a socket type requirement, got %v", err)
	}
}

func TestRestoreReportsInstalledButUnsynced(t *testing.T) {
	source := t.TempDir()
	db, err := store.Open(DBPath(source))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateShortLink("https://example.com", "testcode", time.Hour); err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if _, err := db.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dest := DBPath(t.TempDir())
	err = installDB(dest, &snapshot, func(string) error { return errors.New("sync failure") })
	if !errors.Is(err, ErrDatabaseInstalledNotDurable) {
		t.Fatalf("expected installed state, got %v", err)
	}
	restored, err := store.Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err := restored.ResolveShortLink("testcode"); err != nil {
		t.Fatal(err)
	}
}

func TestWriteDBRefusesAnOpenDatabase(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.CreateShortLink("https://example.com/source", "source01", time.Hour); err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if _, err := db.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}
	if err := WriteDB(dir, &snapshot); err == nil {
		t.Fatal("restore into a live database succeeded")
	}
	if _, err := db.ResolveShortLink("source01"); err != nil {
		t.Fatalf("existing database was changed: %v", err)
	}
}

// An install and a concurrent startup must share a lock even when no database
// file exists yet or when installation replaces the database inode.
func TestInstallHoldsPathLockUntilSnapshotIsInstalled(t *testing.T) {
	src, err := store.Open(DBPath(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if _, err := src.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	started := make(chan struct{})
	proceed := make(chan struct{})
	finished := make(chan error, 1)
	reader := &pausedReader{source: bytes.NewReader(snapshot.Bytes()), started: started, proceed: proceed}
	go func() { finished <- WriteDB(dir, reader) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("restore did not start")
	}
	lock, err := store.LockDatabasePath(DBPath(dir), 0)
	if err == nil {
		_ = lock.Close()
		close(proceed)
		t.Fatal("startup could acquire the database lock during restore")
	}
	type openResult struct {
		db  *store.DB
		err error
	}
	opened := make(chan openResult, 1)
	go func() {
		db, err := store.Open(DBPath(dir))
		opened <- openResult{db, err}
	}()
	select {
	case result := <-opened:
		if result.db != nil {
			_ = result.db.Close()
		}
		close(proceed)
		t.Fatalf("startup returned while restore was in progress: %v", result.err)
	case <-time.After(150 * time.Millisecond):
	}
	close(proceed)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	var db *store.DB
	select {
	case result := <-opened:
		if result.err != nil {
			t.Fatalf("could not open restored database: %v", result.err)
		}
		db = result.db
	case <-time.After(4 * time.Second):
		t.Fatal("startup remained blocked after restore")
	}
	defer db.Close()
	if _, err := store.LockDatabasePath(DBPath(dir), 0); err == nil {
		t.Fatal("restore could acquire the database lock while open")
	}
}

type pausedReader struct {
	source      io.Reader
	started     chan struct{}
	proceed     chan struct{}
	startedRead bool
}

func (r *pausedReader) Read(p []byte) (int, error) {
	if !r.startedRead {
		r.startedRead = true
		close(r.started)
		<-r.proceed
	}
	return r.source.Read(p)
}

func TestFailedRestoreReleasesPathLock(t *testing.T) {
	dir := t.TempDir()
	if err := WriteDB(dir, strings.NewReader("invalid snapshot")); err == nil {
		t.Fatal("invalid snapshot accepted")
	}
	db, err := store.Open(DBPath(dir))
	if err != nil {
		t.Fatalf("failed restore retained the database lock: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	lock, err := store.LockDatabasePath(DBPath(dir), 0)
	if err != nil {
		t.Fatalf("closed database retained the lock: %v", err)
	}
	_ = lock.Close()
}

func TestDumpDBDoesNotCreateMissingDatabase(t *testing.T) {
	dir := t.TempDir()
	if err := DumpDB(dir, io.Discard); err == nil {
		t.Fatal("missing database was accepted")
	}
	if _, err := os.Stat(DBPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("database was created during backup: %v", err)
	}
}

func TestHealthcheckUsesConfiguredListenAddress(t *testing.T) {
	for _, network := range []string{"tcp4", "tcp6"} {
		t.Run(network, func(t *testing.T) {
			address := "127.0.0.1:0"
			if network == "tcp6" {
				address = "[::1]:0"
			}
			ln, err := net.Listen(network, address)
			if err != nil {
				t.Skipf("%s unavailable: %v", network, err)
			}
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Host != "app.example.com" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch r.URL.Path {
				case "/healthz":
					io.WriteString(w, "ok\n")
				case "/readyz":
					io.WriteString(w, "ready\n")
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})}
			go srv.Serve(ln)
			t.Cleanup(func() { _ = srv.Close() })
			t.Setenv("LISTEN_ADDR", ln.Addr().String())
			t.Setenv("APP_DOMAIN", "app.example.com")
			t.Setenv("API_DOMAIN", "api.example.com")
			t.Setenv("SHORT_LINKS_ENABLED", "false")
			if err := Healthcheck(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestHealthcheckSharesDeadlineAcrossProbes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(1700 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		if r.URL.Path == "/healthz" {
			_, _ = io.WriteString(w, "ok\n")
		} else {
			_, _ = io.WriteString(w, "ready\n")
		}
	}))
	defer srv.Close()
	t.Setenv("LISTEN_ADDR", strings.TrimPrefix(srv.URL, "http://"))
	t.Setenv("APP_DOMAIN", "app.example.com")
	t.Setenv("API_DOMAIN", "api.example.com")
	t.Setenv("SHORT_LINKS_ENABLED", "false")
	if err := Healthcheck(); err == nil {
		t.Fatal("healthcheck accepted probes whose combined duration exceeded the timeout")
	}
}

func TestHealthcheckRequiresDirectHealthyAndReadyResponses(t *testing.T) {
	for _, failure := range []string{"unready", "unexpected response", "redirect"} {
		t.Run(failure, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/healthz" {
					io.WriteString(w, "ok\n")
					return
				}
				switch failure {
				case "unready":
					w.WriteHeader(http.StatusServiceUnavailable)
				case "unexpected response":
					io.WriteString(w, "other service")
				case "redirect":
					http.Redirect(w, r, "/healthz", http.StatusFound)
				}
			}))
			defer srv.Close()
			t.Setenv("LISTEN_ADDR", strings.TrimPrefix(srv.URL, "http://"))
			t.Setenv("APP_DOMAIN", "app.example.com")
			t.Setenv("API_DOMAIN", "api.example.com")
			t.Setenv("SHORT_LINKS_ENABLED", "false")
			if err := Healthcheck(); err == nil {
				t.Fatal("unhealthy service passed the container healthcheck")
			}
		})
	}
}

func TestReadLiveBackupRejectsIncompleteStream(t *testing.T) {
	var output bytes.Buffer
	if err := readLiveBackup(bytes.NewReader(bytes.Repeat([]byte("x"), 100)), &output); err == nil {
		t.Fatal("incomplete live backup was accepted")
	}
}

func TestReadLiveBackupRejectsCorruptedStream(t *testing.T) {
	payload := []byte("snapshot contents")
	digest := sha256.Sum256(payload)
	stream := append(append(append([]byte(nil), payload...), []byte(backupTrailerMagic)...), digest[:]...)
	stream[0] ^= 1
	if err := readLiveBackup(bytes.NewReader(stream), io.Discard); err == nil {
		t.Fatal("corrupted live backup was accepted")
	}
}

func TestRestoreDestinationRequiresTheExpectedFileIdentity(t *testing.T) {
	dir := t.TempDir()
	expectedPath := filepath.Join(dir, "original")
	otherPath := filepath.Join(dir, "other")
	for _, path := range []string{expectedPath, otherPath} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	expected, err := os.Lstat(expectedPath)
	if err != nil {
		t.Fatal(err)
	}
	file, err := openRestoreDestination(otherPath, expected)
	if err == nil {
		file.Close()
		t.Fatal("restore accepted a file with a different identity")
	}
	file, err = openRestoreDestination(expectedPath, expected)
	if err != nil {
		t.Fatalf("restore rejected the expected regular file: %v", err)
	}
	file.Close()
}

func TestDumpDBFallsBackAfterSocketOwnerExits(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	socketDir, err := os.MkdirTemp("/tmp", backupSocketDirPrefix)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	socket := filepath.Join(socketDir, "db.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(socket, filepath.Join(dir, backupLocator)); err != nil {
		t.Fatal(err)
	}
	if _, err := dialAdminBackup(socket); !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("expected a refused socket: %v", err)
	}
	var body bytes.Buffer
	if err := DumpDB(dir, &body); err != nil || body.Len() == 0 {
		t.Fatalf("offline snapshot: %d bytes, %v", body.Len(), err)
	}
}

func TestDiscoverableBackupReplacesOnlyStaleSymlink(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	locator := filepath.Join(dir, backupLocator)
	invalid := filepath.Join(dir, "missing.sock")
	if err := os.Symlink(invalid, locator); err != nil {
		t.Fatal(err)
	}
	stop, err := startDiscoverableBackup(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := DumpDB(dir, io.Discard); err != nil {
		t.Fatalf("new socket: %v", err)
	}
	stop()
	if err := os.WriteFile(locator, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cleanup, err := startDiscoverableBackup(dir, db); err == nil {
		cleanup()
		t.Fatal("replaced a regular file")
	}
	if data, err := os.ReadFile(locator); err != nil || string(data) != "keep" {
		t.Fatalf("locator changed: %v", err)
	}
}

func TestBackupCloseWaitsForSnapshotTrailer(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "subweb-backup-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "db.sock")
	started, release := make(chan struct{}), make(chan struct{})
	ln, err := serveAdminBackupSocket(socket, func(w io.Writer) (int64, error) {
		n, err := io.WriteString(w, "first")
		close(started)
		<-release
		if err != nil {
			return int64(n), err
		}
		m, err := io.WriteString(w, "second")
		return int64(n + m), err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	c, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("backup did not start")
	}
	done := make(chan error, 1)
	go func() { done <- ln.Close() }()
	select {
	case <-done:
		t.Fatal("close returned before the snapshot finished")
	case <-time.After(60 * time.Millisecond):
	}
	resume()
	var body bytes.Buffer
	if err := readLiveBackup(c, &body); err != nil || body.String() != "firstsecond" {
		t.Fatalf("incomplete snapshot or trailer: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("backup did not drain")
	}
}

func TestServeContextCancellation(t *testing.T) {
	dir := t.TempDir()
	for k, v := range map[string]string{
		"DATA_DIR": dir, "SHORT_LINKS_ENABLED": "false", "IP_HASH_SECRET": "",
		"APP_DOMAIN": "app.example.test", "API_DOMAIN": "api.example.test", "API_URL": "",
		"MANAGED_SUBSCRIPTIONS_ENABLED": "true", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN": strings.Repeat("ab", 32),
	} {
		t.Setenv(k, v)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	t.Setenv("LISTEN_ADDR", addr)
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if err := ServeContext(stopped, nil); err != nil {
		t.Errorf("already canceled: %v", err)
	}
	if _, err := os.Stat(DBPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Error("canceled startup touched storage")
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ServeContext(ctx, nil) }()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(4 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatalf("startup ended early: %v", err)
		case <-timeout:
			t.Fatal("startup did not finish")
		case <-tick.C:
		}
		if c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			c.Close()
			break
		}
	}
	socket, err := adminSocketPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not finish")
	}
	for _, name := range []string{socket, filepath.Dir(socket), filepath.Join(dir, backupLocator)} {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("backup resource not released: %v", err)
		}
	}
	ln, err = net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	lock, err := store.LockDatabasePath(DBPath(dir), 0)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
}
