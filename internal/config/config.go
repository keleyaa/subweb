// Package config parses and validates the unified Subweb runtime configuration.
package config

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultListenAddr                 = "0.0.0.0:8080"
	DefaultHostPort                   = 18080
	DefaultDataDir                    = "/data"
	DefaultShortLinkMaxActive         = 100_000
	DefaultShortLinkTTL               = 90 * 24 * time.Hour
	DefaultConversionRateLimit        = 20
	DefaultConversionRateWindow       = time.Minute
	DefaultConversionRateMaxKeys      = 16384
	DefaultConversionMaxRequestBytes  = 16 << 10
	DefaultConversionMaxResponseBytes = 8 << 20
	DefaultConversionRequestTimeout   = 12 * time.Second
	DefaultConversionDNSTimeout       = 2500 * time.Millisecond
	DefaultConversionConnectTimeout   = 5 * time.Second
	DefaultConversionMaxConcurrency   = 8
	DefaultConversionMaxPerIP         = 3
	DefaultShortCreateLimit           = 10
	DefaultShortCreateWindow          = 10 * time.Minute
	DefaultShortDailyLimit            = 50
	DefaultShortDailyWindow           = 24 * time.Hour
	DefaultShortDailyMaxKeys          = 65536
	DefaultShortResolveLimit          = 60
	DefaultShortResolveWindow         = 10 * time.Second
	DefaultTurnstileTimeout           = 3 * time.Second
	DefaultRulesetCacheMaxEntries     = 128
	DefaultRulesetCacheMaxBytes       = 32 << 20
	DefaultRulesetCacheTTL            = 30 * time.Minute
)

// Config holds the immutable runtime settings for a single-binary Subweb server.
type Config struct {
	ListenAddr         string
	HostPort           int
	LogLevel           string
	DataDir            string
	AllowEmptyDatabase bool

	AppDomain            string
	AppOrigin            string
	APIDomain            string
	ShortDomain          string
	ShortOrigin          string
	APIURL               string
	CustomBackendEnabled bool
	TrustedProxyCIDR     *net.IPNet

	ShortLinksEnabled       bool
	ShortLinkTTL            time.Duration
	ShortLinkMaxActive      int
	ManagedLinksEnabled     bool
	ManagedLinksAdminToken  string
	ManagedSnapshotsEnabled bool

	IPHashSecret       []byte
	TurnstileEnabled   bool
	TurnstileSiteKey   string
	TurnstileSecretKey string
	TurnstileTimeout   time.Duration

	ConversionRateLimit        int
	ConversionRateWindow       time.Duration
	ConversionRateMaxKeys      int
	ConversionMaxRequestBytes  int64
	ConversionMaxResponseBytes int64
	ConversionRequestTimeout   time.Duration
	ConversionDNSTimeout       time.Duration
	ConversionConnectTimeout   time.Duration
	ConversionMaxConcurrency   int
	ConversionMaxPerIP         int

	ShortLinkCreateLimit   int
	ShortLinkCreateWindow  time.Duration
	ShortLinkDailyLimit    int
	ShortLinkDailyWindow   time.Duration
	ShortLinkDailyMaxKeys  int
	ShortLinkResolveLimit  int
	ShortLinkResolveWindow time.Duration

	RulesetCacheMaxEntries int
	RulesetCacheMaxBytes   int64
	RulesetCacheTTL        time.Duration
}

// ValidHostname checks whether host is a strict RFC 1123 ASCII DNS hostname (no port, no trailing dot).
func ValidHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 || strings.HasSuffix(host, ".") {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !isAlphaNum && c != '-' {
				return false
			}
		}
	}
	tld := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(tld); i++ {
		if tld[i] < '0' || tld[i] > '9' {
			allDigits = false
			break
		}
	}
	return !allDigits
}

// IsHex64 reports whether s is a lowercase 64-character hexadecimal token (32 bytes).
func IsHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// IsPlaceholderHex64 identifies the all-zero example value, not general hex tokens.
func IsPlaceholderHex64(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0") == ""
}

// ValidateTurnstileKeys also checks a pair staged before short links are enabled.
func ValidateTurnstileKeys(site, secret string) error {
	if strings.TrimSpace(site) != site || strings.TrimSpace(secret) != secret {
		return errors.New("Turnstile keys must not contain leading or trailing whitespace")
	}
	if site == "" || secret == "" {
		return errors.New("TURNSTILE_SITE_KEY and TURNSTILE_SECRET_KEY are required when TURNSTILE_ENABLED=true")
	}
	return nil
}

