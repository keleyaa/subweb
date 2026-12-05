package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/keleyaa/subweb/services/gateway/internal/config"
	"github.com/keleyaa/subweb/services/gateway/internal/shortcode"
)

// Dependencies are the handlers and readiness check used by the HTTP server.
//
// Dependency handlers must use only http.ResponseWriter's base Header, WriteHeader,
// and Write methods. Gateway atomically buffers their responses, so streaming,
// WebSocket upgrades, connection hijacking, HTTP/2 push, flushing, and other
// optional ResponseWriter capabilities are unsupported.
type Dependencies struct {
	Converter     http.Handler
	AppShortLinks http.Handler
	ManagedLinks  http.Handler
	ShortLinks    http.Handler
	Static        http.Handler
	RuntimeConfig http.Handler
	Readiness     func(context.Context) error
	Logger        *slog.Logger
}

// NewServer creates the Gateway's single HTTP entrypoint.
func NewServer(cfg config.Config, deps Dependencies) *http.Server {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	handler := gatewayHandler{
		cfg:    cfg,
		deps:   deps,
		logger: logger,
	}
	return &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           http.HandlerFunc(handler.serveHTTP),
		ReadHeaderTimeout: publicReadHeaderTimeout,
		ReadTimeout:       publicReadTimeout,
		WriteTimeout:      publicWriteTimeout,
		IdleTimeout:       publicIdleTimeout,
		MaxHeaderBytes:    publicMaxHeaderBytes,
	}
}

type gatewayHandler struct {
	cfg    config.Config
	deps   Dependencies
	logger *slog.Logger
}

type hostKind int

const (
	publicReadHeaderTimeout = 5 * time.Second
	publicReadTimeout       = 30 * time.Second
	publicWriteTimeout      = 30 * time.Second
	publicIdleTimeout       = 60 * time.Second
	publicMaxHeaderBytes    = 32 * 1024

	unknownHost hostKind = iota
	appHost
	apiHost
	shortHost
)

func (handler gatewayHandler) serveHTTP(response http.ResponseWriter, request *http.Request) {
	requestID := newRequestID()
	startedAt := time.Now()
	writer := &requestIDResponseWriter{
		ResponseWriter: response,
		requestID:      requestID,
	}
	writer.enforceRequestID()
	// The Gateway sets these itself so deployments that do not install the
	// documented reverse-proxy snippet still receive them. CSP and HSTS remain
	// the external TLS entry point's responsibility because it owns the origin.
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.Header().Set("Referrer-Policy", "no-referrer")
	writer.Header().Set("X-Frame-Options", "DENY")
	writer.Header().Set("Permissions-Policy", "camera=(), geolocation=(), microphone=()")

	defer func() {
		if recover() != nil {
			handler.logger.Error("gateway handler panic",
				"request_id", requestID,
				"method", request.Method,
				"status", http.StatusInternalServerError,
			)
			WriteProblem(writer, requestID, Problem{
				Status: http.StatusInternalServerError,
				Code:   "internal_error",
			})
		}
		writer.enforceRequestID()
		handler.logAccess(request, writer, requestID, startedAt)
	}()

	host := handler.classifyHost(request.Host)
	if host == unknownHost {
		writeStatusProblem(writer, requestID, http.StatusMisdirectedRequest, "misdirected_request")
		return
	}

	switch request.URL.Path {
	case "/healthz":
		if request.Method != http.MethodGet {
			writeMethodNotAllowed(writer, requestID, http.MethodGet)
			return
		}
		writeOK(writer)
		return
	case "/readyz":
		if host == shortHost {
			writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
			return
		}
		if request.Method != http.MethodGet {
			writeMethodNotAllowed(writer, requestID, http.MethodGet)
			return
		}
		if handler.deps.Readiness != nil && handler.deps.Readiness(request.Context()) != nil {
			writeStatusProblem(writer, requestID, http.StatusServiceUnavailable, "service_unavailable")
			return
		}
		writeOK(writer)
		return
	}

	switch host {
	case apiHost:
		handler.serveAPI(writer, request, requestID)
	case appHost:
		handler.serveApp(writer, request, requestID)
	case shortHost:
		handler.serveShort(writer, request, requestID)
	default:
		writeStatusProblem(writer, requestID, http.StatusMisdirectedRequest, "misdirected_request")
	}
}

