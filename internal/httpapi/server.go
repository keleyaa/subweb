// Package httpapi is the single HTTP surface of Subweb: static SPA, /sub conversion,
// short links, hosted subscriptions, health probes and runtime config.
package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/keleyaa/subweb/internal/config"
	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/pipeline"
	"github.com/keleyaa/subweb/internal/netguard"
	"github.com/keleyaa/subweb/internal/ratelimit"
	"github.com/keleyaa/subweb/internal/store"
	"github.com/keleyaa/subweb/internal/submeta"
	"github.com/keleyaa/subweb/internal/turnstile"
)

// Verifier checks a Turnstile token.
type Verifier interface {
	Verify(ctx context.Context, token, remoteIP string) error
}

// Deps are the injectable collaborators of the server.
type Deps struct {
	Config   config.Config
	Engine   *engine.Engine
	Store    *store.DB // nil when persistence disabled
	Static   fs.FS     // SPA files (root contains index.html); may be nil
	Verifier Verifier  // nil → built from config
	Logger   *slog.Logger
}

type Server struct {
	cfg      config.Config
	eng      *engine.Engine
	db       *store.DB
	static   fs.FS
	verifier Verifier
	log      *slog.Logger

	hasher                 *ratelimit.IPHasher
	convLimit              *ratelimit.Limiter
	convLimitNet           *ratelimit.Limiter
	managedLimNet          *ratelimit.Limiter
	managedReadSlots       chan struct{}
	managedAdminReadSlots  chan struct{}
	managedDeleteReadSlots chan struct{}
	managedReadGate        *ratelimit.InFlightGate
	managedDeleteReadGate  *ratelimit.InFlightGate
	shortCreate            *ratelimit.Limiter
	shortDaily             *ratelimit.Limiter
	shortVerify            *ratelimit.Limiter
	shortVerifyNet         *ratelimit.Limiter
	verifyRate             *ratelimit.Limiter
	verifySlots            chan struct{}
	shortRes               *ratelimit.Limiter
	shortCreateNet         *ratelimit.Limiter
	shortResNet            *ratelimit.Limiter
	managedLim             *ratelimit.Limiter
	convGate               *ratelimit.InFlightGate
	managedFirst           managedFirstCache
}

func New(d Deps) *Server {
	c := d.Config
	s := &Server{cfg: c, eng: d.Engine, db: d.Store, static: d.Static, verifier: d.Verifier, log: d.Logger}
	if s.log == nil {
		s.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if s.verifier == nil && c.TurnstileEnabled {
		s.verifier = turnstile.New(c.TurnstileSecretKey, c.AppDomain, c.TurnstileTimeout)
	}
	s.hasher = ratelimit.NewIPHasher(c.IPHashSecret)
	s.convLimit = ratelimit.NewLimiter(c.ConversionRateLimit, c.ConversionRateWindow, c.ConversionRateMaxKeys)
	s.convLimitNet = ratelimit.NewLimiter(2*c.ConversionRateLimit, c.ConversionRateWindow, c.ConversionRateMaxKeys)
	s.managedLimNet = ratelimit.NewLimiter(60, time.Minute, 0)
	s.managedReadSlots = make(chan struct{}, 8)
	s.managedAdminReadSlots = make(chan struct{}, 8)
	s.managedDeleteReadSlots = make(chan struct{}, 8)
	s.managedReadGate = ratelimit.NewInFlightGate(8, 2)
	s.managedDeleteReadGate = ratelimit.NewInFlightGate(8, 2)
	s.shortCreate = ratelimit.NewLimiter(c.ShortLinkCreateLimit, c.ShortLinkCreateWindow, 0)
	s.shortDaily = ratelimit.NewLimiter(c.ShortLinkDailyLimit, c.ShortLinkDailyWindow, c.ShortLinkDailyMaxKeys)
	// Bound third-party validation independently from the creation quota.
	s.shortVerify = ratelimit.NewLimiter(3*c.ShortLinkCreateLimit, c.ShortLinkCreateWindow, 0)
	s.shortVerifyNet = ratelimit.NewLimiter(6*c.ShortLinkCreateLimit, c.ShortLinkCreateWindow, 0)
	s.verifyRate = ratelimit.NewLimiter(30, time.Second, 1)
	s.verifySlots = make(chan struct{}, 8)
	s.shortRes = ratelimit.NewLimiter(c.ShortLinkResolveLimit, c.ShortLinkResolveWindow, 0)
	s.shortCreateNet = ratelimit.NewLimiter(2*c.ShortLinkCreateLimit, c.ShortLinkCreateWindow, 0)
	s.shortResNet = ratelimit.NewLimiter(2*c.ShortLinkResolveLimit, c.ShortLinkResolveWindow, 0)
	s.managedLim = ratelimit.NewLimiter(30, time.Minute, 0)
	s.convGate = ratelimit.NewInFlightGate(c.ConversionMaxConcurrency, c.ConversionMaxPerIP)
	return s
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int) { w.status = c; w.ResponseWriter.WriteHeader(c) }

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func newRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rid := newRequestID()
	w.Header().Set("X-Request-Id", rid)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	sw := &statusWriter{ResponseWriter: w, status: 200}
	route := s.route(sw, r)
	// Zero-PII access log: no IP, no query string, no codes/tokens.
	level := slog.LevelInfo
	if sw.status == http.StatusOK && (route == "healthz" || route == "readyz") {
		level = slog.LevelDebug
	}
	s.log.Log(r.Context(), level, "request", "id", rid, "method", r.Method, "route", route, "status", sw.status, "ms", time.Since(start).Milliseconds())
}

