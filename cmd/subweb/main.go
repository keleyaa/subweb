package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/keleyaa/subweb/internal/app"
	"github.com/keleyaa/subweb/internal/config"
	"github.com/keleyaa/subweb/internal/ctl"
	"github.com/keleyaa/subweb/internal/store"
	"github.com/keleyaa/subweb/internal/webui"
)

var buildVersion = "dev"

const usage = `subweb %s

Usage: subweb [command]
  serve (default)   run the server
  init              create or update .env (interactive or flags)
  up | down | status | logs | verify | doctor
  upgrade           --version vX.Y.Z | --image repo@sha256:... | --images-env file
  backup            [--output /abs/path/file.db] [--retention N] [--target container|local] [--data-dir dir]
                    default: ./backups/subweb-data-YYYYMMDDTHHMMSSZ.db (UTC)
                    only timestamped names are eligible for verification and retention
                    use restore --input for custom names
  verify-backup     [--dir ./backups]
  restore           --input snapshot.db [--target container|local] [--data-dir dir]
  migrate-redis     --redis-addr 127.0.0.1:6379|rediss://host:6379 [--redis-password-file file] [--strict]
                    or --tsv file [--tsv-expiry-unit auto|seconds|milliseconds]
                    [--target container|local] [--data-dir dir]
  healthcheck | version
`

func main() {
	cmd, args := parseCommand(os.Args[1:])
	if err := run(cmd, args); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func parseCommand(args []string) (string, []string) {
	if len(args) == 0 {
		return "serve", nil
	}
	cmd := args[0]
	switch cmd {
	case "--healthcheck":
		cmd = "healthcheck"
	case "--version":
		cmd = "version"
	case "-h", "--help":
		cmd = "help"
	}
	return cmd, args[1:]
}

const maintenanceSignalGrace = 500 * time.Millisecond

// Maintenance commands have time to begin cleanup after the first signal.
// A later interrupt can still terminate the CLI if cleanup becomes stuck.
func maintenanceSignals(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	signals := make(chan os.Signal, 2)
	done := make(chan struct{})
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-done:
			return
		case <-signals:
		}
		first := time.Now()
		cancel()
		go fmt.Fprintln(os.Stderr, "操作已中断，正在清理或回滚。再次按 Ctrl+C 可强制退出。")
		for {
			select {
			case <-done:
				return
			case sig := <-signals:
				if time.Since(first) >= maintenanceSignalGrace {
					os.Exit(128 + int(sig.(syscall.Signal)))
				}
			}
		}
	}()
	return ctx, sync.OnceFunc(func() {
		signal.Stop(signals)
		close(done)
		cancel()
	})
}

func commandContext(cmd string) (context.Context, context.CancelFunc) {
	ctx := context.Background()
	switch cmd {
	case "upgrade", "backup", "restore", "migrate-redis":
		return maintenanceSignals(ctx)
	case "serve", "up", "down", "status", "logs", "verify", "doctor", "verify-backup", "__dump-db", "__write-db", "__import-legacy-links":
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		// After the first cancellation, subsequent signals use the system
		// disposition so a stalled command can be interrupted.
		unregister := context.AfterFunc(ctx, stop)
		return ctx, func() {
			unregister()
			stop()
		}
	default:
		return ctx, func() {}
	}
}