// logAccess records one line per served request at info level. It intentionally
// excludes health probes, query strings, subscription URLs, raw client IPs, and
// short codes so the access log stays useful without becoming a data leak.
func (handler gatewayHandler) logAccess(request *http.Request, writer *requestIDResponseWriter, requestID string, startedAt time.Time) {
	hostKind := handler.classifyHost(request.Host)
	route := accessRoute(hostKind, request)
	if route == "" {
		return
	}
	handler.logger.Info("gateway request",
		"request_id", requestID,
		"host", accessHostClass(hostKind),
		"method", request.Method,
		"route", route,
		"status", writer.statusCode(),
		"duration_ms", time.Since(startedAt).Milliseconds(),
	)
}

// accessRoute maps a request onto a stable label. Health and readiness probes
// return an empty label so the container healthcheck cannot flood the log.
func accessRoute(hostKind hostKind, request *http.Request) string {
	if request.URL == nil {
		return "unknown"
	}
	path := request.URL.Path
	switch path {
	case "/healthz", "/readyz":
		return ""
	case "/sub":
		if hostKind == apiHost {
			return "sub"
		}
		return "foreign-host"
	case "/managed-api/links":
		return "managed-control"
	case "/short-api/links":
		if hostKind == appHost {
			return "short-create"
		}
		return "foreign-host"
	case "/conf/config.js":
		return "runtime-config"
	}
	if strings.HasPrefix(path, "/managed/") {
		return "managed-read"
	}
	if shortcode.ValidPath(path) {
		return "short-resolve"
	}
	if path == "/assets" || strings.HasPrefix(path, "/assets/") {
		return "asset"
	}
	return "static"
}

func accessHostClass(hostKind hostKind) string {
	switch hostKind {
	case appHost:
		return "app"
	case apiHost:
		return "api"
	case shortHost:
		return "short"
	default:
		return "unknown"
	}
}

func (handler gatewayHandler) serveAPI(writer http.ResponseWriter, request *http.Request, requestID string) {
	if strings.HasPrefix(request.URL.Path, "/managed/") && handler.deps.ManagedLinks != nil {
		handler.serveDependency(handler.deps.ManagedLinks, writer, request, requestID, handler.cfg.APIDomain)
		return
	}

	if request.URL.Path != "/sub" {
		writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
		return
	}
	if request.Method != http.MethodGet {
		writeMethodNotAllowed(writer, requestID, http.MethodGet)
		return
	}
	if handler.deps.Converter == nil {
		writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
		return
	}
	origins := request.Header.Values("Origin")
	converter := http.HandlerFunc(func(response http.ResponseWriter, sanitized *http.Request) {
		response.Header().Add("Vary", "Origin")
		if len(origins) == 1 && origins[0] == "https://"+handler.cfg.AppDomain {
			response.Header().Set("Access-Control-Allow-Origin", origins[0])
		}
		handler.deps.Converter.ServeHTTP(response, sanitized)
	})
	handler.serveDependency(converter, writer, request, requestID, handler.cfg.APIDomain)
}

