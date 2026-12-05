package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/keleyaa/subweb/services/gateway/internal/config"
	"github.com/keleyaa/subweb/services/gateway/internal/conversion"
	"github.com/keleyaa/subweb/services/gateway/internal/egress"
	"github.com/keleyaa/subweb/services/gateway/internal/httpapi"
	"github.com/keleyaa/subweb/services/gateway/internal/linkstore"
	"github.com/keleyaa/subweb/services/gateway/internal/managedlinks"
	"github.com/keleyaa/subweb/services/gateway/internal/myurls"
	"github.com/keleyaa/subweb/services/gateway/internal/policy"
	"github.com/keleyaa/subweb/services/gateway/internal/privacy"
	"github.com/keleyaa/subweb/services/gateway/internal/ratelimit"
	"github.com/keleyaa/subweb/services/gateway/internal/runtimeconfig"
	"github.com/keleyaa/subweb/services/gateway/internal/shortcode"
	"github.com/keleyaa/subweb/services/gateway/internal/staticfiles"
	"github.com/keleyaa/subweb/services/gateway/internal/turnstile"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--healthcheck" {
		os.Exit(runHealthcheck())
	}
	if len(os.Args) >= 2 && os.Args[1] == "--export-links" {
		os.Exit(runExportLinks(os.Args[2:]))
	}

	cfg, err := config.Load(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}

	logger := newLogger(cfg.LogLevel)
	logger.Info("gateway starting",
		"listen", cfg.ListenAddr,
		"egress_listen", cfg.EgressListenAddr,
		"restricted_egress_listen", cfg.EgressRestrictedListenAddr,
		"short_links_enabled", cfg.ShortLinksEnabled,
		"log_level", cfg.LogLevel,
	)

	servers, closeResources, err := buildServers(cfg, logger)
	if err != nil {
		log.Fatal(err)
	}
	defer closeResources()

	shutdownSignal, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serverErrors := make(chan error, len(servers.all))
	for _, server := range servers.all {
		go serve(server, serverErrors)
	}

	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			shutdownServers(servers.all...)
			log.Fatal(err)
		}
	case <-shutdownSignal.Done():
		if err := shutdownServers(servers.all...); err != nil {
			log.Fatal(err)
		}
		for range len(servers.all) {
			if err := <-serverErrors; err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Fatal(err)
			}
		}
	}
}

// newLogger builds the Gateway's structured logger. The configured level also
// gates the access log: warn or error keeps only failures and warnings.
func newLogger(level string) *slog.Logger {
	options := &slog.HandlerOptions{Level: slog.LevelInfo}
	switch level {
	case "debug":
		options.Level = slog.LevelDebug
	case "warn":
		options.Level = slog.LevelWarn
	case "error":
		options.Level = slog.LevelError
	}
	return slog.New(slog.NewTextHandler(os.Stderr, options))
}

func serve(server *http.Server, errors chan<- error) {
	errors <- server.ListenAndServe()
}

func runHealthcheck() int {
	egressAddress, err := egressHealthAddress(os.Getenv("EGRESS_LISTEN_ADDR"))
	if err != nil || checkEgressListener(egressAddress) != nil {
		return 1
	}
	if shortLinksEnabledForHealthcheck(os.Getenv("SHORT_LINKS_ENABLED")) {
		restrictedAddress, err := egressHealthAddressNamed(os.Getenv("EGRESS_RESTRICTED_LISTEN_ADDR"), defaultEgressRestrictedListenAddress)
		if err != nil || checkEgressListener(restrictedAddress) != nil {
			return 1
		}
	}

	request, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
	if err != nil {
		return 1
	}
	request.Host = os.Getenv("APP_DOMAIN")
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return 1
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return 1
	}
	return 0
}

func egressHealthAddress(listenAddress string) (string, error) {
	return egressHealthAddressNamed(listenAddress, defaultEgressListenAddress)
}

func egressHealthAddressNamed(listenAddress, fallback string) (string, error) {
	if listenAddress == "" {
		listenAddress = fallback
	}
	_, port, err := net.SplitHostPort(listenAddress)
	if err != nil || port == "" {
		return "", errors.New("invalid egress listen address")
	}
	return net.JoinHostPort("127.0.0.1", port), nil
}

