package netguard

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/keleyaa/subweb/internal/config"
	"github.com/keleyaa/subweb/internal/submeta"
)

// Error represents a classified outbound security or network error safe for problem mapping.
type Error struct {
	Code   string
	Status int
	Detail string
}

func (e Error) Error() string {
	if e.Detail != "" {
		return e.Code + ": " + e.Detail
	}
	return e.Code
}

const (
	// Bound headers independently of the response body, including on redirects.
	maxResponseHeaderBytes = 64 << 10

	subwebAgent = "Subweb/1.0.0"

	UAMihomo       = "mihomo/1.19.12 (" + subwebAgent + "; Clash.Meta)"
	UASingBox      = "sing-box/1.14.7 (" + subwebAgent + ")"
	UASurge        = "Surge/3390 CFNetwork/1568.200.51 Darwin/24.1.0"
	UAShadowrocket = "Shadowrocket/2450 CFNetwork/1568.200.51 Darwin/24.1.0"
	UADefault      = UAMihomo
)

// Resolver abstracts DNS lookup for deterministic SSRF testing.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// FetchResult holds the bounded payload and sanitized subscription response headers.
type FetchResult struct {
	Body                  []byte
	ContentType           string
	SubscriptionUserinfo  string
	ProfileUpdateInterval string
	ProfileTitle          string
	ContentDisposition    string
}

// Options configures a zero-trust outbound HTTP(S) Fetcher.
type Options struct {
	Resolver       Resolver
	DNSTimeout     time.Duration
	ConnectTimeout time.Duration
	RequestTimeout time.Duration
	MaxResponse    int64
	MaxRedirects   int
	// AllowLoopbackHTTP is ONLY enabled in unit tests for local httptest servers.
	AllowLoopbackHTTP bool
}

// Fetcher executes SSRF-guarded remote fetches pinned to validated public unicast IPs.
type Fetcher struct {
	opts Options
}

// NewFetcher constructs a hardened outbound Fetcher.
func NewFetcher(opts Options) *Fetcher {
	if opts.Resolver == nil {
		opts.Resolver = net.DefaultResolver
	}
	if opts.DNSTimeout <= 0 {
		opts.DNSTimeout = 2500 * time.Millisecond
	}
	if opts.ConnectTimeout <= 0 {
		opts.ConnectTimeout = 5 * time.Second
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = 12 * time.Second
	}
	if opts.MaxResponse <= 0 {
		opts.MaxResponse = 8 << 20
	}
	if opts.MaxRedirects < 0 {
		opts.MaxRedirects = 0
	}
	return &Fetcher{opts: opts}
}

// ValidateURL verifies URL syntax, scheme, port, and resolves + validates public unicast IPs.
func (f *Fetcher) ValidateURL(ctx context.Context, rawURL string) (*url.URL, []netip.Addr, uint16, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, 0, err
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || len(rawURL) > 4096 {
		return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "empty or oversized URL"}
	}
	for _, r := range rawURL {
		if r <= 0x20 || r == 0x7f {
			return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "control character in URL"}
		}
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "invalid URL structure or credentials"}
	}

	host := parsed.Hostname()
	if host == "" || strings.HasSuffix(host, ".") {
		return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "invalid hostname"}
	}

	var port uint16
	switch parsed.Scheme {
	case "https":
		port = 443
		if p := parsed.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n != 443 {
				return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "only port 443 is permitted"}
			}
		}
	case "http":
		if !f.opts.AllowLoopbackHTTP || (host != "127.0.0.1" && host != "localhost") {
			return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "https scheme required"}
		}
		port = 80
		if p := parsed.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "invalid loopback port"}
			}
			port = uint16(n)
		}
		return parsed, []netip.Addr{netip.MustParseAddr("127.0.0.1")}, port, nil
	default:
		return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "unsupported scheme"}
	}

	// Literal IP address in URL: validate directly without DNS lookup.
	if literalIP, err := netip.ParseAddr(host); err == nil {
		if !IsPublicUnicast(literalIP) {
			return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "non-public IP literal"}
		}
		return parsed, []netip.Addr{literalIP}, port, nil
	}

	if !f.opts.AllowLoopbackHTTP {
		lower := strings.ToLower(host)
		internal := lower == "home.arpa"
		for _, suffix := range []string{".local", ".internal", ".localhost", ".home.arpa"} {
			if strings.HasSuffix(lower, suffix) {
				internal = true
			}
		}
		if !strings.Contains(host, ".") || !config.ValidHostname(host) || internal {
			return nil, nil, 0, Error{Code: "url_not_allowed", Status: http.StatusForbidden, Detail: "public hostname required"}
		}
	}
	dnsCtx, cancel := context.WithTimeout(ctx, f.opts.DNSTimeout)
	defer cancel()
	addrs, err := f.opts.Resolver.LookupNetIP(dnsCtx, "ip", host)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, nil, 0, ctxErr
	}
	// A resolver may finish concurrently with its deadline. Do not use a
	// result after the DNS-specific budget has already expired.
	if errors.Is(dnsCtx.Err(), context.DeadlineExceeded) {
		return nil, nil, 0, Error{Code: "dns_timeout", Status: http.StatusGatewayTimeout, Detail: "DNS lookup timed out"}
	}
	if err != nil {
		var networkErr net.Error
		if errors.As(err, &networkErr) && networkErr.Timeout() {
			return nil, nil, 0, Error{Code: "dns_timeout", Status: http.StatusGatewayTimeout, Detail: "DNS lookup timed out"}
		}
		return nil, nil, 0, Error{Code: "dns_lookup_failed", Status: http.StatusBadGateway, Detail: "DNS resolution failed"}
	}
	if len(addrs) == 0 {
		return nil, nil, 0, Error{Code: "dns_lookup_failed", Status: http.StatusBadGateway, Detail: "no DNS records"}
	}

	// Only validated public addresses are passed to the fixed-IP dialer.
	validated := make([]netip.Addr, 0, len(addrs))
	seen := make(map[netip.Addr]struct{}, len(addrs))
	for _, a := range addrs {
		a = a.Unmap()
		if !IsPublicUnicast(a) {
			continue
		}
		if _, exists := seen[a]; exists {
			continue
		}
		seen[a] = struct{}{}
		validated = append(validated, a)
	}
	if len(validated) == 0 {
		return nil, nil, 0, Error{Code: "dns_non_public", Status: http.StatusForbidden, Detail: "resolved non-public IP"}
	}
	return parsed, validated, port, nil
}

