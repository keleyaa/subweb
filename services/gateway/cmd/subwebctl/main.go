package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/keleyaa/subweb/services/gateway/internal/ctl"
)

var buildVersion = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	ctx := context.Background()
	workDir, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "subwebctl error: %v\n", err)
		return 1
	}
	envFile := os.Getenv("SUBWEB_ENV_FILE")

	// Extract global flags before the subcommand.
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch {
		case args[0] == "-h" || args[0] == "--help":
			printUsage()
			return 0
		case args[0] == "--version":
			fmt.Printf("subwebctl %s\n", buildVersion)
			return 0
		case args[0] == "--dir" && len(args) >= 2:
			workDir = args[1]
			args = args[2:]
		case args[0] == "--env-file" && len(args) >= 2:
			envFile = args[1]
			args = args[2:]
		default:
			fmt.Fprintf(os.Stderr, "subwebctl error: unknown flag %q\n", args[0])
			printUsage()
			return 2
		}
	}

	if len(args) == 0 {
		printUsage()
		return 2
	}

	absDir, err := filepath.Abs(workDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "subwebctl error: %v\n", err)
		return 1
	}
	if envFile == "" {
		envFile = filepath.Join(absDir, ".env")
	} else if !filepath.IsAbs(envFile) {
		envFile = filepath.Join(absDir, envFile)
	}

	cmd := args[0]
	rest := args[1:]
	rt := &ctl.Runtime{
		WorkDir: absDir,
		EnvFile: envFile,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
	}

	switch cmd {
	case "init":
		if err := runInitCmd(ctx, absDir, envFile, rest); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl init error: %v\n", err)
			return 1
		}
	case "up":
		fs := flag.NewFlagSet("up", flag.ContinueOnError)
		noPull := fs.Bool("no-pull", false, "skip docker compose pull before starting")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if err := rt.Up(ctx, *noPull); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl up error: %v\n", err)
			return 1
		}
	case "down":
		if err := rt.Down(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl down error: %v\n", err)
			return 1
		}
	case "status":
		if err := rt.Status(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl status error: %v\n", err)
			return 1
		}
	case "logs":
		if err := rt.Logs(ctx, rest); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl logs error: %v\n", err)
			return 1
		}
	case "verify":
		if err := rt.Verify(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl verify error: %v\n", err)
			return 1
		}
	case "doctor":
		if err := rt.Doctor(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl doctor error: %v\n", err)
			return 1
		}
	case "upgrade":
		fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
		version := fs.String("version", "", "release tag vX.Y.Z resolved via GHCR OCI API")
		image := fs.String("image", "", "immutable Gateway image repository@sha256:digest")
		subconverterImage := fs.String("subconverter-image", "", "immutable SubConverter image repository@sha256:digest")
		imagesEnv := fs.String("images-env", "", "path to release deploy/images.env")
		lockFile := fs.String("lock", "", "path to deploy/versions.lock.json")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if err := rt.Upgrade(ctx, ctl.UpgradeOptions{
			Version:           *version,
			GatewayImage:      *image,
			SubConverterImage: *subconverterImage,
			ImagesEnvFile:     *imagesEnv,
			VersionLockFile:   *lockFile,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl upgrade error: %v\n", err)
			return 1
		}
	case "backup":
		fs := flag.NewFlagSet("backup", flag.ContinueOnError)
		output := fs.String("output", "", "absolute path for the verified RDB snapshot")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if err := rt.Backup(ctx, *output); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl backup error: %v\n", err)
			return 1
		}
	case "restore":
		fs := flag.NewFlagSet("restore", flag.ContinueOnError)
		backup := fs.String("backup", "", "absolute path to the verified RDB snapshot")
		confirm := fs.Bool("confirm-stop-writes", false, "confirm stopping writes during restore")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if err := rt.Restore(ctx, *backup, *confirm); err != nil {
			fmt.Fprintf(os.Stderr, "subwebctl restore error: %v\n", err)
			return 1
		}
	case "help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "subwebctl error: unknown command %q\n", cmd)
		printUsage()
		return 2
	}
	return 0
}

