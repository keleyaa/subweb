package ctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/keleyaa/subweb/services/gateway/internal/config"
	"github.com/keleyaa/subweb/services/gateway/internal/hostname"
)

// InitOptions configures subwebctl init (both interactive and flag-driven).
type InitOptions struct {
	WorkDir                  string
	EnvFile                  string
	ImagesEnvFile            string
	VersionLockFile          string
	AppDomain                string
	APIDomain                string
	APIURL                   string
	Port                     int
	TrustedProxyCIDR         string
	CustomBackendEnabled     bool
	ShortLinksEnabled        bool
	ShortDomain              string
	ShortLinkTTLSeconds      int
	TurnstileSiteKey         string
	TurnstileSecretKey       string
	TurnstileSecretKeyStdin  bool
	ManagedEnabled           bool
	ManagedSnapshotsEnabled  bool
	Version                  string
	GatewayImage             string
	SubConverterImage        string
	RotateSecrets            bool
	Interactive              bool
	Resolver                 *OCIResolver
	Stdin                    io.Reader
	Stdout                   io.Writer
	Stderr                   io.Writer
}

// InitResult summarizes what subwebctl init wrote.
type InitResult struct {
	EnvFile       string
	LinkvirelFile string
	ComposeFiles  []string
	Images        ImageSet
	ManagedToken  string
	GeneratedNew  bool
}