// Fetch retrieves rawURL using fixed-IP dialing, bounded body read, and optional safe redirects.
func (f *Fetcher) Fetch(ctx context.Context, rawURL, userAgent string) (FetchResult, error) {
	if userAgent == "" {
		userAgent = UADefault
	}
	reqCtx, cancel := context.WithTimeout(ctx, f.opts.RequestTimeout)
	defer cancel()

	currentURL := rawURL
	maxHops := f.opts.MaxRedirects
	for hop := 0; hop <= maxHops; hop++ {
		parsed, addrs, port, err := f.ValidateURL(reqCtx, currentURL)
		if err != nil {
			return FetchResult{}, err
		}

		res, redirectTo, err := f.fetchOneHop(reqCtx, parsed, addrs, port, userAgent, hop < maxHops)
		if err != nil {
			return FetchResult{}, err
		}
		if redirectTo == "" {
			return res, nil
		}
		currentURL = redirectTo
	}
	return FetchResult{}, Error{Code: "upstream_error", Status: http.StatusBadGateway, Detail: "too many redirects"}
}

// Ignore the host supplied by Transport. It must never trigger a second DNS lookup.
func fixedIPDialer(addrs []netip.Addr, port uint16, dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		var lastErr error
		for _, ip := range addrs {
			conn, err := dial(ctx, "tcp", netip.AddrPortFrom(ip, port).String())
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = errors.New("no addresses to dial")
		}
		return nil, lastErr
	}
}

