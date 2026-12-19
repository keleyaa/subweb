package parser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

var errShareAddress = errors.New("invalid proxy address or port")

var errVMessCertificatePolicy = errors.New("VMess share link uses Xray certificate verification (pcs or vcn) that cannot be converted equivalently")

func tryDecodeBase64String(s string) (string, bool) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	// Most inputs need no normalization. Preserve support for mixed
	// alphabets and Unicode whitespace without allocating a slice of words.
	if i := strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == '-' || r == '_'
	}); i >= 0 {
		var compact strings.Builder
		compact.Grow(len(s))
		compact.WriteString(s[:i])
		for _, r := range s[i:] {
			switch {
			case unicode.IsSpace(r):
				continue
			case r == '-':
				r = '+'
			case r == '_':
				r = '/'
			}
			if r != '=' && (r > unicode.MaxASCII || !strings.ContainsRune(alphabet, r)) {
				return "", false
			}
			compact.WriteByte(byte(r))
		}
		s = compact.String()
	}
	s = strings.TrimRight(s, "=")
	if s == "" {
		return "", false
	}
	b, err := base64.RawStdEncoding.DecodeString(s)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func hasKnownScheme(line string) bool {
	i := strings.Index(line, "://")
	if i <= 0 {
		return false
	}
	switch strings.ToLower(line[:i]) {
	case "ss", "ssr", "vmess", "vless", "trojan", "hysteria2", "hy2", "hysteria", "hy", "tuic",
		"anytls", "wireguard", "wg", "socks", "socks5", "http", "https":
		return true
	}
	return false
}

// Only include recognized protocol identifiers in a diagnostic. A malformed
// link or INI field can contain credentials, even where a scheme is expected.
func diagnosticProtocol(kind string) ir.Protocol {
	switch kind {
	case "shadowsocks":
		return ir.ProtoSS
	case "shadowsocksr":
		return ir.ProtoSSR
	case "hy":
		return ir.ProtoHysteria
	case "hy2":
		return ir.ProtoHysteria2
	case "wg":
		return ir.ProtoWireGuard
	case "socks", "socks5-tls":
		return ir.ProtoSOCKS5
	case "https":
		return ir.ProtoHTTP
	case "tuic-v5":
		return ir.ProtoTUIC
	case "ss", "ssr", "vmess", "vless", "trojan", "hysteria", "hysteria2", "tuic", "anytls", "wireguard", "socks5", "http", "snell", "mieru":
		return ir.Protocol(kind)
	}
	return ""
}