// RunInit validates inputs, resolves immutable images, and writes .env (+ linkvirel.env).
func RunInit(ctx context.Context, opts InitOptions) (InitResult, error) {
	if opts.WorkDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return InitResult{}, err
		}
		opts.WorkDir = wd
	}
	if opts.EnvFile == "" {
		opts.EnvFile = filepath.Join(opts.WorkDir, ".env")
	}
	if opts.ImagesEnvFile == "" {
		candidate := filepath.Join(opts.WorkDir, "deploy", "images.env")
		if _, err := os.Stat(candidate); err == nil {
			opts.ImagesEnvFile = candidate
		}
	}
	if opts.VersionLockFile == "" {
		opts.VersionLockFile = filepath.Join(opts.WorkDir, "deploy", "versions.lock.json")
	}
	if opts.Port == 0 {
		opts.Port = 18080
	}
	if opts.ShortLinkTTLSeconds == 0 {
		opts.ShortLinkTTLSeconds = 7776000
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
	if opts.Resolver == nil {
		opts.Resolver = NewGHCRResolver()
	}

	if opts.Interactive {
		if err := runInteractiveWizard(ctx, &opts); err != nil {
			return InitResult{}, err
		}
	}

	if opts.TurnstileSecretKeyStdin {
		if !opts.ShortLinksEnabled {
			return InitResult{}, errors.New("--turnstile-secret-key-stdin requires short links to be enabled")
		}
		secret, err := readSingleLineSecret(opts.Stdin)
		if err != nil {
			return InitResult{}, fmt.Errorf("read Turnstile secret key from stdin: %w", err)
		}
		opts.TurnstileSecretKey = secret
	}

	if err := validateInitOptions(&opts); err != nil {
		return InitResult{}, err
	}

	images, err := resolveInitImages(ctx, &opts)
	if err != nil {
		return InitResult{}, err
	}

	lock, err := AcquireLock(opts.EnvFile)
	if err != nil {
		return InitResult{}, err
	}
	defer lock.Release()

	existing := make(map[string]string)
	if info, statErr := os.Lstat(opts.EnvFile); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return InitResult{}, errors.New("existing .env must be a regular, non-symlink file")
		}
		parsed, parseErr := ParseEnvFile(opts.EnvFile)
		if parseErr != nil {
			return InitResult{}, fmt.Errorf("parse existing .env: %w", parseErr)
		}
		existing = parsed
	} else if !os.IsNotExist(statErr) {
		return InitResult{}, statErr
	}

	secretOrNew := func(key string) (string, error) {
		if !opts.RotateSecrets && IsHex64(existing[key]) {
			return existing[key], nil
		}
		return RandomHex32()
	}

	composeFiles := ComposeFilesFor(opts.ShortLinksEnabled, opts.ManagedEnabled)
	envMap := map[string]string{
		"COMPOSE_PROJECT_NAME":   "subweb",
		"COMPOSE_FILE":           strings.Join(composeFiles, ":"),
		"APP_DOMAIN":             opts.AppDomain,
		"API_DOMAIN":             opts.APIDomain,
		"API_URL":                opts.APIURL,
		"SUBWEB_PORT":            strconv.Itoa(opts.Port),
		"CUSTOM_BACKEND_ENABLED": strconv.FormatBool(opts.CustomBackendEnabled),
		"SHORT_LINKS_ENABLED":    strconv.FormatBool(opts.ShortLinksEnabled),
		"SUBWEB_IMAGE":           images.Gateway,
		"SUBCONVERTER_IMAGE":     images.SubConverter,
	}
	if opts.TrustedProxyCIDR != "" {
		envMap["TRUSTED_PROXY_CIDR"] = opts.TrustedProxyCIDR
	}

	var linkvirelFile string
	if opts.ShortLinksEnabled {
		ipHashSecret, err := secretOrNew("IP_HASH_SECRET")
		if err != nil {
			return InitResult{}, err
		}
		linkvirelToken, err := secretOrNew("LINKVIREL_API_TOKEN")
		if err != nil {
			return InitResult{}, err
		}
		redisPassword, err := secretOrNew("SHORTLINK_REDIS_PASSWORD")
		if err != nil {
			return InitResult{}, err
		}
		ttl := strconv.Itoa(opts.ShortLinkTTLSeconds)
		envMap["SHORT_DOMAIN"] = opts.ShortDomain
		envMap["SHORT_LINK_TTL_SECONDS"] = ttl
		envMap["IP_HASH_SECRET"] = ipHashSecret
		envMap["LINKVIREL_API_TOKEN"] = linkvirelToken
		envMap["LINKVIREL_ENV_FILE"] = "./linkvirel.env"
		envMap["SHORTLINK_REDIS_PASSWORD"] = redisPassword
		envMap["TURNSTILE_SITE_KEY"] = opts.TurnstileSiteKey
		envMap["TURNSTILE_SECRET_KEY"] = opts.TurnstileSecretKey
		envMap["LINKVIREL_IMAGE"] = images.Linkvirel
		envMap["REDIS_IMAGE"] = images.Redis

		linkvirelContent, err := RenderLinkvirelEnv(opts.ShortDomain, linkvirelToken, redisPassword, ttl)
		if err != nil {
			return InitResult{}, err
		}
		linkvirelFile = filepath.Join(filepath.Dir(opts.EnvFile), "linkvirel.env")
		if err := WriteFileAtomic(linkvirelFile, linkvirelContent, 0o444); err != nil {
			return InitResult{}, fmt.Errorf("write linkvirel.env: %w", err)
		}
	}

	var managedToken string
	if opts.ManagedEnabled {
		token, err := secretOrNew("MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN")
		if err != nil {
			return InitResult{}, err
		}
		managedToken = token
		envMap["MANAGED_SUBSCRIPTIONS_ENABLED"] = "true"
		envMap["MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"] = token
		envMap["MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"] = strconv.FormatBool(opts.ManagedSnapshotsEnabled)
	}

	// Validate the generated configuration directly against Gateway's own config.Load.
	if err := validateWithGatewayConfig(envMap, opts.ManagedEnabled); err != nil {
		return InitResult{}, fmt.Errorf("generated configuration failed Gateway validation: %w", err)
	}

	rendered, err := RenderEnv(envMap)
	if err != nil {
		return InitResult{}, err
	}
	if err := WriteFileAtomic(opts.EnvFile, rendered, 0o600); err != nil {
		return InitResult{}, fmt.Errorf("write %s: %w", opts.EnvFile, err)
	}

	return InitResult{
		EnvFile:       opts.EnvFile,
		LinkvirelFile: linkvirelFile,
		ComposeFiles:  composeFiles,
		Images:        images,
		ManagedToken:  managedToken,
		GeneratedNew:  len(existing) == 0,
	}, nil
}

