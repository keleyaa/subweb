// Package app wires configuration, store, engine and HTTP server into a runnable process.
package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/keleyaa/subweb/internal/config"
	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/httpapi"
	"github.com/keleyaa/subweb/internal/netguard"
	"github.com/keleyaa/subweb/internal/store"
)

const backupTrailerMagic = "SWBKv1\x00\x00"

const backupLocator = ".subweb-backup-socket"
const backupSocketDirPrefix = "subweb-bk-"

// ErrDatabaseInstalledNotDurable indicates the snapshot replaced the database,
// but the parent directory could not be synced to durable storage.
var ErrDatabaseInstalledNotDurable = errors.New("database installed but directory sync failed")

func adminSocketPath(dataDir string) (string, error) {
	path, err := os.Readlink(filepath.Join(dataDir, backupLocator))
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(path)
	if path != filepath.Join("/tmp", filepath.Base(parent), "db.sock") || filepath.Dir(parent) != "/tmp" || !strings.HasPrefix(filepath.Base(parent), backupSocketDirPrefix) || filepath.Base(path) != "db.sock" || len(path) > 103 {
		return "", errors.New("invalid live backup socket locator")
	}
	return path, nil
}

// startDiscoverableBackup creates a short Unix socket path in a private directory.
// The database path lock is held by db for the endpoint's entire lifetime.
func startDiscoverableBackup(dataDir string, db *store.DB) (func(), error) {
	dir, err := os.MkdirTemp("/tmp", backupSocketDirPrefix)
	if err != nil {
		return nil, err
	}
	socket := filepath.Join(dir, "db.sock")
	listener, err := startAdminBackupSocket(socket, db)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	locator := filepath.Join(dataDir, backupLocator)
	if info, err := os.Lstat(locator); err == nil && info.Mode()&os.ModeSymlink != 0 {
		// The path lock excludes a live publisher. Replace even a malformed
		// locator, but only clean up a validated socket in its private directory.
		oldSocket, oldErr := adminSocketPath(dataDir)
		if err := os.Remove(locator); err != nil {
			_ = listener.Close()
			_ = os.Remove(dir)
			return nil, err
		}
		if oldErr == nil && validateAdminSocketDir(filepath.Dir(oldSocket)) == nil {
			if info, err := os.Lstat(oldSocket); err == nil && info.Mode()&os.ModeSocket != 0 {
				_ = os.Remove(oldSocket)
			}
			_ = os.Remove(filepath.Dir(oldSocket))
		}
	}
	if err := os.Symlink(socket, locator); err != nil {
		_ = listener.Close()
		_ = os.Remove(dir)
		return nil, err
	}
	return sync.OnceFunc(func() {
		_ = os.Remove(locator)
		_ = listener.Close()
		_ = os.Remove(dir)
	}), nil
}

// DBPath returns the bbolt database location under dataDir.
func DBPath(dataDir string) string { return filepath.Join(dataDir, "subweb.db") }

func newLogger(level string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}

// Serve runs the HTTP server until SIGINT/SIGTERM. static may be nil.
func Serve(static fs.FS) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return ServeContext(ctx, static)
}