// parseURIOrBase64 parses a plain or Base64-wrapped list of share URIs.
func parseURIOrBase64(ctx context.Context, text string, meta ir.SourceMeta) (ir.Profile, error) {
	body := text
	// A URL in a comment must not mask a Base64-wrapped subscription.
	var payload strings.Builder
	hasShareURI := false
	for line := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if err := ctx.Err(); err != nil {
			return ir.Profile{}, err
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if hasKnownScheme(line) {
			hasShareURI = true
			break
		}
		payload.WriteString(line)
		payload.WriteByte('\n')
	}
	if !hasShareURI {
		dec, ok := tryDecodeBase64String(payload.String())
		if !ok {
			return ir.Profile{}, ErrUnrecognizedFormat
		}
		raw := []byte(dec)
		cleaned := cleanSubscriptionBody(raw)
		trimmed := bytes.TrimSpace(cleaned)
		if len(trimmed) == 0 {
			return ir.Profile{}, ErrUnrecognizedFormat
		}
		body = string(cleaned)
		title := meta.ProfileTitle
		meta = normalizeSourceMeta(meta, cleaned)
		if title != "" {
			meta.ProfileTitle = title
		}
		// A Base64-wrapped full config.
		if trimmed[0] == '{' {
			if p, err := parseSingBox(ctx, trimmed, meta); err != errNotSingBoxJSON {
				return p, err
			}
		}
		if isSurgeINI(ctx, body) {
			return parseSurgeINI(ctx, body, meta)
		}
		if looksLikeYAMLConfig(ctx, body) {
			if p, err := parseMihomoSubscription(ctx, raw, cleaned, meta); err != ErrUnrecognizedFormat {
				return p, err
			}
		}
	}
	meta.Format = "uri"
	prof := ir.Profile{Meta: meta}
	index := 0
	for line := range strings.FieldsFuncSeq(body, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if err := ctx.Err(); err != nil {
			return ir.Profile{}, err
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || !hasKnownScheme(line) {
			continue
		}
		index++
		node, err := parseShareURI(ctx, line)
		if err != nil {
			// Never report the URL, its fragment or a raw URL decoder error.
			scheme, _, _ := strings.Cut(line, "://")
			proto := diagnosticProtocol(strings.ToLower(scheme))
			reason := string(proto) + " 分享链接格式无效"
			switch {
			case errors.Is(err, errVMessCertificatePolicy):
				reason = "VMess 分享链接的 Xray 证书校验策略（pcs 或 vcn）无法等价转换"
			case errors.Is(err, errShareAddress):
				reason = string(proto) + " 分享链接的地址或端口无效"
			}
			prof.RejectNode("URI #"+strconv.Itoa(index), proto, reason)
			continue
		}
		if nodeLimitExceeded(&prof) {
			break
		}
		prof.Nodes = append(prof.Nodes, node)
	}
	if len(prof.Nodes) == 0 && prof.RejectedCount == 0 {
		return ir.Profile{}, ErrUnrecognizedFormat
	}
	return prof, nil
}

// ParseShareURI parses a single proxy share link into a ProxyNode.
func ParseShareURI(raw string) (ir.ProxyNode, error) {
	return parseShareURI(context.Background(), raw)
}

func parseShareURI(ctx context.Context, raw string) (node ir.ProxyNode, err error) {
	defer func() {
		if err == nil {
			err = node.CheckFieldLimits()
			if err != nil {
				node = ir.ProxyNode{}
			}
		}
	}()
	raw = strings.TrimSpace(raw)
	i := strings.Index(raw, "://")
	if i <= 0 {
		return ir.ProxyNode{}, fmt.Errorf("invalid share link")
	}
	scheme := strings.ToLower(raw[:i])
	switch scheme {
	case "ss":
		return parseSS(raw)
	case "ssr":
		return parseSSR(raw)
	case "vmess":
		return parseVMess(ctx, raw)
	case "vless", "trojan", "hysteria2", "hy2", "hysteria", "hy", "tuic", "anytls", "socks", "socks5", "http", "https":
		return parseGenericURIContext(ctx, scheme, raw)
	case "wireguard", "wg":
		return parseWireGuardURI(raw)
	}
	return ir.ProxyNode{}, fmt.Errorf("unsupported scheme %q", scheme)
}

// Percent and base64 decoding can yield arbitrary bytes even in an ASCII URI.
// Normalize decoded text only, leaving structured payloads to their validators.
func uriText(s string) string {
	return strings.ToValidUTF8(s, "\uFFFD")
}

func parseShareQuery(raw string) (url.Values, error) {
	return parseURIQuery(raw, false)
}

func fragName(u *url.URL, fallback string) string {
	if n := strings.TrimSpace(u.Fragment); n != "" {
		return uriText(n)
	}
	return fallback
}

func hostPort(u *url.URL) (string, int, error) {
	sep := strings.LastIndexByte(u.Host, ':')
	if sep < 0 {
		return "", 0, errShareAddress
	}
	h, valid := ir.ShareServer(u.Host[:sep], true)
	p, err := strconv.Atoi(u.Port())
	if !valid || err != nil || p < 1 || p > 65535 {
		return "", 0, errShareAddress
	}
	return h, p, nil
}

func parsePort(value any) (int, bool) {
	port, err := strconv.Atoi(scalarText(value))
	return port, err == nil && port >= 1 && port <= 65535
}

// SIP003 plugins commonly use unescaped semicolons inside a query value.
// Split on ampersands before unescaping, retaining encoded delimiters.
func parseSSQuery(raw string) (url.Values, error) {
	return parseURIQuery(raw, true)
}

// URI query parameters use percent escapes. A literal plus is data, unlike
// application/x-www-form-urlencoded, so it must not become a space.
func parseURIQuery(raw string, allowSemicolon bool) (url.Values, error) {
	return parseURIQueryContext(context.Background(), raw, allowSemicolon)
}
func parseURIQueryContext(ctx context.Context, raw string, allowSemicolon bool) (url.Values, error) {
	if strings.Count(raw, "&") >= 256 {
		return nil, errNodeFields
	}
	q := make(url.Values)
	for item := range strings.SplitSeq(raw, "&") {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if item == "" {
			continue
		}
		// Match net/url's existing strict handling outside SIP003 plugin
		// values, where literal semicolons delimit options.
		if !allowSemicolon && strings.Contains(item, ";") {
			return nil, fmt.Errorf("invalid semicolon in query")
		}
		key, value, _ := strings.Cut(item, "=")
		key, err := url.PathUnescape(key)
		if err != nil {
			return nil, err
		}
		value, err = url.PathUnescape(value)
		if err != nil {
			return nil, err
		}
		if err := checkNodeScalar(key, value); err != nil {
			return nil, err
		}
		if key == "extra" && len(value) > ir.MaxNodeExtraBytes {
			return nil, errNodeFields
		}
		q.Add(key, uriText(value))
	}
	return q, nil
}

const maxEncodedShareURI = 128 << 10

func parseSS(raw string) (ir.ProxyNode, error) {
	if len(raw) > maxEncodedShareURI {
		return ir.ProxyNode{}, errNodeFields
	}
	rest := raw[len("ss://"):]
	name := ""
	if i := strings.Index(rest, "#"); i >= 0 {
		name, _ = url.PathUnescape(rest[i+1:])
		name = uriText(name)
		rest = rest[:i]
	}
	query := ""
	if i := strings.Index(rest, "?"); i >= 0 {
		query = rest[i+1:]
		rest = rest[:i]
	}
	rest = strings.TrimSuffix(rest, "/")
	var userinfo, hp string
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		userinfo, hp = rest[:at], rest[at+1:]
		if dec, err := url.PathUnescape(userinfo); err == nil {
			userinfo = dec
		}
		if !strings.Contains(userinfo, ":") {
			if d, ok := tryDecodeBase64String(userinfo); ok {
				userinfo = d
			}
		}
	} else {
		d, ok := tryDecodeBase64String(rest)
		if !ok {
			return ir.ProxyNode{}, fmt.Errorf("invalid ss link")
		}
		at := strings.LastIndex(d, "@")
		if at < 0 {
			return ir.ProxyNode{}, fmt.Errorf("invalid ss link")
		}
		userinfo, hp = d[:at], d[at+1:]
	}
	cipher, pass, ok := strings.Cut(uriText(userinfo), ":")
	if !ok {
		return ir.ProxyNode{}, fmt.Errorf("invalid ss userinfo")
	}
	u, err := url.Parse("x://" + hp)
	if err != nil {
		return ir.ProxyNode{}, err
	}
	h, p, err := hostPort(u)
	if err != nil {
		return ir.ProxyNode{}, err
	}
	n := ir.ProxyNode{Name: name, Protocol: ir.ProtoSS, Server: h, Port: p, Cipher: cipher, Password: pass, UDP: true, UDPSet: false}
	if n.Name == "" {
		n.Name = fmt.Sprintf("%s:%d", h, p)
	}
	if query != "" {
		q, err := parseSSQuery(query)
		if err != nil {
			return ir.ProxyNode{}, fmt.Errorf("invalid ss link query")
		}
		if pl := q.Get("plugin"); pl != "" {
			plugin, rawOptions, _ := strings.Cut(pl, ";")
			if plugin == "simple-obfs" {
				plugin = "obfs-local"
			}
			n.Plugin = plugin
			options, ok := parseSIP003Options(rawOptions)
			if !ok {
				return ir.ProxyNode{}, fmt.Errorf("invalid ss plugin options")
			}
			if plugin == "obfs-local" || plugin == "v2ray-plugin" {
				n.PluginFromSIP003 = true
				n.PluginRawOptions = rawOptions
			}
			if plugin == "obfs-local" {
				n.Plugin = "obfs"
				mode, exists := options["obfs"]
				if !exists {
					mode = "http"
				}
				n.PluginOpts = map[string]any{"mode": mode}
				if host, exists := options["obfs-host"]; exists {
					n.PluginOpts["host"] = host
				}
				for k, v := range options {
					if k != "obfs" && k != "obfs-host" {
						n.PluginOpts["sip003:"+k] = v
					}
				}
			} else {
				n.PluginOpts = make(map[string]any, len(options))
				for k, v := range options {
					n.PluginOpts[k] = v
				}
				if plugin == "v2ray-plugin" {
					if _, exists := options["mode"]; !exists {
						n.PluginOpts["mode"] = "websocket"
					}
					for _, key := range []string{"mux", "tls"} {
						switch strings.ToLower(options[key]) {
						case "1", "true":
							n.PluginOpts[key] = true
						case "0", "false":
							n.PluginOpts[key] = false
						}
					}
				}
			}
		}
	}
	return n, nil
}