func run(cmd string, args []string) error {
	switch cmd {
	case "serve", "healthcheck", "version", "down", "status", "verify", "doctor":
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			fmt.Printf(usage, buildVersion)
			return nil
		}
		if cmd == "serve" && len(args) != 0 {
			return errors.New("serve does not accept arguments; use environment variables to configure it")
		}
		fallthrough
	case "help", "-h", "--help", "__dump-db", "__write-db", "__import-legacy-links":
		if len(args) != 0 {
			return fmt.Errorf("%s does not accept arguments", cmd)
		}
	}
	ctx, stop := commandContext(cmd)
	defer stop()
	wd, _ := os.Getwd()
	rt := &ctl.Runtime{WorkDir: wd}
	switch cmd {
	case "serve":
		static, err := webui.FS()
		if err := verifyFrontend(static, err, buildVersion); err != nil {
			return err
		}
		return app.ServeContext(ctx, static)
	case "healthcheck":
		return app.Healthcheck()
	case "version":
		fmt.Printf("subweb %s\n", buildVersion)
		return nil
	case "help", "-h", "--help":
		fmt.Printf(usage, buildVersion)
		return nil
	case "init":
		fs := flag.NewFlagSet("init", flag.ContinueOnError)
		o := ctl.InitOptions{WorkDir: wd, PreserveAPIURL: true, PreserveCustomBackend: true, PreserveShortLinks: true,
			PreserveTurnstile: true, PreserveManaged: true, PreserveSnapshots: true}
		fs.StringVar(&o.AppDomain, "app-domain", "", "frontend domain (required on first init, omit to keep existing)")
		fs.StringVar(&o.APIDomain, "api-domain", "", "conversion API domain (required on first init, omit to keep existing)")
		fs.StringVar(&o.APIURL, "api-url", "", "public conversion API URL (omit to preserve when the API domain is unchanged)")
		fs.StringVar(&o.ShortDomain, "short-domain", "", "short-link domain")
		fs.BoolVar(&o.ShortLinksEnabled, "short-links", false, "enable short links")
		turnstileOn := fs.Bool("turnstile", true, "enable Cloudflare Turnstile on short-link creation")
		fs.StringVar(&o.TurnstileSiteKey, "turnstile-site-key", "", "")
		fs.BoolVar(&o.TurnstileSecretKeyStdin, "turnstile-secret-stdin", false, "read secret from stdin")
		fs.BoolVar(&o.ManagedEnabled, "managed", false, "enable hosted subscriptions")
		fs.BoolVar(&o.ManagedSnapshotsEnabled, "managed-snapshots", false, "")
		fs.StringVar(&o.TrustedProxyCIDR, "trusted-proxy-cidr", "", "single trusted reverse-proxy address /32 or /128 (omit to detect the Compose gateway on first init or preserve the existing value; empty disables forwarding)")
		fs.BoolVar(&o.CustomBackendEnabled, "custom-backend", true, "allow custom conversion backends (omit to preserve existing value)")
		fs.StringVar(&o.GatewayImage, "image", "", "immutable image repo@sha256:...")
		fs.StringVar(&o.Version, "version", "", "release tag to resolve")
		fs.IntVar(&o.Port, "port", 0, "host port for the loopback mapping (omit to keep existing)")
		fs.BoolVar(&o.RotateSecrets, "rotate-secrets", false, "")
		fs.BoolVar(&o.Interactive, "interactive", false, "")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "port":
				o.PortSet = true
			case "short-domain":
				o.ShortDomainSet = true
			case "app-domain":
				o.AppDomainSet = true
			case "api-domain":
				o.APIDomainSet = true
			case "api-url":
				o.PreserveAPIURL = false
			case "trusted-proxy-cidr":
				o.TrustedProxyCIDRSet = true
			case "custom-backend":
				o.PreserveCustomBackend = false
			case "short-links":
				o.ShortLinksSet = true
				o.PreserveShortLinks = false
			case "turnstile":
				o.TurnstileSet = true
			case "managed":
				o.ManagedSet = true
				o.PreserveManaged = false
			case "managed-snapshots":
				o.PreserveSnapshots = false
			}
		})
		o.TurnstileDisabled = !*turnstileOn
		res, err := ctl.RunInit(ctx, o)
		if err != nil {
			return err
		}
		fmt.Printf("wrote %s (image %s)\n", res.EnvFile, res.Image)
		if res.ManagedToken != "" {
			fmt.Println("managed admin token stored in .env (MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN)")
		}
		return nil
	case "up":
		fs := flag.NewFlagSet("up", flag.ContinueOnError)
		noPull := fs.Bool("no-pull", false, "")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return rt.Up(ctx, *noPull)
	case "down":
		return rt.Down(ctx)
	case "status":
		return rt.Status(ctx)
	case "logs":
		return rt.Logs(ctx, args)
	case "verify":
		return rt.Verify(ctx)
	case "doctor":
		return rt.Doctor(ctx)
	case "upgrade":
		var o ctl.UpgradeOptions
		if err := parseFlags(upgradeFlags(&o), args); err != nil {
			return err
		}
		return rt.Upgrade(ctx, o)
	case "__dump-db":
		return app.DumpDBContext(ctx, envOr("DATA_DIR", config.DefaultDataDir), os.Stdout)
	case "__write-db":
		return app.InstallDBContext(ctx, app.DBPath(envOr("DATA_DIR", config.DefaultDataDir)), cancellableInput(ctx, os.Stdin))
	case "__import-legacy-links":
		entries, err := readMigrationEntriesWithLimitsContext(ctx, cancellableInput(ctx, os.Stdin), store.MigrationMaxInputBytes, store.MigrationMaxEntries)
		if err != nil {
			return err
		}
		return importLegacyLinksContext(ctx, envOr("DATA_DIR", config.DefaultDataDir), entries)
	case "backup":
		fs := flag.NewFlagSet("backup", flag.ContinueOnError)
		out := fs.String("output", "", "absolute snapshot path (default ./backups/subweb-data-YYYYMMDDTHHMMSSZ.db in UTC). Custom names outside this pattern require restore --input and skip automatic verification and retention")
		ret := fs.Int("retention", 14, "number of complete automatic backups to retain (0 disables retention)")
		data := fs.String("data-dir", "", "local bbolt directory (incompatible with --target container)")
		target := fs.String("target", "", "backup source: container or local (default: infer from current directory)")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if *ret < 0 {
			return errors.New("--retention must be non-negative")
		}
		if *out == "" {
			*out = filepath.Join(wd, "backups", ctl.DefaultBackupName(time.Now()))
		}
		mode, dir, err := resolveBackupLocation("backup", wd, *target, *data)
		if err != nil {
			return err
		}
		if mode == "container" {
			if err := rt.BackupContainer(ctx, *out, *ret, 10240); err != nil {
				return err
			}
		} else {
			if err := ctl.BackupLocalDirContext(ctx, dir, *out, *ret, 10240); err != nil {
				return err
			}
		}
		fmt.Println("backup written:", *out)
		return nil
	case "verify-backup":
		fs := flag.NewFlagSet("verify-backup", flag.ContinueOnError)
		dir := fs.String("dir", filepath.Join(wd, "backups"), "backup directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		latest, err := ctl.VerifyLatestBackupContext(ctx, *dir, os.Stderr)
		if err != nil {
			return err
		}
		fmt.Println("backup verified:", latest)
		return nil
	case "restore":
		fs := flag.NewFlagSet("restore", flag.ContinueOnError)
		in := fs.String("input", "", "snapshot file")
		data := fs.String("data-dir", "", "local bbolt directory (incompatible with --target container)")
		target := fs.String("target", "", "restore destination: container or local (default: infer from current directory)")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if *in == "" {
			return fmt.Errorf("--input is required")
		}
		mode, dir, err := resolveBackupLocation("restore", wd, *target, *data)
		if err != nil {
			return err
		}
		if mode == "container" {
			return rt.RestoreContainer(ctx, *in)
		}
		return ctl.RestoreLocalDBContext(ctx, *in, app.DBPath(dir))
	case "migrate-redis":
		fs := flag.NewFlagSet("migrate-redis", flag.ContinueOnError)
		addr := fs.String("redis-addr", "", "")
		passwordFile := fs.String("redis-password-file", "", "read the Redis password from an owner-only regular file (defaults to REDIS_PASSWORD)")
		strict := fs.Bool("strict", false, "reject Redis keys outside the short-link namespace")
		tsv := fs.String("tsv", "", "")
		expiryUnit := fs.String("tsv-expiry-unit", "auto", "unit of the TSV expiry column: auto, seconds, or milliseconds")
		data := fs.String("data-dir", "", "local bbolt directory (incompatible with --target container)")
		target := fs.String("target", "", "migration destination: container or local (default: infer from current directory)")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if (*tsv == "") == (*addr == "") {
			return fmt.Errorf("provide exactly one of --redis-addr or --tsv")
		}
		if *tsv == "" && *expiryUnit != "auto" {
			return errors.New("--tsv-expiry-unit requires --tsv")
		}
		if *strict && *addr == "" {
			return errors.New("--strict requires --redis-addr")
		}
		if *passwordFile != "" && *addr == "" {
			return errors.New("--redis-password-file requires --redis-addr")
		}
		mode, dir, err := resolveBackupLocation("migration", wd, *target, *data)
		if err != nil {
			return err
		}
		var entries []store.LegacyLinkEntry
		var skipped int
		switch {
		case *tsv != "":
			f, e := os.Open(*tsv)
			if e != nil {
				return e
			}
			defer f.Close()
			entries, err = store.ParseLegacyTSVWithExpiryUnit(f, *expiryUnit)
		default:
			password, readErr := readRedisPassword(*passwordFile)
			if readErr != nil {
				return readErr
			}
			entries, skipped, err = store.ScanLiveRedisShortLinks(ctx, *addr, password, 10*time.Second, *strict)
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if skipped > 0 {
			fmt.Fprintf(os.Stderr, "Redis scan skipped %d non-short-link keys\n", skipped)
		}
		if mode == "container" {
			return rt.MigrateContainer(ctx, entries)
		}
		return importLegacyLinksContext(ctx, dir, entries)
	}
	fmt.Fprintf(os.Stderr, usage, buildVersion)
	return fmt.Errorf("unknown command %q", cmd)
}

