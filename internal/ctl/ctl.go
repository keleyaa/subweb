// Package ctl implements zero-toolchain operational subcommands for the unified
// single-container Subweb deployment (init, up, down, status, logs, upgrade,
// backup, restore, migrate-redis, doctor, verify).
package ctl

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/compose-spec/compose-go/v2/dotenv"

	"github.com/keleyaa/subweb/internal/app"
	"github.com/keleyaa/subweb/internal/config"
	"github.com/keleyaa/subweb/internal/store"
)

const imageRepositoryPattern = `(?:[a-z0-9][a-z0-9.-]*:[0-9]+/)?[a-z0-9][a-z0-9._/-]*`

var immutableImageRe = regexp.MustCompile(`^` + imageRepositoryPattern + `@sha256:[0-9a-f]{64}$`)
var imageTagRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
var tagDigestNormalizeRe = regexp.MustCompile(`^(` + imageRepositoryPattern + `):[A-Za-z0-9._-]+(@sha256:[0-9a-f]{64})$`)

var errPlaceholderImage = errors.New("SUBWEB_IMAGE contains a placeholder digest (pass --image, --version, or deploy/images.env)")

// NormalizeImmutableImage normalizes repo:tag@sha256:hex -> repo@sha256:hex and rejects mutable tags.
func NormalizeImmutableImage(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if m := tagDigestNormalizeRe.FindStringSubmatch(ref); len(m) == 3 {
		ref = m[1] + m[2]
	}
	if !immutableImageRe.MatchString(ref) {
		return "", fmt.Errorf("image %q must be an immutable repository@sha256:<64-hex> reference", ref)
	}
	if strings.HasSuffix(ref, "@sha256:"+strings.Repeat("0", 64)) {
		return "", errPlaceholderImage
	}
	return ref, nil
}

// CommandSpec describes a subprocess invocation.
type CommandSpec struct {
	Dir    string
	Name   string
	Args   []string
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

type Runner interface {
	Run(ctx context.Context, spec CommandSpec) error
}

type ExecRunner struct{}

func terminalOutput(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	var group int32
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGPGRP, uintptr(unsafe.Pointer(&group)))
	return err == 0
}

func (ExecRunner) Run(ctx context.Context, spec CommandSpec) error {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if terminalOutput(spec.Stdout) || terminalOutput(spec.Stderr) {
			err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		return cmd.Process.Signal(os.Interrupt)
	}
	cmd.WaitDelay = 10 * time.Second
	cmd.Dir = spec.Dir
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	cmd.Stdin = spec.Stdin
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	err := cmd.Run()
	if ctx.Err() != nil && cmd.Process != nil {
		// The child group was created by this runner. Kill remaining plugins after
		// WaitDelay or graceful exit, including children holding inherited pipes.
		if cleanup := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); cleanup != nil && !errors.Is(cleanup, syscall.ESRCH) {
			return errors.Join(err, cleanup)
		}
	}
	return err
}

var blockedEnvPrefixes = []string{
	"COMPOSE_", "SUBWEB_", "LISTEN_ADDR", "APP_DOMAIN", "APP_ORIGIN", "API_DOMAIN", "API_URL",
	"SHORT_", "TURNSTILE_", "IP_HASH_SECRET", "TRUSTED_PROXY_CIDR",
	"CUSTOM_BACKEND_ENABLED", "MANAGED_SUBSCRIPTIONS_", "CONVERSION_",
	"DATA_DIR", "LOG_LEVEL",
}

func sanitizedEnv(extra ...string) []string {
	raw := os.Environ()
	out := make([]string, 0, len(raw)+len(extra))
	for _, e := range raw {
		name, _, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		blocked := false
		for _, p := range blockedEnvPrefixes {
			if name == p || strings.HasPrefix(name, p) {
				blocked = true
				break
			}
		}
		if !blocked {
			out = append(out, e)
		}
	}
	return append(out, extra...)
}

// ParseEnvFile parses the Compose environment file using the same shell
// environment passed to Compose by the runtime.
func ParseEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseEnv(data)
}

func parseEnv(data []byte) (map[string]string, error) {
	// Reject unexpectedly long lines instead of rewriting an unreadable file.
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	environ := make(map[string]string)
	for _, entry := range sanitizedEnv() {
		key, value, _ := strings.Cut(entry, "=")
		environ[key] = value
	}
	values, err := dotenv.ParseWithLookup(bytes.NewReader(data), func(key string) (string, bool) {
		value, ok := environ[key]
		return value, ok
	})
	if err != nil {
		// Compose parser errors can include the contents of an unterminated secret.
		return nil, errors.New("invalid Compose environment file syntax or interpolation")
	}
	// Compose takes shell variables ahead of values from --env-file.
	for key := range values {
		if value, ok := environ[key]; ok {
			values[key] = value
		}
	}
	return values, nil
}