func parseSSR(raw string) (ir.ProxyNode, error) {
	if len(raw) > maxEncodedShareURI {
		return ir.ProxyNode{}, errNodeFields
	}
	d, ok := tryDecodeBase64String(raw[len("ssr://"):])
	if !ok {
		return ir.ProxyNode{}, fmt.Errorf("invalid ssr link")
	}
	main, query, _ := strings.Cut(d, "/?")
	parts := make([]string, 6)
	rest := uriText(main)
	for i := 5; i > 0; i-- {
		idx := strings.LastIndexByte(rest, ':')
		if idx < 0 {
			return ir.ProxyNode{}, fmt.Errorf("invalid ssr fields")
		}
		parts[i] = rest[idx+1:]
		rest = rest[:idx]
	}
	parts[0] = rest
	if len(parts) < 6 {
		return ir.ProxyNode{}, fmt.Errorf("invalid ssr fields")
	}
	n := len(parts)
	port, err := strconv.Atoi(parts[n-5])
	if err != nil || port < 1 || port > 65535 {
		return ir.ProxyNode{}, errShareAddress
	}
	pass, validPassword := tryDecodeBase64String(parts[n-1])
	if parts[n-1] != "" && !validPassword {
		return ir.ProxyNode{}, fmt.Errorf("invalid ssr password")
	}
	node := ir.ProxyNode{
		Protocol: ir.ProtoSSR, Server: strings.Join(parts[:n-5], ":"), Port: port,
		SSRProtocol: parts[n-4], Cipher: parts[n-3], SSRObfs: parts[n-2], Password: uriText(pass), UDP: true,
	}
	if node.Server, ok = ir.ShareServer(node.Server, false); !ok {
		return ir.ProxyNode{}, fmt.Errorf("invalid ssr server")
	}
	q, err := parseShareQuery(query)
	if err != nil {
		return ir.ProxyNode{}, fmt.Errorf("invalid ssr link query")
	}
	decoded := make(map[string]string, 3)
	for _, key := range []string{"obfsparam", "protoparam", "remarks"} {
		value := q.Get(key)
		if value == "" {
			continue
		}
		decodedValue, ok := tryDecodeBase64String(value)
		if !ok {
			return ir.ProxyNode{}, fmt.Errorf("invalid ssr %s", key)
		}
		decoded[key] = uriText(decodedValue)
	}
	node.SSRObfsParam = decoded["obfsparam"]
	node.SSRProtocolParam = decoded["protoparam"]
	node.Name = decoded["remarks"]
	if node.Name == "" {
		node.Name = fmt.Sprintf("%s:%d", node.Server, node.Port)
	}
	return node, nil
}

