package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/services/gateway/internal/config"
	"github.com/keleyaa/subweb/services/gateway/internal/privacy"
	"github.com/keleyaa/subweb/services/gateway/internal/ratelimit"
)

func TestBuildServersRoutesAppAndShortLinksToOneUpstream(t *testing.T) {
	var appHeaders, shortHeaders http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/api/short":
			appHeaders = request.Header.Clone()
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusCreated)
			_, _ = writer.Write([]byte(`{"Code":1,"ShortUrl":"https://short.example.test/Ab3dE9_x"}`))
		case request.Method == http.MethodGet && request.URL.Path == "/Ab3dE9_x":
			shortHeaders = request.Header.Clone()
			writer.Header().Set("Location", "https://destination.example.test/subscription")
			writer.WriteHeader(http.StatusFound)
		default:
			t.Errorf("unexpected upstream request = %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	cfg := testGatewayConfig(t, upstream.URL, true)
	servers, closeResources, err := buildServers(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResources()
	defer closeAllServers(servers.all)
	server := servers.public

	appRequest := httptest.NewRequest(http.MethodPost, "http://"+cfg.AppDomain+"/short-api/links", strings.NewReader(`{"url":"https://1.1.1.1/sub"}`))
	appRequest.Host = cfg.AppDomain
	appRequest.RemoteAddr = "198.51.100.10:1234"
	appRequest.Header.Set("Content-Type", "application/json")
	appRequest.Header.Set("Authorization", "secret")
	appRequest.Header.Set("Cookie", "session=secret")
	appRequest.Header.Set("Origin", "https://evil.example.test")
	appRequest.Header.Set("X-Forwarded-For", "203.0.113.9")
	appResponse := httptest.NewRecorder()
	server.Handler.ServeHTTP(appResponse, appRequest)
	if appResponse.Code != http.StatusCreated {
		t.Fatalf("app status = %d, want %d; body=%q", appResponse.Code, http.StatusCreated, appResponse.Body.String())
	}

	shortRequest := httptest.NewRequest(http.MethodGet, "http://"+cfg.ShortDomain+"/Ab3dE9_x", nil)
	shortRequest.Host = cfg.ShortDomain
	shortRequest.RemoteAddr = "198.51.100.10:1234"
	shortResponse := httptest.NewRecorder()
	server.Handler.ServeHTTP(shortResponse, shortRequest)
	if shortResponse.Code != http.StatusFound {
		t.Fatalf("short status = %d, want %d; body=%q", shortResponse.Code, http.StatusFound, shortResponse.Body.String())
	}

	if got := appHeaders.Get("Authorization"); got != "Bearer test-token" {
		t.Fatalf("create Authorization = %q, want the Linkvirel token", got)
	}
	for name, headers := range map[string]http.Header{"app": appHeaders, "short": shortHeaders} {
		for _, header := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"} {
			if got := headers.Get(header); got != "" {
				t.Fatalf("%s %s = %q, want no client identity forwarded to Linkvirel", name, header, got)
			}
		}
	}
	for _, testCase := range []struct {
		host, method, path string
		status             int
	}{
		{cfg.ShortDomain, http.MethodPost, "/short-api/links", http.StatusNotFound},
		{cfg.ShortDomain, http.MethodPost, "/api/links", http.StatusNotFound},
		{cfg.AppDomain, http.MethodPost, "/api/links", http.StatusMethodNotAllowed},
		{cfg.APIDomain, http.MethodPost, "/short-api/links", http.StatusNotFound},
		{"unknown.example.test", http.MethodPost, "/short-api/links", http.StatusMisdirectedRequest},
		{cfg.ShortDomain, http.MethodPost, "/Ab3dE9_x", http.StatusMethodNotAllowed},
	} {
		request := httptest.NewRequest(testCase.method, "https://"+testCase.host+testCase.path, strings.NewReader(`{}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.Handler.ServeHTTP(response, request)
		if response.Code != testCase.status {
			t.Fatalf("%s %s %s status = %d, want %d", testCase.host, testCase.method, testCase.path, response.Code, testCase.status)
		}
	}
	if got := appHeaders.Get("Authorization"); got != "Bearer test-token" {
		t.Fatalf("app Authorization = %q, want only the Linkvirel token", got)
	}
	for _, name := range []string{"Cookie", "Origin"} {
		if got := appHeaders.Get(name); got != "" {
			t.Fatalf("app %s = %q, want empty", name, got)
		}
	}
}

func TestReadinessProbesLinkvirelWhenShortLinksAreEnabled(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path != "/api/readyz" {
				t.Errorf("health path = %q", request.URL.Path)
			}
			writer.WriteHeader(status)
		}))
		cfg := testGatewayConfig(t, upstream.URL, true)
		hasher, err := privacy.NewIPHasher([]byte("0123456789abcdef0123456789abcdef"))
		if err != nil {
			t.Fatal(err)
		}
		client, closeLinks, counter := buildShortLinkClient(
			cfg,
			ratelimit.NewMemoryStore(),
			http.DefaultTransport,
			hasher,
			gatewayURLPolicy{resolver: net.DefaultResolver, timeout: time.Second},
		)
		if client == nil {
			t.Fatal("buildShortLinkClient() returned no client")
		}
		readiness := readinessFunc(cfg, counter, client)
		err = readiness(context.Background())
		closeLinks()
		upstream.Close()
		if (err == nil) != (status == http.StatusOK) {
			t.Fatalf("status %d readiness error = %v", status, err)
		}
	}
}

func TestEgressHealthcheckRequiresListeningPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	if err := checkEgressListener(listener.Addr().String()); err != nil {
		t.Fatalf("checkEgressListener() error = %v, want nil", err)
	}

	listener.Close()
	if err := checkEgressListener(listener.Addr().String()); err == nil {
		t.Fatal("checkEgressListener() error = nil, want unavailable listener error")
	}
}

func TestEgressHealthAddressUsesLoopbackAndConfiguredPort(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "default", want: "127.0.0.1:25502"},
		{name: "configured", input: "0.0.0.0:3128", want: "127.0.0.1:3128"},
		{name: "invalid", input: "not-an-address", wantErr: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := egressHealthAddress(testCase.input)
			if testCase.wantErr {
				if err == nil {
					t.Fatal("egressHealthAddress() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("egressHealthAddress() error = %v, want nil", err)
			}
			if got != testCase.want {
				t.Fatalf("egressHealthAddress() = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestReadinessRejectsNilContextWhenShortLinksAreEnabled(t *testing.T) {
	cfg := testGatewayConfig(t, "", true)
	if err := readinessFunc(cfg, pingableCounterStore{CounterStore: ratelimit.NewMemoryStore()}, testReadinessClient{})(nil); err == nil {
		t.Fatal("readiness error = nil, want unavailable error")
	}
}

func TestReadinessFailsClosedWhenMyURLsDependenciesAreMissing(t *testing.T) {
	cfg := testGatewayConfig(t, "", true)
	readiness := readinessFunc(cfg, pingableCounterStore{CounterStore: ratelimit.NewMemoryStore()})
	if err := readiness(context.Background()); err == nil {
		t.Fatal("readiness error = nil, want unavailable error")
	}
}

func TestReadinessFailsClosedWhenRedisPingIsUnavailable(t *testing.T) {
	cfg := testGatewayConfig(t, "", true)
	readiness := readinessFunc(
		cfg,
		ratelimit.NewMemoryStore(),
		testReadinessClient{},
	)
	if err := readiness(context.Background()); err == nil {
		t.Fatal("readiness error = nil, want unavailable error")
	}
}

func TestReadinessReturnsRedisFailure(t *testing.T) {
	cfg := testGatewayConfig(t, "", true)
	wantErr := errors.New("redis unavailable")
	readiness := readinessFunc(
		cfg,
		pingableCounterStore{CounterStore: ratelimit.NewMemoryStore(), pingErr: wantErr},
		testReadinessClient{},
	)
	if err := readiness(context.Background()); !errors.Is(err, wantErr) {
		t.Fatalf("readiness error = %v, want %v", err, wantErr)
	}
}

type pingableCounterStore struct {
	ratelimit.CounterStore
	pingErr error
}

func (store pingableCounterStore) Ping(context.Context) error {
	return store.pingErr
}

type testReadinessClient struct{}

func (testReadinessClient) Create(context.Context, []byte, http.Header) (*http.Response, error) {
	return nil, nil
}

func (testReadinessClient) Resolve(context.Context, string, http.Header) (*http.Response, error) {
	return nil, nil
}

func (testReadinessClient) Health(context.Context) error {
	return nil
}

func TestGatewayURLPolicyPreservesTotalDeadline(t *testing.T) {
	resolver := resolverFunc(func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	requestContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := (gatewayURLPolicy{resolver: resolver, timeout: time.Second}).AuthorizeURL(requestContext, "https://example.test/sub")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("AuthorizeURL error = %v, want context deadline exceeded", err)
	}
}

type resolverFunc func(context.Context, string, string) ([]netip.Addr, error)

func (resolver resolverFunc) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return resolver(ctx, network, host)
}

func TestBuildServersDisablesShortLinkDependencies(t *testing.T) {
	cfg := testGatewayConfig(t, "", false)
	cfg.IPHashSecret = nil
	cfg.LinkvirelUpstream = nil
	cfg.LinkvirelAPIToken = ""

	servers, closeResources, err := buildServers(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResources()
	defer closeAllServers(servers.all)
	server := servers.public

	request := httptest.NewRequest(http.MethodPost, "http://"+cfg.AppDomain+"/short-api/links", strings.NewReader(`{}`))
	request.Host = cfg.AppDomain
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNotFound)
	}
}

func mustParseURL(t *testing.T, value string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func testGatewayConfig(t *testing.T, upstream string, shortLinksEnabled bool) config.Config {
	t.Helper()
	parseURL := func(value string) *url.URL {
		if value == "" {
			return nil
		}
		return mustParseURL(t, value)
	}
	return config.Config{
		ListenAddr:                    "127.0.0.1:0",
		EgressListenAddr:              "127.0.0.1:0",
		EgressRestrictedListenAddr:    "127.0.0.1:0",
		EgressAllowedHosts:            []string{"challenges.cloudflare.com"},
		AppDomain:                     "app.example.test",
		APIDomain:                     "api.example.test",
		ShortDomain:                   "short.example.test",
		APIURL:                        parseURL("https://api.example.test"),
		ShortLinksEnabled:             shortLinksEnabled,
		CustomBackendEnabled:          true,
		LinkvirelAPIToken:             "test-token",
		IPHashSecret:                  []byte("0123456789abcdef0123456789abcdef"),
		TurnstileSiteKey:              "site-key",
		SubConverterUpstream:          parseURL("http://subconverter:25500"),
		LinkvirelUpstream:             parseURL(upstream),
		ConversionRateLimit:           10,
		ConversionRateWindow:          time.Minute,
		ConversionMaxRequestBytes:     16 * 1024,
		ConversionMaxResponseBytes:    8 * 1024 * 1024,
		ConversionRequestTimeout:      10 * time.Second,
		ConversionDNSTimeout:          2 * time.Second,
		EgressConnectTimeout:          5 * time.Second,
		ConversionMaxConcurrency:      4,
		ConversionMaxConcurrencyPerIP: 2,
	}
}

func closeAllServers(servers []*http.Server) {
	for _, server := range servers {
		_ = server.Close()
	}
}

func TestBuildServersAddsRestrictedEgressOnlyWhenShortLinksAreEnabled(t *testing.T) {
	for _, testCase := range []struct {
		shortLinksEnabled bool
		wantServers       int
	}{
		{shortLinksEnabled: true, wantServers: 3},
		{shortLinksEnabled: false, wantServers: 2},
	} {
		upstream := ""
		if testCase.shortLinksEnabled {
			upstream = "http://linkvirel:28765"
		}
		cfg := testGatewayConfig(t, upstream, testCase.shortLinksEnabled)
		servers, closeResources, err := buildServers(cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(servers.all) != testCase.wantServers {
			t.Fatalf("short links %t: servers = %d, want %d", testCase.shortLinksEnabled, len(servers.all), testCase.wantServers)
		}
		closeResources()
		closeAllServers(servers.all)
	}
}

func TestShortLinksEnabledForHealthcheckFollowsGatewayDefault(t *testing.T) {
	for value, want := range map[string]bool{"": true, "true": true, "false": false} {
		if got := shortLinksEnabledForHealthcheck(value); got != want {
			t.Fatalf("shortLinksEnabledForHealthcheck(%q) = %t, want %t", value, got, want)
		}
	}
}

func TestNewLoggerGatesTheAccessLogByConfiguredLevel(t *testing.T) {
	for level, want := range map[string]struct{ info, warn bool }{
		"debug": {info: true, warn: true},
		"info":  {info: true, warn: true},
		"warn":  {info: false, warn: true},
		"error": {info: false, warn: false},
	} {
		logger := newLogger(level)
		if got := logger.Enabled(context.Background(), slog.LevelInfo); got != want.info {
			t.Fatalf("newLogger(%q) info enabled = %t, want %t", level, got, want.info)
		}
		if got := logger.Enabled(context.Background(), slog.LevelWarn); got != want.warn {
			t.Fatalf("newLogger(%q) warn enabled = %t, want %t", level, got, want.warn)
		}
	}
}

func TestReadinessAcceptsOneHealthyMyURLsInstance(t *testing.T) {
	cfg := testGatewayConfig(t, "", true)
	readiness := readinessFunc(cfg, pingableCounterStore{CounterStore: ratelimit.NewMemoryStore()}, testReadinessClient{})
	if err := readiness(context.Background()); err != nil {
		t.Fatalf("single-instance readiness error = %v", err)
	}
}