// ServeContext stops accepting work when ctx is canceled, including during startup.
func ServeContext(ctx context.Context, static fs.FS) error {
	if ctx.Err() != nil {
		return nil
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("configuration error: %w", err)
	}
	log := newLogger(cfg.LogLevel)

	var db *store.DB
	var closeBackup func()
	if cfg.NeedsPersistentStore() {
		if ctx.Err() != nil {
			return nil
		}
		if db, err = store.OpenWithOptions(DBPath(cfg.DataDir), store.OpenOptions{
			AllowEmptyDatabase: cfg.AllowEmptyDatabase, Logger: log,
			ShortLinkMaxActive: cfg.ShortLinkMaxActive,
		}); err != nil {
			return err
		}
		defer db.Close()
		if ctx.Err() != nil {
			return nil
		}
		var lnErr error
		if closeBackup, lnErr = startDiscoverableBackup(cfg.DataDir, db); lnErr == nil {
			defer closeBackup()
		} else {
			log.Warn("admin hot-backup socket unavailable", "err", lnErr)
		}
	}
	fetchOptions := netguard.Options{
		DNSTimeout: cfg.ConversionDNSTimeout, ConnectTimeout: cfg.ConversionConnectTimeout,
		RequestTimeout: cfg.ConversionRequestTimeout, MaxResponse: cfg.ConversionMaxResponseBytes, MaxRedirects: 3,
	}
	ruleFetchOptions := fetchOptions
	ruleFetchOptions.MaxResponse = min(fetchOptions.MaxResponse, ruleset.MaxRuleListBytes)
	rules := ruleset.NewWithFetchTimeout(netguard.NewFetcher(ruleFetchOptions), cfg.RulesetCacheMaxEntries, cfg.RulesetCacheMaxBytes,
		cfg.RulesetCacheTTL, cfg.ConversionRequestTimeout)
	fetchOptions.MaxResponse = min(fetchOptions.MaxResponse, parser.MaxSubscriptionSize)
	subscriptions := netguard.NewFetcher(fetchOptions)
	srv := httpapi.New(httpapi.Deps{Config: cfg, Engine: engine.NewWithTimeout(subscriptions, rules, conversionTimeout(cfg)), Store: db, Static: static, Logger: log})

	hs := newHTTPServer(cfg, srv)
	requestCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	hs.BaseContext = func(net.Listener) context.Context { return requestCtx }
	defer hs.Close()
	if ctx.Err() != nil {
		return nil
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("listen on %s: %w", cfg.ListenAddr, err)
	}
	if ctx.Err() != nil {
		_ = ln.Close()
		return nil
	}
	errCh := make(chan error, 1)
	go func() { errCh <- hs.Serve(ln) }()
	log.Info("subweb listening", "addr", ln.Addr().String(), "store", db != nil)
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	if closeBackup != nil {
		// Drain the backup and HTTP server concurrently. The deferred OnceFunc
		// joins this call before the database is closed.
		go closeBackup()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), conversionTimeout(cfg)+20*time.Second)
	defer cancel()
	if err := hs.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		cancelRequests()
		return err
	}
	// Serve may still be starting when cancellation wins the select.
	if err := <-errCh; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func conversionTimeout(cfg config.Config) time.Duration {
	return max(engine.DefaultConversionTimeout, cfg.ConversionRequestTimeout+5*time.Second)
}

func newHTTPServer(cfg config.Config, handler http.Handler) *http.Server {
	// net/http counts the request line against this limit along with the headers.
	const headerBudget = 16 << 10
	return &http.Server{
		Addr: cfg.ListenAddr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: conversionTimeout(cfg) + 15*time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: headerBudget + int(cfg.ConversionMaxRequestBytes),
	}
}

func validateAdminSocketDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 {
		return errors.New("admin socket directory must be a mode-0700 directory")
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return errors.New("admin socket directory UID mismatch")
	}
	return nil
}

func startAdminBackupSocket(sockPath string, db *store.DB) (net.Listener, error) {
	return serveAdminBackupSocket(sockPath, db.BackupTo)
}

// The accept loop holds one reference until it can no longer start a backup.
type backupListener struct {
	net.Listener
	workers     sync.WaitGroup
	mu          sync.Mutex
	connections map[net.Conn]struct{}
	closing     bool
}

func (l *backupListener) Close() error {
	err := l.Listener.Close()
	l.mu.Lock()
	l.closing = true
	// Give an in-progress snapshot a short grace period to finish its trailer.
	// Closing the connection then wakes blocked socket writes during shutdown.
	timers := make([]*time.Timer, 0, len(l.connections))
	for c := range l.connections {
		timers = append(timers, time.AfterFunc(5*time.Second, func() { _ = c.Close() }))
	}
	l.mu.Unlock()
	l.workers.Wait()
	for _, timer := range timers {
		timer.Stop()
	}
	return err
}