// validListenHostname accepts local single-label and fully qualified DNS names.
func validListenHostname(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

// Load parses and validates runtime configuration from an environment lookup function.
func Load(getenv func(string) string) (Config, error) {
	if getenv == nil {
		return Config{}, errors.New("config: getenv is nil")
	}
	get := func(key string) string {
		return strings.TrimSpace(getenv(key))
	}

	cfg := Config{
		ListenAddr:                 DefaultListenAddr,
		HostPort:                   DefaultHostPort,
		LogLevel:                   "info",
		DataDir:                    DefaultDataDir,
		CustomBackendEnabled:       true,
		ShortLinksEnabled:          true,
		ShortLinkTTL:               DefaultShortLinkTTL,
		ShortLinkMaxActive:         DefaultShortLinkMaxActive,
		TurnstileEnabled:           true,
		TurnstileTimeout:           DefaultTurnstileTimeout,
		ConversionRateLimit:        DefaultConversionRateLimit,
		ConversionRateWindow:       DefaultConversionRateWindow,
		ConversionRateMaxKeys:      DefaultConversionRateMaxKeys,
		ConversionMaxRequestBytes:  DefaultConversionMaxRequestBytes,
		ConversionMaxResponseBytes: DefaultConversionMaxResponseBytes,
		ConversionRequestTimeout:   DefaultConversionRequestTimeout,
		ConversionDNSTimeout:       DefaultConversionDNSTimeout,
		ConversionConnectTimeout:   DefaultConversionConnectTimeout,
		ConversionMaxConcurrency:   DefaultConversionMaxConcurrency,
		ConversionMaxPerIP:         DefaultConversionMaxPerIP,
		ShortLinkCreateLimit:       DefaultShortCreateLimit,
		ShortLinkCreateWindow:      DefaultShortCreateWindow,
		ShortLinkDailyLimit:        DefaultShortDailyLimit,
		ShortLinkDailyWindow:       DefaultShortDailyWindow,
		ShortLinkDailyMaxKeys:      DefaultShortDailyMaxKeys,
		ShortLinkResolveLimit:      DefaultShortResolveLimit,
		ShortLinkResolveWindow:     DefaultShortResolveWindow,
		RulesetCacheMaxEntries:     DefaultRulesetCacheMaxEntries,
		RulesetCacheMaxBytes:       DefaultRulesetCacheMaxBytes,
		RulesetCacheTTL:            DefaultRulesetCacheTTL,
	}

	if v := get("LISTEN_ADDR"); v != "" {
		host, portStr, err := net.SplitHostPort(v)
		if err != nil {
			return Config{}, fmt.Errorf("LISTEN_ADDR %q must be host:port", v)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return Config{}, fmt.Errorf("LISTEN_ADDR port %q must be 1..65535", portStr)
		}
		if host != "" && net.ParseIP(host) == nil && !validListenHostname(host) {
			return Config{}, fmt.Errorf("LISTEN_ADDR host %q must be an IP or valid hostname", host)
		}
		cfg.ListenAddr = v
	}

	if v := get("SUBWEB_PORT"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return Config{}, fmt.Errorf("SUBWEB_PORT %q must be a host mapping port in 1..65535", v)
		}
		cfg.HostPort = p
	}

	if v := strings.ToLower(get("LOG_LEVEL")); v != "" {
		switch v {
		case "debug", "info", "warn", "error":
			cfg.LogLevel = v
		default:
			return Config{}, fmt.Errorf("LOG_LEVEL %q must be debug, info, warn, or error", v)
		}
	}

	if v := get("DATA_DIR"); v != "" {
		cfg.DataDir = v
	}

	cfg.AppDomain = strings.ToLower(get("APP_DOMAIN"))
	if !ValidHostname(cfg.AppDomain) {
		return Config{}, fmt.Errorf("APP_DOMAIN %q must be a valid ASCII hostname", cfg.AppDomain)
	}
	cfg.APIDomain = strings.ToLower(get("API_DOMAIN"))
	if !ValidHostname(cfg.APIDomain) {
		return Config{}, fmt.Errorf("API_DOMAIN %q must be a valid ASCII hostname", cfg.APIDomain)
	}
	if strings.EqualFold(cfg.AppDomain, cfg.APIDomain) {
		return Config{}, errors.New("APP_DOMAIN and API_DOMAIN must be distinct hostnames")
	}
	cfg.AppOrigin = "https://" + cfg.AppDomain
	if raw := get("APP_ORIGIN"); raw != "" {
		origin, err := normalizeHTTPSOrigin(raw, cfg.AppDomain, false)
		if err != nil {
			return Config{}, errors.New("APP_ORIGIN must be an HTTPS origin for APP_DOMAIN with an optional valid port")
		}
		cfg.AppOrigin = origin
	}

	var err error
	if cfg.AllowEmptyDatabase, err = ParseAllowEmptyDatabase(get("SUBWEB_ALLOW_EMPTY_DB")); err != nil {
		return Config{}, err
	}
	if cfg.CustomBackendEnabled, err = ParseBool(get("CUSTOM_BACKEND_ENABLED"), true, "CUSTOM_BACKEND_ENABLED"); err != nil {
		return Config{}, err
	}
	if cfg.ShortLinksEnabled, err = ParseBool(get("SHORT_LINKS_ENABLED"), true, "SHORT_LINKS_ENABLED"); err != nil {
		return Config{}, err
	}
	if cfg.ManagedLinksEnabled, err = ParseBool(get("MANAGED_SUBSCRIPTIONS_ENABLED"), false, "MANAGED_SUBSCRIPTIONS_ENABLED"); err != nil {
		return Config{}, err
	}
	if cfg.ManagedSnapshotsEnabled, err = ParseBool(get("MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"), false, "MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS"); err != nil {
		return Config{}, err
	}

	apiURLRaw := get("API_URL")
	if apiURLRaw == "" {
		apiURLRaw = "https://" + cfg.APIDomain
	}
	if cfg.APIURL, err = normalizeAPIURL(apiURLRaw); err != nil {
		return Config{}, err
	}

	if cidrRaw := get("TRUSTED_PROXY_CIDR"); cidrRaw != "" {
		prefix, err := netip.ParsePrefix(cidrRaw)
		if err != nil || !prefix.IsSingleIP() {
			return Config{}, errors.New("TRUSTED_PROXY_CIDR must be a single proxy address (IPv4 /32 or IPv6 /128)")
		}
		// Match the form used by trustedProxy, including IPv4-mapped IPv6.
		addr := prefix.Addr().Unmap()
		cfg.TrustedProxyCIDR = &net.IPNet{IP: addr.AsSlice(), Mask: net.CIDRMask(addr.BitLen(), addr.BitLen())}
	}

	for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"} {
		if IsPlaceholderHex64(getenv(key)) {
			return Config{}, fmt.Errorf("%s must be a random secret, not the all-zero placeholder", key)
		}
	}
	if secretHex := getenv("IP_HASH_SECRET"); secretHex != "" {
		if !IsHex64(secretHex) {
			return Config{}, errors.New("IP_HASH_SECRET must be a 64-character lowercase hex string")
		}
		decoded, _ := hex.DecodeString(secretHex)
		cfg.IPHashSecret = decoded
	} else if cfg.ShortLinksEnabled {
		return Config{}, errors.New("IP_HASH_SECRET is required when SHORT_LINKS_ENABLED=true")
	}

	if cfg.ShortLinksEnabled {
		cfg.ShortDomain = strings.ToLower(get("SHORT_DOMAIN"))
		if !ValidHostname(cfg.ShortDomain) {
			return Config{}, fmt.Errorf("SHORT_DOMAIN %q must be a valid ASCII hostname", cfg.ShortDomain)
		}
		if strings.EqualFold(cfg.ShortDomain, cfg.AppDomain) || strings.EqualFold(cfg.ShortDomain, cfg.APIDomain) {
			return Config{}, errors.New("SHORT_DOMAIN must differ from APP_DOMAIN and API_DOMAIN")
		}
		cfg.ShortOrigin = "https://" + cfg.ShortDomain
		if raw := get("SHORT_ORIGIN"); raw != "" {
			origin, err := normalizeHTTPSOrigin(raw, cfg.ShortDomain, false)
			if err != nil {
				return Config{}, errors.New("SHORT_ORIGIN must be an HTTPS origin for SHORT_DOMAIN with an optional valid port")
			}
			cfg.ShortOrigin = origin
		}
		if v := get("SHORT_LINK_MAX_ACTIVE"); v != "" {
			if cfg.ShortLinkMaxActive, err = parseIntRange(v, 1, 10_000_000, "SHORT_LINK_MAX_ACTIVE"); err != nil {
				return Config{}, err
			}
		}
		if v := get("SHORT_LINK_TTL_SECONDS"); v != "" {
			sec, err := parseIntRange(v, 60, 365*24*3600, "SHORT_LINK_TTL_SECONDS")
			if err != nil {
				return Config{}, err
			}
			cfg.ShortLinkTTL = time.Duration(sec) * time.Second
		}
		if v := get("SHORT_LINK_DAILY_LIMIT"); v != "" {
			if cfg.ShortLinkDailyLimit, err = parseIntRange(v, 1, 10000, "SHORT_LINK_DAILY_LIMIT"); err != nil {
				return Config{}, err
			}
		}
		if v := get("SHORT_LINK_DAILY_WINDOW_SECONDS"); v != "" {
			sec, err := parseIntRange(v, 1, 86400, "SHORT_LINK_DAILY_WINDOW_SECONDS")
			if err != nil {
				return Config{}, err
			}
			cfg.ShortLinkDailyWindow = time.Duration(sec) * time.Second
		}
		if v := get("SHORT_LINK_DAILY_MAX_KEYS"); v != "" {
			if cfg.ShortLinkDailyMaxKeys, err = parseIntRange(v, 1, 262144, "SHORT_LINK_DAILY_MAX_KEYS"); err != nil {
				return Config{}, err
			}
		}
		if cfg.TurnstileEnabled, err = ParseBool(get("TURNSTILE_ENABLED"), true, "TURNSTILE_ENABLED"); err != nil {
			return Config{}, err
		}
		cfg.TurnstileSiteKey = getenv("TURNSTILE_SITE_KEY")
		cfg.TurnstileSecretKey = getenv("TURNSTILE_SECRET_KEY")
		if cfg.TurnstileEnabled {
			if err := ValidateTurnstileKeys(cfg.TurnstileSiteKey, cfg.TurnstileSecretKey); err != nil {
				return Config{}, err
			}
		}
	} else {
		cfg.TurnstileEnabled = false
	}

	if cfg.ManagedLinksEnabled {
		cfg.ManagedLinksAdminToken = getenv("MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN")
		if !IsHex64(cfg.ManagedLinksAdminToken) {
			return Config{}, errors.New("MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN must be a 64-character lowercase hex string when MANAGED_SUBSCRIPTIONS_ENABLED=true")
		}
	}

	if v := get("CONVERSION_RATE_LIMIT"); v != "" {
		if cfg.ConversionRateLimit, err = parseIntRange(v, 1, 10000, "CONVERSION_RATE_LIMIT"); err != nil {
			return Config{}, err
		}
	}
	if v := get("CONVERSION_RATE_MAX_KEYS"); v != "" {
		if cfg.ConversionRateMaxKeys, err = parseIntRange(v, 1, 262144, "CONVERSION_RATE_MAX_KEYS"); err != nil {
			return Config{}, err
		}
	}
	if v := get("CONVERSION_RATE_WINDOW_SECONDS"); v != "" {
		sec, err := parseIntRange(v, 1, 86400, "CONVERSION_RATE_WINDOW_SECONDS")
		if err != nil {
			return Config{}, err
		}
		cfg.ConversionRateWindow = time.Duration(sec) * time.Second
	}
	if v := get("CONVERSION_MAX_REQUEST_BYTES"); v != "" {
		n, err := parseIntRange(v, 1024, 1<<20, "CONVERSION_MAX_REQUEST_BYTES")
		if err != nil {
			return Config{}, err
		}
		cfg.ConversionMaxRequestBytes = int64(n)
	}
	if v := get("CONVERSION_MAX_RESPONSE_BYTES"); v != "" {
		n, err := parseIntRange(v, 64<<10, 32<<20, "CONVERSION_MAX_RESPONSE_BYTES")
		if err != nil {
			return Config{}, err
		}
		cfg.ConversionMaxResponseBytes = int64(n)
	}
	if v := get("CONVERSION_REQUEST_TIMEOUT_MS"); v != "" {
		ms, err := parseIntRange(v, 1000, 60000, "CONVERSION_REQUEST_TIMEOUT_MS")
		if err != nil {
			return Config{}, err
		}
		cfg.ConversionRequestTimeout = time.Duration(ms) * time.Millisecond
	}
	if v := get("CONVERSION_DNS_TIMEOUT_MS"); v != "" {
		ms, err := parseIntRange(v, 250, 15000, "CONVERSION_DNS_TIMEOUT_MS")
		if err != nil {
			return Config{}, err
		}
		cfg.ConversionDNSTimeout = time.Duration(ms) * time.Millisecond
	}
	if v := get("CONVERSION_CONNECT_TIMEOUT_MS"); v != "" {
		ms, err := parseIntRange(v, 500, 30000, "CONVERSION_CONNECT_TIMEOUT_MS")
		if err != nil {
			return Config{}, err
		}
		cfg.ConversionConnectTimeout = time.Duration(ms) * time.Millisecond
	}
	if v := get("CONVERSION_MAX_CONCURRENCY"); v != "" {
		if cfg.ConversionMaxConcurrency, err = parseIntRange(v, 1, 256, "CONVERSION_MAX_CONCURRENCY"); err != nil {
			return Config{}, err
		}
	}
	if v := get("CONVERSION_MAX_CONCURRENCY_PER_IP"); v != "" {
		if cfg.ConversionMaxPerIP, err = parseIntRange(v, 1, cfg.ConversionMaxConcurrency, "CONVERSION_MAX_CONCURRENCY_PER_IP"); err != nil {
			return Config{}, err
		}
	} else if cfg.ConversionMaxPerIP > cfg.ConversionMaxConcurrency {
		cfg.ConversionMaxPerIP = cfg.ConversionMaxConcurrency
	}

	return cfg, nil
}