func upgradeFlags(o *ctl.UpgradeOptions) *flag.FlagSet {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	fs.StringVar(&o.Version, "version", "", "release tag to resolve to an immutable GHCR digest")
	fs.StringVar(&o.Image, "image", "", "immutable image reference (repo@sha256:...)")
	fs.StringVar(&o.ImagesEnvFile, "images-env", "", "file containing the immutable SUBWEB_IMAGE reference")
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%s does not accept positional arguments", fs.Name())
	}
	return nil
}

func verifyFrontend(static fs.FS, embedErr error, version string) error {
	if embedErr == nil {
		_, embedErr = fs.Stat(static, "index.html")
	}
	if embedErr == nil {
		return nil
	}
	if version == "dev" {
		fmt.Fprintln(os.Stderr, "embedded frontend unavailable; run npm run build to serve the Studio UI")
		return nil
	}
	return fmt.Errorf("embedded frontend unavailable: %w; run npm run build or use a complete release artifact", embedErr)
}

func readRedisPassword(path string) (string, error) {
	if path == "" {
		return os.Getenv("REDIS_PASSWORD"), nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("Redis password file must be a regular non-symlink file with owner-only permissions (0600)")
	}
	// Check the opened file too. A replacement must never redirect or block the read.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0077 != 0 {
		return "", errors.New("Redis password file changed while opening it")
	}
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return "", err
	}
	if len(data) > 65536 {
		return "", errors.New("Redis password file exceeds 64 KiB")
	}
	password := strings.TrimSuffix(string(data), "\r\n")
	if len(password) == len(data) {
		password = strings.TrimSuffix(password, "\n")
	}
	return password, nil
}

