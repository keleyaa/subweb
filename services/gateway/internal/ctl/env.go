package ctl

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// Lock holds an advisory POSIX flock on a deployment state file.
type Lock struct {
	file *os.File
	path string
}

// AcquireLock locks <target>.lock exclusively using flock.
func AcquireLock(target string) (*Lock, error) {
	lockPath := target + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("create lock directory: %w", err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("deployment state is locked by another process (%s): %w", lockPath, err)
	}
	return &Lock{file: f, path: lockPath}, nil
}

// Release unlocks and closes the flock handle.
func (l *Lock) Release() {
	if l == nil || l.file == nil {
		return
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}

// RequireSecureEnvFile verifies that path is a regular, non-symlink file with mode 0600.
func RequireSecureEnvFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("production .env is required: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("production .env must be a regular, non-symlink file")
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		return fmt.Errorf("production .env must have mode 0600 (got %04o)", perm)
	}
	return nil
}

// ParseEnvFile reads KEY=VALUE lines from an env file. Duplicate keys are rejected.
func ParseEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseEnv(f)
}

// ParseEnv parses KEY=VALUE lines from r.
func ParseEnv(r io.Reader) (map[string]string, error) {
	values := make(map[string]string)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("invalid env syntax on line %d", lineNo)
		}
		key := strings.TrimSpace(line[:eq])
		val := line[eq+1:]
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("duplicate env key %q on line %d", key, lineNo)
		}
		values[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

// WriteFileAtomic writes content to a sibling temp file, sets perm, syncs, and renames.
func WriteFileAtomic(path string, content []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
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
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// RenderEnv serializes env values in a deterministic, clean order.
func RenderEnv(values map[string]string) ([]byte, error) {
	preferredOrder := []string{
		"COMPOSE_PROJECT_NAME",
		"COMPOSE_FILE",
		"APP_DOMAIN",
		"API_DOMAIN",
		"API_URL",
		"SUBWEB_PORT",
		"TRUSTED_PROXY_CIDR",
		"CUSTOM_BACKEND_ENABLED",
		"SHORT_LINKS_ENABLED",
		"SHORT_DOMAIN",
		"SHORT_LINK_TTL_SECONDS",
		"IP_HASH_SECRET",
		"LINKVIREL_API_TOKEN",
		"LINKVIREL_ENV_FILE",
		"SHORTLINK_REDIS_PASSWORD",
		"TURNSTILE_SITE_KEY",
		"TURNSTILE_SECRET_KEY",
		"MANAGED_SUBSCRIPTIONS_ENABLED",
		"MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN",
		"MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS",
		"SUBWEB_IMAGE",
		"SUBCONVERTER_IMAGE",
		"LINKVIREL_IMAGE",
		"REDIS_IMAGE",
	}

	seen := make(map[string]bool, len(values))
	var b strings.Builder
	b.WriteString("# Managed by subwebctl. Keep mode 0600 and never commit to Git.\n")
	writePair := func(k, v string) error {
		if hasControlChars(k) || hasControlChars(v) {
			return fmt.Errorf("env value for %q contains control characters", k)
		}
		fmt.Fprintf(&b, "%s=%s\n", k, v)
		return nil
	}

	for _, k := range preferredOrder {
		if v, ok := values[k]; ok {
			seen[k] = true
			if err := writePair(k, v); err != nil {
				return nil, err
			}
		}
	}

	extraKeys := make([]string, 0, len(values))
	for k := range values {
		if !seen[k] {
			extraKeys = append(extraKeys, k)
		}
	}
	sort.Strings(extraKeys)
	for _, k := range extraKeys {
		if err := writePair(k, values[k]); err != nil {
			return nil, err
		}
	}

	return []byte(b.String()), nil
}

// RenderLinkvirelEnv renders the read-only Linkvirel .env file mounted at /app/.env.
func RenderLinkvirelEnv(shortDomain, apiToken, redisPassword, ttlSeconds string) ([]byte, error) {
	for name, val := range map[string]string{
		"SHORT_DOMAIN":             shortDomain,
		"LINKVIREL_API_TOKEN":      apiToken,
		"SHORTLINK_REDIS_PASSWORD": redisPassword,
		"SHORT_LINK_TTL_SECONDS":   ttlSeconds,
	} {
		if val == "" || hasControlChars(val) {
			return nil, fmt.Errorf("invalid %s for linkvirel.env", name)
		}
	}
	content := fmt.Sprintf(`LINKVIREL_CORS_ENABLED=false
LINKVIREL_PUBLIC_BASE_URLS='["https://%s"]'
LINKVIREL_REDIS_HOST=redis
LINKVIREL_REDIS_PORT=6379
LINKVIREL_REDIS_DB=0
LINKVIREL_REDIS_PASSWORD=%s
LINKVIREL_PORT=28765
LINKVIREL_API_TOKEN=%s
LINKVIREL_SHORT_TTL_SECS=%s
LINKVIREL_REDIRECT_STATUS=302
LINKVIREL_CACHE_CAPACITY=5000
LINKVIREL_REDIS_CONNECTIONS=2
LINKVIREL_REDIS_MAX_INFLIGHT=256
LINKVIREL_MAX_CONCURRENT_REQUESTS=512
LINKVIREL_LOG_FILTER=warn,linkvirel=info
`, shortDomain, redisPassword, apiToken, ttlSeconds)
	return []byte(content), nil
}

// ComposeFilesFor returns the ordered Compose files for the chosen feature flags.
func ComposeFilesFor(shortLinksEnabled, managedEnabled bool) []string {
	files := []string{"compose.yaml"}
	if shortLinksEnabled {
		files = append(files, "compose.shortlinks.yaml")
	}
	if managedEnabled {
		files = append(files, "compose.managed.yaml")
	}
	return files
}

// RandomHex32 generates a cryptographically secure 64-character lowercase hex secret.
func RandomHex32() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// IsHex64 reports whether s is a 64-character hexadecimal string.
func IsHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