// shortLinksEnabledForHealthcheck mirrors the Gateway default: only the
// explicit "false" value runs the two-service profile without MyUrls.
func shortLinksEnabledForHealthcheck(value string) bool {
	return value != "false"
}

func checkEgressListener(address string) error {
	connection, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		return err
	}
	return connection.Close()
}

// gatewayServers holds every listener the Gateway runs. The public API server is
// named separately from the full set so callers and tests never depend on the
// order servers were appended in.
type gatewayServers struct {
	public *http.Server
	all    []*http.Server
}

func buildServers(cfg config.Config, logger *slog.Logger) (gatewayServers, func(), error) {
	resolver := net.DefaultResolver
	urlPolicy := gatewayURLPolicy{resolver: resolver, timeout: cfg.ConversionDNSTimeout}

	ipHasher, err := newIPHasher(cfg)
	if err != nil {
		return gatewayServers{}, func() {}, err
	}
	counterStore, closeStore, err := newCounterStore(cfg)
	if err != nil {
		return gatewayServers{}, func() {}, err
	}
	rateLimiter, err := ratelimit.NewRateLimiter(counterStore, int64(cfg.ConversionRateLimit), cfg.ConversionRateWindow)
	if err != nil {
		closeStore()
		return gatewayServers{}, func() {}, err
	}
	semaphore, err := policy.NewSemaphore(cfg.ConversionMaxConcurrency)
	if err != nil {
		closeStore()
		return gatewayServers{}, func() {}, err
	}
	ipGate, err := policy.NewInFlightGate(cfg.ConversionMaxConcurrencyPerIP)
	if err != nil {
		closeStore()
		return gatewayServers{}, func() {}, err
	}

	internalTransport := http.DefaultTransport.(*http.Transport).Clone()
	internalTransport.Proxy = nil
	internalTransport.TLSHandshakeTimeout = cfg.EgressConnectTimeout
	converter := &conversion.Service{
		Policy:      urlPolicy,
		RateLimiter: rateLimiter,
		IPHasher:    ipHasher,
		Semaphore:   semaphore,
		IPGate:      ipGate,
		Upstream:    cfg.SubConverterUpstream,
		Transport:   internalTransport,
		MaxRequest:  cfg.ConversionMaxRequestBytes,
		MaxResponse: cfg.ConversionMaxResponseBytes,
		Timeout:     cfg.ConversionRequestTimeout,
	}

	staticRoot := os.Getenv("STATIC_ROOT")
	if staticRoot == "" {
		staticRoot = "/app/dist"
	}
	static := staticfiles.New(staticRoot, cfg.AppDomain)
	runtime := runtimeconfig.New(cfg.APIURL.String(), cfg.ShortLinksEnabled, cfg.CustomBackendEnabled, cfg.TurnstileSiteKey, cfg.ManagedLinksDirectory != "", cfg.ManagedSnapshotsEnabled)
	dependencies := httpapi.Dependencies{
		Converter:     converter,
		Static:        static,
		RuntimeConfig: runtime,
		Readiness:     readinessFunc(cfg, counterStore),
		Logger:        logger,
	}

	var authorizer *egress.TokenAuthorizer
	if authorizer, err = egress.NewAuthorizer(resolver, cfg.ConversionDNSTimeout, 30*time.Second); err != nil {
		closeStore()
		return gatewayServers{}, func() {}, err
	}
	dialer, err := egress.NewDialer(cfg.EgressConnectTimeout)
	if err != nil {
		closeStore()
		return gatewayServers{}, func() {}, err
	}
	servers := []*http.Server{
		egress.NewProxyServer(cfg.EgressListenAddr, egress.NewProxy(authorizer, dialer)),
	}

	if cfg.ShortLinksEnabled {
		client, closeLinks, readinessCounter := buildShortLinkClient(cfg, counterStore, internalTransport, ipHasher, urlPolicy)
		if client == nil {
			closeStore()
			return gatewayServers{}, func() {}, errors.New("configure short-link backend")
		}
		previousClose := closeStore
		closeStore = func() {
			closeLinks()
			previousClose()
		}
		dependencies.ShortLinks = myurls.NewHandler(client, cfg.ConversionMaxRequestBytes)
		dependencies.Readiness = readinessFunc(cfg, readinessCounter, client)

		restrictedProxy, err := egress.NewRestrictedProxy(authorizer, dialer, cfg.EgressAllowedHosts)
		if err != nil {
			closeStore()
			return gatewayServers{}, func() {}, err
		}
		servers = append(servers, egress.NewProxyServer(cfg.EgressRestrictedListenAddr, restrictedProxy))
	}
	if cfg.ManagedLinksDirectory != "" {
		managed, err := managedlinks.Open(cfg.ManagedLinksDirectory, cfg.ManagedLinksAdminToken, cfg.APIDomain, cfg.ManagedSnapshotsEnabled, converter, conversion.IsRecognizedProfile)
		if err != nil {
			closeStore()
			return gatewayServers{}, func() {}, err
		}
		previousClose := closeStore
		closeStore = func() { _ = managed.Close(); previousClose() }
		dependencies.ManagedLinks = managed
	}
	public := httpapi.NewServer(cfg, dependencies)
	return gatewayServers{public: public, all: append(servers, public)}, closeStore, nil
}