func readMigrationEntries(r io.Reader) ([]store.LegacyLinkEntry, error) {
	return readMigrationEntriesWithLimits(r, store.MigrationMaxInputBytes, store.MigrationMaxEntries)
}

func readMigrationEntriesWithLimits(r io.Reader, maxBytes int64, maxEntries int) ([]store.LegacyLinkEntry, error) {
	return readMigrationEntriesWithLimitsContext(context.Background(), r, maxBytes, maxEntries)
}
func readMigrationEntriesWithLimitsContext(ctx context.Context, r io.Reader, maxBytes int64, maxEntries int) (entries []store.LegacyLinkEntry, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if closer, ok := r.(io.Closer); ok {
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { defer close(done); closer.Close() })
		defer func() {
			if !stop() {
				<-done
			}
		}()
	}
	defer func() {
		if ctx.Err() != nil {
			entries = nil
			err = ctx.Err()
		}
	}()
	limited := &io.LimitedReader{R: migrationContextReader{ctx, r}, N: maxBytes + 1}
	decoder := jsontext.NewDecoder(limited)
	start, err := decoder.ReadToken()
	if err != nil || start.Kind() != '[' {
		return nil, errors.New("migration input must be a JSON array")
	}
	for decoder.PeekKind() != ']' {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(entries) >= maxEntries {
			return nil, errors.New("migration input exceeds the supported record count")
		}
		var entry store.LegacyLinkEntry
		if err := json.UnmarshalDecode(decoder, &entry, json.RejectUnknownMembers(true), json.MatchCaseInsensitiveNames(true)); err != nil {
			return nil, fmt.Errorf("read migration input: %w", err)
		}
		entries = append(entries, entry)
	}
	if _, err := decoder.ReadToken(); err != nil {
		return nil, fmt.Errorf("read migration input: %w", err)
	}
	if _, err := decoder.ReadToken(); err != io.EOF || limited.N == 0 {
		return nil, errors.New("migration input exceeds the byte limit or has trailing content")
	}
	return entries, nil
}