func (s *Server) hostOf(r *http.Request) string {
	h := strings.ToLower(r.Host)
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	return strings.TrimSuffix(h, ".")
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) string {
	host := s.hostOf(r)
	isApp := host == s.cfg.AppDomain
	isAPI := host == s.cfg.APIDomain
	isShort := s.cfg.ShortLinksEnabled && host == s.cfg.ShortDomain
	if !isApp && !isAPI && !isShort {
		writeErr(w, http.StatusMisdirectedRequest, "misdirected_request", "unknown host")
		return "misdirected"
	}
	p := r.URL.Path
	if clean := path.Clean(p); p != clean && (clean == "/" || p != clean+"/") {
		writeErr(w, http.StatusBadRequest, "bad_path", "non-canonical path")
		return "bad_path"
	}
	switch {
	case p == "/healthz":
		if !allowProbeMethod(w, r) {
			return "healthz"
		}
		writeProbe(w, r, "ok\n")
		return "healthz"
	case p == "/readyz":
		if !allowProbeMethod(w, r) {
			return "readyz"
		}
		if s.db != nil {
			if err := s.db.Ping(); err != nil {
				writeErr(w, http.StatusServiceUnavailable, "not_ready", "store unavailable")
				return "readyz"
			}
		}
		// Report only trust of the actual TCP peer, never a forwarded address.
		if r.Header.Get("X-Subweb-Proxy-Check") == "1" {
			trusted := "0"
			if s.trustedProxy(remoteIP(r)) {
				trusted = "1"
			}
			w.Header().Set("X-Subweb-Proxy-Trusted", trusted)
		}
		writeProbe(w, r, "ready\n")
		return "readyz"
	case isAPI && p == "/sub":
		s.handleSub(w, r)
		return "sub"
	case isAPI && strings.HasPrefix(p, "/managed/"):
		s.handleManagedFetch(w, r, strings.TrimPrefix(p, "/managed/"))
		return "managed_fetch"
	case isApp && path.Clean(p) == "/conf/config.js":
		s.handleConfigJS(w, r)
		return "config"
	case isApp && p == "/short-api/links":
		s.handleShortCreate(w, r)
		return "short_create"
	case isApp && strings.HasPrefix(p, "/managed-api/"):
		s.handleManagedAPI(w, r)
		return "managed_api"
	}
	if isShort && len(p) > 1 && !strings.Contains(p[1:], "/") && store.ValidShortCode(p[1:]) && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		s.handleShortResolve(w, r, p[1:])
		return "short_resolve"
	}
	if isApp {
		s.serveStatic(w, r)
		return "static"
	}
	writeErr(w, http.StatusNotFound, "not_found", "not found")
	return "not_found"
}

func allowProbeMethod(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or HEAD required")
	return false
}

func writeProbe(w http.ResponseWriter, r *http.Request, body string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, body)
	}
}

// ---------- helpers ----------

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func remoteIP(r *http.Request) string {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remote = r.RemoteAddr
	}
	return remote
}

func (s *Server) trustedProxy(ip string) bool {
	if s.cfg.TrustedProxyCIDR == nil {
		return false
	}
	a, err := netip.ParseAddr(strings.TrimSpace(ip))
	return err == nil && s.cfg.TrustedProxyCIDR.Contains(a.Unmap().AsSlice())
}

func (s *Server) clientIP(r *http.Request) string {
	remote := remoteIP(r)
	if !s.trustedProxy(remote) {
		return remote
	}
	if values := r.Header.Values("X-Forwarded-For"); len(values) > 0 {
		// Repeated X-Forwarded-For fields form one ordered forwarding chain.
		parts := strings.Split(strings.Join(values, ","), ",")
		for i := len(parts) - 1; i >= 0; i-- {
			ip := strings.TrimSpace(parts[i])
			if _, err := netip.ParseAddr(ip); err != nil {
				break
			}
			if !s.trustedProxy(ip) {
				return ip
			}
		}
		return remote
	}
	if values := r.Header.Values("X-Real-IP"); len(values) != 0 {
		rip := strings.TrimSpace(values[len(values)-1])
		if _, err := netip.ParseAddr(rip); err == nil && !s.trustedProxy(rip) {
			return rip
		}
	}
	return remote
}

func (s *Server) clientKey(r *http.Request) string {
	ip := s.clientIP(r)
	if addr, err := netip.ParseAddr(ip); err == nil {
		addr = addr.Unmap()
		if addr.Is4() {
			ip = addr.String()
		} else {
			// Temporary IPv6 addresses within a subnet share the same budget.
			ip = netip.PrefixFrom(addr, 64).Masked().String()
		}
	}
	return s.hasher.Hash(ip)
}

func (s *Server) isAllowedOrigin(origin string) bool {
	if s.cfg.AllowsHTTPSOrigin(origin) {
		return true
	}
	if !strings.HasPrefix(s.cfg.APIURL, "http://") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.Opaque != "" || u.User != nil || u.Path != "" || u.RawPath != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(origin, "#") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1"
}

func (s *Server) setCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	w.Header().Add("Vary", "Origin")
	if origin == "" {
		return true
	}
	if !s.isAllowedOrigin(origin) {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Expose-Headers", "Subscription-Userinfo, Profile-Update-Interval, Content-Disposition, Retry-After")
	return true
}