func (handler gatewayHandler) serveApp(writer http.ResponseWriter, request *http.Request, requestID string) {
	if strings.HasPrefix(request.URL.Path, "/managed/") {
		writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
		return
	}
	if strings.HasPrefix(request.URL.Path, "/managed-api/") {
		if handler.deps.ManagedLinks == nil || request.URL.Path != "/managed-api/links" {
			writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
			return
		}
		origins := request.Header.Values("Origin")
		if len(origins) != 1 || origins[0] != "https://"+handler.cfg.AppDomain {
			writeStatusProblem(writer, requestID, http.StatusForbidden, "origin_invalid")
			return
		}
		handler.serveDependency(handler.deps.ManagedLinks, writer, request, requestID, handler.cfg.AppDomain)
		return
	}

	if request.URL.Path == "/short-api/links" {
		if request.URL.RawQuery != "" {
			writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
			return
		}
		shortLinks := handler.deps.AppShortLinks
		if shortLinks == nil {
			shortLinks = handler.deps.ShortLinks
		}
		if shortLinks == nil {
			writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
			return
		}
		if request.Method != http.MethodPost {
			writeMethodNotAllowed(writer, requestID, http.MethodPost)
			return
		}
		handler.serveDependency(shortLinks, writer, request, requestID, handler.cfg.AppDomain)
		return
	}

	if shortcode.ValidPath(request.URL.Path) {
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			writeMethodNotAllowed(writer, requestID, "GET, HEAD")
			return
		}
		shortLinks := handler.deps.AppShortLinks
		if shortLinks == nil {
			shortLinks = handler.deps.ShortLinks
		}
		if shortLinks == nil {
			writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
			return
		}
		handler.serveDependency(shortLinks, writer, request, requestID, handler.cfg.AppDomain)
		return
	}

	if strings.HasPrefix(request.URL.Path, "/short-api/") {
		writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
		return
	}
	if request.URL.Path == "/conf/config.js" && handler.deps.RuntimeConfig != nil {
		handler.deps.RuntimeConfig.ServeHTTP(writer, request)
		return
	}
	if handler.deps.Static == nil {
		writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
		return
	}
	handler.deps.Static.ServeHTTP(writer, request)
}

func (handler gatewayHandler) serveShort(writer http.ResponseWriter, request *http.Request, requestID string) {
	if !shortcode.ValidPath(request.URL.Path) {
		writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
		return
	}
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		writeMethodNotAllowed(writer, requestID, "GET, HEAD")
		return
	}
	shortLinks := handler.deps.ShortLinks
	if shortLinks == nil {
		shortLinks = handler.deps.AppShortLinks
	}
	if shortLinks == nil {
		writeStatusProblem(writer, requestID, http.StatusNotFound, "not_found")
		return
	}
	handler.serveDependency(shortLinks, writer, request, requestID, handler.cfg.ShortDomain)
}

func (handler gatewayHandler) serveDependency(dependency http.Handler, writer http.ResponseWriter, request *http.Request, requestID, publicDomain string) {
	dependencyRequest := request.Clone(request.Context())
	if dependencyRequest.Header == nil {
		dependencyRequest.Header = make(http.Header)
	}
	for header := range dependencyRequest.Header {
		name := strings.ToLower(header)
		if name == "authorization" ||
			name == "proxy-authorization" ||
			name == "cookie" ||
			name == "origin" ||
			name == "forwarded" ||
			strings.HasPrefix(name, "x-forwarded-") ||
			name == "x-real-ip" {
			delete(dependencyRequest.Header, header)
		}
	}
	dependencyRequest.Host = publicDomain
	dependencyRequest.Header.Set("X-Forwarded-Host", publicDomain)
	dependencyRequest.Header.Set("X-Forwarded-Proto", "https")
	dependencyRequest.Header.Set("X-Request-ID", requestID)
	if clientIP := handler.clientIP(request); clientIP != "" {
		dependencyRequest.RemoteAddr = net.JoinHostPort(clientIP, "0")
		dependencyRequest.Header.Set("X-Forwarded-For", clientIP)
		dependencyRequest.Header.Set("X-Real-IP", clientIP)
	}

	buffer := newBufferedResponseWriter(request.Method)
	dependency.ServeHTTP(buffer, dependencyRequest)
	if buffer.invalidStatus {
		writeStatusProblem(writer, requestID, http.StatusBadGateway, "upstream_invalid_status")
		return
	}
	if buffer.status == http.StatusSwitchingProtocols {
		writeStatusProblem(writer, requestID, http.StatusBadGateway, "upstream_protocol_not_supported")
		return
	}
	buffer.commit(writer)
}