func validateInitOptions(opts *InitOptions) error {
	if !hostname.Valid(opts.AppDomain) {
		return fmt.Errorf("APP_DOMAIN %q must be a plain hostname", opts.AppDomain)
	}
	if !hostname.Valid(opts.APIDomain) {
		return fmt.Errorf("API_DOMAIN %q must be a plain hostname", opts.APIDomain)
	}
	if strings.EqualFold(opts.AppDomain, opts.APIDomain) {
		return errors.New("APP_DOMAIN and API_DOMAIN must be distinct")
	}
	if opts.APIURL == "" {
		opts.APIURL = "https://" + opts.APIDomain
	}
	if opts.Port < 1024 || opts.Port > 65535 {
		return fmt.Errorf("SUBWEB_PORT must be between 1024 and 65535 (got %d)", opts.Port)
	}
	if opts.TrustedProxyCIDR != "" {
		ip, ipNet, err := net.ParseCIDR(opts.TrustedProxyCIDR)
		if err != nil || !ip.Equal(ipNet.IP) {
			return fmt.Errorf("TRUSTED_PROXY_CIDR %q must be a canonical CIDR", opts.TrustedProxyCIDR)
		}
		ones, _ := ipNet.Mask.Size()
		if ones <= 0 {
			return errors.New("TRUSTED_PROXY_CIDR must not trust all addresses")
		}
	}
	if opts.ShortLinksEnabled {
		if !hostname.Valid(opts.ShortDomain) {
			return fmt.Errorf("SHORT_DOMAIN %q must be a plain hostname", opts.ShortDomain)
		}
		if strings.EqualFold(opts.ShortDomain, opts.AppDomain) || strings.EqualFold(opts.ShortDomain, opts.APIDomain) {
			return errors.New("SHORT_DOMAIN, APP_DOMAIN, and API_DOMAIN must be distinct")
		}
		if strings.TrimSpace(opts.TurnstileSiteKey) == "" {
			return errors.New("Turnstile Site Key is required when short links are enabled")
		}
		if strings.TrimSpace(opts.TurnstileSecretKey) == "" {
			return errors.New("Turnstile Secret Key is required when short links are enabled (pass via --turnstile-secret-key-stdin or interactive prompt)")
		}
		if opts.ShortLinkTTLSeconds < 60 || opts.ShortLinkTTLSeconds > 315_360_000 {
			return errors.New("SHORT_LINK_TTL_SECONDS must be between 60 and 315360000")
		}
	} else {
		if opts.ShortDomain != "" || opts.TurnstileSiteKey != "" || opts.TurnstileSecretKey != "" {
			return errors.New("SHORT_DOMAIN and Turnstile keys must not be set when short links are disabled")
		}
	}
	if opts.Version != "" && opts.GatewayImage != "" {
		return errors.New("--version and --image may not be used together")
	}
	return nil
}