func (s *Server) mapConversionError(w http.ResponseWriter, err error) {
	var ne netguard.Error
	var ee engine.Error
	if errors.As(err, &ne) && ne.Code == "dns_non_public" || errors.As(err, &ee) && ee.Code == "dns_non_public" {
		s.log.Debug("upstream DNS rejected", "code", "dns_non_public", "detail", "resolved non-public IP")
	}
	mapErr(w, err)
}

func mapErr(w http.ResponseWriter, err error) {
	var ee engine.Error
	var ne netguard.Error
	switch {
	case errors.As(err, &ee):
		writeErr(w, ee.Status, ee.Code, ee.Detail)
	case errors.As(err, &ne):
		writeErr(w, ne.Status, ne.Code, "upstream request rejected or failed")
	case errors.Is(err, context.Canceled):
		writeErr(w, 499, "client_closed", "request canceled")
	case errors.Is(err, context.DeadlineExceeded):
		writeErr(w, http.StatusGatewayTimeout, "timeout", "conversion timed out")
	default:
		writeErr(w, http.StatusInternalServerError, "internal_error", "internal error")
	}
}

// ---------- /sub ----------

func parseBoolPtr(v string) *bool {
	switch strings.ToLower(v) {
	case "true", "1":
		t := true
		return &t
	case "false", "0":
		f := false
		return &f
	}
	return nil
}

func queryBool(q url.Values, name string, fallback bool) bool {
	if value := parseBoolPtr(q.Get(name)); value != nil {
		return *value
	}
	return fallback
}

func splitSources(raw string) []string {
	var out []string
	for p := range strings.FieldsFuncSeq(raw, func(r rune) bool { return r == '|' || r == '\n' || r == '\r' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
			if len(out) > engine.MaxSources {
				break
			}
		}
	}
	return out
}

// Only discard a completely blank expression. Spaces around a real
// pattern are significant. Include the BOM treated as whitespace by JS.
func nodeFilter(raw string) string {
	if strings.TrimFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' }) == "" {
		return ""
	}
	return raw
}

// ParseOptions converts /sub query parameters to ConversionOptions.
func ParseOptions(q url.Values) (ir.ConversionOptions, error) {
	t, ok := ir.ParseTarget(q.Get("target"), q.Get("ver"))
	if !ok {
		return ir.ConversionOptions{}, engine.Error{Status: http.StatusBadRequest, Code: "invalid_target", Detail: "unsupported target"}
	}
	opts := ir.ConversionOptions{
		Target: t, SourceURLs: splitSources(q.Get("url")), ConfigURL: strings.TrimSpace(q.Get("config")),
		Include: nodeFilter(q.Get("include")), Exclude: nodeFilter(q.Get("exclude")),
		Emoji: queryBool(q, "emoji", true),
		UDP:   parseBoolPtr(q.Get("udp")), SkipCertVerify: parseBoolPtr(q.Get("scv")), TFO: parseBoolPtr(q.Get("tfo")),
		Sort: queryBool(q, "sort", false), NodeListOnly: queryBool(q, "list", false), AppendType: queryBool(q, "append_type", false),
		Preserve: queryBool(q, "preserve", true), StrictDNS: queryBool(q, "strict", false), ProviderMode: q.Get("mode") == "provider",
		RuleSetMode: queryBool(q, "rule_set", false), Filename: sanitizeFilename(q.Get("filename")),
	}
	if len(opts.SourceURLs) == 0 {
		return opts, engine.Error{Status: http.StatusBadRequest, Code: "missing_url", Detail: "url is required"}
	}
	if len(opts.Include) > 4096 || len(opts.Exclude) > 4096 {
		return opts, engine.Error{Status: http.StatusBadRequest, Code: "invalid_regex", Detail: "regex too long"}
	}
	if err := engine.ValidateOptions(opts); err != nil {
		return opts, err
	}
	return opts, nil
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`"\/:*?<>|;`, r) {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= 100 {
			break
		}
	}
	return b.String()
}

func (s *Server) acquireConversion(w http.ResponseWriter, r *http.Request, key string) func() {
	release, limit := s.convGate.TryAcquireWithNetwork(key, s.clientNetworkKey(r))
	if release == nil {
		if limit == ratelimit.ClientLimit {
			w.Header().Set("Retry-After", "1")
			writeErr(w, http.StatusTooManyRequests, "too_many_inflight", "too many concurrent requests")
		} else {
			w.Header().Set("Retry-After", "2")
			writeErr(w, http.StatusServiceUnavailable, "busy", "server busy")
		}
	}
	return release
}

func (s *Server) handleSub(w http.ResponseWriter, r *http.Request) {
	if !s.setCORS(w, r) {
		writeErr(w, http.StatusForbidden, "origin_not_allowed", "origin not allowed")
		return
	}
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Max-Age", "600")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	if int64(len(r.URL.RawQuery)) > s.cfg.ConversionMaxRequestBytes {
		writeErr(w, http.StatusRequestURITooLong, "request_too_large", "query too large")
		return
	}
	key := s.clientKey(r)
	if denied, retry := ratelimit.AllowAll(s.shortNetwork(r, s.convLimitNet), s.convLimit.For(key)); denied != nil {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
		return
	}
	release := s.acquireConversion(w, r, key)
	if release == nil {
		return
	}
	defer release()

	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_query", "invalid query string")
		return
	}
	opts, err := ParseOptions(q)
	if err != nil {
		mapErr(w, err)
		return
	}
	var out engine.Output
	isInspection := queryBool(q, "inspect", false)
	if isInspection {
		out, err = s.eng.Inspect(r.Context(), opts)
	} else {
		out, err = s.eng.Convert(r.Context(), opts)
	}
	if err != nil {
		s.mapConversionError(w, err)
		return
	}
	if s.writeOutput(w, r, out, opts.Filename, isInspection) && !isInspection {
		s.convGate.RecordSuccess(key)
	}
}

