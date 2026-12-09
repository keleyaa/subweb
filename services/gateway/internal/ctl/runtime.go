package ctl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CommandSpec describes an external command executed by subwebctl.
type CommandSpec struct {
	Dir    string
	Name   string
	Args   []string
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Runner abstracts external command execution for deterministic testing.
type Runner interface {
	Run(ctx context.Context, spec CommandSpec) error
}

// ExecRunner executes commands via os/exec.
type ExecRunner struct{}

// Run executes spec using os/exec.
func (ExecRunner) Run(ctx context.Context, spec CommandSpec) error {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	cmd.Dir = spec.Dir
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	cmd.Stdin = spec.Stdin
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	return cmd.Run()
}

// Runtime coordinates Docker Compose lifecycle operations for a deployment directory.
type Runtime struct {
	WorkDir    string
	EnvFile    string
	Runner     Runner
	HTTPClient *http.Client
	Resolver   *OCIResolver
	Stdout     io.Writer
	Stderr     io.Writer
}

func (r *Runtime) defaults() {
	if r.Runner == nil {
		r.Runner = ExecRunner{}
	}
	if r.HTTPClient == nil {
		r.HTTPClient = &http.Client{Timeout: 5 * time.Second}
	}
	if r.Resolver == nil {
		r.Resolver = NewGHCRResolver()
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

func (r *Runtime) loadValidatedEnv() (map[string]string, error) {
	if err := RequireSecureEnvFile(r.EnvFile); err != nil {
		return nil, err
	}
	envMap, err := ParseEnvFile(r.EnvFile)
	if err != nil {
		return nil, err
	}
	managed := envMap["MANAGED_SUBSCRIPTIONS_ENABLED"] == "true"
	if err := validateWithGatewayConfig(envMap, managed); err != nil {
		return nil, fmt.Errorf(".env failed Gateway config validation: %w", err)
	}
	for _, key := range []string{"SUBWEB_IMAGE", "SUBCONVERTER_IMAGE"} {
		if err := ValidateImmutableImage(envMap[key]); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
	}
	if envMap["SHORT_LINKS_ENABLED"] != "false" {
		for _, key := range []string{"LINKVIREL_IMAGE", "REDIS_IMAGE"} {
			if err := ValidateImmutableImage(envMap[key]); err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	return envMap, nil
}

func (r *Runtime) composeArgs(envFile string, envMap map[string]string, extra ...string) []string {
	files := composeFilesFromEnv(envMap)
	args := []string{"compose", "--env-file", envFile}
	for _, f := range files {
		args = append(args, "-f", f)
	}
	return append(args, extra...)
}

func composeFilesFromEnv(envMap map[string]string) []string {
	if raw := strings.TrimSpace(envMap["COMPOSE_FILE"]); raw != "" {
		parts := strings.Split(raw, ":")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	shortEnabled := envMap["SHORT_LINKS_ENABLED"] != "false"
	managedEnabled := envMap["MANAGED_SUBSCRIPTIONS_ENABLED"] == "true"
	return ComposeFilesFor(shortEnabled, managedEnabled)
}

func (r *Runtime) runCompose(ctx context.Context, envFile string, envMap map[string]string, stdout, stderr io.Writer, extra ...string) error {
	return r.Runner.Run(ctx, CommandSpec{
		Dir:    r.WorkDir,
		Name:   "docker",
		Args:   r.composeArgs(envFile, envMap, extra...),
		Stdout: stdout,
		Stderr: stderr,
	})
}

// Up validates .env, pulls immutable images (unless noPull), and brings the stack up healthy.
func (r *Runtime) Up(ctx context.Context, noPull bool) error {
	r.defaults()
	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()

	envMap, err := r.loadValidatedEnv()
	if err != nil {
		return err
	}
	if err := r.runCompose(ctx, r.EnvFile, envMap, io.Discard, r.Stderr, "config", "--quiet"); err != nil {
		return fmt.Errorf("compose config validation failed: %w", err)
	}
	if !noPull {
		if err := r.runCompose(ctx, r.EnvFile, envMap, r.Stdout, r.Stderr, "pull"); err != nil {
			return fmt.Errorf("pull images: %w", err)
		}
	}
	return r.runCompose(ctx, r.EnvFile, envMap, r.Stdout, r.Stderr, "up", "-d", "--no-build", "--pull", "never", "--remove-orphans", "--wait")
}

// Down stops and removes containers without touching persistent volumes.
func (r *Runtime) Down(ctx context.Context) error {
	r.defaults()
	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()

	envMap, err := r.loadValidatedEnv()
	if err != nil {
		return err
	}
	return r.runCompose(ctx, r.EnvFile, envMap, r.Stdout, r.Stderr, "down", "--remove-orphans")
}

// Status shows container status.
func (r *Runtime) Status(ctx context.Context) error {
	r.defaults()
	envMap, err := r.loadValidatedEnv()
	if err != nil {
		return err
	}
	return r.runCompose(ctx, r.EnvFile, envMap, r.Stdout, r.Stderr, "ps")
}

// Logs streams compose logs.
func (r *Runtime) Logs(ctx context.Context, extraArgs []string) error {
	r.defaults()
	envMap, err := r.loadValidatedEnv()
	if err != nil {
		return err
	}
	args := append([]string{"logs"}, extraArgs...)
	return r.runCompose(ctx, r.EnvFile, envMap, r.Stdout, r.Stderr, args...)
}

// Verify validates compose configuration and probes the loopback Gateway health endpoint.
func (r *Runtime) Verify(ctx context.Context) error {
	r.defaults()
	envMap, err := r.loadValidatedEnv()
	if err != nil {
		return err
	}
	if err := r.runCompose(ctx, r.EnvFile, envMap, io.Discard, r.Stderr, "config", "--quiet"); err != nil {
		return fmt.Errorf("compose config invalid: %w", err)
	}
	port := envMap["SUBWEB_PORT"]
	if port == "" {
		port = "18080"
	}
	url := fmt.Sprintf("http://127.0.0.1:%s/healthz", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Host = envMap["APP_DOMAIN"]
	resp, err := r.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("gateway loopback healthcheck failed (%s): %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("gateway healthcheck returned HTTP %d", resp.StatusCode)
	}
	fmt.Fprintf(r.Stdout, "subweb verification passed (127.0.0.1:%s)\n", port)
	return nil
}

// Doctor checks Docker Engine, Compose v2, .env security, compose files, and linkvirel.env sync.
func (r *Runtime) Doctor(ctx context.Context) error {
	r.defaults()
	var buf bytes.Buffer
	if err := r.Runner.Run(ctx, CommandSpec{Dir: r.WorkDir, Name: "docker", Args: []string{"version", "--format", "{{.Server.Version}}"}, Stdout: &buf, Stderr: r.Stderr}); err != nil {
		return fmt.Errorf("docker engine unavailable: %w", err)
	}
	if err := r.Runner.Run(ctx, CommandSpec{Dir: r.WorkDir, Name: "docker", Args: []string{"compose", "version"}, Stdout: io.Discard, Stderr: r.Stderr}); err != nil {
		return fmt.Errorf("docker compose v2 unavailable: %w", err)
	}
	envMap, err := r.loadValidatedEnv()
	if err != nil {
		return err
	}
	for _, f := range composeFilesFromEnv(envMap) {
		p := f
		if !filepath.IsAbs(p) {
			p = filepath.Join(r.WorkDir, f)
		}
		if _, err := os.Stat(p); err != nil {
			return fmt.Errorf("missing compose file %s: %w", f, err)
		}
	}
	if envMap["SHORT_LINKS_ENABLED"] != "false" {
		lvPath := envMap["LINKVIREL_ENV_FILE"]
		if lvPath == "" {
			lvPath = "./linkvirel.env"
		}
		if !filepath.IsAbs(lvPath) {
			lvPath = filepath.Join(r.WorkDir, lvPath)
		}
		lvMap, err := ParseEnvFile(lvPath)
		if err != nil {
			return fmt.Errorf("read linkvirel.env: %w", err)
		}
		if lvMap["LINKVIREL_API_TOKEN"] != envMap["LINKVIREL_API_TOKEN"] || lvMap["LINKVIREL_REDIS_PASSWORD"] != envMap["SHORTLINK_REDIS_PASSWORD"] {
			return errors.New("linkvirel.env secrets are out of sync with .env; re-run subwebctl init")
		}
	}
	if err := r.runCompose(ctx, r.EnvFile, envMap, io.Discard, r.Stderr, "config", "--quiet"); err != nil {
		return fmt.Errorf("compose config invalid: %w", err)
	}
	fmt.Fprintf(r.Stdout, "doctor passed (docker=%s, compose_files=%s)\n", strings.TrimSpace(buf.String()), strings.Join(composeFilesFromEnv(envMap), ","))
	return nil
}

// UpgradeOptions specifies target release images for subwebctl upgrade.
type UpgradeOptions struct {
	Version           string
	GatewayImage      string
	SubConverterImage string
	ImagesEnvFile     string
	VersionLockFile   string
}

// Upgrade atomically upgrades immutable images and rolls back the stack if health checks fail.
func (r *Runtime) Upgrade(ctx context.Context, opts UpgradeOptions) error {
	r.defaults()
	if opts.Version != "" && opts.GatewayImage != "" {
		return errors.New("--version and --image may not be used together")
	}

	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()

	currentEnv, err := r.loadValidatedEnv()
	if err != nil {
		return err
	}

	nextEnv := make(map[string]string, len(currentEnv))
	for k, v := range currentEnv {
		nextEnv[k] = v
	}

	if opts.ImagesEnvFile != "" {
		loaded, err := LoadImagesEnv(opts.ImagesEnvFile)
		if err != nil {
			return err
		}
		if loaded.Gateway != "" {
			nextEnv["SUBWEB_IMAGE"] = loaded.Gateway
		}
		if loaded.SubConverter != "" {
			nextEnv["SUBCONVERTER_IMAGE"] = loaded.SubConverter
		}
		if currentEnv["SHORT_LINKS_ENABLED"] != "false" {
			if loaded.Linkvirel != "" {
				nextEnv["LINKVIREL_IMAGE"] = loaded.Linkvirel
			}
			if loaded.Redis != "" {
				nextEnv["REDIS_IMAGE"] = loaded.Redis
			}
		}
	}
	if opts.Version != "" {
		gw, sc, err := r.Resolver.ResolveRelease(ctx, opts.Version)
		if err != nil {
			return err
		}
		nextEnv["SUBWEB_IMAGE"] = gw
		nextEnv["SUBCONVERTER_IMAGE"] = sc
	}
	if opts.GatewayImage != "" {
		if err := ValidateImmutableImage(opts.GatewayImage); err != nil {
			return fmt.Errorf("--image: %w", err)
		}
		nextEnv["SUBWEB_IMAGE"] = opts.GatewayImage
	}
	if opts.SubConverterImage != "" {
		if err := ValidateImmutableImage(opts.SubConverterImage); err != nil {
			return fmt.Errorf("--subconverter-image: %w", err)
		}
		nextEnv["SUBCONVERTER_IMAGE"] = opts.SubConverterImage
	}
	if opts.VersionLockFile != "" && currentEnv["SHORT_LINKS_ENABLED"] != "false" {
		lv, rd, err := LoadLockedExternalImages(opts.VersionLockFile)
		if err != nil {
			return err
		}
		nextEnv["LINKVIREL_IMAGE"] = lv
		nextEnv["REDIS_IMAGE"] = rd
	}

	stagedBytes, err := RenderEnv(nextEnv)
	if err != nil {
		return err
	}
	stagedPath := r.EnvFile + ".upgrade.tmp"
	if err := WriteFileAtomic(stagedPath, stagedBytes, 0o600); err != nil {
		return err
	}
	defer os.Remove(stagedPath)

	// Validate both current and staged compose configurations before pulling.
	if err := r.runCompose(ctx, r.EnvFile, currentEnv, io.Discard, r.Stderr, "config", "--quiet"); err != nil {
		return fmt.Errorf("current compose configuration is invalid: %w", err)
	}
	if err := r.runCompose(ctx, stagedPath, nextEnv, io.Discard, r.Stderr, "config", "--quiet"); err != nil {
		return fmt.Errorf("target compose configuration is invalid: %w", err)
	}
	if err := r.runCompose(ctx, stagedPath, nextEnv, r.Stdout, r.Stderr, "pull"); err != nil {
		return fmt.Errorf("pull target release images: %w", err)
	}

	if err := r.runCompose(ctx, stagedPath, nextEnv, r.Stdout, r.Stderr, "up", "-d", "--no-build", "--pull", "never", "--remove-orphans", "--wait"); err != nil {
		fmt.Fprintln(r.Stderr, "Upgrade failed; rolling back to previous stack without deleting volumes...")
		if rbErr := r.runCompose(ctx, r.EnvFile, currentEnv, r.Stdout, r.Stderr, "up", "-d", "--no-build", "--pull", "never", "--remove-orphans", "--wait"); rbErr != nil {
			return fmt.Errorf("upgrade failed (%w) and automatic rollback failed (%v)", err, rbErr)
		}
		return fmt.Errorf("upgrade failed and previous stack was restored: %w", err)
	}

	if err := os.Rename(stagedPath, r.EnvFile); err != nil {
		return fmt.Errorf("publish upgraded .env: %w", err)
	}
	fmt.Fprintln(r.Stdout, "Upgrade verified and saved.")
	return nil
}