func resolveInitImages(ctx context.Context, opts *InitOptions) (ImageSet, error) {
	var set ImageSet

	// 1. Load defaults from release bundle deploy/images.env if present.
	if opts.ImagesEnvFile != "" {
		loaded, err := LoadImagesEnv(opts.ImagesEnvFile)
		if err != nil {
			return ImageSet{}, err
		}
		set = loaded
	}

	// 2. Fallback to deploy/versions.lock.json for Linkvirel & Redis if needed.
	if opts.ShortLinksEnabled && (set.Linkvirel == "" || set.Redis == "") {
		lv, rd, err := LoadLockedExternalImages(opts.VersionLockFile)
		if err != nil {
			return ImageSet{}, err
		}
		if set.Linkvirel == "" {
			set.Linkvirel = lv
		}
		if set.Redis == "" {
			set.Redis = rd
		}
	}

	// 3. Apply explicit --version or --image / --subconverter-image overrides.
	if opts.Version != "" {
		gw, sc, err := opts.Resolver.ResolveRelease(ctx, opts.Version)
		if err != nil {
			return ImageSet{}, err
		}
		set.Gateway = gw
		set.SubConverter = sc
	}
	if opts.GatewayImage != "" {
		if err := ValidateImmutableImage(opts.GatewayImage); err != nil {
			return ImageSet{}, fmt.Errorf("--image: %w", err)
		}
		set.Gateway = opts.GatewayImage
	}
	if opts.SubConverterImage != "" {
		if err := ValidateImmutableImage(opts.SubConverterImage); err != nil {
			return ImageSet{}, fmt.Errorf("--subconverter-image: %w", err)
		}
		set.SubConverter = opts.SubConverterImage
	}

	if err := ValidateImmutableImage(set.Gateway); err != nil {
		return ImageSet{}, errors.New("Gateway image requires an immutable @sha256: digest (provide --version vX.Y.Z, --image, or deploy/images.env)")
	}
	if err := ValidateImmutableImage(set.SubConverter); err != nil {
		return ImageSet{}, errors.New("SubConverter image requires an immutable @sha256: digest (provide --version vX.Y.Z, --subconverter-image, or deploy/images.env)")
	}
	if opts.ShortLinksEnabled {
		if err := ValidateImmutableImage(set.Linkvirel); err != nil {
			return ImageSet{}, fmt.Errorf("Linkvirel image: %w", err)
		}
		if err := ValidateImmutableImage(set.Redis); err != nil {
			return ImageSet{}, fmt.Errorf("Redis image: %w", err)
		}
	}
	return set, nil
}

func validateWithGatewayConfig(envMap map[string]string, managedEnabled bool) error {
	lookup := func(key string) string {
		switch key {
		case "SUBCONVERTER_UPSTREAM":
			return "http://subconverter:25500"
		case "LINKVIREL_UPSTREAM":
			if envMap["SHORT_LINKS_ENABLED"] == "true" {
				return "http://linkvirel:28765"
			}
			return ""
		case "TURNSTILE_ENABLED":
			if envMap["SHORT_LINKS_ENABLED"] == "true" {
				return "true"
			}
			return "false"
		case "MANAGED_SUBSCRIPTIONS_DIRECTORY":
			if managedEnabled {
				return "/app/managed-subscriptions"
			}
			return ""
		default:
			return envMap[key]
		}
	}
	_, err := config.Load(lookup)
	return err
}