func (s *Server) writeOutput(w http.ResponseWriter, r *http.Request, out engine.Output, filename string, inspect bool) bool {
	h := w.Header()
	h.Set("Content-Type", out.ContentType)
	h.Set("Cache-Control", "no-store")
	if out.DNSGroupApproximated {
		h.Set("Warning", `299 subweb "dns_group_approximated"`)
	}
	if out.DNSPoolApproximated {
		h.Add("Warning", `299 subweb "dns_pool_approximated"`)
	}
	if !inspect {
		setSubscriptionHeaders(h, subscriptionHeaders(out, filename))
	}
	return writeSubscriptionBody(w, r, out.Body)
}

func writeSubscriptionBody(w http.ResponseWriter, r *http.Request, body []byte) bool {
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return false
	}
	n, err := w.Write(body)
	return err == nil && n == len(body) && r.Context().Err() == nil
}

func subscriptionHeaders(out engine.Output, filename string) *store.ManagedSnapshotHeaders {
	headers := &store.ManagedSnapshotHeaders{
		SubscriptionUserinfo:  out.Meta.SubscriptionUserinfo,
		ProfileUpdateInterval: out.Meta.ProfileUpdateInterval,
	}
	name := filename
	if name == "" {
		name = sanitizeFilename(out.Meta.ProfileTitle)
	}
	if name != "" {
		headers.ContentDisposition = "attachment; filename*=UTF-8''" + strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
	} else {
		headers.ContentDisposition = out.Meta.ContentDisposition
	}
	return headers
}

func setSubscriptionHeaders(h http.Header, headers *store.ManagedSnapshotHeaders) {
	if headers == nil {
		return
	}
	for name, value := range map[string]string{
		"Subscription-Userinfo":   submeta.Userinfo(headers.SubscriptionUserinfo),
		"Profile-Update-Interval": submeta.Interval(headers.ProfileUpdateInterval),
		"Content-Disposition":     headers.ContentDisposition,
	} {
		if value == "" || len(value) > 4096 {
			continue
		}
		valid := true
		for _, r := range value {
			if (r < 0x20 && r != '\t') || r == 0x7f {
				valid = false
				break
			}
		}
		if valid {
			h.Set(name, value)
		}
	}
}

// ---------- config.js & static ----------

func (s *Server) handleConfigJS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	siteKey := ""
	if s.cfg.ShortLinksEnabled && s.cfg.TurnstileEnabled {
		siteKey = s.cfg.TurnstileSiteKey
	}
	cfg := map[string]any{
		"apiUrl": s.cfg.APIURL, "shortLinksEnabled": s.cfg.ShortLinksEnabled, "customBackendEnabled": s.cfg.CustomBackendEnabled,
		"conversionMaxRequestBytes": s.cfg.ConversionMaxRequestBytes,
		"turnstileSiteKey":          siteKey, "managedLinksEnabled": s.cfg.ManagedLinksEnabled,
		"managedSnapshotsEnabled": s.cfg.ManagedSnapshotsEnabled,
	}
	b, _ := json.Marshal(cfg)
	payload := fmt.Sprintf("window.__SUBWEB_CONFIG__ = %s;\nwindow.config = window.__SUBWEB_CONFIG__;\n", b)
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, payload)
}

func (s *Server) csp() string {
	turnstile := ""
	if s.cfg.ShortLinksEnabled && s.cfg.TurnstileEnabled {
		turnstile = " https://challenges.cloudflare.com"
	}
	return "default-src 'self'; script-src 'self'" + turnstile + "; frame-src 'self'" + turnstile + "; " +
		"connect-src 'self' " + s.cfg.APIURL + turnstile + "; img-src 'self' data:; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'"
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", s.csp())
	h.Set("X-Frame-Options", "DENY")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	if s.static == nil {
		writeErr(w, http.StatusNotFound, "not_found", "frontend not bundled")
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	for _, segment := range strings.Split(name, "/") {
		if strings.HasPrefix(segment, ".") || strings.HasPrefix(segment, "_") {
			writeErr(w, http.StatusNotFound, "not_found", "not found")
			return
		}
	}
	if name == "" || name == "." {
		name = "index.html"
	}
	if !isPublicAsset(name) {
		_, err := fs.Stat(s.static, name)
		if path.Ext(name) != "" || strings.HasPrefix(name, "assets/") || !errors.Is(err, fs.ErrNotExist) {
			writeErr(w, http.StatusNotFound, "not_found", "not found")
			return
		}
		name = "index.html"
	}
	data, err := fs.ReadFile(s.static, name)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	origin := s.cfg.AppOrigin
	if origin == "" {
		origin = "https://" + s.cfg.AppDomain
	}
	if name == "index.html" || name == "robots.txt" || name == "sitemap.xml" {
		data = []byte(strings.ReplaceAll(string(data), "__SUBWEB_PUBLIC_ORIGIN__", origin))
	}
	if strings.HasPrefix(name, "assets/") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	ct := contentTypeByExt(path.Ext(name))
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func isPublicAsset(name string) bool {
	switch name {
	case "index.html", "apple-touch-icon.png", "favicon.svg", "icon-192.png", "icon-512.png",
		"robots.txt", "site.webmanifest", "sitemap.xml":
		return true
	}
	file, asset := strings.CutPrefix(name, "assets/")
	if !asset || strings.Contains(file, "/") {
		return false
	}
	switch path.Ext(file) {
	case ".js", ".mjs", ".css", ".svg", ".png", ".woff2":
		return true
	}
	return false
}

func contentTypeByExt(ext string) string {
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".json":
		return "application/json"
	case ".webmanifest":
		return "application/manifest+json"
	case ".xml":
		return "application/xml; charset=utf-8"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".woff2":
		return "font/woff2"
	}
	return "application/octet-stream"
}

// ---------- short links ----------

// Do not let HTTP/1 drain an unfinished upload before flushing an early response.
func rejectUnreadBody(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	if r.ProtoMajor == 1 && r.Body != nil && r.Body != http.NoBody {
		w.Header().Set("Connection", "close")
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
	}
	writeErr(w, status, code, msg)
}

func (s *Server) readJSON(w http.ResponseWriter, r *http.Request, v any, maxBytes int64, timeout time.Duration) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		rejectUnreadBody(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type", "application/json required")
		return false
	}
	rc := http.NewResponseController(w)
	if timeout > 0 {
		_ = rc.SetReadDeadline(time.Now().Add(timeout))
	}
	if err := jsonv2.UnmarshalRead(http.MaxBytesReader(w, r.Body, maxBytes), v, jsonv2.MatchCaseInsensitiveNames(true)); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			rejectUnreadBody(w, r, http.StatusRequestEntityTooLarge, "request_too_large", "JSON body too large")
		} else {
			rejectUnreadBody(w, r, http.StatusBadRequest, "invalid_body", "invalid JSON body")
		}
		return false
	}
	// UnmarshalRead verifies EOF. Only the conversion phase may outlive the read budget.
	if timeout > 0 {
		_ = rc.SetReadDeadline(time.Time{})
	}
	return true
}