type gatewayURLPolicy struct {
	resolver policy.Resolver
	timeout  time.Duration
}

func (gatewayURLPolicy gatewayURLPolicy) AuthorizeURL(ctx context.Context, value string) (policy.DialTarget, error) {
	if ctx == nil {
		return policy.DialTarget{}, context.Canceled
	}
	lookupContext, cancel := context.WithTimeout(ctx, gatewayURLPolicy.timeout)
	defer cancel()
	target, err := policy.ValidateRemoteURL(lookupContext, value, gatewayURLPolicy.resolver, policy.Options{})
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return policy.DialTarget{}, context.DeadlineExceeded
	}
	return target, err
}

func newIPHasher(cfg config.Config) (*privacy.IPHasher, error) {
	secret := cfg.IPHashSecret
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, errors.New("generate local IP hash secret")
		}
	}
	return privacy.NewIPHasher(secret)
}

func newCounterStore(config.Config) (ratelimit.CounterStore, func(), error) {
	return ratelimit.NewMemoryStore(), func() {}, nil
}

// linkReadinessStore adds a store health probe to the embedded rate-limit counter.
type linkReadinessStore struct {
	ratelimit.CounterStore
	store *linkstore.LinkvirelStore
}

// Ping reports whether the short-link database is reachable.
func (store linkReadinessStore) Ping(ctx context.Context) error {
	return store.store.Health(ctx)
}