func importLegacyLinks(dir string, entries []store.LegacyLinkEntry) error {
	return importLegacyLinksContext(context.Background(), dir, entries)
}
func importLegacyLinksContext(ctx context.Context, dir string, entries []store.LegacyLinkEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	allowEmpty, err := config.ParseAllowEmptyDatabase(os.Getenv("SUBWEB_ALLOW_EMPTY_DB"))
	if err != nil {
		return err
	}
	db, err := store.OpenWithOptions(app.DBPath(dir), store.OpenOptions{AllowEmptyDatabase: allowEmpty})
	if err != nil {
		return err
	}
	defer db.Close()
	n, err := db.ImportLegacyLinksContext(ctx, entries)
	if err != nil {
		return err
	}
	fmt.Printf("migrated %d/%d short links (includes existing matches, omits expired entries)\n", n, len(entries))
	return nil
}

func envOr(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func hasComposeStack(wd string) bool {
	if _, err := os.Stat(filepath.Join(wd, "compose.yaml")); err != nil {
		return false
	}
	if _, err := os.Stat(filepath.Join(wd, ".env")); err != nil {
		return false
	}
	return true
}

func resolveBackupLocation(command, wd, target, dataDir string) (string, string, error) {
	mode, err := backupTarget(wd, target, dataDir)
	if err != nil {
		return "", "", err
	}
	if mode == "container" {
		fmt.Fprintln(os.Stderr, command+" target: container")
		return mode, "", nil
	}
	dir := dataDir
	envDir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dir == "" {
		dir = config.DefaultDataDir
		if envDir != "" {
			dir = envDir
		}
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	path := app.DBPath(dir)
	if target == "" && dataDir == "" && (envDir == "" || filepath.Clean(envDir) == config.DefaultDataDir) {
		return "", "", fmt.Errorf("%s could not locate a Compose stack; pass --target local to use %s, or specify --data-dir", command, path)
	}
	fmt.Fprintf(os.Stderr, "%s target: local (%s)\n", command, path)
	return mode, dir, nil
}

func backupTarget(wd, explicit, dataDir string) (string, error) {
	switch explicit {
	case "":
		if dataDir == "" && hasComposeStack(wd) {
			return "container", nil
		}
		return "local", nil
	case "container":
		if dataDir != "" {
			return "", errors.New("--data-dir cannot be combined with --target container")
		}
		return explicit, nil
	case "local":
		return explicit, nil
	default:
		return "", errors.New("--target must be container or local")
	}
}

type migrationContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r migrationContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// cancellableInput is used only by process-lifetime CLI input commands. A
// blocking read from fd 0 may outlive cancellation until this process exits.
// The worker owns its buffers and never shares mutable bytes with the reader.
func cancellableInput(ctx context.Context, r io.Reader) io.Reader {
	return &cancelInput{ctx: ctx, r: r}
}

type inputChunk struct {
	data []byte
	err  error
}
type cancelInput struct {
	ctx     context.Context
	r       io.Reader
	once    sync.Once
	chunks  chan inputChunk
	pending []byte
	err     error
}

func (r *cancelInput) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	r.once.Do(func() {
		r.chunks = make(chan inputChunk)
		go func() {
			for {
				buf := make([]byte, 32<<10)
				n, err := r.r.Read(buf)
				select {
				case r.chunks <- inputChunk{buf[:n], err}:
				case <-r.ctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		}()
	})
	for len(r.pending) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		select {
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		case c := <-r.chunks:
			r.pending, r.err = c.data, c.err
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