func parseVMess(ctx context.Context, raw string) (ir.ProxyNode, error) {
	if err := ctx.Err(); err != nil {
		return ir.ProxyNode{}, err
	}
	payload := raw[len("vmess://"):]
	// Reject before allocating the decoded bytes. Plain Shadowrocket URIs
	// continue through their existing generic parser.
	if limit := base64.StdEncoding.EncodedLen(64 << 10); len(payload) > limit {
		if strings.Contains(payload, "@") {
			return parseGenericURIContext(ctx, "vmess", raw)
		}
		encoded := 0
		for i, r := range payload {
			if i%4096 == 0 {
				if err := ctx.Err(); err != nil {
					return ir.ProxyNode{}, err
				}
			}
			if !unicode.IsSpace(r) {
				encoded++
			}
			if encoded > limit {
				return ir.ProxyNode{}, errJSONStructure
			}
		}
	}
	d, ok := tryDecodeBase64String(raw[len("vmess://"):])
	if !ok {
		return parseGenericURIContext(ctx, "vmess", raw) // Shadowrocket-style plain URI
	}
	d = uriText(d)
	if len(d) > 64<<10 {
		return ir.ProxyNode{}, errJSONStructure
	}
	// Each container and token consumes at least one byte.
	if len(d) > 0 {
		if err := scanJSON(ctx, strings.NewReader(d), nil); err != nil {
			if errors.Is(err, errJSONStructure) || errors.Is(err, errNodeFields) || ctx.Err() != nil {
				return ir.ProxyNode{}, err
			}
			return ir.ProxyNode{}, fmt.Errorf("invalid vmess json")
		}
	}
	// Keep exact number spellings for the legacy decoder, after validating that
	// there is one complete JSON value with unique fields and valid Unicode.
	if !jsontext.Value(d).IsValid() {
		return ir.ProxyNode{}, fmt.Errorf("invalid vmess json")
	}
	var m map[string]any
	dec := json.NewDecoder(strings.NewReader(d))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return ir.ProxyNode{}, fmt.Errorf("invalid vmess json")
	}
	str := func(k string) string {
		switch v := m[k].(type) {
		case string:
			return v
		case json.Number:
			return v.String()
		}
		return ""
	}
	port, err := strconv.Atoi(str("port"))
	server, valid := ir.ShareServer(str("add"), false)
	if err != nil || port < 1 || port > 65535 || !valid {
		return ir.ProxyNode{}, errShareAddress
	}
	aid, _ := strconv.Atoi(str("aid"))
	n := ir.ProxyNode{
		Name: str("ps"), Protocol: ir.ProtoVMess, Server: server, Port: port, UUID: str("id"),
		AlterID: aid, Cipher: str("scy"), PacketEncoding: str("packetEncoding"), UDP: true,
	}
	if n.Cipher == "" {
		n.Cipher = "auto"
	}
	if n.Name == "" {
		n.Name = fmt.Sprintf("%s:%d", n.Server, n.Port)
	}
	net := shareNetwork(str("net"))
	headerType := str("type")
	if net == "tcp" && headerType == "http" {
		net, headerType = "http", ""
	}
	n.Transport = ir.TransportConfig{Network: net, Path: str("path"), Host: str("host")}
	if net == "ws" && !parsePathEarlyData(&n.Transport, nil) {
		return ir.ProxyNode{}, fmt.Errorf("invalid WebSocket early data")
	}
	if headerType != "none" {
		n.Transport.VMessHeaderType = headerType
	}
	if net == "grpc" {
		n.Transport.ServiceName = str("path")
		n.Transport.Path = ""
	}
	tls := strings.ToLower(strings.TrimSpace(str("tls")))
	if m["tls"] == true || tls == "tls" || tls == "true" || tls == "1" {
		// Xray accepts certificate authorities in pcs and verifies a separate
		// set of names in vcn. Neither field can be represented by our TLS IR.
		for _, key := range []string{"pcs", "vcn"} {
			if value := m[key]; value != nil && value != "" {
				return ir.ProxyNode{}, errVMessCertificatePolicy
			}
		}
		n.TLS = ir.TLSConfig{Enabled: true, SNI: str("sni"), ClientFingerprint: str("fp")}
		if insecure, ok := m["insecure"]; ok && insecure != nil {
			value := ""
			switch v := insecure.(type) {
			case string:
				value = strings.ToLower(v)
			case json.Number:
				value = v.String()
			case bool:
				value = strconv.FormatBool(v)
			}
			switch value {
			case "1", "true":
				n.TLS.SkipCertVerify, n.TLS.SkipCertVerifySet = true, true
			case "0", "false":
				n.TLS.SkipCertVerifySet = true
			case "":
				if insecure != "" {
					return ir.ProxyNode{}, fmt.Errorf("invalid vmess insecure option")
				}
			default:
				return ir.ProxyNode{}, fmt.Errorf("invalid vmess insecure option")
			}
		}
		alpn, ok := asStrListLimit(m["alpn"], ir.MaxNodeALPN)
		if !ok {
			return n, errNodeFields
		}
		n.TLS.ALPN = alpn
		if n.TLS.SNI == "" {
			firstHost, _, _ := strings.Cut(n.Transport.Host, ",")
			n.TLS.SNI = strings.TrimSpace(firstHost)
		}
	}
	return n, nil
}