func (f *Fetcher) fetchOneHop(ctx context.Context, target *url.URL, addrs []netip.Addr, port uint16, userAgent string, allowRedirect bool) (FetchResult, string, error) {
	baseDialer := &net.Dialer{Timeout: f.opts.ConnectTimeout}
	transport := &http.Transport{
		Proxy:                  nil,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: maxResponseHeaderBytes,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: target.Hostname(),
		},
		DialContext: fixedIPDialer(addrs, port, baseDialer.DialContext),
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return FetchResult{}, "", Error{Code: "url_not_allowed", Status: http.StatusForbidden}
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Accept", "application/yaml, text/yaml, application/json, text/plain, */*")

	resp, err := client.Do(req)
	if err != nil {
		var networkErr net.Error
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return FetchResult{}, "", Error{Code: "upstream_timeout", Status: http.StatusGatewayTimeout}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return FetchResult{}, "", ctx.Err()
		}
		if errors.As(err, &networkErr) && networkErr.Timeout() {
			return FetchResult{}, "", Error{Code: "upstream_timeout", Status: http.StatusGatewayTimeout}
		}
		return FetchResult{}, "", Error{Code: "upstream_error", Status: http.StatusBadGateway}
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if allowRedirect {
			if loc := strings.TrimSpace(resp.Header.Get("Location")); loc != "" {
				nextURL, err := target.Parse(loc)
				if err == nil {
					nextURL.Fragment, nextURL.RawFragment = "", ""
					return FetchResult{}, nextURL.String(), nil
				}
			}
		}
		return FetchResult{}, "", Error{Code: "upstream_redirect_blocked", Status: http.StatusBadGateway}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status := http.StatusBadGateway
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			status = http.StatusBadRequest
		}
		return FetchResult{}, "", Error{Code: "upstream_http_error", Status: status, Detail: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	// This client never sends Range. A partial representation can look like a
	// valid subscription while silently omitting nodes or routing rules.
	if resp.StatusCode == http.StatusPartialContent || resp.Header.Get("Content-Range") != "" {
		return FetchResult{}, "", Error{Code: "upstream_http_error", Status: http.StatusBadGateway, Detail: "unexpected partial response"}
	}

	return f.readResponse(ctx, resp)
}

// readResponse applies wire and decoded bounds before interpreting cancellation.
func (f *Fetcher) readResponse(ctx context.Context, resp *http.Response) (FetchResult, string, error) {
	var err error
	wire := &wireReader{reader: io.LimitReader(resp.Body, f.opts.MaxResponse+1)}
	var reader io.Reader = wire
	var gz *gzip.Reader
	var buffered *bufio.Reader
	encoding := ""
	for _, line := range resp.Header.Values("Content-Encoding") {
		for _, token := range strings.Split(line, ",") {
			token = strings.ToLower(strings.TrimSpace(token))
			if token == "" || token == "identity" {
				continue
			}
			if token != "gzip" || encoding != "" {
				return FetchResult{}, "", Error{Code: "upstream_error", Status: http.StatusBadGateway}
			}
			encoding = token
		}
	}
	if encoding == "gzip" {
		buffered = bufio.NewReader(wire)
		gz, err = gzip.NewReader(buffered)
		if err == nil {
			gz.Multistream(false)
			reader = gz
			defer gz.Close()
		}
	}
	var body []byte
	if err == nil {
		body, err = io.ReadAll(io.LimitReader(reader, f.opts.MaxResponse+1))
	}
	if wire.bytes > f.opts.MaxResponse || int64(len(body)) > f.opts.MaxResponse {
		return FetchResult{}, "", Error{Code: "response_too_large", Status: http.StatusBadGateway}
	}
	// A single member is accepted. Reject trailing members without draining them.
	if err == nil && buffered != nil {
		_, tailErr := buffered.ReadByte()
		if tailErr != io.EOF {
			if wire.bytes > f.opts.MaxResponse {
				return FetchResult{}, "", Error{Code: "response_too_large", Status: http.StatusBadGateway}
			}
			if tailErr != nil {
				err = tailErr
			} else {
				err = errors.New("trailing gzip data")
			}
		}
	}

	if err != nil {
		var networkErr net.Error
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return FetchResult{}, "", Error{Code: "upstream_timeout", Status: http.StatusGatewayTimeout}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return FetchResult{}, "", ctx.Err()
		}
		if errors.As(err, &networkErr) && networkErr.Timeout() {
			return FetchResult{}, "", Error{Code: "upstream_timeout", Status: http.StatusGatewayTimeout}
		}
		return FetchResult{}, "", Error{Code: "upstream_error", Status: http.StatusBadGateway}
	}
	if wire.bytes > f.opts.MaxResponse || int64(len(body)) > f.opts.MaxResponse {
		return FetchResult{}, "", Error{Code: "response_too_large", Status: http.StatusBadGateway}
	}

	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return FetchResult{}, "", Error{Code: "upstream_timeout", Status: http.StatusGatewayTimeout}
		}
		return FetchResult{}, "", ctx.Err()
	}

	return FetchResult{
		Body:                  body,
		ContentType:           strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0])),
		SubscriptionUserinfo:  submeta.Userinfo(resp.Header.Get("Subscription-Userinfo")),
		ProfileUpdateInterval: submeta.Interval(resp.Header.Get("Profile-Update-Interval")),
		ProfileTitle:          sanitizeTitle(resp.Header.Get("Profile-Title")),
		ContentDisposition:    sanitizeDisposition(resp.Header.Get("Content-Disposition")),
	}, "", nil
}

func invalidHeaderRune(r rune) bool {
	return (r < 0x20 && r != '\t') || r == 0x7f
}

func sanitizeTitle(v string) string {
	v = strings.Trim(v, " \t")
	if len(v) == 0 || len(v) > 128 || strings.ContainsFunc(v, invalidHeaderRune) {
		return ""
	}
	return v
}

func sanitizeDisposition(v string) string {
	v = strings.Trim(v, " \t")
	if len(v) == 0 || len(v) > 256 || strings.ContainsFunc(v, invalidHeaderRune) {
		return ""
	}
	disposition, _, err := mime.ParseMediaType(v)
	if err != nil || (disposition != "attachment" && disposition != "inline") {
		return ""
	}
	return v
}

type wireReader struct {
	reader io.Reader
	bytes  int64
}

func (r *wireReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.bytes += int64(n)
	return n, err
}