func serveAdminBackupSocket(sockPath string, backup func(io.Writer) (int64, error)) (net.Listener, error) {
	dir := filepath.Dir(sockPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := validateAdminSocketDir(dir); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(sockPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("admin socket path is not a socket")
		}
		if err := os.Remove(sockPath); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	listener := &backupListener{Listener: ln, connections: make(map[net.Conn]struct{})}
	listener.workers.Go(func() {
		active := make(chan net.Conn, 1)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			select {
			case active <- conn:
			default:
				_ = conn.Close()
				continue
			}
			listener.mu.Lock()
			if listener.closing {
				listener.mu.Unlock()
				<-active
				_ = conn.Close()
				return
			}
			listener.connections[conn] = struct{}{}
			listener.mu.Unlock()
			listener.workers.Go(func() {
				defer func() { listener.mu.Lock(); delete(listener.connections, conn); listener.mu.Unlock() }()
				defer func() { <-active }()
				defer conn.Close()
				const timeout = 10 * time.Minute
				// Bound a blocked writer even while Close waits for the trailer.
				timer := time.AfterFunc(timeout, func() { _ = conn.Close() })
				defer timer.Stop()
				progress := &idleConn{Conn: conn, idle: 30 * time.Second, end: time.Now().Add(timeout)}
				hash := sha256.New()
				if _, err := backup(io.MultiWriter(progress, hash)); err != nil {
					return
				}
				_, _ = progress.Write(append([]byte(backupTrailerMagic), hash.Sum(nil)...))
			})
		}
	})
	return listener, nil
}

// DumpDB streams a consistent bbolt snapshot to w. When a live server owns the DB
// in the same container, it streams lock-free over AdminSocketPath; otherwise it opens DBPath directly.
func DumpDB(dataDir string, w io.Writer) error {
	return DumpDBContext(context.Background(), dataDir, w)
}
func DumpDBContext(ctx context.Context, dataDir string, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w = contextWriter{ctx, w}
	sockPath, err := adminSocketPath(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return store.BackupExisting(DBPath(dataDir), w)
	}
	if err != nil {
		return fmt.Errorf("live database backup locator: %w", err)
	}
	conn, err := dialAdminBackup(sockPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			return store.BackupExisting(DBPath(dataDir), w)
		}
		return fmt.Errorf("live database backup socket: %w", err)
	}
	defer conn.Close()
	end := time.Now().Add(10 * time.Minute)
	timer := time.AfterFunc(time.Until(end), func() { _ = conn.Close() })
	defer timer.Stop()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	err = readLiveBackup(&idleConn{Conn: conn, idle: 30 * time.Second, end: end}, w)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func dialAdminBackup(sockPath string) (net.Conn, error) {
	if err := validateAdminSocketDir(filepath.Dir(sockPath)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(sockPath)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 {
		return nil, errors.New("admin backup endpoint must be a mode-0600 Unix socket")
	}
	return net.DialTimeout("unix", sockPath, 2*time.Second)
}

// readLiveBackup withholds the final trailer while streaming the snapshot. A
// successful trailer proves that the server completed the bbolt transaction.
func readLiveBackup(r io.Reader, w io.Writer) error {
	const trailerSize = len(backupTrailerMagic) + sha256.Size
	hash := sha256.New()
	dst := io.MultiWriter(w, hash)
	tail := make([]byte, 0, trailerSize+32*1024)
	buf := make([]byte, 32*1024)
	var written int64
	for {
		n, err := r.Read(buf)
		tail = append(tail, buf[:n]...)
		if len(tail) > trailerSize {
			count := len(tail) - trailerSize
			m, writeErr := dst.Write(tail[:count])
			written += int64(m)
			if writeErr != nil {
				return writeErr
			}
			if m != count {
				return io.ErrShortWrite
			}
			copy(tail, tail[count:])
			tail = tail[:trailerSize]
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return err
			}
			break
		}
	}
	if written == 0 || len(tail) != trailerSize || string(tail[:len(backupTrailerMagic)]) != backupTrailerMagic || !bytes.Equal(tail[len(backupTrailerMagic):], hash.Sum(nil)) {
		return errors.New("incomplete or invalid snapshot from live server socket")
	}
	return nil
}