func applyTLSQuery(n *ir.ProxyNode, q url.Values) error {
	sec := strings.ToLower(q.Get("security"))
	if n.Protocol.RequiresTLS() || sec == "tls" || q.Get("tls") == "1" {
		n.TLS.Enabled = true
	}
	n.TLS.SNI = firstNonEmpty(q.Get("sni"), q.Get("peer"), q.Get("serverName"))
	n.TLS.ClientFingerprint = q.Get("fp")
	if a := q.Get("alpn"); a != "" {
		alpn, ok := asStrListLimit(a, ir.MaxNodeALPN)
		if !ok {
			return errNodeFields
		}
		n.TLS.ALPN = alpn
	}
	if v := firstNonEmpty(q.Get("allowInsecure"), q.Get("allow_insecure"), q.Get("insecure"), q.Get("skip-cert-verify")); v != "" {
		n.TLS.SkipCertVerify = v == "1" || strings.EqualFold(v, "true")
		n.TLS.SkipCertVerifySet = true
	}
	n.TLS.CertFingerprintSHA256 = ir.CanonicalCertificatePin(firstNonEmpty(q.Get("pinSHA256"), q.Get("pinsha256")))
	if sec == "reality" {
		n.TLS.Reality = ir.RequestedReality(q.Get("pbk"), q.Get("sid"), q.Get("spx"))
		n.TLS.Enabled = n.TLS.Enabled || n.TLS.Reality.Enabled
	}
	if e := firstNonEmpty(q.Get("ech"), q.Get("echconfig")); e != "" {
		// Older form encoders used '+' for spaces in the PEM boundaries.
		// Never decode '+' as whitespace in the Base64 payload itself.
		if strings.HasPrefix(e, "-----BEGIN+ECH+CONFIGS-----") {
			e = strings.Replace(e, "-----BEGIN+ECH+CONFIGS-----", "-----BEGIN ECH CONFIGS-----", 1)
			e = strings.Replace(e, "-----END+ECH+CONFIGS-----", "-----END ECH CONFIGS-----", 1)
		}
		n.TLS.ECH = ir.ECHConfig{Enabled: true, Config: e}
		n.TLS.Enabled = true
	}
	if e := q.Get("ech-query-server-name"); e != "" {
		n.TLS.Enabled = true
		n.TLS.ECH.Enabled = true
		n.TLS.ECH.QueryServerName = e
	}
	return nil
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

func shareNetwork(network string) string {
	network = strings.ToLower(strings.TrimSpace(network))
	if network == "" || network == "raw" || network == "none" {
		return "tcp"
	}
	if network == "splithttp" {
		return "xhttp"
	}
	return network
}

func applyTransportQuery(ctx context.Context, n *ir.ProxyNode, q url.Values) error {
	t := shareNetwork(firstNonEmpty(q.Get("type"), q.Get("network")))
	n.Transport.Network = t
	n.Transport.Path = q.Get("path")
	n.Transport.Host = firstNonEmpty(q.Get("host"), q.Get("authority"))
	n.Transport.ServiceName = q.Get("serviceName")
	if t == "xhttp" || t == "splithttp" {
		n.Transport.Network = "xhttp"
		n.Transport.XHTTPMode = q.Get("mode")
		if ex := q.Get("extra"); ex != "" {
			var m map[string]any
			if len(ex) > ir.MaxNodeExtraBytes {
				return errNodeFields
			}
			if err := scanExtraJSON(ctx, ex); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(ex), &m); err != nil {
				return errNodeFields
			}
			if err := ir.CheckExtraLimits(m); err != nil {
				return err
			}
			n.Transport.XHTTPExtra = m
		}
	}
	if t == "tcp" && q.Get("headerType") == "http" {
		n.Transport.Network = "http"
	}
	return nil
}