// NeedsPersistentStore reports whether the server requires the embedded bbolt database.
func (c Config) NeedsPersistentStore() bool {
	return c.ShortLinksEnabled || c.ManagedLinksEnabled
}

// AllowsHTTPSOrigin accepts exactly one configured origin. Browsers may
// spell an FQDN with its trailing dot and the default port explicitly.
func (c Config) AllowsHTTPSOrigin(raw string) bool {
	origin, err := normalizeHTTPSOrigin(raw, c.AppDomain, true)
	if err != nil {
		return false
	}
	if c.AppOrigin == "" {
		return origin == "https://"+c.AppDomain
	}
	return origin == c.AppOrigin
}

func normalizeHTTPSOrigin(raw, domain string, request bool) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Path != "" || u.RawPath != "" ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") || strings.ContainsAny(u.Host, "[]") || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("invalid HTTPS origin")
	}
	host := strings.ToLower(u.Hostname())
	if request {
		host = strings.TrimSuffix(host, ".")
	}
	if host == "" || host != domain {
		return "", errors.New("invalid HTTPS origin host")
	}
	origin := "https://" + host
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", errors.New("invalid HTTPS origin port")
		}
		if n != 443 {
			origin += ":" + strconv.Itoa(n)
		}
	}
	return origin, nil
}