func (handler gatewayHandler) classifyHost(value string) hostKind {
	host := requestHostname(value)
	if !isStrictASCIIHostname(host) {
		return unknownHost
	}
	switch {
	case strings.EqualFold(host, handler.cfg.AppDomain):
		return appHost
	case strings.EqualFold(host, handler.cfg.APIDomain):
		return apiHost
	case handler.cfg.ShortDomain != "" && strings.EqualFold(host, handler.cfg.ShortDomain):
		return shortHost
	default:
		return unknownHost
	}
}

func requestHostname(value string) string {
	if value == "" {
		return ""
	}
	if !strings.Contains(value, ":") {
		return value
	}
	if strings.Count(value, ":") != 1 {
		return ""
	}
	host, port, found := strings.Cut(value, ":")
	if !found || host == "" || strings.ContainsAny(host, "[]") || !isValidAuthorityPort(port) {
		return ""
	}
	return host
}

func isStrictASCIIHostname(value string) bool {
	if len(value) == 0 || len(value) > 253 {
		return false
	}

	labelStart := 0
	for index := 0; index <= len(value); index++ {
		if index != len(value) && value[index] != '.' {
			continue
		}

		label := value[labelStart:index]
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, character := range label {
			if (character < 'a' || character > 'z') &&
				(character < 'A' || character > 'Z') &&
				(character < '0' || character > '9') &&
				character != '-' {
				return false
			}
		}
		labelStart = index + 1
	}

	return true
}

func isValidAuthorityPort(value string) bool {
	if value == "" {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	port, err := strconv.Atoi(value)
	return err == nil && port >= 1 && port <= 65535
}

func (handler gatewayHandler) clientIP(request *http.Request) string {
	peerIP := socketClientIP(request.RemoteAddr)
	if peerIP == "" || handler.cfg.TrustedProxyCIDR == nil {
		return peerIP
	}
	peerAddress := net.ParseIP(peerIP)
	if peerAddress == nil || !handler.cfg.TrustedProxyCIDR.Contains(peerAddress) {
		return peerIP
	}
	if forwardedIP := clientIPFromForwardedFor(request.Header.Values("X-Forwarded-For"), handler.cfg.TrustedProxyCIDR); forwardedIP != "" {
		return forwardedIP
	}
	if realIP := clientIPFromRealIP(request.Header.Values("X-Real-IP")); realIP != "" {
		return realIP
	}
	return peerIP
}

func clientIPFromForwardedFor(values []string, trustedProxyCIDR *net.IPNet) string {
	for valueIndex := len(values) - 1; valueIndex >= 0; valueIndex-- {
		addresses := strings.Split(values[valueIndex], ",")
		for addressIndex := len(addresses) - 1; addressIndex >= 0; addressIndex-- {
			address := net.ParseIP(strings.TrimSpace(addresses[addressIndex]))
			if address == nil {
				return ""
			}
			if !trustedProxyCIDR.Contains(address) {
				return address.String()
			}
		}
	}
	return ""
}

func clientIPFromRealIP(values []string) string {
	if len(values) != 1 {
		return ""
	}
	address := net.ParseIP(strings.TrimSpace(values[0]))
	if address == nil {
		return ""
	}
	return address.String()
}

func socketClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return ""
	}
	address := net.ParseIP(host)
	if address == nil {
		return ""
	}
	return address.String()
}

func writeOK(writer http.ResponseWriter) {
	writer.Header().Set("Content-Type", "text/plain")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write([]byte("ok\n"))
}