func parseGenericURI(scheme, raw string) (ir.ProxyNode, error) {
	return parseGenericURIContext(context.Background(), scheme, raw)
}
func parseGenericURIContext(ctx context.Context, scheme, raw string) (ir.ProxyNode, error) {
	// Pre-extract Hysteria2 authority port-hopping (e.g. host:443,5000-6000) before url.Parse,
	// because Go's net/url rejects non-numeric port lists.
	rawForParse := raw
	var preHopPorts string
	if scheme == "hysteria2" || scheme == "hy2" {
		rawForParse, preHopPorts = normalizePortHoppingAuthority(raw)
		if preHopPorts != "" && (!ir.ValidPortList(preHopPorts) || strings.Contains(preHopPorts, " ")) {
			return ir.ProxyNode{}, fmt.Errorf("invalid %s port range: %w", scheme, errShareAddress)
		}
	}
	u, err := url.Parse(rawForParse)
	if err != nil {
		return ir.ProxyNode{}, fmt.Errorf("invalid %s link", scheme)
	}
	h, p, err := hostPort(u)
	if err != nil {
		return ir.ProxyNode{}, err
	}
	q, err := parseURIQueryContext(ctx, u.RawQuery, false)
	if err != nil {
		return ir.ProxyNode{}, fmt.Errorf("invalid %s link query", scheme)
	}
	n := ir.ProxyNode{Server: h, Port: p, UDP: true}
	n.Name = fragName(u, fmt.Sprintf("%s:%d", h, p))
	user := uriText(u.User.Username())
	pass, hasPass := u.User.Password()
	pass = uriText(pass)
	switch scheme {
	case "vless":
		n.Protocol, n.UUID, n.Flow, n.PacketEncoding = ir.ProtoVLESS, user, q.Get("flow"), q.Get("packetEncoding")
		if err := applyTransportQuery(ctx, &n, q); err != nil {
			return n, err
		}
		if err := applyTLSQuery(&n, q); err != nil {
			return n, err
		}
	case "vmess":
		n.Protocol, n.UUID, n.Cipher = ir.ProtoVMess, user, firstNonEmpty(q.Get("encryption"), "auto")
		n.PacketEncoding = q.Get("packetEncoding")
		if err := applyTransportQuery(ctx, &n, q); err != nil {
			return n, err
		}
		if err := applyTLSQuery(&n, q); err != nil {
			return n, err
		}
	case "trojan":
		n.Protocol = ir.ProtoTrojan
		n.Password = user
		if hasPass {
			n.Password = user + ":" + pass
		}
		if err := applyTransportQuery(ctx, &n, q); err != nil {
			return n, err
		}
		if err := applyTLSQuery(&n, q); err != nil {
			return n, err
		}
	case "anytls":
		n.Protocol = ir.ProtoAnyTLS
		n.Password = user
		if hasPass {
			n.Password = user + ":" + pass
		}
		if err := applyTLSQuery(&n, q); err != nil {
			return n, err
		}
	case "hysteria2", "hy2":
		n.Protocol = ir.ProtoHysteria2
		n.Password = user
		if hasPass {
			n.Password = user + ":" + pass
		}
		if preHopPorts != "" {
			n.Ports = preHopPorts
		}
		if m := q.Get("mport"); m != "" {
			n.Ports = m
		}
		n.Obfs = q.Get("obfs")
		n.ObfsPassword = q.Get("obfs-password")
		if err := applyTLSQuery(&n, q); err != nil {
			return n, err
		}
	case "hysteria", "hy":
		n.Protocol = ir.ProtoHysteria
		n.Transport.Network = strings.ToLower(strings.TrimSpace(q.Get("protocol")))
		auth := user
		if hasPass {
			auth += ":" + pass
		}
		n.AuthString = firstNonEmpty(q.Get("auth"), auth)
		n.Obfs, n.ObfsPassword = q.Get("obfs"), q.Get("obfsParam")
		if err := parseHysteriaRates(&n, q.Get("upmbps"), q.Get("downmbps")); err != nil {
			return ir.ProxyNode{}, fmt.Errorf("invalid Hysteria %s bandwidth", err)
		}
		n.Ports = q.Get("mport")
		if err := applyTLSQuery(&n, q); err != nil {
			return n, err
		}
	case "tuic":
		n.Protocol, n.UUID, n.Password = ir.ProtoTUIC, user, pass
		n.Token = q.Get("token")
		n.CongestionControl = q.Get("congestion_control")
		n.UDPRelayMode = q.Get("udp_relay_mode")
		if err := applyTLSQuery(&n, q); err != nil {
			return n, err
		}
	case "socks", "socks5":
		n.Protocol, n.Username, n.Password = ir.ProtoSOCKS5, user, pass
		if !hasPass && user != "" {
			if d, ok := tryDecodeBase64String(user); ok {
				if username, password, hasSeparator := strings.Cut(uriText(d), ":"); hasSeparator {
					n.Username, n.Password = username, password
				}
			}
		}
	case "http", "https":
		n.Protocol, n.Username, n.Password = ir.ProtoHTTP, user, pass
		if scheme == "https" {
			if strings.EqualFold(q.Get("security"), "reality") {
				return ir.ProxyNode{}, fmt.Errorf("HTTPS proxy links do not support Reality")
			}
			if err := applyTLSQuery(&n, q); err != nil {
				return n, err
			}
			n.TLS.Enabled = true
		}
	}
	if n.Transport.Network == "ws" && !parsePathEarlyData(&n.Transport, nil) {
		return ir.ProxyNode{}, fmt.Errorf("invalid WebSocket early data")
	}
	if n.Ports != "" && !ir.ValidPortList(n.Ports) {
		return ir.ProxyNode{}, fmt.Errorf("invalid %s port range: %w", scheme, errShareAddress)
	}
	return n, nil
}