func runInitCmd(ctx context.Context, workDir, envFile string, args []string) error {
	for _, a := range args {
		if a == "--turnstile-secret-key" || strings.HasPrefix(a, "--turnstile-secret-key=") {
			return errors.New("Turnstile secret keys must be passed via --turnstile-secret-key-stdin, never in argv")
		}
	}

	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	opts := ctl.InitOptions{
		WorkDir: workDir,
		EnvFile: envFile,
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
	}
	fs.StringVar(&opts.AppDomain, "app-domain", "", "frontend hostname (APP_DOMAIN)")
	fs.StringVar(&opts.APIDomain, "api-domain", "", "conversion API hostname (API_DOMAIN)")
	fs.StringVar(&opts.APIURL, "api-url", "", "public API base URL (default https://<api-domain>)")
	fs.IntVar(&opts.Port, "subweb-port", 18080, "host loopback port bound by Gateway")
	fs.StringVar(&opts.TrustedProxyCIDR, "trusted-proxy-cidr", "", "optional trusted reverse-proxy CIDR")
	fs.BoolVar(&opts.CustomBackendEnabled, "custom-backend-enabled", true, "allow custom backend selection in UI")
	fs.BoolVar(&opts.ShortLinksEnabled, "short-links-enabled", true, "enable Linkvirel + Redis short-link layer")
	disableShortLinks := fs.Bool("disable-short-links", false, "run conversion-only two-service stack")
	fs.StringVar(&opts.ShortDomain, "short-domain", "", "short-link hostname (SHORT_DOMAIN)")
	fs.IntVar(&opts.ShortLinkTTLSeconds, "short-link-ttl", 7776000, "short-link TTL in seconds")
	fs.StringVar(&opts.TurnstileSiteKey, "turnstile-site-key", "", "Cloudflare Turnstile site key")
	fs.BoolVar(&opts.TurnstileSecretKeyStdin, "turnstile-secret-key-stdin", false, "read Cloudflare Turnstile secret key from stdin")
	fs.BoolVar(&opts.ManagedEnabled, "managed-subscriptions", false, "enable optional managed-subscriptions layer")
	fs.BoolVar(&opts.ManagedSnapshotsEnabled, "managed-snapshots", false, "allow cached snapshots for managed subscriptions")
	fs.StringVar(&opts.Version, "version", "", "release tag vX.Y.Z resolved via GHCR OCI API")
	fs.StringVar(&opts.GatewayImage, "image", "", "immutable Gateway image repository@sha256:digest")
	fs.StringVar(&opts.SubConverterImage, "subconverter-image", "", "immutable SubConverter image repository@sha256:digest")
	fs.StringVar(&opts.ImagesEnvFile, "images-env", "", "path to release deploy/images.env")
	fs.StringVar(&opts.VersionLockFile, "lock", "", "path to deploy/versions.lock.json")
	fs.BoolVar(&opts.RotateSecrets, "rotate-secrets", false, "rotate generated 64-hex internal secrets")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *disableShortLinks {
		opts.ShortLinksEnabled = false
	}
	if len(args) == 0 {
		opts.Interactive = true
	}

	res, err := ctl.RunInit(ctx, opts)
	if err != nil {
		return err
	}
	fmt.Printf("Configuration written to %s (COMPOSE_FILE=%s)\n", res.EnvFile, strings.Join(res.ComposeFiles, ":"))
	if res.LinkvirelFile != "" {
		fmt.Printf("Linkvirel configuration written to %s\n", res.LinkvirelFile)
	}
	if res.ManagedToken != "" {
		fmt.Println("Managed subscriptions enabled; keep MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN private inside .env (mode 0600).")
	}
	return nil
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `Usage: subwebctl [--dir PATH] [--env-file PATH] <command> [options]

Commands:
  init       Initialize or update .env (interactive with no args, or flag-driven)
  up         Validate .env, pull pinned images, and start the stack
  down       Stop and remove containers (preserves persistent volumes)
  status     Show service status
  logs       Show service logs
  verify     Validate Compose config and probe Gateway loopback /healthz
  doctor     Check Docker Engine, Compose v2, .env permissions, and sync state
  upgrade    Atomically upgrade pinned images with automatic rollback on failure
  backup     Create a verified Redis RDB short-link snapshot + SHA-256 checksum
  restore    Restore a verified Redis RDB snapshot (--confirm-stop-writes required)`)
}