func (s *Server) sameOrigin(r *http.Request) bool {
	return s.isAllowedOrigin(r.Header.Get("Origin"))
}

// canonicalShortURL uses the same HTTP(S) special-query encoding for storage,
// size checks and Location. Keep escapes, parameter ordering and repeated keys.
func canonicalShortURL(raw string, legacy bool) (*url.URL, bool) {
	if strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, false
	}
	if legacy {
		raw = strings.TrimSpace(raw)
	} else if strings.Contains(raw, "#") {
		// url.Parse discards an empty fragment, including a trailing '#'.
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, false
	}
	const hexDigits = "0123456789ABCDEF"
	var query strings.Builder
	query.Grow(len(u.RawQuery))
	for i := 0; i < len(u.RawQuery); i++ {
		c := u.RawQuery[i]
		if c <= ' ' || c >= 0x7f || c == '"' || c == '#' || c == '<' || c == '>' || c == '\'' {
			query.WriteByte('%')
			query.WriteByte(hexDigits[c>>4])
			query.WriteByte(hexDigits[c&15])
		} else {
			query.WriteByte(c)
		}
	}
	u.RawQuery = query.String()
	return u, true
}

func (s *Server) validTargetURL(u *url.URL) bool {
	if u == nil || u.User != nil || u.Fragment != "" || u.RawFragment != "" || len(u.String()) > 8192 || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	if s.isBuiltinConversion(u) {
		// The generated redirect must fit the query limit enforced by /sub.
		if int64(len(u.RawQuery)) > s.cfg.ConversionMaxRequestBytes {
			return false
		}
		_, err := url.ParseQuery(u.RawQuery)
		return err == nil
	}
	return s.cfg.CustomBackendEnabled && u.Scheme == "https" && strings.HasSuffix(u.Path, "/sub") &&
		path.Clean(u.Path) == u.Path && config.ValidHostname(u.Hostname())
}

func (s *Server) isBuiltinConversion(u *url.URL) bool {
	api, _ := url.Parse(s.cfg.APIURL)
	return api != nil && strings.EqualFold(u.Hostname(), api.Hostname()) && u.Scheme == api.Scheme &&
		u.Path == "/sub" && effectivePort(u) == effectivePort(api)
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		// URL parsers normalize numeric ports, including leading zeroes. Treat
		// equivalent spellings as the same origin when creating a short link.
		if number, err := strconv.Atoi(port); err == nil {
			return strconv.Itoa(number)
		}
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	if u.Scheme == "http" {
		return "80"
	}
	return ""
}

// shortNetwork returns a disabled quota for IPv4, including mapped addresses.
func (s *Server) shortNetwork(r *http.Request, limit *ratelimit.Limiter) ratelimit.Quota {
	key := s.clientNetworkKey(r)
	if key == "" {
		return ratelimit.Quota{}
	}
	return limit.For(key)
}
func (s *Server) clientNetworkKey(r *http.Request) string {
	addr, err := netip.ParseAddr(s.clientIP(r))
	if err != nil || !addr.Unmap().Is6() {
		return ""
	}
	return s.hasher.Hash(netip.PrefixFrom(addr, 48).Masked().String())
}

func shortLimitError(w http.ResponseWriter, retry int, detail string) {
	w.Header().Set("Retry-After", strconv.Itoa(retry))
	writeErr(w, http.StatusTooManyRequests, "rate_limited", detail)
}

// A verification slot covers only siteverify. A busy instance must not
// charge a client, nor may a rejected prefix consume the global rate.
func (s *Server) verifyShort(r *http.Request, key, token string) (error, int) {
	select {
	case s.verifySlots <- struct{}{}:
		defer func() { <-s.verifySlots }()
	default:
		return nil, 1
	}
	if _, retry := ratelimit.AllowAll(s.shortNetwork(r, s.shortVerifyNet), s.shortVerify.For(key), s.verifyRate.For("siteverify")); retry != 0 {
		return nil, retry
	}
	if s.verifier == nil {
		return turnstile.ErrInvalid, 0
	}
	return s.verifier.Verify(r.Context(), token, s.clientIP(r)), 0
}

