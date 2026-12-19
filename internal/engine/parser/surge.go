package parser

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

// Strip comments and section headers identically on both INI passes.
func surgeEntry(line string, section *string) string {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "//") {
		return ""
	}
	if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
		*section = "[" + strings.ToLower(strings.TrimSpace(line[1:len(line)-1])) + "]"
		return ""
	}
	return line
}

// INI can contain many more rejected lines than real nodes. Only rescan
// overflow when a valid node uses underlying-proxy. Keep at most two
// occurrences per referenced name to distinguish a rejection from ambiguity.
func lateSurgeDialers(ctx context.Context, text string, prof *ir.Profile) error {
	wanted := make(map[string]int)
	for _, n := range prof.Nodes {
		if n.DialerProxy != "" {
			wanted[n.DialerProxy] = 2
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	section := "[proxy]"
	for raw := range strings.SplitSeq(text, "\n") {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := surgeEntry(raw, &section)
		if section != "[proxy]" || line == "" {
			continue
		}
		name, _, named := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if named && wanted[name] > 0 {
			if _, _, err := parseSurgeProxyLine(line); err != nil {
				prof.RejectedDialerNames = append(prof.RejectedDialerNames, name)
				wanted[name]--
			}
		}
	}
	return nil
}

// parseSurgeINI parses the [Proxy] and [General] sections of Surge / Loon configs.
func parseSurgeINI(ctx context.Context, text string, meta ir.SourceMeta) (ir.Profile, error) {
	text = strings.ToValidUTF8(text, "\uFFFD")
	meta.Format = "surge"
	prof := ir.Profile{Meta: meta}
	section := ""
	direct := make(map[ir.DNSServer]struct{})
	remote := make(map[ir.DNSServer]struct{})
	warnedSnellDefault := false
	proxiesTruncated := false
	var lastInvalid, lastName, lastReason string
	var lastProtocol ir.Protocol
	var offset, overflowStart int
	proxyEnd := len(text)
	for raw := range strings.SplitSeq(text, "\n") {
		if err := ctx.Err(); err != nil {
			return ir.Profile{}, err
		}
		start := offset
		offset += len(raw) + 1
		line := surgeEntry(raw, &section)
		if line == "" {
			continue
		}
		switch section {
		case "[proxy]":
			if proxiesTruncated {
				continue
			}
			if overflowStart == 0 && prof.RejectedCount == ir.MaxNodeDiagnostics {
				overflowStart = start
			}
			if line == lastInvalid {
				prof.RejectNode(lastName, lastProtocol, lastReason)
				continue
			}
			n, skip, err := parseSurgeProxyLine(line)
			if err != nil {
				lastInvalid, lastName, lastProtocol, lastReason = line, n.Name, n.Protocol, err.Error()
				prof.RejectNode(lastName, lastProtocol, lastReason)
				continue
			}
			if skip {
				continue
			}
			if nodeLimitExceeded(&prof) {
				// Skip all further proxies but keep scanning for [General] DNS.
				proxyEnd = start
				proxiesTruncated = true
				continue
			}
			if n.Protocol == ir.ProtoSnell && n.SnellVersion == 0 {
				n.SnellVersion = n.SurgeSnellVersion()
				if !warnedSnellDefault {
					prof.Meta.AddWarning("INI 未写 Snell 版本，转换器按 v4 处理。Surge 的默认值不同，请按服务端版本显式填写 version")
					warnedSnellDefault = true
				}
			}
			prof.Nodes = append(prof.Nodes, n)
		case "[general]":
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
			if (k == "encrypted-dns-server" || k == "doh3-server") && strings.EqualFold(v, "off") {
				continue
			}
			if k == "encrypted-dns-server" || k == "dns-server" || k == "doh-server" || k == "doq-server" || k == "doh3-server" {
				addresses := 0
				for raw := range strings.SplitSeq(v, ",") {
					if err := ctx.Err(); err != nil {
						return ir.Profile{}, err
					}
					raw = strings.TrimSpace(raw)
					if raw == "" {
						continue
					}
					addresses++
					if addresses > maxDNSServers {
						return ir.Profile{}, errTooManyDNSServers
					}
					prof.DNS.HasSourceDNS = true
					srv, ok := ParseDNSServerString(raw)
					if !ok {
						prof.DNS.DroppedResolvers = true
						continue
					}
					// The key selects HTTP/3 even with an ordinary HTTPS URL.
					if k == "doh3-server" && srv.Type == "https" {
						srv.Type = "h3"
					}
					// Plain Surge resolvers are direct even when a mixed pool
					// enables respect-rules in the converted Clash profile.
					if k == "dns-server" && srv.Detour == "" && (srv.Type == "udp" || srv.Type == "tcp" || srv.Type == "local") {
						srv.Detour = "direct"
					}
					if classifyDNSServer(srv, false) {
						prof.DNS.RemoteServers = appendUniqueDNSServer(prof.DNS.RemoteServers, remote, srv)
					} else {
						prof.DNS.DirectServers = appendUniqueDNSServer(prof.DNS.DirectServers, direct, srv)
					}
					if len(direct)+len(remote) > maxDNSServers {
						return ir.Profile{}, errTooManyDNSServers
					}
				}
			}
		}
	}
	if prof.RejectedCount > ir.MaxNodeDiagnostics {
		if err := lateSurgeDialers(ctx, text[overflowStart:proxyEnd], &prof); err != nil {
			return ir.Profile{}, err
		}
	}
	if len(prof.Nodes) == 0 && prof.RejectedCount == 0 && !prof.DNS.HasSourceDNS {
		return ir.Profile{}, ErrUnrecognizedFormat
	}
	return prof, nil
}

func splitSurgeFields(s string) []string {
	var out []string
	var cur strings.Builder
	inQ := false
	escaped := false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\' && inQ:
			cur.WriteRune(r)
			escaped = true
		case r == '"':
			inQ = !inQ
			cur.WriteRune(r)
		case r == ',' && !inQ:
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	return append(out, strings.TrimSpace(cur.String()))
}

func unquoteProxyField(field string) string {
	if len(field) >= 2 && field[0] == '"' && field[len(field)-1] == '"' {
		return strings.NewReplacer("\\\"", "\"", "\\\\", "\\").Replace(field[1 : len(field)-1])
	}
	return field
}

// An unquoted ALPN list shares its separator with positional fields. Reserve
// the node's positional arguments before consuming any extra protocols.
func surgePositionalCount(typ string, kv map[string]string, available int) int {
	switch typ {
	case "vless":
		if kv["username"] == "" {
			return 1
		}
	case "snell":
		if kv["psk"] == "" {
			return 1
		}
	case "mieru":
		if available >= 2 && kv["username"] == "" && kv["password"] == "" {
			return 2
		}
	case "trojan", "hysteria2", "anytls", "tuic", "tuic-v5":
		hasToken := (typ == "tuic" || typ == "tuic-v5") && kv["token"] != ""
		if kv["password"] == "" && !hasToken {
			return 1
		}
	case "ss", "shadowsocks", "shadowsocksr", "vmess", "socks5", "socks5-tls", "http", "https":
		if available >= 2 && kv["username"] == "" && kv["password"] == "" {
			return 2
		}
	}
	return 0
}

// A padded positional key often ends in '='. Known options remain keyed even
// when empty. Unknown options with a value remain forward compatible.
func surgeKeyedField(key, value string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return false
	}
	for _, ch := range key {
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
			return false
		}
	}
	switch key {
	case "alpn", "alterid", "down-mbps", "download-bandwidth", "ech-config", "encrypt-method",
		"fast-open", "flow", "grpc-service-name", "hop-interval", "host", "obfs", "obfs-host", "obfs-name",
		"obfs-param", "obfs-password", "obfs-uri", "password", "path", "port-hopping",
		"port-hopping-interval", "protocol", "protocol-param", "psk", "public-key", "reuse",
		"salamander-password", "server-cert-fingerprint-sha256", "server-ports", "short-id",
		"skip-cert-verify", "sni", "tfo", "tls", "tls-cert-sha256", "tls-name", "tls-profile",
		"tls-pubkey-sha256", "token", "traffic-pattern", "handshake-mode", "transport", "udp", "udp-relay",
		"underlying-proxy", "up-mbps", "upload-bandwidth", "username", "uuid", "version", "vmess-aead",
		"ws", "ws-tls", "over-tls", "ws-headers", "ws-path", "xhttp-header", "xhttp-mode":
		return true
	}
	return strings.Trim(value, "= \t") != ""
}