func normalizeAPIURL(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || strings.Trim(parsed.EscapedPath(), "/") != "" || parsed.ForceQuery || parsed.RawQuery != "" || strings.Contains(raw, "#") {
		return "", errors.New("API_URL must be a clean http(s) origin URL")
	}
	if strings.HasSuffix(parsed.Host, ":") {
		return "", errors.New("API_URL port must be 1..65535")
	}
	if port := parsed.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", errors.New("API_URL port must be 1..65535")
		}
	}
	host := strings.ToLower(parsed.Hostname())
	switch parsed.Scheme {
	case "https":
		if !ValidHostname(host) {
			return "", errors.New("API_URL host must be a valid domain for https")
		}
	case "http":
		if host != "127.0.0.1" && host != "localhost" {
			return "", errors.New("API_URL plain http is only allowed on 127.0.0.1 or localhost")
		}
	default:
		return "", errors.New("API_URL scheme must be https (or http for loopback)")
	}
	return parsed.Scheme + "://" + strings.ToLower(parsed.Host), nil
}

// ParseAllowEmptyDatabase interprets the recovery opt-in consistently for
// server startup and commands that open the database directly.
func ParseAllowEmptyDatabase(raw string) (bool, error) {
	return ParseBool(raw, false, "SUBWEB_ALLOW_EMPTY_DB")
}

// ParseBool accepts the boolean values supported in the environment file.
func ParseBool(raw string, fallback bool, name string) (bool, error) {
	if raw == "" {
		return fallback, nil
	}
	switch strings.ToLower(raw) {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, fmt.Errorf("%s %q must be true, false, 1, or 0", name, raw)
	}
}

func parseIntRange(raw string, minVal, maxVal int, name string) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil || n < minVal || n > maxVal {
		return 0, fmt.Errorf("%s %q must be an integer in [%d, %d]", name, raw, minVal, maxVal)
	}
	return n, nil
}