// normalizePortHoppingAuthority rewrites "hy2://pw@host:443,5000-6000?..." into
// "hy2://pw@host:443?..." and returns the full port-hopping expression safely.
func normalizePortHoppingAuthority(raw string) (string, string) {
	schemeEnd := strings.Index(raw, "://")
	if schemeEnd < 0 {
		return raw, ""
	}
	rest := raw[schemeEnd+3:]
	authEnd := strings.IndexAny(rest, "/?#")
	auth := rest
	suffix := ""
	if authEnd >= 0 {
		auth = rest[:authEnd]
		suffix = rest[authEnd:]
	}
	at := strings.LastIndex(auth, "@")
	userinfo := ""
	hostport := auth
	if at >= 0 {
		userinfo = auth[:at+1]
		hostport = auth[at+1:]
	}
	// A colon after the authority separator may delimit a port range.
	// Keep literal IPv6 colons inside the brackets.
	colon := strings.IndexByte(hostport, ':')
	if strings.HasPrefix(hostport, "[") {
		end := strings.Index(hostport, "]:")
		if end < 0 {
			return raw, ""
		}
		colon = end + 1
	}
	if colon < 0 {
		return raw, ""
	}
	ports := hostport[colon+1:]
	if !strings.ContainsAny(ports, ",-:") {
		return raw, ""
	}
	ports = strings.ReplaceAll(ports, ":", "-")
	first := ports[:strings.IndexAny(ports, ",-")]
	return raw[:schemeEnd+3] + userinfo + hostport[:colon+1] + first + suffix, ports
}