// Only unquoted continuations are ambiguous. Keep protocol versions such
// as http/1.1, and leave positional credentials (including padding) intact.
var surgeALPNContinuation = regexp.MustCompile(`^[A-Za-z0-9._-]+(?:/[0-9]+(?:\.[0-9]+)*)?$`)

func parseSurgeProxyLine(line string) (ir.ProxyNode, bool, error) {
	name, rest, ok := strings.Cut(line, "=")
	if !ok {
		return ir.ProxyNode{}, false, fmt.Errorf("INI 节点缺少名称分隔符")
	}
	name = strings.TrimSpace(name)
	if strings.Count(rest, ",") > 256 {
		return ir.ProxyNode{}, false, errNodeFields
	}
	f := splitSurgeFields(strings.TrimSpace(rest))
	n := ir.ProxyNode{Name: name}
	var typ string
	if len(f) >= 1 {
		typ = strings.ToLower(unquoteProxyField(f[0]))
		n.Protocol = diagnosticProtocol(typ)
		switch typ {
		case "direct", "reject", "reject-tinygif", "reject-drop":
			return ir.ProxyNode{}, true, nil
		}
	}
	if len(f) < 3 {
		return n, false, fmt.Errorf("INI 节点字段不足")
	}
	port, err := strconv.Atoi(f[2])
	if err != nil || port < 1 || port > 65535 {
		return n, false, fmt.Errorf("INI 节点端口无效")
	}
	server := unquoteProxyField(f[1])
	if strings.TrimSpace(server) == "" {
		return n, false, fmt.Errorf("INI 节点缺少服务器地址")
	}
	n.Server, n.Port, n.UDP = server, port, true
	kv := map[string]string{}
	var pos []string
	var xhttpHeaders []string
	var inALPN bool
	var alpnStart, alpnEnd int
	for _, x := range f[3:] {
		k, v, keyed := strings.Cut(x, "=")
		quoted := strings.HasPrefix(x, `"`)
		if keyed && !quoted && surgeKeyedField(k, v) {
			k = strings.ToLower(strings.TrimSpace(k))
			v = strings.TrimSpace(v)
			inALPN = k == "alpn" && !strings.HasPrefix(v, `"`)
			if k == "alpn" {
				alpnStart, alpnEnd = len(pos), len(pos)
			}
			kv[k] = unquoteProxyField(v)
			if k == "xhttp-header" {
				if len(xhttpHeaders) >= ir.MaxNodeHeaders {
					return n, false, errNodeFields
				}
				xhttpHeaders = append(xhttpHeaders, kv[k])
			}
		} else {
			pos = append(pos, unquoteProxyField(x))
			inALPN = inALPN && !quoted && surgeALPNContinuation.MatchString(x)
			if inALPN {
				alpnEnd = len(pos)
			}
		}
	}
	for protocol := range strings.SplitSeq(kv["alpn"], ",") {
		if protocol = strings.TrimSpace(protocol); protocol != "" {
			if len(n.TLS.ALPN) >= ir.MaxNodeALPN {
				return n, false, errNodeFields
			}
			n.TLS.ALPN = append(n.TLS.ALPN, protocol)
		}
	}
	if alpnEnd > alpnStart {
		// Positional fields before ALPN are already accounted for.
		reserved := max(0, surgePositionalCount(typ, kv, len(pos))-alpnStart)
		end := min(alpnEnd, len(pos)-reserved)
		if end > alpnStart {
			if len(n.TLS.ALPN)+end-alpnStart > ir.MaxNodeALPN {
				return n, false, errNodeFields
			}
			n.TLS.ALPN = append(n.TLS.ALPN, pos[alpnStart:end]...)
			pos = append(pos[:alpnStart], pos[end:]...)
		}
	}
	truthy := func(k string) bool {
		v := strings.TrimSpace(kv[k])
		return v == "1" || strings.EqualFold(v, "true")
	}
	firstPos := ""
	if len(pos) > 0 {
		firstPos = pos[0]
	}
	switch typ {
	case "ss", "shadowsocks":
		n.Protocol, n.Cipher, n.Password = ir.ProtoSS, kv["encrypt-method"], kv["password"]
		if len(pos) >= 2 {
			n.Cipher, n.Password = pos[0], pos[1]
		}
		if o := strings.ToLower(strings.TrimSpace(firstNonEmpty(kv["obfs"], kv["obfs-name"]))); o != "" && o != "none" {
			n.Plugin = "obfs"
			n.PluginOpts = map[string]any{"mode": o}
			if h := kv["obfs-host"]; h != "" {
				n.PluginOpts["host"] = h
			}
		}
	case "shadowsocksr":
		n.Protocol, n.Cipher, n.Password = ir.ProtoSSR, kv["encrypt-method"], kv["password"]
		if len(pos) >= 2 {
			n.Cipher, n.Password = pos[0], pos[1]
		}
		n.SSRProtocol, n.SSRProtocolParam = kv["protocol"], kv["protocol-param"]
		n.SSRObfs, n.SSRObfsParam = kv["obfs"], kv["obfs-param"]
	case "vmess":
		n.Protocol, n.UUID, n.Cipher = ir.ProtoVMess, kv["username"], firstNonEmpty(kv["encrypt-method"], "auto")
		if len(pos) >= 2 {
			n.Cipher, n.UUID = pos[0], pos[1]
		}
		n.AlterID, _ = strconv.Atoi(kv["alterid"])
		// Surge carries the AEAD switch, not the legacy alternate ID count.
		switch strings.ToLower(kv["vmess-aead"]) {
		case "true", "1":
			n.AlterID = 0
		case "false", "0":
			n.AlterID = max(n.AlterID, 1)
		}
	case "vless":
		n.Protocol, n.UUID = ir.ProtoVLESS, firstNonEmpty(kv["username"], firstPos)
		n.Flow = kv["flow"]
		if key := kv["public-key"]; key != "" {
			n.TLS.Enabled = true
			n.TLS.Reality = ir.RealityConfig{Enabled: true, PublicKey: key, ShortID: kv["short-id"]}
		}
	case "trojan":
		n.Protocol, n.Password = ir.ProtoTrojan, firstNonEmpty(kv["password"], firstPos)
		n.TLS.Enabled = true
	case "hysteria2":
		n.Protocol, n.Password = ir.ProtoHysteria2, firstNonEmpty(kv["password"], firstPos)
		n.TLS.Enabled = true
		n.ObfsPassword = firstNonEmpty(kv["salamander-password"], kv["obfs-password"])
		if n.ObfsPassword != "" {
			n.Obfs = "salamander"
		}
		if raw := firstNonEmpty(kv["port-hopping-interval"], kv["hop-interval"]); !parseHopInterval(&n, raw, "") || raw != "" && n.HopInterval == "0s" {
			return n, false, fmt.Errorf("INI 节点的端口跳跃间隔无效")
		}
		if err := parseHysteriaRates(&n, firstNonEmpty(kv["up-mbps"], kv["upload-bandwidth"]), firstNonEmpty(kv["download-bandwidth"], kv["down-mbps"])); err != nil {
			return n, false, fmt.Errorf("INI 节点的 %s 带宽无效", err)
		}
		n.Ports = strings.ReplaceAll(kv["port-hopping"], ";", ",")
		if n.Ports == "" {
			n.Ports = strings.ReplaceAll(kv["server-ports"], ":", "-")
		}
	case "tuic", "tuic-v5":
		n.Protocol, n.UUID, n.Password, n.Token = ir.ProtoTUIC, kv["uuid"], firstNonEmpty(kv["password"], firstPos), kv["token"]
		n.TLS.Enabled = true
	case "anytls":
		n.Protocol, n.Password = ir.ProtoAnyTLS, firstNonEmpty(kv["password"], firstPos)
		n.TLS.Enabled = true
	case "snell":
		n.Protocol, n.Password = ir.ProtoSnell, firstNonEmpty(kv["psk"], firstPos)
		if value, exists := kv["reuse"]; exists {
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "true", "1":
				n.SnellReuse = true
			case "false", "0":
			default:
				return n, false, fmt.Errorf("INI 节点的 Snell reuse 无效")
			}
		}
		if version := kv["version"]; version != "" {
			n.SnellVersion, err = strconv.Atoi(version)
			if err != nil || n.SnellVersion < 1 {
				return n, false, fmt.Errorf("INI 节点的 Snell version 无效")
			}
		}
		n.UDP = false
		n.Plugin = strings.ToLower(strings.TrimSpace(firstNonEmpty(kv["obfs"], kv["obfs-name"])))
		if n.Plugin == "http" || n.Plugin == "tls" {
			n.PluginOpts = map[string]any{"mode": n.Plugin, "host": firstNonEmpty(kv["obfs-host"], server)}
		}
		if n.Plugin == "http" {
			n.SnellObfsURI = kv["obfs-uri"]
		}
	case "mieru":
		if len(pos) != 2 {
			return n, false, fmt.Errorf("INI 节点的 Mieru 需要用户名和密码")
		}
		n.Protocol, n.Username, n.Password = ir.ProtoMieru, pos[0], pos[1]
		n.MieruTransport, n.MieruTrafficPattern = strings.ToUpper(firstNonEmpty(strings.TrimSpace(kv["transport"]), "TCP")), kv["traffic-pattern"]
		n.MieruHandshakeMode = kv["handshake-mode"]
		n.UDP = false
	case "socks5", "socks5-tls":
		n.Protocol, n.Username, n.Password = ir.ProtoSOCKS5, kv["username"], kv["password"]
		if len(pos) >= 2 {
			n.Username, n.Password = pos[0], pos[1]
		}
		n.TLS.Enabled = typ == "socks5-tls"
	case "http", "https":
		n.Protocol, n.Username, n.Password = ir.ProtoHTTP, kv["username"], kv["password"]
		if len(pos) >= 2 {
			n.Username, n.Password = pos[0], pos[1]
		}
		n.TLS.Enabled = typ == "https"
	default:
		return n, false, fmt.Errorf("暂不支持该 INI 节点类型")
	}
	n.DialerProxy = kv["underlying-proxy"]
	n.TFO = truthy("tfo") || truthy("fast-open")
	n.TFOSet = kv["tfo"] != "" || kv["fast-open"] != ""
	if _, ok := kv["udp"]; ok {
		n.UDP, n.UDPSet = truthy("udp"), true
	} else if _, ok := kv["udp-relay"]; ok {
		n.UDP, n.UDPSet = truthy("udp-relay"), true
	}
	if truthy("tls") || truthy("ws-tls") || truthy("over-tls") {
		n.TLS.Enabled = true
	}
	n.TLS.SNI = firstNonEmpty(kv["sni"], kv["tls-name"])
	// Versioned Loon names are not portable uTLS profile names. Keep the
	// spelling for Loon and the browser family for Mihomo and share links.
	switch profile := kv["tls-profile"]; profile {
	case "", "default", "global":
	case "safari-ios18", "safari-ios-26":
		n.TLS.LoonProfile, n.TLS.ClientFingerprint = profile, "safari"
	case "chrome147", "chrome":
		n.TLS.LoonProfile, n.TLS.ClientFingerprint = profile, "chrome"
	default:
		n.TLS.LoonProfile = profile
	}
	if e := kv["ech-config"]; e != "" {
		switch n.Protocol {
		case ir.ProtoVMess, ir.ProtoVLESS, ir.ProtoTrojan, ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoAnyTLS, ir.ProtoHTTP, ir.ProtoSOCKS5:
			n.TLS.ECH = ir.ECHConfig{Enabled: true, Config: e, ImpliedTLS: !n.TLS.Enabled && (n.Protocol == ir.ProtoHTTP || n.Protocol == ir.ProtoSOCKS5)}
			n.TLS.Enabled = true
		case ir.ProtoSS, ir.ProtoSnell:
			n.TLS.ECH = ir.ECHConfig{Enabled: true, Config: e}
		}
	}
	// Loon gives the public key pin precedence over the certificate pin.
	if pin := firstNonEmpty(kv["tls-pubkey-sha256"], kv["tls-cert-sha256"], kv["server-cert-fingerprint-sha256"]); pin != "" {
		if len(pin) != 2*sha256.Size {
			return n, false, fmt.Errorf("INI 节点的 TLS 指纹无效")
		}
		digest, err := hex.DecodeString(pin)
		if err != nil || len(digest) != sha256.Size || !n.TLS.Enabled {
			return n, false, fmt.Errorf("INI 节点的 TLS 指纹无效")
		}
		if kv["tls-pubkey-sha256"] != "" {
			n.TLS.CertPublicKeySHA256 = []string{base64.StdEncoding.EncodeToString(digest)}
		} else {
			n.TLS.CertFingerprintSHA256 = pin
		}
	}
	switch strings.ToLower(strings.TrimSpace(kv["skip-cert-verify"])) {
	case "true", "1", "false", "0":
		n.TLS.SkipCertVerify, n.TLS.SkipCertVerifySet = truthy("skip-cert-verify"), true
	}
	n.Transport.Network = strings.ToLower(strings.TrimSpace(kv["transport"]))
	switch n.Protocol {
	case ir.ProtoMieru:
		n.Transport.Network = "" // the protocol has a distinct TCP/UDP transport
	case ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoAnyTLS:
	default:
		n.Transport.Network = firstNonEmpty(n.Transport.Network, "tcp")
	}
	n.Transport.Path = kv["path"]
	n.Transport.Host = kv["host"]
	if truthy("ws") {
		n.Transport.Network = "ws"
		n.Transport.Path = firstNonEmpty(kv["ws-path"], n.Transport.Path)
		if h := kv["ws-headers"]; h != "" {
			if strings.Count(h, "|") >= ir.MaxNodeHeaders {
				return n, false, errNodeFields
			}
			n.Transport.Headers = make(map[string]string)
			for entry := range strings.SplitSeq(h, "|") {
				key, value, ok := strings.Cut(entry, ":")
				key, value = strings.TrimSpace(key), strings.TrimSpace(value)
				if !ok || key == "" {
					continue
				}
				if strings.EqualFold(key, "host") {
					n.Transport.Host = value
					key = "Host"
				}
				n.Transport.Headers[key] = value
			}
		}
	}
	switch n.Transport.Network {
	case "ws":
		n.Transport.LiteralWSPath = true
	case "grpc":
		n.Transport.ServiceName = kv["grpc-service-name"]
	case "xhttp":
		n.Transport.XHTTPMode = kv["xhttp-mode"]
		if len(xhttpHeaders) > 0 {
			n.Transport.Headers = make(map[string]string, len(xhttpHeaders))
			for _, header := range xhttpHeaders {
				key, value, ok := strings.Cut(header, ":")
				if !ok || strings.TrimSpace(key) == "" {
					return n, false, fmt.Errorf("INI 节点的 XHTTP 请求头无效")
				}
				key, value = strings.TrimSpace(key), strings.TrimSpace(value)
				if strings.EqualFold(key, "host") {
					n.Transport.Host = value
					key = "Host"
				}
				n.Transport.Headers[key] = value
			}
		}
	}
	if n.Ports != "" && !ir.ValidPortList(n.Ports) {
		return n, false, fmt.Errorf("INI 节点的端口范围无效")
	}
	return n, false, n.CheckFieldLimits()
}