// buildShortLinkClient wires the Gateway adapter to Linkvirel. It returns a
// nil client when configuration is inconsistent so the caller can abort
// startup.
func buildShortLinkClient(
	cfg config.Config,
	counterStore ratelimit.CounterStore,
	transport http.RoundTripper,
	ipHasher *privacy.IPHasher,
	urlPolicy gatewayURLPolicy,
) (myurls.Client, func(), ratelimit.CounterStore) {
	store, err := linkstore.NewLinkvirelStore(linkstore.LinkvirelOptions{
		BaseURL:   cfg.LinkvirelUpstream,
		Token:     cfg.LinkvirelAPIToken,
		ShortHost: cfg.ShortDomain,
		Client: &http.Client{
			Transport: transport,
			Timeout:   5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	})
	if err != nil {
		return nil, func() {}, counterStore
	}

	memory := ratelimit.NewMemoryStore()
	client, err := myurls.NewLocalClient(myurls.LocalOptions{
		Store:      store,
		PublicBase: &url.URL{Scheme: "https", Host: cfg.ShortDomain},
		TTL:        cfg.ShortLinkTTL,
		Limiter:    memory,
		IPHasher:   ipHasher,
		Challenge:  challengeVerifier(cfg),
		SiteKey:    cfg.TurnstileSiteKey,
		ValidateURL: func(ctx context.Context, value string) error {
			_, err := urlPolicy.AuthorizeURL(ctx, value)
			return err
		},
		CreateLimit:   cfg.ShortLinkCreateLimit,
		CreateWindow:  cfg.ShortLinkCreateWindow,
		DailyLimit:    cfg.ShortLinkDailyLimit,
		DailyWindow:   cfg.ShortLinkDailyWindow,
		ResolveLimit:  cfg.ShortLinkResolveLimit,
		ResolveWindow: cfg.ShortLinkResolveWindow,
	})
	if err != nil {
		_ = store.Close()
		return nil, func() {}, counterStore
	}
	return client, func() { _ = store.Close() }, linkReadinessStore{CounterStore: memory, store: store}
}

// challengeVerifier returns nil when Turnstile is disabled.
func challengeVerifier(cfg config.Config) myurls.ChallengeVerifier {
	if !cfg.TurnstileEnabled {
		return nil
	}
	return turnstile.New(cfg.TurnstileSecretKey, cfg.AppDomain, cfg.TurnstileTimeout)
}

const readinessTimeout = 5 * time.Second
const defaultEgressListenAddress = "0.0.0.0:25502"
const defaultEgressRestrictedListenAddress = "0.0.0.0:25503"

type readinessStore interface {
	Ping(context.Context) error
}

func readinessFunc(cfg config.Config, store ratelimit.CounterStore, myURLsClients ...myurls.Client) func(context.Context) error {
	return func(ctx context.Context) error {
		if !cfg.ShortLinksEnabled {
			return nil
		}
		redisStore, ok := store.(readinessStore)
		if ctx == nil || !ok || len(myURLsClients) != 1 {
			return myurls.ErrUnavailable
		}
		checkContext, cancel := context.WithTimeout(ctx, readinessTimeout)
		defer cancel()
		if err := redisStore.Ping(checkContext); err != nil {
			return err
		}
		for _, client := range myURLsClients {
			if client == nil {
				return myurls.ErrUnavailable
			}
			if err := client.Health(checkContext); err != nil {
				return err
			}
		}
		return nil
	}
}

func shutdownServers(servers ...*http.Server) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var firstErr error
	for _, server := range servers {
		if err := server.Shutdown(ctx); firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// short-link export command
//
// Reads a SQLite snapshot produced by v1.2.0 and writes RESP SET commands so
// the snapshot can be piped into redis-cli --pipe during the v2 migration.
func runExportLinks(args []string) int {
	flags := flag.NewFlagSet("export-links", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	dbPath := flags.String("db", "", "SQLite snapshot path")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *dbPath == "" {
		fmt.Fprintln(os.Stderr, "export-links: -db is required")
		return 2
	}

	store, err := linkstore.OpenSQLiteReadOnly(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "export-links: %v\n", err)
		return 1
	}
	defer func() { _ = store.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	writer := bufio.NewWriter(os.Stdout)
	stats := exportStats{}
	now := time.Now()

	err = store.Walk(ctx, func(link linkstore.Link) error {
		stats.scanned++
		if !link.ExpiresAt.IsZero() && !link.ExpiresAt.After(now) {
			stats.skippedExpired++
			return nil
		}
		if !importable(link.Code, link.URL) {
			stats.invalid++
			return nil
		}
		return writeRESPSet(writer, link)
	})
	if err == nil {
		err = writer.Flush()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "export-links: %v\n", err)
		return 1
	}

	stats.exported = stats.scanned - stats.skippedExpired - stats.invalid
	fmt.Fprintf(os.Stderr, "scanned=%d exported=%d skipped_expired=%d invalid=%d\n",
		stats.scanned, stats.exported, stats.skippedExpired, stats.invalid)
	return 0
}

type exportStats struct {
	scanned        int
	exported       int
	skippedExpired int
	invalid        int
}

func writeRESPSet(writer *bufio.Writer, link linkstore.Link) error {
	parts := []string{"SET", link.Code, link.URL, "NX"}
	if !link.ExpiresAt.IsZero() {
		parts = append(parts, "PXAT", strconv.FormatInt(link.ExpiresAt.UnixMilli(), 10))
	}
	if _, err := fmt.Fprintf(writer, "*%d\r\n", len(parts)); err != nil {
		return err
	}
	for _, part := range parts {
		if _, err := fmt.Fprintf(writer, "$%d\r\n%s\r\n", len(part), part); err != nil {
			return err
		}
	}
	return nil
}

func importable(code, target string) bool {
	if !shortcode.ValidCode(code) {
		return false
	}
	if target == "" || len(target) > 4096 {
		return false
	}
	return !strings.ContainsFunc(target, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	})
}