// WriteDB validates a bbolt snapshot from r and atomically installs it at DBPath(dataDir).
func WriteDB(dataDir string, r io.Reader) error {
	return InstallDB(DBPath(dataDir), r)
}

// InstallDB installs a verified snapshot. Stop all database users before calling it.
func InstallDB(dbPath string, r io.Reader) error {
	return InstallDBContext(context.Background(), dbPath, r)
}

func InstallDBContext(ctx context.Context, dbPath string, r io.Reader) error {
	return installDBContext(ctx, dbPath, r, syncDatabaseDirectory)
}
func installDB(dbPath string, r io.Reader, syncDir func(string) error) error {
	return installDBContext(context.Background(), dbPath, r, syncDir)
}
func installDBContext(ctx context.Context, dbPath string, r io.Reader, syncDir func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r = contextReader{ctx, r}
	dataDir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dataDir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("database directory must be a non-symlink directory")
	}
	ownerInfo := info
	pathLock, err := store.LockDatabasePath(dbPath, 0)
	if err != nil {
		return err
	}
	defer pathLock.Close()
	dbInfo, err := os.Lstat(dbPath)
	switch {
	case err == nil:
		if !dbInfo.Mode().IsRegular() {
			return errors.New("database destination must be a regular non-symlink file")
		}
		ownerInfo = dbInfo
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if err := preserveFileOwnership(pathLock, ownerInfo); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, ".restore-subweb-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	defer tmp.Close()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := io.Copy(tmp, r); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := store.VerifySnapshotStructure(tmpName); err != nil {
		return err
	}
	if dbInfo != nil {
		f, err := openRestoreDestination(dbPath, dbInfo)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return fmt.Errorf("database is in use, stop all database writers before restoring: %w", err)
		}
		defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	} else if _, err := os.Lstat(dbPath); err == nil {
		return errors.New("database destination appeared during restore")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := preserveFileOwnership(tmp, ownerInfo); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dbPath); err != nil {
		return err
	}
	if err := syncDir(dataDir); err != nil {
		return errors.Join(ErrDatabaseInstalledNotDurable, err)
	}
	return nil
}

func openRestoreDestination(path string, expected os.FileInfo) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(expected, opened) {
		_ = file.Close()
		return nil, errors.New("database destination changed while opening")
	}
	return file, nil
}

func syncDatabaseDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Healthcheck probes the local server (used by the container HEALTHCHECK; distroless has no curl).
func Healthcheck() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		return err
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	c := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, probe := range []struct{ path, body string }{{"/healthz", "ok\n"}, {"/readyz", "ready\n"}} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+probe.path, nil)
		if err != nil {
			return err
		}
		req.Host = cfg.AppDomain
		resp, err := c.Do(req)
		if err != nil {
			return err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(len(probe.body)+1)))
		resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("read %s: %w", probe.path, readErr)
		}
		if resp.StatusCode != http.StatusOK || string(body) != probe.body {
			return fmt.Errorf("%s did not return the expected Subweb response (HTTP %d)", probe.path, resp.StatusCode)
		}
	}
	return nil
}

func preserveFileOwnership(file *os.File, owner os.FileInfo) error {
	want, ok := owner.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	current, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("cannot determine current file ownership")
	}
	return preserveOwnership(int(current.Uid), int(current.Gid), int(want.Uid), int(want.Gid), file.Chown)
}

func preserveOwnership(currentUID, currentGID, uid, gid int, chown func(int, int) error) error {
	if currentUID == uid && currentGID == gid {
		return nil
	}
	err := chown(uid, gid)
	for _, allowed := range []error{syscall.EPERM, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.EINVAL} {
		if errors.Is(err, allowed) {
			return nil
		}
	}
	return err
}