func parseWireGuardURI(raw string) (ir.ProxyNode, error) {
	// A standard Base64 key can contain an unescaped slash. Locate the
	// userinfo separator before letting net/url parse the host and suffix.
	schemeEnd := strings.Index(raw, "://")
	if schemeEnd < 0 {
		return ir.ProxyNode{}, fmt.Errorf("invalid wireguard link")
	}
	rest := raw[schemeEnd+3:]
	authority, suffix := rest, ""
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		authority, suffix = rest[:i], rest[i:]
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 || strings.Contains(authority[:at], "@") {
		return ir.ProxyNode{}, fmt.Errorf("invalid wireguard link")
	}
	privateKey, err := url.PathUnescape(authority[:at])
	if err != nil {
		return ir.ProxyNode{}, fmt.Errorf("invalid wireguard link")
	}
	u, err := url.Parse(raw[:schemeEnd+3] + authority[at+1:] + suffix)
	if err != nil || u.User != nil || (u.Path != "" && u.Path != "/") || u.Opaque != "" {
		return ir.ProxyNode{}, fmt.Errorf("invalid wireguard link")
	}
	h, p, err := hostPort(u)
	if err != nil {
		return ir.ProxyNode{}, err
	}
	q, err := parseShareQuery(u.RawQuery)
	if err != nil {
		return ir.ProxyNode{}, fmt.Errorf("invalid wireguard link query")
	}
	n := ir.ProxyNode{
		Name: fragName(u, fmt.Sprintf("%s:%d", h, p)), Protocol: ir.ProtoWireGuard, Server: h, Port: p, UDP: true,
		PrivateKey: uriText(privateKey), PublicKey: firstNonEmpty(q.Get("publickey"), q.Get("publicKey")),
		PreSharedKey: firstNonEmpty(q.Get("presharedkey"), q.Get("preSharedKey")),
	}
	if a := firstNonEmpty(q.Get("address"), q.Get("ip")); a != "" {
		n.LocalAddresses = strings.Split(a, ",")
	}
	if q.Has("reserved") {
		raw := q.Get("reserved")
		var value any = raw
		if strings.Contains(raw, ",") {
			items := strings.SplitN(raw, ",", 4)
			if len(items) != 3 {
				return ir.ProxyNode{}, fmt.Errorf("invalid WireGuard reserved bytes")
			}
			value = []any{strings.TrimSpace(items[0]), strings.TrimSpace(items[1]), strings.TrimSpace(items[2])}
		}
		reserved, ok := parseWireGuardReserved(value)
		if !ok {
			return ir.ProxyNode{}, fmt.Errorf("invalid WireGuard reserved bytes")
		}
		n.Reserved = reserved
	}
	n.MTU, _ = strconv.Atoi(q.Get("mtu"))
	return n, nil
}