func (s *Server) handleShortCreate(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.ShortLinksEnabled || s.db == nil {
		rejectUnreadBody(w, r, http.StatusNotFound, "not_found", "short links disabled")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		rejectUnreadBody(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	if !s.sameOrigin(r) {
		rejectUnreadBody(w, r, http.StatusForbidden, "origin_not_allowed", "origin not allowed")
		return
	}
	key := s.clientKey(r)
	var body struct {
		URL            string `json:"url"`
		Alias          string `json:"alias"`
		TurnstileToken string `json:"turnstileToken"`
	}
	if !s.readJSON(w, r, &body, 16<<10, 0) {
		return
	}
	target, valid := canonicalShortURL(body.URL, false)
	if !valid || !s.validTargetURL(target) {
		writeErr(w, http.StatusBadRequest, "invalid_url", "url must be a conversion link")
		return
	}
	alias := strings.TrimSpace(body.Alias)
	if alias != "" && !store.ValidShortCode(alias) {
		writeErr(w, http.StatusBadRequest, "invalid_alias", "invalid or reserved alias")
		return
	}
	if s.cfg.TurnstileEnabled {
		verifyErr, retry := s.verifyShort(r, key, body.TurnstileToken)
		if retry != 0 {
			shortLimitError(w, retry, "too many verification attempts")
			return
		}
		switch {
		case errors.Is(verifyErr, context.Canceled):
			mapErr(w, verifyErr)
			return
		case errors.Is(verifyErr, context.DeadlineExceeded):
			writeErr(w, http.StatusGatewayTimeout, "turnstile_timeout", "human verification timed out")
			return
		case verifyErr != nil:
			writeErr(w, http.StatusForbidden, "turnstile_failed", "human verification failed")
			return
		}
	}
	if denied, retry := ratelimit.AllowAll(s.shortNetwork(r, s.shortCreateNet), s.shortCreate.For(key), s.shortDaily.For(key)); denied != nil {
		message := "too many requests"
		if denied == s.shortDaily {
			message = "daily limit reached"
		}
		shortLimitError(w, retry, message)
		return
	}
	// Custom converters may use a different regex dialect.
	if s.isBuiltinConversion(target) {
		q := target.Query()
		if !validateNodeFilters(w, r, ir.ConversionOptions{
			Include: nodeFilter(q.Get("include")), Exclude: nodeFilter(q.Get("exclude")),
			ProviderMode: q.Get("mode") == "provider",
		}) {
			return
		}
	}
	link, err := s.db.CreateShortLinkContext(r.Context(), target.String(), alias, s.cfg.ShortLinkTTL)
	switch {
	case errors.Is(err, store.ErrShortCapacity):
		writeErr(w, http.StatusServiceUnavailable, "short_capacity", "active short link capacity reached")
		return
	case errors.Is(err, store.ErrAliasUnavailable):
		writeErr(w, http.StatusConflict, "alias_unavailable", "alias unavailable")
		return
	case err != nil:
		writeStoreLookupError(w, err)
		return
	}
	shortOrigin := s.cfg.ShortOrigin
	if shortOrigin == "" {
		shortOrigin = "https://" + s.cfg.ShortDomain
	}
	writeJSON(w, http.StatusCreated, map[string]any{"code": link.Code, "shortUrl": shortOrigin + "/" + link.Code, "expiresAt": link.ExpiresAt})
}

func (s *Server) handleShortResolve(w http.ResponseWriter, r *http.Request, code string) {
	if s.db == nil {
		writeErr(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	if _, retry := ratelimit.AllowAll(s.shortNetwork(r, s.shortResNet), s.shortRes.For(s.clientKey(r))); retry != 0 {
		shortLimitError(w, retry, "too many requests")
		return
	}
	link, err := s.db.ResolveShortLink(code)
	if err != nil {
		writeStoreLookupError(w, err)
		return
	}
	// Legacy imports preserve the original value. Trim surrounding spaces
	// only after checking the original record for control characters.
	target, valid := canonicalShortURL(link.URL, true)
	if !valid {
		writeErr(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header()["Content-Type"] = nil // Suppress http.Redirect's HTML fallback.
	http.Redirect(w, r, target.String(), http.StatusFound)
}

// ---------- hosted (managed) subscriptions ----------

func (s *Server) handleManagedAPI(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.ManagedLinksEnabled || s.db == nil {
		rejectUnreadBody(w, r, http.StatusNotFound, "not_found", "hosted subscriptions disabled")
		return
	}
	if !s.sameOrigin(r) {
		rejectUnreadBody(w, r, http.StatusForbidden, "origin_not_allowed", "origin not allowed")
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/managed-api/")
	allow := http.MethodPost
	switch sub {
	case "links":
		allow += ", " + http.MethodDelete
	case "links/status", "links/rotate":
	default:
		rejectUnreadBody(w, r, http.StatusNotFound, "not_found", "not found")
		return
	}
	if r.Method != http.MethodPost && (sub != "links" || r.Method != http.MethodDelete) {
		w.Header().Set("Allow", allow)
		rejectUnreadBody(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	if denied, retry := ratelimit.AllowAll(s.shortNetwork(r, s.managedLimNet), s.managedLim.For(s.clientKey(r))); denied != nil {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		rejectUnreadBody(w, r, http.StatusTooManyRequests, "rate_limited", "too many requests")
		return
	}
	if sub == "links" && r.Method == http.MethodPost {
		auth, token, hasScheme := strings.Cut(r.Header.Get("Authorization"), " ")
		if !hasScheme || !strings.EqualFold(auth, "Bearer") || s.cfg.ManagedLinksAdminToken == "" ||
			subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), []byte(s.cfg.ManagedLinksAdminToken)) != 1 {
			rejectUnreadBody(w, r, http.StatusUnauthorized, "unauthorized", "invalid admin token")
			return
		}
	}
	var body struct {
		Query        string `json:"query"`
		KeepSnapshot bool   `json:"keepSnapshot"`
		OwnerToken   string `json:"ownerToken"`
	}
	maxBodyBytes := int64(16 << 10)
	maxQueryBytes := s.cfg.ConversionMaxRequestBytes
	if maxQueryBytes <= 0 {
		maxQueryBytes = 64 << 10
	}
	if r.Method == http.MethodPost && (sub == "links" || sub == "links/rotate") {
		// JSON can expand a single byte into a six-byte Unicode escape.
		maxBodyBytes += 6 * maxQueryBytes
	}
	if !s.readManagedJSON(w, r, &body, maxBodyBytes, sub == "links" && r.Method == http.MethodPost) {
		return
	}
	if int64(len(body.Query)) > maxQueryBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "request_too_large", "managed query too large")
		return
	}
	if err := r.Context().Err(); err != nil {
		mapErr(w, err)
		return
	}
	switch {
	case sub == "links" && r.Method == http.MethodPost:
		validated, ok := s.validateManagedQuery(w, r, body.Query, nil)
		if !ok {
			return
		}
		owner, rec, err := s.db.CreateManagedContext(r.Context(), body.Query, body.KeepSnapshot && s.cfg.ManagedSnapshotsEnabled)
		if errors.Is(err, store.ErrQuotaExceeded) {
			writeErr(w, http.StatusConflict, "quota_exceeded", "hosted link quota reached")
			return
		} else if err != nil {
			writeStoreLookupError(w, err)
			return
		}
		if validated != nil {
			s.managedFirst.put(rec.AccessToken, *validated)
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ownerToken": owner, "url": s.cfg.APIURL + "/managed/" + rec.AccessToken, "expiresAt": rec.ExpiresAt})
	case sub == "links/status" && r.Method == http.MethodPost:
		rec, err := s.db.GetManagedByOwner(body.OwnerToken)
		if err != nil {
			writeStoreLookupError(w, err)
			return
		}
		s.writeManagedStatus(w, rec)
	case sub == "links/rotate" && r.Method == http.MethodPost:
		var validated *engine.Output
		if body.Query != "" {
			var ok bool
			validated, ok = s.validateManagedQuery(w, r, body.Query, &body.OwnerToken)
			if !ok {
				return
			}
		}
		rec, err := s.db.RotateManagedContext(r.Context(), body.OwnerToken, body.Query, body.Query != "")
		if err != nil {
			writeStoreLookupError(w, err)
			return
		}
		if validated != nil {
			s.managedFirst.put(rec.AccessToken, *validated)
		}
		s.writeManagedStatus(w, rec)
	case sub == "links" && r.Method == http.MethodDelete:
		if err := s.db.RevokeManagedContext(r.Context(), body.OwnerToken); err != nil {
			writeStoreLookupError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) writeManagedStatus(w http.ResponseWriter, rec store.ManagedRecord) {
	enabled := s.cfg.ManagedSnapshotsEnabled && rec.KeepSnapshot
	writeJSON(w, http.StatusOK, map[string]any{
		"url": s.cfg.APIURL + "/managed/" + rec.AccessToken, "expiresAt": rec.ExpiresAt,
		"lastResult": rec.LastResult, "lastChecked": rec.LastChecked, "lastSuccess": rec.LastSuccess, "keepSnapshot": rec.KeepSnapshot,
		"snapshotAvailable": enabled && len(rec.SnapshotPayload) > 0,
		"snapshotTooLarge":  enabled && rec.SnapshotTooLarge,
	})
}

func parseManagedOptions(raw string, legacy bool) (ir.ConversionOptions, bool, error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return ir.ConversionOptions{}, false, engine.Error{Status: http.StatusBadRequest, Code: "invalid_query", Detail: "invalid query string"}
	}
	opts, err := ParseOptions(q)
	if err != nil {
		return ir.ConversionOptions{}, false, err
	}
	downgraded, err := managedStrictPolicy(&opts, legacy)
	return opts, downgraded, err
}

// Legacy strict queries are downgraded only in memory during refresh.
func managedStrictPolicy(opts *ir.ConversionOptions, legacy bool) (downgraded bool, err error) {
	if !opts.StrictDNS {
		return false, nil
	}
	if !legacy {
		return false, engine.Error{Status: http.StatusBadRequest, Code: "strict_not_supported_for_managed", Detail: "strict DNS is only available for direct conversion"}
	}
	opts.StrictDNS = false
	return true, nil
}

func setManagedDowngradeHeader(h http.Header, downgraded bool) {
	if downgraded {
		h.Set("X-Subweb-Strict-Downgraded", "1")
	}
}

// Compile filters before persisting a link, without fetching its subscription.
func validateNodeFilters(w http.ResponseWriter, r *http.Request, opts ir.ConversionOptions) bool {
	if opts.ProviderMode || (opts.Include == "" && opts.Exclude == "") {
		return true
	}
	if _, _, err := pipeline.ProcessNodes(r.Context(), nil, opts); err != nil {
		var pe pipeline.Error
		if errors.As(err, &pe) {
			writeErr(w, http.StatusBadRequest, pe.Code, pe.Detail)
		} else {
			mapErr(w, err)
		}
		return false
	}
	return true
}

func (s *Server) validateManagedQuery(w http.ResponseWriter, r *http.Request, raw string, owner *string) (*engine.Output, bool) {
	opts, _, err := parseManagedOptions(raw, false)
	if err != nil {
		mapErr(w, err)
		return nil, false
	}
	if owner != nil {
		if _, err := s.db.GetManagedByOwner(*owner); err != nil {
			writeStoreLookupError(w, err)
			return nil, false
		}
	}
	if !validateNodeFilters(w, r, opts) {
		return nil, false
	}
	release := s.acquireConversion(w, r, s.clientKey(r))
	if release == nil {
		return nil, false
	}
	defer release()
	// Use the same parser, rules and renderer as refresh.
	out, err := s.eng.Convert(r.Context(), opts)
	if err != nil {
		var failure engine.Error
		if errors.As(err, &failure) && (failure.Code == "dns_incompatible" || failure.Code == "rule_incompatible") {
			failure.Status = http.StatusBadRequest
			err = failure
		}
		s.mapConversionError(w, err)
		return nil, false
	}
	return &out, true
}

func (s *Server) handleManagedFetch(w http.ResponseWriter, r *http.Request, token string) {
	if !s.cfg.ManagedLinksEnabled || s.db == nil || !config.IsHex64(token) {
		writeErr(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	key := s.clientKey(r)
	if denied, retry := ratelimit.AllowAll(s.shortNetwork(r, s.convLimitNet), s.convLimit.For(key)); denied != nil {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
		return
	}
	rec, err := s.db.GetManagedByAccess(token)
	if err != nil {
		writeStoreLookupError(w, err)
		return
	}
	release := s.acquireConversion(w, r, key)
	if release == nil {
		return
	}
	defer release()

	opts, downgraded, perr := parseManagedOptions(rec.Query, true)
	var out engine.Output
	if perr == nil {
		var cached bool
		out, cached = s.managedFirst.take(r.Context(), token, r.Method == http.MethodGet)
		if !cached {
			out, perr = s.eng.Convert(r.Context(), opts)
		}
	}
	if err := r.Context().Err(); err != nil {
		mapErr(w, err)
		return
	}
	if perr != nil {
		if err := s.db.RecordManagedFetchContext(r.Context(), token, "error", "", nil, nil, s.cfg.ManagedSnapshotsEnabled); err != nil {
			writeStoreLookupError(w, err)
			return
		}
		// A concurrent request may have refreshed the snapshot while conversion ran.
		// Re-read it and confirm the access token remains valid before fallback.
		rec, err = s.db.GetManagedByAccess(token)
		if err != nil {
			writeStoreLookupError(w, err)
			return
		}
		if rec.KeepSnapshot && s.cfg.ManagedSnapshotsEnabled && len(rec.SnapshotPayload) > 0 {
			setManagedDowngradeHeader(w.Header(), downgraded)
			w.Header().Set("X-Subweb-Snapshot", "stale")
			w.Header().Set("Warning", `110 subweb "Response is stale"`)
			w.Header().Set("Content-Type", rec.SnapshotMIME)
			w.Header().Set("Cache-Control", "no-store")
			setSubscriptionHeaders(w.Header(), rec.SnapshotHeaders)
			// A complete snapshot delivery counts for returning-client
			// admission even though the upstream refresh failed.
			if writeSubscriptionBody(w, r, rec.SnapshotPayload) {
				s.convGate.RecordSuccess(key)
			}
			return
		}
		s.mapConversionError(w, perr)
		return
	}
	if err := s.db.RecordManagedFetchContext(r.Context(), token, "live", out.ContentType, out.Body, subscriptionHeaders(out, opts.Filename), s.cfg.ManagedSnapshotsEnabled); err != nil {
		writeStoreLookupError(w, err)
		return
	}
	setManagedDowngradeHeader(w.Header(), downgraded)
	if s.writeOutput(w, r, out, opts.Filename, false) {
		s.convGate.RecordSuccess(key)
	}
}

func writeStoreLookupError(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		mapErr(w, err)
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	writeErr(w, http.StatusServiceUnavailable, "store_unavailable", "store unavailable")
}

// Limit only request decoding. Conversion and database work never retain a slot.
func (s *Server) readManagedJSON(w http.ResponseWriter, r *http.Request, body any, maxBytes int64, admin bool) bool {
	slots := s.managedReadSlots
	var release func()
	if admin {
		slots = s.managedAdminReadSlots
	} else {
		gate := s.managedReadGate
		if r.Method == http.MethodDelete {
			slots = s.managedDeleteReadSlots
			gate = s.managedDeleteReadGate
		}
		release, _ = gate.TryAcquireWithNetwork(s.clientKey(r), s.clientNetworkKey(r))
		if release == nil {
			w.Header().Set("Retry-After", "5")
			rejectUnreadBody(w, r, http.StatusServiceUnavailable, "busy", "request reader busy")
			return false
		}
		defer release()
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		w.Header().Set("Retry-After", "5")
		rejectUnreadBody(w, r, http.StatusServiceUnavailable, "busy", "request reader busy")
		return false
	}
	return s.readJSON(w, r, body, maxBytes, 5*time.Second)
}