func runInteractiveWizard(ctx context.Context, opts *InitOptions) error {
	reader := bufio.NewReader(opts.Stdin)
	prompt := func(label, defaultVal string) (string, error) {
		if defaultVal != "" {
			fmt.Fprintf(opts.Stderr, "%s [%s]: ", label, defaultVal)
		} else {
			fmt.Fprintf(opts.Stderr, "%s: ", label)
		}
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return defaultVal, nil
		}
		return val, nil
	}

	var err error
	if opts.AppDomain == "" {
		opts.AppDomain, err = prompt("APP domain", "")
		if err != nil {
			return err
		}
	}
	if opts.APIDomain == "" {
		opts.APIDomain, err = prompt("API domain", "")
		if err != nil {
			return err
		}
	}
	if !hostname.Valid(opts.AppDomain) || !hostname.Valid(opts.APIDomain) || strings.EqualFold(opts.AppDomain, opts.APIDomain) {
		return errors.New("APP and API domains must be distinct valid hostnames")
	}

	shortChoice, err := prompt("Enable short links (true/false)", "true")
	if err != nil {
		return err
	}
	switch shortChoice {
	case "true":
		opts.ShortLinksEnabled = true
	case "false":
		opts.ShortLinksEnabled = false
	default:
		return errors.New("expected true or false for short links")
	}

	if opts.ShortLinksEnabled {
		opts.ShortDomain, err = prompt("SHORT domain", "")
		if err != nil {
			return err
		}
		opts.TurnstileSiteKey, err = prompt("Turnstile Site Key", "")
		if err != nil {
			return err
		}
	}

	managedChoice, err := prompt("Enable managed subscriptions (true/false)", "false")
	if err != nil {
		return err
	}
	opts.ManagedEnabled = managedChoice == "true"

	opts.TrustedProxyCIDR, err = prompt("Trusted proxy CIDR (optional)", "")
	if err != nil {
		return err
	}

	// Only ask for release version if images aren't already bundled in deploy/images.env.
	if opts.ImagesEnvFile == "" && opts.Version == "" && opts.GatewayImage == "" {
		opts.Version, err = prompt("Release version (vX.Y.Z)", "")
		if err != nil {
			return err
		}
	}

	images, err := resolveInitImages(ctx, opts)
	if err != nil {
		return err
	}
	opts.GatewayImage = images.Gateway
	opts.SubConverterImage = images.SubConverter
	opts.Version = ""

	fmt.Fprintln(opts.Stderr, "\nDeployment summary")
	fmt.Fprintf(opts.Stderr, "  APP domain: %s\n", opts.AppDomain)
	fmt.Fprintf(opts.Stderr, "  API domain: %s\n", opts.APIDomain)
	fmt.Fprintf(opts.Stderr, "  Short links: %v\n", opts.ShortLinksEnabled)
	if opts.ShortLinksEnabled {
		fmt.Fprintf(opts.Stderr, "  SHORT domain: %s\n", opts.ShortDomain)
	}
	fmt.Fprintf(opts.Stderr, "  Managed subscriptions: %v\n", opts.ManagedEnabled)
	fmt.Fprintf(opts.Stderr, "  Gateway image: %s\n", images.Gateway)
	fmt.Fprintf(opts.Stderr, "  SubConverter image: %s\n", images.SubConverter)

	confirm, err := prompt("Continue with this deployment (yes/no)", "no")
	if err != nil {
		return err
	}
	if confirm != "yes" {
		return errors.New("deployment cancelled")
	}

	if opts.ShortLinksEnabled && opts.TurnstileSecretKey == "" {
		secret, err := readHiddenTTYSecret(opts.Stderr)
		if err != nil {
			return err
		}
		opts.TurnstileSecretKey = secret
	}
	return nil
}

func readSingleLineSecret(r io.Reader) (string, error) {
	scanner := bufio.NewScanner(r)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return "", err
		}
		return "", errors.New("empty secret on stdin")
	}
	secret := strings.TrimSpace(scanner.Text())
	if secret == "" {
		return "", errors.New("empty secret on stdin")
	}
	return secret, nil
}

func readHiddenTTYSecret(stderr io.Writer) (string, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", errors.New("Turnstile Secret Key requires an interactive terminal (/dev/tty)")
	}
	defer tty.Close()

	fmt.Fprint(tty, "Turnstile Secret Key (hidden): ")
	disable := exec.Command("stty", "-echo")
	disable.Stdin = tty
	if err := disable.Run(); err != nil {
		return "", errors.New("unable to hide terminal echo for Turnstile Secret Key")
	}
	defer func() {
		restore := exec.Command("stty", "echo")
		restore.Stdin = tty
		_ = restore.Run()
		fmt.Fprintln(tty)
	}()

	secret, err := readSingleLineSecret(tty)
	if err != nil {
		return "", fmt.Errorf("read Turnstile Secret Key: %w", err)
	}
	_ = stderr
	return secret, nil
}