func writeMethodNotAllowed(writer http.ResponseWriter, requestID, allow string) {
	writer.Header().Set("Allow", allow)
	writeStatusProblem(writer, requestID, http.StatusMethodNotAllowed, "method_not_allowed")
}

func writeStatusProblem(writer http.ResponseWriter, requestID string, status int, code string) {
	WriteProblem(writer, requestID, Problem{
		Status: status,
		Code:   code,
	})
}

type requestIDResponseWriter struct {
	http.ResponseWriter
	requestID string
	status    int
}

func (writer *requestIDResponseWriter) WriteHeader(status int) {
	writer.enforceRequestID()
	if writer.status == 0 {
		writer.status = status
	}
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *requestIDResponseWriter) Write(body []byte) (int, error) {
	writer.enforceRequestID()
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
	return writer.ResponseWriter.Write(body)
}

// statusCode reports the status the handler committed, defaulting to 200 for
// handlers that only wrote a body.
func (writer *requestIDResponseWriter) statusCode() int {
	if writer.status == 0 {
		return http.StatusOK
	}
	return writer.status
}

func (writer *requestIDResponseWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *requestIDResponseWriter) enforceRequestID() {
	header := writer.Header()
	for name := range header {
		if strings.EqualFold(name, "X-Request-ID") {
			delete(header, name)
		}
	}
	header.Set("X-Request-ID", writer.requestID)
}

type bufferedResponseWriter struct {
	header        http.Header
	finalHeader   http.Header
	body          bytes.Buffer
	method        string
	status        int
	wroteHeader   bool
	invalidStatus bool
}

func newBufferedResponseWriter(method string) *bufferedResponseWriter {
	return &bufferedResponseWriter{header: make(http.Header), method: method}
}

func (writer *bufferedResponseWriter) Header() http.Header {
	return writer.header
}

func (writer *bufferedResponseWriter) WriteHeader(status int) {
	if writer.wroteHeader {
		return
	}
	if status < http.StatusContinue || status > 999 {
		writer.invalidStatus = true
		writer.wroteHeader = true
		return
	}
	if status < http.StatusOK {
		if status != http.StatusSwitchingProtocols {
			return
		}
		writer.status = status
		writer.wroteHeader = true
		return
	}
	writer.status = status
	writer.finalHeader = writer.header.Clone()
	writer.wroteHeader = true
}

func (writer *bufferedResponseWriter) Write(body []byte) (int, error) {
	if !writer.wroteHeader {
		if len(body) > 0 && writer.header.Get("Content-Type") == "" {
			writer.header.Set("Content-Type", http.DetectContentType(body))
		}
		writer.WriteHeader(http.StatusOK)
	}
	if len(body) > 0 && (writer.method == http.MethodHead || writer.status == http.StatusNoContent || writer.status == http.StatusNotModified) {
		return 0, http.ErrBodyNotAllowed
	}
	return writer.body.Write(body)
}

func (writer *bufferedResponseWriter) commit(destination http.ResponseWriter) {
	if writer.invalidStatus {
		return
	}

	status := writer.status
	header := writer.finalHeader
	if !writer.wroteHeader {
		status = http.StatusOK
		header = writer.header
	}

	destinationHeader := destination.Header()
	for name := range destinationHeader {
		delete(destinationHeader, name)
	}
	for name, values := range header {
		destinationHeader[name] = append([]string(nil), values...)
	}
	destination.WriteHeader(status)
	if writer.body.Len() > 0 {
		_, _ = destination.Write(writer.body.Bytes())
	}
}

var requestIDFallbackCounter atomic.Uint64

func newRequestID() string {
	var bytes [16]byte
	if count, err := rand.Read(bytes[:]); err == nil && count == len(bytes) {
		return hex.EncodeToString(bytes[:])
	}
	return fmt.Sprintf("fallback-%x-%x", time.Now().UnixNano(), requestIDFallbackCounter.Add(1))
}