// RenderEnv serializes literal values in Compose environment file syntax.
func RenderEnv(m map[string]string) ([]byte, error) {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if k == "" || strings.ContainsAny(k, "=\r\n\x00") || strings.ContainsAny(v, "\r\n\x00") {
			return nil, fmt.Errorf("invalid control character in env %q", k)
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var buf bytes.Buffer
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`)
	for _, k := range keys {
		fmt.Fprintf(&buf, "%s=\"%s\"\n", k, escape.Replace(m[k]))
	}
	return buf.Bytes(), nil
}

// WriteFileAtomic writes content atomically via a same-directory temp file + fsync + rename.
func WriteFileAtomic(path string, content []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-subweb-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if err := syncDirectory(dir); err != nil {
		return fmt.Errorf("file installed but directory sync failed: %w", err)
	}
	return nil
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// RequireSecureEnvFile ensures path is a regular non-symlink file with mode 0600.
func RequireSecureEnvFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular non-symlink file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s permissions are %04o; must be 0600 (chmod 0600 %s)", path, info.Mode().Perm(), path)
	}
	return nil
}

type FileLock struct {
	f *os.File
}

func AcquireLock(path string) (*FileLock, error) {
	lockPath := path + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, err
	}
	return lockFile(lockPath, syscall.LOCK_EX|syscall.LOCK_NB)
}

func lockFile(lockPath string, operation int) (*FileLock, error) {
	// A verifier can read archived backups without creating or modifying a lock.
	flags := syscall.O_RDONLY | syscall.O_NONBLOCK
	if operation&syscall.LOCK_EX != 0 {
		flags = syscall.O_CREAT | syscall.O_RDWR
	}
	fd, err := syscall.Open(lockPath, flags|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), lockPath)
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, errors.New("lock file must be a regular file")
	}
	if operation&syscall.LOCK_EX != 0 {
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	if err := syscall.Flock(int(f.Fd()), operation); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("acquire lock %s: %w", lockPath, err)
	}
	return &FileLock{f: f}, nil
}

func (l *FileLock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	_ = l.f.Close()
}

// InitOptions configures `subweb init`.
type InitOptions struct {
	Runner                  Runner
	WorkDir                 string
	EnvFile                 string
	ImagesEnvFile           string
	AppDomain               string
	AppDomainSet            bool
	APIDomain               string
	APIDomainSet            bool
	APIURL                  string
	PreserveAPIURL          bool
	Port                    int
	PortSet                 bool
	TrustedProxyCIDR        string
	TrustedProxyCIDRSet     bool
	CustomBackendEnabled    bool
	PreserveCustomBackend   bool
	ShortLinksEnabled       bool
	ShortLinksSet           bool
	PreserveShortLinks      bool
	ShortDomain             string
	ShortDomainSet          bool
	ShortLinkTTLSeconds     int
	TurnstileDisabled       bool
	TurnstileSet            bool // An explicit preference applies even while short links are disabled.
	PreserveTurnstile       bool
	TurnstileSiteKey        string
	TurnstileSecretKey      string
	TurnstileSecretKeyStdin bool
	ManagedEnabled          bool
	ManagedSet              bool
	PreserveManaged         bool
	ManagedSnapshotsEnabled bool
	PreserveSnapshots       bool
	GatewayImage            string
	Version                 string
	RotateSecrets           bool
	Interactive             bool
	Stdin                   io.Reader
	Stdout                  io.Writer
	Stderr                  io.Writer
}

type InitResult struct {
	EnvFile      string
	Image        string
	ManagedToken string
}

// A nil snapshot means the file did not exist. Compare the original bytes
// after prompting so even a concurrent change to comments is detected.
func readInitEnv(file string) ([]byte, error) {
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat existing .env: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("existing .env must be a regular non-symlink file")
	}
	// Use the checked file for both the unlocked preview and the locked reread.
	source, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open existing .env: %w", err)
	}
	defer source.Close()
	opened, err := source.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat open .env: %w", err)
	}
	if !os.SameFile(info, opened) {
		return nil, errors.New(".env changed while opening it")
	}
	data, err := io.ReadAll(source)
	if err != nil {
		return nil, fmt.Errorf("read existing .env: %w", err)
	}
	return data, nil
}

func (opts *InitOptions) fillDefaults(ctx context.Context, existing map[string]string) error {
	if !opts.AppDomainSet && opts.AppDomain == "" {
		opts.AppDomain = existing["APP_DOMAIN"]
	}
	if !opts.APIDomainSet && opts.APIDomain == "" {
		opts.APIDomain = existing["API_DOMAIN"]
	}
	if !opts.ShortDomainSet && opts.ShortDomain == "" {
		opts.ShortDomain = existing["SHORT_DOMAIN"]
	}
	if err := opts.setProxyDefault(ctx, existing); err != nil {
		return err
	}
	shortDefault := true
	if opts.Interactive {
		// The CLI marks explicit false options. A direct caller may omit
		// the preservation flags and still expects the saved prompt defaults.
		opts.PreserveShortLinks = !opts.ShortLinksSet && !opts.ShortLinksEnabled
		opts.PreserveManaged = !opts.ManagedSet && !opts.ManagedEnabled
		opts.PreserveTurnstile = !opts.TurnstileDisabled
		if opts.TurnstileSiteKey == "" {
			opts.TurnstileSiteKey = existing["TURNSTILE_SITE_KEY"]
		}
	} else if len(existing) == 0 {
		return nil
	} else {
		// Preserve explicit flags in a preseeded .env, but use the legacy
		// short-link default only for an already configured application.
		_, imageErr := NormalizeImmutableImage(existing["SUBWEB_IMAGE"])
		shortDefault = imageErr == nil || strings.TrimSpace(existing["APP_DOMAIN"]) != "" ||
			strings.TrimSpace(existing["API_DOMAIN"]) != "" || strings.TrimSpace(existing["SHORT_LINKS_ENABLED"]) != ""
	}
	for _, setting := range []struct {
		preserve bool
		key      string
		target   *bool
		fallback bool
	}{
		{opts.PreserveShortLinks, "SHORT_LINKS_ENABLED", &opts.ShortLinksEnabled, shortDefault},
		{opts.PreserveManaged, "MANAGED_SUBSCRIPTIONS_ENABLED", &opts.ManagedEnabled, false},
	} {
		if setting.preserve {
			value, err := config.ParseBool(strings.TrimSpace(existing[setting.key]), setting.fallback, setting.key)
			if err != nil {
				return fmt.Errorf("invalid existing %s", setting.key)
			}
			*setting.target = value
		}
	}
	if opts.PreserveTurnstile && !opts.TurnstileSet {
		enabled, err := config.ParseBool(strings.TrimSpace(existing["TURNSTILE_ENABLED"]), true, "TURNSTILE_ENABLED")
		if err != nil {
			return errors.New("invalid existing TURNSTILE_ENABLED")
		}
		opts.TurnstileDisabled = !enabled
	}
	return nil
}

// RunInit generates or updates a mode-0600 .env file for the single-container stack.
func RunInit(ctx context.Context, opts InitOptions) (InitResult, error) {
	// Capture caller intent before interactive defaults fill in an existing site key.
	turnstileRequested := opts.TurnstileSet || opts.TurnstileSiteKey != "" ||
		opts.TurnstileSecretKey != "" || opts.TurnstileSecretKeyStdin
	if opts.WorkDir == "" {
		wd, _ := os.Getwd()
		opts.WorkDir = wd
	}
	if opts.EnvFile == "" {
		opts.EnvFile = filepath.Join(opts.WorkDir, ".env")
	}
	if opts.Stdin == nil {
		opts.Stdin = os.Stdin
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}

	var preview []byte
	if opts.Interactive {
		var err error
		preview, err = readInitEnv(opts.EnvFile)
		if err != nil {
			return InitResult{}, err
		}
		var defaults map[string]string
		if preview != nil {
			defaults, err = parseEnv(preview)
			if err != nil {
				return InitResult{}, fmt.Errorf("read existing .env: %w", err)
			}
		}
		if err := opts.fillDefaults(ctx, defaults); err != nil {
			return InitResult{}, err
		}
		if err := promptInteractive(&opts, defaults); err != nil {
			return InitResult{}, err
		}
	}

	lock, err := AcquireLock(opts.EnvFile)
	if err != nil {
		return InitResult{}, err
	}
	defer lock.Release()

	data, err := readInitEnv(opts.EnvFile)
	if err != nil {
		return InitResult{}, err
	}
	reinitializing := data != nil
	if opts.Interactive && (reinitializing != (preview != nil) || !bytes.Equal(preview, data)) {
		return InitResult{}, errors.New(".env changed during interactive initialization; run init again")
	}
	var existing map[string]string
	if reinitializing {
		existing, err = parseEnv(data)
		if err != nil {
			return InitResult{}, fmt.Errorf("read existing .env: %w", err)
		}
	}
	if !opts.Interactive {
		reinitializing = len(existing) != 0
		if err := opts.fillDefaults(ctx, existing); err != nil {
			return InitResult{}, err
		}
	}
	opts.AppDomain = strings.ToLower(strings.TrimSpace(opts.AppDomain))
	opts.APIDomain = strings.ToLower(strings.TrimSpace(opts.APIDomain))
	opts.ShortDomain = strings.ToLower(strings.TrimSpace(opts.ShortDomain))
	if opts.PreserveAPIURL && reinitializing && strings.EqualFold(opts.APIDomain, strings.TrimSpace(existing["API_DOMAIN"])) {
		opts.APIURL = existing["API_URL"]
	}
	if opts.APIURL == "" && opts.APIDomain != "" {
		opts.APIURL = "https://" + opts.APIDomain
	}
	// Interactive initialization asks whether hosted subscriptions are enabled,
	// but has no prompt for snapshots. Preserve that existing option unless it
	// was explicitly set on the command line.
	if reinitializing && opts.PreserveSnapshots && existing["MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"] != "" {
		enabled, err := config.ParseBool(existing["MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"], false, "MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS")
		if err != nil {
			return InitResult{}, errors.New("invalid existing MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS")
		}
		opts.ManagedSnapshotsEnabled = enabled
	}
	configureTurnstile := opts.ShortLinksEnabled || turnstileRequested
	if !opts.Interactive && !opts.TurnstileDisabled && opts.TurnstileSecretKeyStdin {
		if err := opts.readTurnstileSecret(bufio.NewScanner(opts.Stdin)); err != nil {
			return InitResult{}, err
		}
	}
	if !opts.PortSet && opts.Port == 0 {
		opts.Port = config.DefaultHostPort
		if port := strings.TrimSpace(existing["SUBWEB_PORT"]); port != "" {
			opts.Port, err = strconv.Atoi(port)
			if err != nil {
				return InitResult{}, fmt.Errorf("invalid existing SUBWEB_PORT: %w", err)
			}
		}
	}
	if configureTurnstile && !opts.TurnstileDisabled && opts.TurnstileSiteKey != "" &&
		opts.TurnstileSiteKey != existing["TURNSTILE_SITE_KEY"] && opts.TurnstileSecretKey == "" {
		return InitResult{}, errors.New("changing the Turnstile site key requires its matching secret key")
	}
	if opts.ShortLinksEnabled && opts.ShortLinkTTLSeconds == 0 {
		if ttl := strings.TrimSpace(existing["SHORT_LINK_TTL_SECONDS"]); ttl != "" {
			opts.ShortLinkTTLSeconds, err = strconv.Atoi(ttl)
			if err != nil {
				return InitResult{}, fmt.Errorf("invalid existing SHORT_LINK_TTL_SECONDS: %w", err)
			}
		} else {
			opts.ShortLinkTTLSeconds = int(config.DefaultShortLinkTTL.Seconds())
		}
	}

	image, err := resolveTargetImage(ctx, opts, existing["SUBWEB_IMAGE"])
	if err != nil {
		return InitResult{}, err
	}

	for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"} {
		if config.IsPlaceholderHex64(existing[key]) {
			// Treat copied example values as missing. Only enabled services need a new secret.
			delete(existing, key)
		} else if (key == "IP_HASH_SECRET" && !opts.ShortLinksEnabled) || (key == "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN" && !opts.ManagedEnabled) {
			if opts.RotateSecrets || !config.IsHex64(existing[key]) {
				delete(existing, key)
			}
		} else if !opts.RotateSecrets && existing[key] != "" && !config.IsHex64(existing[key]) {
			return InitResult{}, fmt.Errorf("invalid existing %s", key)
		}
	}

	secretOrNew := func(key string) (string, error) {
		if !opts.RotateSecrets && config.IsHex64(existing[key]) {
			return existing[key], nil
		}
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		return hex.EncodeToString(b[:]), nil
	}

	envMap := make(map[string]string, len(existing)+16)
	for k, v := range existing {
		envMap[k] = v
	}
	for _, k := range []string{
		"TRUSTED_PROXY_CIDR",
		"MANAGED_SUBSCRIPTIONS_ENABLED",
		// Remove obsolete keys from Redis-based installations.
		"SUBCONVERTER_IMAGE", "LINKVIREL_IMAGE", "REDIS_IMAGE",
		"LINKVIREL_API_TOKEN", "LINKVIREL_ENV_FILE", "SHORTLINK_REDIS_PASSWORD",
	} {
		delete(envMap, k)
	}

	if envMap["COMPOSE_PROJECT_NAME"] == "" {
		envMap["COMPOSE_PROJECT_NAME"] = "subweb"
	}
	envMap["COMPOSE_FILE"] = "compose.yaml"
	envMap["SUBWEB_IMAGE"] = image
	envMap["APP_DOMAIN"] = opts.AppDomain
	envMap["API_DOMAIN"] = opts.APIDomain
	envMap["API_URL"] = opts.APIURL
	envMap["SUBWEB_PORT"] = strconv.Itoa(opts.Port)
	if !opts.PreserveCustomBackend || !reinitializing || envMap["CUSTOM_BACKEND_ENABLED"] == "" {
		envMap["CUSTOM_BACKEND_ENABLED"] = strconv.FormatBool(opts.CustomBackendEnabled)
	}
	envMap["SHORT_LINKS_ENABLED"] = strconv.FormatBool(opts.ShortLinksEnabled)
	if !opts.ShortLinksEnabled && !config.IsHex64(envMap["IP_HASH_SECRET"]) {
		delete(envMap, "IP_HASH_SECRET")
	}
	if opts.TrustedProxyCIDR != "" {
		envMap["TRUSTED_PROXY_CIDR"] = opts.TrustedProxyCIDR
	}

	if configureTurnstile {
		envMap["TURNSTILE_ENABLED"] = strconv.FormatBool(!opts.TurnstileDisabled)
	}
	if configureTurnstile && !opts.TurnstileDisabled {
		if opts.TurnstileSiteKey != "" {
			envMap["TURNSTILE_SITE_KEY"] = opts.TurnstileSiteKey
		}
		if opts.TurnstileSecretKey != "" {
			envMap["TURNSTILE_SECRET_KEY"] = opts.TurnstileSecretKey
		}
		// Load intentionally ignores dormant keys when short links are off.
		if err := config.ValidateTurnstileKeys(envMap["TURNSTILE_SITE_KEY"], envMap["TURNSTILE_SECRET_KEY"]); err != nil {
			return InitResult{}, err
		}
	}
	if opts.ShortLinksEnabled {
		ipSecret, err := secretOrNew("IP_HASH_SECRET")
		if err != nil {
			return InitResult{}, err
		}
		envMap["SHORT_DOMAIN"] = opts.ShortDomain
		envMap["SHORT_LINK_TTL_SECONDS"] = strconv.Itoa(opts.ShortLinkTTLSeconds)
		envMap["IP_HASH_SECRET"] = ipSecret
	} else if opts.ShortDomain != "" {
		envMap["SHORT_DOMAIN"] = opts.ShortDomain
	}

	var managedToken string
	if opts.ManagedEnabled {
		tok, err := secretOrNew("MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN")
		if err != nil {
			return InitResult{}, err
		}
		managedToken = tok
		envMap["MANAGED_SUBSCRIPTIONS_ENABLED"] = "true"
		envMap["MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"] = tok
		envMap["MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"] = strconv.FormatBool(opts.ManagedSnapshotsEnabled)
	} else if !opts.PreserveSnapshots {
		envMap["MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"] = strconv.FormatBool(opts.ManagedSnapshotsEnabled)
	}

	if err := validateEnv(envMap, composeDefaultConcurrency); err != nil {
		return InitResult{}, fmt.Errorf("configuration validation failed: %w", err)
	}

	rendered, err := RenderEnv(envMap)
	if err != nil {
		return InitResult{}, err
	}
	if err := WriteFileAtomic(opts.EnvFile, rendered, 0o600); err != nil {
		return InitResult{}, err
	}
	if !opts.ShortLinksEnabled && turnstileRequested {
		if opts.TurnstileDisabled {
			fmt.Fprintln(opts.Stdout, "短链未启用，已保存关闭 Turnstile 的设置，原有密钥保持不变。")
		} else {
			fmt.Fprintln(opts.Stdout, "已保存站点密钥和服务端密钥，Turnstile 设置将在启用短链后生效。")
		}
	}
	return InitResult{EnvFile: opts.EnvFile, Image: image, ManagedToken: managedToken}, nil
}

func resolveTargetImage(ctx context.Context, opts InitOptions, fallback string) (string, error) {
	if opts.Version != "" && opts.GatewayImage != "" {
		return "", errors.New("--version and --image cannot be used together")
	}
	if opts.GatewayImage != "" {
		return NormalizeImmutableImage(opts.GatewayImage)
	}
	if opts.Version != "" {
		return resolveGHCRTagDigest(ctx, "keleyaa/subweb", opts.Version)
	}
	imgEnv := opts.ImagesEnvFile
	// A release bundle's images.env describes its original image. Re-running
	// init after an upgrade must keep the image already selected in .env.
	if imgEnv == "" && fallback != "" {
		image, err := NormalizeImmutableImage(fallback)
		if !errors.Is(err, errPlaceholderImage) {
			return image, err
		}
		fallback = ""
	}
	if imgEnv == "" {
		candidate := filepath.Join(opts.WorkDir, "deploy", "images.env")
		if _, err := os.Stat(candidate); err == nil {
			imgEnv = candidate
		}
	}
	if imgEnv != "" {
		m, err := ParseEnvFile(imgEnv)
		if err != nil {
			return "", err
		}
		if m["SUBWEB_IMAGE"] != "" {
			return NormalizeImmutableImage(m["SUBWEB_IMAGE"])
		}
	}
	if fallback != "" {
		return NormalizeImmutableImage(fallback)
	}
	return "", errors.New("no immutable SUBWEB_IMAGE provided (pass --image, --version, or deploy/images.env)")
}

func resolveGHCRTagDigest(ctx context.Context, repo, tag string) (string, error) {
	if !imageTagRe.MatchString(tag) {
		return "", errors.New("invalid OCI image tag for --version")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	tokReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://ghcr.io/token?scope=repository:"+repo+":pull", nil)
	if err != nil {
		return "", err
	}
	tokResp, err := client.Do(tokReq)
	if err != nil {
		return "", err
	}
	defer tokResp.Body.Close()
	var tokPayload struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(tokResp.Body, 64<<10)).Decode(&tokPayload); err != nil || tokPayload.Token == "" {
		return "", errors.New("failed to acquire anonymous GHCR pull token")
	}
	manReq, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://ghcr.io/v2/"+repo+"/manifests/"+tag, nil)
	if err != nil {
		return "", err
	}
	manReq.Header.Set("Authorization", "Bearer "+tokPayload.Token)
	manReq.Header.Set("Accept", strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", "))
	manResp, err := client.Do(manReq)
	if err != nil {
		return "", err
	}
	defer manResp.Body.Close()
	if manResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GHCR manifest lookup for %s:%s returned HTTP %d", repo, tag, manResp.StatusCode)
	}
	digest := strings.TrimSpace(manResp.Header.Get("Docker-Content-Digest"))
	return NormalizeImmutableImage("ghcr.io/" + repo + "@" + digest)
}

func (opts *InitOptions) readTurnstileSecret(sc *bufio.Scanner) error {
	if !sc.Scan() || strings.TrimSpace(sc.Text()) == "" {
		return errors.New("empty Turnstile secret key on stdin")
	}
	opts.TurnstileSecretKey = strings.TrimSpace(sc.Text())
	return nil
}

func promptInteractive(opts *InitOptions, existing map[string]string) error {
	sc := bufio.NewScanner(opts.Stdin)
	ask := func(label, def string) (string, error) {
		if def != "" {
			fmt.Fprintf(opts.Stdout, "%s [%s]: ", label, def)
		} else {
			fmt.Fprintf(opts.Stdout, "%s: ", label)
		}
		if !sc.Scan() {
			return "", errors.New("aborted")
		}
		val := strings.TrimSpace(sc.Text())
		if val == "" {
			return def, nil
		}
		return val, nil
	}
	yesNo := func(enabled bool) string {
		if enabled {
			return "yes"
		}
		return "no"
	}
	var err error
	if opts.AppDomain, err = ask("Frontend APP_DOMAIN", opts.AppDomain); err != nil {
		return err
	}
	if opts.APIDomain, err = ask("Conversion API_DOMAIN", opts.APIDomain); err != nil {
		return err
	}
	shortAns, err := ask("Enable short links? (yes/no)", yesNo(opts.ShortLinksEnabled))
	if err != nil {
		return err
	}
	opts.ShortLinksEnabled = strings.HasPrefix(strings.ToLower(shortAns), "y")
	if opts.ShortLinksEnabled {
		if opts.ShortDomain, err = ask("Short-link SHORT_DOMAIN", opts.ShortDomain); err != nil {
			return err
		}
		tsAns, err := ask("Enable Cloudflare Turnstile? (yes/no)", yesNo(!opts.TurnstileDisabled))
		if err != nil {
			return err
		}
		opts.TurnstileDisabled = !strings.HasPrefix(strings.ToLower(tsAns), "y")
		if !opts.TurnstileDisabled {
			if opts.TurnstileSiteKey, err = ask("Cloudflare Turnstile Site Key", opts.TurnstileSiteKey); err != nil {
				return err
			}
		}
	}
	managedAns, err := ask("Enable hosted subscriptions? (yes/no)", yesNo(opts.ManagedEnabled))
	if err != nil {
		return err
	}
	opts.ManagedEnabled = strings.HasPrefix(strings.ToLower(managedAns), "y")
	if opts.TrustedProxyCIDR, err = ask("Trusted reverse-proxy CIDR (/32 or /128, Enter to preserve)", opts.TrustedProxyCIDR); err != nil {
		return err
	}
	confirm, err := ask("Type 'yes' to confirm writing configuration", "")
	if err != nil || confirm != "yes" {
		return errors.New("initialization cancelled")
	}
	if !opts.TurnstileDisabled && opts.TurnstileSecretKeyStdin {
		// Reuse the prompt scanner, which may have buffered the next line.
		return opts.readTurnstileSecret(sc)
	}
	if opts.ShortLinksEnabled && !opts.TurnstileDisabled && opts.TurnstileSecretKey == "" {
		secret := existing["TURNSTILE_SECRET_KEY"]
		if opts.TurnstileSiteKey != "" && opts.TurnstileSiteKey == existing["TURNSTILE_SITE_KEY"] &&
			secret != "" && strings.TrimSpace(secret) == secret {
			return nil
		}
		sec, err := readHiddenSecret()
		if err != nil {
			return err
		}
		opts.TurnstileSecretKey = sec
	}
	return nil
}

func readHiddenSecret() (string, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", errors.New("interactive Turnstile secret requires /dev/tty")
	}
	defer tty.Close()
	fmt.Fprint(tty, "Turnstile Secret Key (hidden): ")
	disable := exec.Command("stty", "-echo")
	disable.Stdin = tty
	if err := disable.Run(); err != nil {
		return "", err
	}
	restore := func() {
		cmd := exec.Command("stty", "echo")
		cmd.Stdin = tty
		_ = cmd.Run()
		fmt.Fprintln(tty)
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case <-sigCh:
			restore()
			os.Exit(130)
		case <-done:
		}
	}()
	defer func() {
		signal.Stop(sigCh)
		close(done)
		restore()
	}()
	sc := bufio.NewScanner(tty)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) == "" {
		return "", errors.New("empty Turnstile secret")
	}
	return strings.TrimSpace(sc.Text()), nil
}

// Runtime executes Docker Compose & single-file bbolt backup/restore/migration operations.
type Runtime struct {
	WorkDir    string
	EnvFile    string
	Runner     Runner
	HTTPClient *http.Client
	Stdout     io.Writer
	Stderr     io.Writer
}

func (r *Runtime) defaults() {
	if r.Runner == nil {
		r.Runner = ExecRunner{}
	}
	if r.HTTPClient == nil {
		r.HTTPClient = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	}
	if r.Stdout == nil {
		r.Stdout = os.Stdout
	}
	if r.Stderr == nil {
		r.Stderr = os.Stderr
	}
	if r.EnvFile == "" {
		r.EnvFile = filepath.Join(r.WorkDir, ".env")
	}
}

// Match the service templates during preflight without writing their defaults
// to .env or changing the default used by standalone binaries.
const composeDefaultConcurrency = "4"

func validateEnv(m map[string]string, defaultConcurrency string) error {
	_, err := config.Load(func(k string) string {
		if k == "CONVERSION_MAX_CONCURRENCY" && m[k] == "" {
			return defaultConcurrency
		}
		return m[k]
	})
	return err
}

func (r *Runtime) loadEnv() (map[string]string, error) {
	return r.loadContainerEnv(composeDefaultConcurrency)
}

// Data maintenance must remain available for existing deployments whose
// per-IP limit still assumes the previous service default.
func (r *Runtime) loadContainerEnv(defaultConcurrency string) (map[string]string, error) {
	if err := RequireSecureEnvFile(r.EnvFile); err != nil {
		return nil, err
	}
	m, err := ParseEnvFile(r.EnvFile)
	if err != nil {
		return nil, err
	}
	if err := validateEnv(m, defaultConcurrency); err != nil {
		return nil, err
	}
	if _, err := NormalizeImmutableImage(m["SUBWEB_IMAGE"]); err != nil {
		return nil, fmt.Errorf("SUBWEB_IMAGE: %w", err)
	}
	return m, nil
}

func (r *Runtime) runCompose(ctx context.Context, envFile string, stdout, stderr io.Writer, args ...string) error {
	fullArgs := append([]string{"compose", "--env-file", envFile, "-f", "compose.yaml"}, args...)
	return r.Runner.Run(ctx, CommandSpec{
		Dir:    r.WorkDir,
		Name:   "docker",
		Args:   fullArgs,
		Env:    sanitizedEnv(),
		Stdout: stdout,
		Stderr: stderr,
	})
}

func (r *Runtime) Up(ctx context.Context, noPull bool) error {
	r.defaults()
	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()
	if _, err := r.loadEnv(); err != nil {
		return err
	}
	if err := r.runCompose(ctx, r.EnvFile, io.Discard, r.Stderr, "config", "--quiet"); err != nil {
		return err
	}
	if !noPull {
		if err := r.runCompose(ctx, r.EnvFile, r.Stdout, r.Stderr, "pull"); err != nil {
			return err
		}
	}
	return r.runCompose(ctx, r.EnvFile, r.Stdout, r.Stderr, "up", "-d", "--no-build", "--pull", "never", "--remove-orphans", "--wait")
}

func (r *Runtime) Down(ctx context.Context) error {
	r.defaults()
	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()
	return r.runCompose(ctx, r.EnvFile, r.Stdout, r.Stderr, "down", "--remove-orphans")
}

func (r *Runtime) Status(ctx context.Context) error {
	r.defaults()
	return r.runCompose(ctx, r.EnvFile, r.Stdout, r.Stderr, "ps")
}

func (r *Runtime) Logs(ctx context.Context, extra []string) error {
	r.defaults()
	return r.runCompose(ctx, r.EnvFile, r.Stdout, r.Stderr, append([]string{"logs"}, extra...)...)
}

func (r *Runtime) Verify(ctx context.Context) error {
	r.defaults()
	envMap, err := r.loadEnv()
	if err != nil {
		return err
	}
	if err := r.runCompose(ctx, r.EnvFile, io.Discard, r.Stderr, "config", "--quiet"); err != nil {
		return err
	}
	var running bytes.Buffer
	if err := r.runCompose(ctx, r.EnvFile, &running, r.Stderr, "ps", "-q", "subweb"); err != nil {
		return err
	}
	containers := strings.Fields(running.String())
	if len(containers) != 1 {
		return errors.New("verify requires exactly one running subweb container")
	}
	var image bytes.Buffer
	if err := r.Runner.Run(ctx, CommandSpec{Dir: r.WorkDir, Name: "docker", Env: sanitizedEnv(), Stdout: &image, Stderr: r.Stderr,
		Args: []string{"inspect", "--type", "container", "--format", "{{.Config.Image}}", "--", containers[0]},
	}); err != nil {
		return err
	}
	if strings.TrimSpace(image.String()) != envMap["SUBWEB_IMAGE"] {
		return errors.New("running subweb image differs from SUBWEB_IMAGE")
	}
	if err := r.probeLoopback(ctx, envMap, false); err != nil {
		return err
	}
	fmt.Fprintf(r.Stdout, "subweb verification passed (127.0.0.1:%s)\n", loopbackPort(envMap))
	return nil
}

func loopbackPort(envMap map[string]string) string {
	port := strings.TrimSpace(envMap["SUBWEB_PORT"])
	if port == "" {
		port = strconv.Itoa(config.DefaultHostPort)
	}
	return port
}

func (r *Runtime) probeLoopback(ctx context.Context, envMap map[string]string, readyOnly bool) error {
	port := loopbackPort(envMap)
	client := *r.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, probe := range []struct{ path, expected string }{{"/healthz", "ok\n"}, {"/readyz", "ready\n"}} {
		if readyOnly && probe.path != "/readyz" {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+probe.path, nil)
		if err != nil {
			return err
		}
		req.Host = strings.TrimSpace(envMap["APP_DOMAIN"])
		if probe.path == "/readyz" {
			req.Header.Set("X-Subweb-Proxy-Check", "1")
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("loopback %s probe failed: %w", probe.path, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(len(probe.expected)+1)))
		closeErr := resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%s returned HTTP %d", probe.path, resp.StatusCode)
		}
		if err := errors.Join(readErr, closeErr); err != nil {
			return fmt.Errorf("read %s response: %w", probe.path, err)
		}
		if string(body) != probe.expected {
			return fmt.Errorf("%s did not return the Subweb response", probe.path)
		}
		if probe.path == "/readyz" && resp.Header.Get("X-Subweb-Proxy-Trusted") != "1" {
			fmt.Fprintln(r.Stderr, "warning: cannot confirm that TRUSTED_PROXY_CIDR covers the live loopback peer; clients behind a host proxy may share rate limits. Check the running version and the proxy address.")
		}
	}
	return nil
}

func (r *Runtime) Doctor(ctx context.Context) error {
	r.defaults()
	var ver bytes.Buffer
	if err := r.Runner.Run(ctx, CommandSpec{Dir: r.WorkDir, Name: "docker", Args: []string{"version", "--format", "{{.Server.Version}}"}, Stdout: &ver, Stderr: r.Stderr}); err != nil {
		return fmt.Errorf("docker unavailable: %w", err)
	}
	if err := r.Runner.Run(ctx, CommandSpec{Dir: r.WorkDir, Name: "docker", Args: []string{"compose", "version"}, Stdout: io.Discard, Stderr: r.Stderr}); err != nil {
		return fmt.Errorf("docker compose v2 unavailable: %w", err)
	}
	envMap, err := r.loadEnv()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(r.WorkDir, "compose.yaml")); err != nil {
		return fmt.Errorf("missing compose.yaml: %w", err)
	}
	if err := r.runCompose(ctx, r.EnvFile, io.Discard, r.Stderr, "config", "--quiet"); err != nil {
		return err
	}
	var running bytes.Buffer
	if err := r.runCompose(ctx, r.EnvFile, &running, r.Stderr, "ps", "-q", "subweb"); err != nil {
		return err
	}
	switch len(strings.Fields(running.String())) {
	case 0:
		fmt.Fprintln(r.Stderr, "service stopped: run doctor again after startup to check proxy trust")
	case 1:
		if err := r.probeLoopback(ctx, envMap, true); err != nil {
			return err
		}
	default:
		return errors.New("doctor found multiple running subweb containers")
	}
	fmt.Fprintf(r.Stdout, "doctor passed (docker=%s, stack=single-container)\n", strings.TrimSpace(ver.String()))
	return nil
}

type UpgradeOptions struct {
	Version       string
	Image         string
	ImagesEnvFile string
}

func (r *Runtime) Upgrade(ctx context.Context, opts UpgradeOptions) error {
	r.defaults()
	if opts.Version == "" && opts.Image == "" && opts.ImagesEnvFile == "" {
		return errors.New("upgrade requires --version, --image, or --images-env")
	}
	if (opts.Version != "" && opts.Image != "") ||
		(opts.ImagesEnvFile != "" && (opts.Version != "" || opts.Image != "")) {
		return errors.New("provide exactly one of --version, --image, or --images-env")
	}
	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()

	_, err = r.loadEnv()
	if err != nil {
		return err
	}
	targetImg, err := resolveTargetImage(ctx, InitOptions{
		WorkDir:       r.WorkDir,
		Version:       opts.Version,
		GatewayImage:  opts.Image,
		ImagesEnvFile: opts.ImagesEnvFile,
	}, "")
	if err != nil {
		return err
	}

	previousEnv, err := os.ReadFile(r.EnvFile)
	if err != nil {
		return err
	}
	// Compose uses the last assignment. Appending preserves comments, quoting,
	// and references in all other settings exactly as written by the operator.
	stagedBytes := bytes.Clone(previousEnv)
	if len(stagedBytes) > 0 && stagedBytes[len(stagedBytes)-1] != '\n' {
		stagedBytes = append(stagedBytes, '\n')
	}
	stagedBytes = append(stagedBytes, []byte("SUBWEB_IMAGE="+targetImg+"\n")...)
	staged, err := os.CreateTemp(filepath.Dir(r.EnvFile), filepath.Base(r.EnvFile)+".upgrade-*")
	if err != nil {
		return err
	}
	stagedPath := staged.Name()
	defer os.Remove(stagedPath)
	if _, err := staged.Write(stagedBytes); err != nil {
		_ = staged.Close()
		return err
	}
	if err := staged.Sync(); err != nil {
		_ = staged.Close()
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}

	if err := r.runCompose(ctx, stagedPath, io.Discard, r.Stderr, "config", "--quiet"); err != nil {
		return err
	}
	if err := r.runCompose(ctx, stagedPath, r.Stdout, r.Stderr, "pull"); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(stagedPath, r.EnvFile); err != nil {
		return fmt.Errorf("save upgraded configuration: %w", err)
	}
	if err := syncDirectory(filepath.Dir(r.EnvFile)); err != nil {
		return errors.Join(fmt.Errorf("sync upgraded configuration: %w", err), WriteFileAtomic(r.EnvFile, previousEnv, 0o600))
	}
	rollback := func(cause error) error {
		if ctx.Err() != nil {
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			err := r.runCompose(stopCtx, r.EnvFile, r.Stdout, r.Stderr, "stop", "subweb")
			cancel()
			if err != nil {
				return errors.Join(cause, fmt.Errorf("stop interrupted upgrade before rollback: %w", err))
			}
		}
		if err := WriteFileAtomic(r.EnvFile, previousEnv, 0o600); err != nil {
			return fmt.Errorf("upgrade failed: %w; restore previous configuration also failed: %v", cause, err)
		}
		rbCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := r.runCompose(rbCtx, r.EnvFile, r.Stdout, r.Stderr, "up", "-d", "--no-build", "--pull", "never", "--remove-orphans", "--wait"); err != nil {
			return fmt.Errorf("upgrade failed: %w; rollback also failed: %v", cause, err)
		}
		return fmt.Errorf("upgrade failed and previous container was restored: %w", cause)
	}
	if err := r.runCompose(ctx, r.EnvFile, r.Stdout, r.Stderr, "up", "-d", "--no-build", "--pull", "never", "--remove-orphans", "--wait"); err != nil {
		return rollback(err)
	}
	fmt.Fprintln(r.Stdout, "Upgrade verified and saved.")
	return nil
}

const backupLockName = ".subweb-backup"

// publishBackup stages a verified snapshot before publishing it and its checksum.
func publishBackup(outputPath string, retention int, minFreeKiB uint64, stream func(io.Writer) error) error {
	return publishBackupContext(context.Background(), outputPath, retention, minFreeKiB, stream)
}
func publishBackupContext(ctx context.Context, outputPath string, retention int, minFreeKiB uint64, stream func(io.Writer) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(outputPath) {
		return errors.New("backup --output must be an absolute path")
	}
	outDir := filepath.Dir(outputPath)
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return err
	}
	lock, err := lockFileContext(ctx, filepath.Join(outDir, backupLockName+".lock"), syscall.LOCK_EX)
	if err != nil {
		return fmt.Errorf("lock backup directory: %w", err)
	}
	defer lock.Release()
	if minFreeKiB > 0 {
		var fs syscall.Statfs_t
		if err := syscall.Statfs(outDir, &fs); err != nil {
			return err
		}
		if (fs.Bavail*uint64(fs.Bsize))/1024 < minFreeKiB {
			return fmt.Errorf("insufficient free disk space in %s", outDir)
		}
	}
	pendingBase := outputPath + ".subweb-pending"
	pendingSum, pendingErr := store.ReadSnapshotChecksum(pendingBase)
	if pendingErr != nil && !errors.Is(pendingErr, os.ErrNotExist) {
		return fmt.Errorf("invalid pending backup checksum: %w", pendingErr)
	}
	staleBase := outputPath + ".subweb-stale"
	staleSum, staleErr := store.ReadSnapshotChecksum(staleBase)
	if staleErr != nil && !errors.Is(staleErr, os.ErrNotExist) {
		return fmt.Errorf("invalid staged orphan checksum: %w", staleErr)
	}

	existingChecksum, err := store.ReadSnapshotChecksum(outputPath)
	reuseChecksum := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("backup checksum already exists and cannot be reused: %w", os.ErrExist)
	}
	if _, err := os.Lstat(outputPath); err == nil {
		if reuseChecksum && (pendingErr == nil || staleErr == nil) {
			// The link/copy fallback may leave both names for the same digest.
			if pendingErr == nil && !strings.EqualFold(pendingSum, existingChecksum) {
				return fmt.Errorf("backup checksum conflicts with pending publication: %w", os.ErrExist)
			}
			if err := store.VerifySnapshotWithDigest(outputPath, existingChecksum); err != nil {
				return fmt.Errorf("cannot finish interrupted backup %q: %w", outputPath, err)
			}
			if pendingErr == nil {
				if err := os.Remove(pendingBase + ".sha256"); err != nil {
					return err
				}
			}
			return finishBackupPublication(outDir, outputPath, retention)
		}
		if pendingErr != nil || reuseChecksum {
			return fmt.Errorf("backup path %q already exists: %w", outputPath, os.ErrExist)
		}
		if err := store.VerifySnapshotWithDigest(outputPath, pendingSum); err != nil {
			return fmt.Errorf("cannot finish interrupted backup %q: %w", outputPath, err)
		}
		if err := installBackupChecksum(pendingBase, outputPath); err != nil {
			return err
		}
		return finishBackupPublication(outDir, outputPath, retention)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if retention > 0 {
		if err := checkIncompleteBackupCapacity(outDir); err != nil {
			return err
		}
	}
	stage, err := os.CreateTemp(outDir, ".subweb-backup-*")
	if err != nil {
		return err
	}
	defer stage.Close()
	defer os.Remove(stage.Name())
	defer os.Remove(stage.Name() + ".sha256")
	sum := sha256.New()
	if err := stream(contextWriter{ctx, io.MultiWriter(stage, sum)}); err != nil {
		return err
	}
	if err := stage.Sync(); err != nil {
		return err
	}
	if err := stage.Close(); err != nil {
		return err
	}
	shaLine := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum.Sum(nil)), filepath.Base(outputPath))
	if err := WriteFileAtomic(stage.Name()+".sha256", []byte(shaLine), 0o600); err != nil {
		return err
	}
	if err := store.VerifySnapshotFile(stage.Name()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if reuseChecksum {
		currentChecksum, err := store.ReadSnapshotChecksum(outputPath)
		if err != nil || !strings.EqualFold(currentChecksum, existingChecksum) {
			return errors.New("backup checksum changed during snapshot")
		}
		if !strings.EqualFold(existingChecksum, hex.EncodeToString(sum.Sum(nil))) {
			if staleErr == nil && !strings.EqualFold(staleSum, existingChecksum) {
				return errors.New("staged orphan checksum differs from existing checksum")
			}
			if staleErr != nil {
				if err := publishBackupFile(outputPath+".sha256", staleBase+".sha256", renameBackupNoReplace); err != nil {
					return err
				}
				if err := syncDirectory(outDir); err != nil {
					return err
				}
			}
			// A no-replace rename already removed the source. A hard link
			// or copy fallback may leave both paths until this point.
			if err := os.Remove(outputPath + ".sha256"); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := syncDirectory(outDir); err != nil {
				return err
			}
			reuseChecksum = false
		}
	}
	// The unpublished digest lets the next attempt verify the exact bytes
	// after a crash between publishing the snapshot and its public sidecar.
	if pendingErr == nil {
		if err := os.Remove(pendingBase + ".sha256"); err != nil {
			return err
		}
	}
	if !reuseChecksum {
		if err := publishBackupFile(stage.Name()+".sha256", pendingBase+".sha256", renameBackupNoReplace); err != nil {
			return err
		}
		if err := syncDirectory(outDir); err != nil {
			return err
		}
	}
	if err := publishBackupFile(stage.Name(), outputPath, renameBackupNoReplace); err != nil {
		return err
	}
	if !reuseChecksum {
		if err := syncDirectory(outDir); err != nil {
			return err
		}
		if err := installBackupChecksum(pendingBase, outputPath); err != nil {
			return err
		}
	}
	return finishBackupPublication(outDir, outputPath, retention)
}

func installBackupChecksum(pendingBase, outputPath string) error {
	pending := pendingBase + ".sha256"
	if err := publishBackupFile(pending, outputPath+".sha256", renameBackupNoReplace); err != nil {
		return err
	}
	// The fallback copy can leave the pending source in place.
	if err := os.Remove(pending); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func finishBackupPublication(outDir, outputPath string, retention int) error {
	if err := syncDirectory(outDir); err != nil {
		return fmt.Errorf("sync published backup: %w", err)
	}
	stale := outputPath + ".subweb-stale.sha256"
	if err := os.Remove(stale); err == nil {
		if err := syncDirectory(outDir); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if retention > 0 {
		if err := pruneBackups(outDir, filepath.Base(outputPath), retention); err != nil {
			return fmt.Errorf("backup published but retention failed: %w", err)
		}
	}
	return nil
}

func publishBackupFile(source, destination string, publish func(string, string) error) error {
	if err := publish(source, destination); err == nil {
		return nil
	} else if !errors.Is(err, syscall.ENOTSUP) && !errors.Is(err, syscall.ENOSYS) &&
		!errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.EPERM) {
		return err
	}
	if err := os.Link(source, destination); err == nil {
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return err
	}
	// Filesystems without atomic no-replace publication can expose an incomplete
	// file while it is copied. Validation requires the expected checksum.
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	if copyErr == nil {
		copyErr = out.Sync()
	}
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return errors.Join(err, os.Remove(destination))
	}
	return nil
}

func pruneBackups(dir, published string, retention int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	return pruneBackupEntries(dir, published, retention, entries)
}

func pruneBackupEntries(dir, published string, retention int, entries []os.DirEntry) error {
	if isAutomaticBackupName(published) {
		// Preserve the newly published pair even if the caller chose an older timestamp.
		retention--
	}
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		name := entry.Name()
		if name == published || !isAutomaticBackupName(name) {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		path := filepath.Join(dir, name)
		checksum, err := os.Lstat(path + ".sha256")
		if errors.Is(err, os.ErrNotExist) {
			if err := quarantineIncompleteBackup(dir, path); err != nil {
				return err
			}
			continue
		}
		if err == nil && !checksum.Mode().IsRegular() {
			continue
		}
		if err != nil {
			return err
		}
		if retention > 0 {
			retention--
			continue
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		if err := os.Remove(path + ".sha256"); err != nil {
			return err
		}
	}
	return nil
}

const incompleteBackupPrefix = ".subweb-incomplete-backup-"

func checkIncompleteBackupCapacity(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	return checkIncompleteBackupEntries(dir, entries)
}

func checkIncompleteBackupEntries(dir string, entries []os.DirEntry) error {
	var incomplete []string
	for _, entry := range entries {
		if !isAutomaticBackupName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if _, err := os.Lstat(path + ".sha256"); errors.Is(err, os.ErrNotExist) {
			incomplete = append(incomplete, path)
		} else if err != nil {
			return err
		}
	}
	if len(incomplete) == 0 {
		return nil
	}
	if err := checkIncompleteBackupSlot(dir, incomplete[0], entries); err != nil {
		return err
	}
	if len(incomplete) > 1 {
		return fmt.Errorf("backup quarantine can only hold one snapshot: found %d incomplete backups, including %q and %q", len(incomplete), incomplete[0], incomplete[1])
	}
	return nil
}

func checkIncompleteBackupSlot(dir, path string, entries []os.DirEntry) error {
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), incompleteBackupPrefix) {
			return fmt.Errorf("backup quarantine is full: review and move %q out of the backup directory before archiving %q", filepath.Join(dir, entry.Name()), path)
		}
	}
	return nil
}

// Retain one interrupted snapshot for manual recovery outside normal retention.
func quarantineIncompleteBackup(dir, path string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if err := checkIncompleteBackupSlot(dir, path, entries); err != nil {
		return err
	}
	archive, err := os.MkdirTemp(dir, incompleteBackupPrefix+"*")
	if err != nil {
		return err
	}
	if err := os.Rename(path, filepath.Join(archive, filepath.Base(path))); err != nil {
		return errors.Join(err, os.Remove(archive))
	}
	pending := path + ".subweb-pending.sha256"
	if info, err := os.Lstat(pending); err == nil && info.Mode().IsRegular() {
		if err := os.Rename(pending, filepath.Join(archive, filepath.Base(pending))); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return errors.Join(syncDirectory(archive), syncDirectory(dir))
}

const backupTimeFormat = "20060102T150405Z"

// DefaultBackupName returns the timestamped filename used by automatic retention.
func DefaultBackupName(at time.Time) string {
	return "subweb-data-" + at.UTC().Format(backupTimeFormat) + ".db"
}

func isAutomaticBackupName(name string) bool {
	if !strings.HasPrefix(name, "subweb-data-") || !strings.HasSuffix(name, ".db") {
		return false
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(name, "subweb-data-"), ".db")
	at, err := time.Parse(backupTimeFormat, stamp)
	return err == nil && DefaultBackupName(at) == name
}

// BackupLocalDB snapshots an existing local database and publishes its checksum.
func BackupLocalDB(dbPath, outputPath string, retention int, minFreeKiB uint64) error {
	return publishBackup(outputPath, retention, minFreeKiB, func(w io.Writer) error {
		return store.BackupExisting(dbPath, w)
	})
}

// BackupLocalDir snapshots the local service through its socket when running.
func BackupLocalDir(dataDir, outputPath string, retention int, minFreeKiB uint64) error {
	return BackupLocalDirContext(context.Background(), dataDir, outputPath, retention, minFreeKiB)
}
func BackupLocalDirContext(ctx context.Context, dataDir, outputPath string, retention int, minFreeKiB uint64) error {
	return publishBackupContext(ctx, outputPath, retention, minFreeKiB, func(w io.Writer) error {
		return app.DumpDBContext(ctx, dataDir, w)
	})
}

// RestoreLocalDB verifies snapshotPath and atomically installs it at dbPath.
func RestoreLocalDB(snapshotPath, dbPath string) error {
	return RestoreLocalDBContext(context.Background(), snapshotPath, dbPath)
}
func RestoreLocalDBContext(ctx context.Context, snapshotPath, dbPath string) error {
	f, cleanup, err := stageRestoreInputContext(ctx, snapshotPath)
	if err != nil {
		return err
	}
	defer cleanup()
	return app.InstallDBContext(ctx, dbPath, f)
}

// BackupContainer selects a single source before streaming. Never append
// an offline retry to partial output from a failed or interrupted hot backup.
func (r *Runtime) BackupContainer(ctx context.Context, outputPath string, retention int, minFreeKiB uint64) error {
	r.defaults()
	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()
	if _, err := r.loadMaintenanceEnv(); err != nil {
		return err
	}
	return publishBackupContext(ctx, outputPath, retention, minFreeKiB, func(w io.Writer) error {
		var state bytes.Buffer
		if err := r.runCompose(ctx, r.EnvFile, &state, r.Stderr, "ps", "--all", "--format", "{{.State}}\t{{.Label \"com.docker.compose.oneoff\"}}", "subweb"); err != nil {
			return fmt.Errorf("check backup service state: %w", err)
		}
		serviceState, err := maintenanceServiceState(state.String())
		if err != nil {
			return err
		}
		switch serviceState {
		case "running":
			if err := r.runCompose(ctx, r.EnvFile, w, r.Stderr, "exec", "-T", "subweb", "/subweb", "__dump-db"); err != nil {
				return fmt.Errorf("container hot backup failed: %w", err)
			}

		case "", "exited", "created":
			var random [12]byte
			if _, err := rand.Read(random[:]); err != nil {
				return err
			}
			name := "subweb-bkop-" + hex.EncodeToString(random[:])
			runErr := r.runCompose(ctx, r.EnvFile, w, r.Stderr, "run", "--name", name, "--rm", "--no-deps", "-T", "--pull", "never", "--entrypoint", "/subweb", "subweb", "__dump-db")
			if ctx.Err() != nil {
				runErr = errors.Join(runErr, ctx.Err(), r.cleanupOneOff(ctx, name))
			}
			if runErr != nil {
				return fmt.Errorf("container offline backup failed: %w", runErr)
			}
		default:
			return errors.New("backup requires one running subweb service or a stopped service")
		}
		return nil
	})
}

// RestoreContainer verifies snapshotPath on the host, stops the container, installs
// the snapshot into the Docker volume via /subweb __write-db, and restarts the stack.
func (r *Runtime) RestoreContainer(ctx context.Context, snapshotPath string) error {
	f, cleanup, err := stageRestoreInputContext(ctx, snapshotPath)
	if err != nil {
		return err
	}
	defer cleanup()
	return r.updateContainerDB(ctx, "__write-db", f)
}

// stageRestoreInput checks the private copy that will actually be installed.
// A backup may be replaced or changed while the service is being stopped.
func stageRestoreInput(snapshotPath string) (file *os.File, cleanup func(), err error) {
	return stageRestoreInputContext(context.Background(), snapshotPath)
}
func stageRestoreInputContext(ctx context.Context, snapshotPath string) (file *os.File, cleanup func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	info, err := os.Lstat(snapshotPath)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("backup snapshot must be a regular non-symlink file")
	}
	source, err := os.OpenFile(snapshotPath, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer source.Close()
	opened, err := source.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, nil, errors.New("backup snapshot changed while opening it")
	}
	checksum, err := store.ReadSnapshotChecksum(snapshotPath)
	if err != nil {
		return nil, nil, err
	}
	tmp, err := os.CreateTemp("", "subweb-restore-*.db")
	if err != nil {
		return nil, nil, fmt.Errorf("stage restore snapshot: %w", err)
	}
	discard := func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}
	defer func() {
		if err != nil {
			discard()
		}
	}()
	if err := store.VerifySnapshotDigest(io.TeeReader(contextReader{ctx, source}, tmp), checksum); err != nil {
		return nil, nil, err
	}
	if err := store.VerifySnapshotStructure(tmp.Name()); err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, nil, err
	}
	return tmp, discard, nil
}

// MigrateContainer imports the links directly into the mounted database using a single transaction.
func (r *Runtime) MigrateContainer(ctx context.Context, entries []store.LegacyLinkEntry) error {
	var input bytes.Buffer
	if err := store.WriteLegacyMigrationPayload(&input, entries); err != nil {
		return err
	}
	allowEmpty, err := config.ParseAllowEmptyDatabase(os.Getenv("SUBWEB_ALLOW_EMPTY_DB"))
	if err != nil {
		return err
	}
	var options []string
	if allowEmpty {
		options = []string{"-e", "SUBWEB_ALLOW_EMPTY_DB=1"}
	}
	return r.updateContainerDB(ctx, "__import-legacy-links", &input, options...)
}

func (r *Runtime) updateContainerDB(ctx context.Context, command string, input io.Reader, options ...string) error {
	r.defaults()
	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()
	if _, err := r.loadMaintenanceEnv(); err != nil {
		return err
	}
	var running bytes.Buffer
	if err := r.runCompose(ctx, r.EnvFile, &running, r.Stderr, "ps", "--all", "--format", "{{.State}}\t{{.Label \"com.docker.compose.oneoff\"}}", "subweb"); err != nil {
		return fmt.Errorf("check subweb state before database update: %w", err)
	}
	mustStop, shouldRestart := false, false
	serviceState, err := maintenanceServiceState(running.String())
	if err != nil {
		return err
	}
	switch serviceState {
	case "", "exited", "created", "dead":
	case "running", "restarting":
		mustStop, shouldRestart = true, true
	case "paused":
		mustStop = true
	default:
		return errors.New("database update requires one service with a recognized state")
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	oneOffName := "subweb-dbop-" + hex.EncodeToString(random[:])
	if mustStop {
		if err := r.runCompose(ctx, r.EnvFile, r.Stdout, r.Stderr, "stop", "subweb"); err != nil {
			if !shouldRestart {
				return fmt.Errorf("stop paused service before database update: %w", err)
			}
			// A failed or canceled Compose command can still have stopped the service.
			// Attempt recovery independently of the canceled caller context.
			restartCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			defer cancel()
			upErr := r.runCompose(restartCtx, r.EnvFile, r.Stdout, r.Stderr, "up", "-d", "--no-build", "--pull", "never", "--wait", "subweb")
			if upErr != nil {
				upErr = fmt.Errorf("subweb restart failed after stop attempt: %w", upErr)
			}
			return errors.Join(fmt.Errorf("stop subweb before updating its database: %w", err), upErr)
		}
	}
	args := []string{"compose", "--env-file", r.EnvFile, "-f", "compose.yaml", "run", "--name", oneOffName, "--rm", "--no-deps", "-T", "--pull", "never", "--entrypoint", "/subweb"}
	args = append(args, options...)
	writeErr := r.Runner.Run(ctx, CommandSpec{
		Dir:    r.WorkDir,
		Name:   "docker",
		Args:   append(args, "subweb", command),
		Env:    sanitizedEnv(),
		Stdin:  input,
		Stdout: r.Stdout,
		Stderr: r.Stderr,
	})
	if ctx.Err() != nil {
		if cleanupErr := r.cleanupOneOff(ctx, oneOffName); cleanupErr != nil {
			return errors.Join(writeErr, ctx.Err(), fmt.Errorf("one-off cleanup failed, service left stopped: %w", cleanupErr))
		}
		writeErr = errors.Join(writeErr, ctx.Err())
	}
	var upErr error
	if shouldRestart {
		restartCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		upErr = r.runCompose(restartCtx, r.EnvFile, r.Stdout, r.Stderr, "up", "-d", "--no-build", "--pull", "never", "--wait", "subweb")
	}
	if writeErr != nil {
		writeErr = fmt.Errorf("container database update failed: %w", writeErr)
	}
	if upErr != nil {
		upErr = fmt.Errorf("subweb restart failed after database update attempt: %w", upErr)
	}
	return errors.Join(writeErr, upErr)
}

// VerifyLatestBackup verifies the newest complete automatic snapshot, reporting
// any newer snapshots whose checksum files are missing and staged checksums
// left behind by an interrupted backup publication.
func VerifyLatestBackup(backupDir string, diagnostics io.Writer) (string, error) {
	return VerifyLatestBackupContext(context.Background(), backupDir, diagnostics)
}
func VerifyLatestBackupContext(ctx context.Context, backupDir string, diagnostics io.Writer) (string, error) {
	// Wait for a concurrent publisher to finish the snapshot and its sidecar.
	lock, err := lockFileContext(ctx, filepath.Join(backupDir, backupLockName+".lock"), syscall.LOCK_SH)
	if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.EROFS) {
		return "", fmt.Errorf("lock backup directory for verification: %w", err)
	}
	defer lock.Release()
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), incompleteBackupPrefix) {
			fmt.Fprintf(diagnostics, "quarantined backup requires manual review: %q\n", filepath.Join(backupDir, entry.Name()))
		}
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".subweb-stale.sha256") {
			fmt.Fprintf(diagnostics, "staged backup checksum requires manual review: %q\n", filepath.Join(backupDir, entry.Name()))
		}
	}
	var newestIncomplete string
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if !isAutomaticBackupName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		path := filepath.Join(backupDir, entry.Name())
		// Missing sidecars are expected for interrupted publications. Invalid
		// sidecars and failed integrity checks remain verification errors.
		if _, err := os.Lstat(path + ".sha256"); errors.Is(err, os.ErrNotExist) {
			if newestIncomplete == "" {
				newestIncomplete = path
			}
			fmt.Fprintf(diagnostics, "skipping incomplete backup %q: missing checksum\n", path)
			continue
		} else if err != nil {
			return path, err
		}
		return path, verifyBackupFileContext(ctx, path)
	}
	if newestIncomplete != "" {
		return newestIncomplete, fmt.Errorf("backup %q: missing checksum and no complete automatic backup: %w", newestIncomplete, os.ErrNotExist)
	}
	return "", fmt.Errorf("no backup snapshots found in %s", backupDir)
}

func verifyBackupFile(snapshotPath string) error {
	return verifyBackupFileContext(context.Background(), snapshotPath)
}
func verifyBackupFileContext(ctx context.Context, snapshotPath string) error {
	_, cleanup, err := stageRestoreInputContext(ctx, snapshotPath)
	if err == nil {
		cleanup()
	}
	return err
}

func maintenanceServiceState(output string) (string, error) {
	state := ""
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\t", 2)
		if len(fields) == 2 && strings.EqualFold(strings.TrimSpace(fields[1]), "true") {
			return "", errors.New("cannot run database maintenance while a one-off subweb container exists; inspect and remove it first")
		}
		if state != "" {
			return "", errors.New("database maintenance requires one main subweb container")
		}
		state = strings.TrimSpace(fields[0])
	}
	return state, nil
}
func (r *Runtime) cleanupOneOff(ctx context.Context, name string) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	for {
		var diagnostics bytes.Buffer
		err := r.Runner.Run(cleanupCtx, CommandSpec{Dir: r.WorkDir, Name: "docker", Args: []string{"rm", "-f", name}, Env: sanitizedEnv(), Stdout: io.Discard, Stderr: &diagnostics})
		message := strings.ToLower(diagnostics.String())
		if err == nil || strings.Contains(message, "no such container") {
			return nil
		}
		if !strings.Contains(message, "already in progress") {
			return fmt.Errorf("remove maintenance container %s manually: %w", name, err)
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-cleanupCtx.Done():
			timer.Stop()
			return fmt.Errorf("cleanup timed out for %s: %w", name, cleanupCtx.Err())
		case <-timer.C:
		}
	}
}
