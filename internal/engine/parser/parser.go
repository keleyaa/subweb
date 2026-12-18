package parser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

// Both structured input formats define auth as standard Base64. An auth
// string (including a URI query value) is literal even if it looks encoded.
func decodeHysteriaAuth(n *ir.ProxyNode, encoded string) bool {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	setHysteriaAuth(n, raw)
	return true
}

func setHysteriaAuth(n *ir.ProxyNode, raw []byte) {
	if utf8.Valid(raw) {
		n.AuthString = string(raw)
	} else {
		n.AuthBase64 = base64.StdEncoding.EncodeToString(raw)
	}
}

// MaxSubscriptionSize is the hard upper bound (4 MiB) enforced on upstream subscription payloads.
const MaxSubscriptionSize = 4 * 1024 * 1024

// maxNodes bounds the number of nodes accepted from one source.
const maxNodes = 5000

// Call only after parsing a valid candidate, before adding it to the profile.
// The first omitted node triggers the warning and ends node collection.
func nodeLimitExceeded(prof *ir.Profile) bool {
	if len(prof.Nodes) < maxNodes {
		return false
	}
	prof.Meta.AddWarning("node limit reached")
	return true
}

var (
	// ErrInputTooLarge is returned when a subscription payload exceeds MaxSubscriptionSize.
	ErrInputTooLarge = errors.New("subscription input exceeds maximum 4 MiB limit")
	// ErrEmptySubscription is returned when a subscription payload is empty after stripping BOM/whitespace.
	ErrEmptySubscription = errors.New("subscription input is empty")
	// ErrUnrecognizedFormat is returned when no valid proxy nodes or recognizable profile can be parsed.
	ErrUnrecognizedFormat = errors.New("unrecognized or empty subscription format")
)

// cleanSubscriptionBody removes BOMs only before the first non-space
// character of a line. Keep indentation and the caller's buffer. YAML scalar
// content is resolved separately by subscriptionYAML.
func cleanSubscriptionBody(data []byte) []byte {
	data = bytes.Trim(data, "\r\n")
	if !bytes.Contains(data, []byte("\uFEFF")) {
		return data
	}
	var out []byte
	start := 0
	leading := true
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		switch {
		case r == '\r' || r == '\n':
			leading = true
		case leading && r == '\uFEFF':
			if out == nil {
				out = make([]byte, 0, len(data))
			}
			out = append(out, data[start:i]...)
			start = i + size
		case leading && !unicode.IsSpace(r):
			leading = false
		}
		i += size
	}
	if out == nil {
		return data
	}
	return bytes.Trim(append(out, data[start:]...), "\r\n")
}

func validUTF8Bytes(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	return bytes.ToValidUTF8(data, []byte("\uFFFD"))
}

// ParseSubscription auto-detects and parses an upstream subscription body (Mihomo/Clash YAML,
// sing-box JSON, Surge/Loon INI, or Base64 / plain URI list) into the lossless IR Profile.
func ParseSubscription(body []byte, meta ir.SourceMeta) (ir.Profile, error) {
	return ParseSubscriptionContext(context.Background(), body, meta)
}

type subscriptionReader struct {
	ctx context.Context
	r   io.Reader
}

func (r subscriptionReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p[:min(len(p), 32*1024)])
}

// ParseSubscriptionContext parses a subscription and stops on cancellation.
func ParseSubscriptionContext(ctx context.Context, body []byte, meta ir.SourceMeta) (profile ir.Profile, err error) {
	if err := ctx.Err(); err != nil {
		return ir.Profile{}, err
	}
	defer func() {
		if ctxErr := ctx.Err(); ctxErr != nil {
			profile, err = ir.Profile{}, ctxErr
		} else if err == nil {
			if limit := profile.DNS.CheckLimits(); limit != nil {
				profile, err = ir.Profile{}, limit
				return
			}
			for i := range profile.Nodes {
				n := &profile.Nodes[i]
				if (n.Protocol == ir.ProtoVMess || n.Protocol == ir.ProtoVLESS) && n.PacketEncoding != "" && n.CanonicalPacketEncoding() == "" {
					n.PacketEncoding, n.PacketEncodingSet = "", false
					profile.Meta.AddWarning("已省略 " + string(n.Protocol) + " 节点未知的 packetEncoding 值")
				}
			}
			profile.Meta.FinalizeWarnings()
		}
	}()
	if len(body) > MaxSubscriptionSize {
		return ir.Profile{}, fmt.Errorf("%w: got %d bytes", ErrInputTooLarge, len(body))
	}

	cleaned := cleanSubscriptionBody(body)
	trimmed := bytes.TrimSpace(cleaned)
	if len(trimmed) == 0 {
		return ir.Profile{}, ErrEmptySubscription
	}

	outMeta := normalizeSourceMeta(meta, cleaned)

	// 1. sing-box JSON may also supply just a DNS configuration for merging.
	if trimmed[0] == '{' && isSingBoxJSON(ctx, trimmed) {
		profile, err := parseSingBox(ctx, trimmed, outMeta)
		if err != nil {
			return ir.Profile{}, err
		}
		return profile, nil
	}

	// 2. Surge / Loon INI detection includes proxy sections, DNS-only
	// General sections and managed configuration banners.
	text := string(cleaned)
	if isSurgeINI(ctx, text) {
		profile, err := parseSurgeINI(ctx, text, outMeta)
		if err != nil {
			return ir.Profile{}, err
		}
		return profile, nil
	}

	// 3. Mihomo / Clash YAML detection (always enforces yaml.Node AST safety check first!).
	if looksLikeYAMLConfig(ctx, text) {
		rootNode, err := subscriptionYAML(ctx, body, cleaned)
		if err != nil {
			return ir.Profile{}, err
		}
		if hasMihomoRootKeys(rootNode) {
			return parseMihomoYAML(ctx, rootNode, outMeta)
		}
	}

	// 4. URI List or Base64-encoded subscription (Note: Base64 might also decode into URIs,
	// or occasionally a Base64-wrapped YAML/JSON/INI config).
	if err := ctx.Err(); err != nil {
		return ir.Profile{}, err
	}
	return parseURIOrBase64(ctx, text, outMeta)
}

func normalizeSourceMeta(meta ir.SourceMeta, body []byte) ir.SourceMeta {
	out := meta
	if out.SourceCount <= 0 {
		out.SourceCount = 1
	}
	if out.ProfileTitle != "" {
		out.ProfileTitle = decodeProfileTitleValue(out.ProfileTitle)
	}

	// Extract inline header comments (# subscription-userinfo:, # profile-title:, # profile-update-interval:)
	// when upstream HTTP headers did not supply them.
	scanLimit := len(body)
	if scanLimit > 4096 {
		scanLimit = 4096
	}
	headerSample := string(body[:scanLimit])
	for _, line := range strings.Split(headerSample, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, "//") {
			continue
		}
		comment := strings.TrimSpace(strings.TrimLeft(trimmed, "#/"))
		lower := strings.ToLower(comment)
		switch {
		case out.SubscriptionUserinfo == "" && strings.HasPrefix(lower, "subscription-userinfo:"):
			out.SubscriptionUserinfo = strings.TrimSpace(comment[len("subscription-userinfo:"):])
		case out.ProfileTitle == "" && strings.HasPrefix(lower, "profile-title:"):
			out.ProfileTitle = decodeProfileTitleValue(strings.TrimSpace(comment[len("profile-title:"):]))
		case out.ProfileUpdateInterval == "" && strings.HasPrefix(lower, "profile-update-interval:"):
			out.ProfileUpdateInterval = strings.TrimSpace(comment[len("profile-update-interval:"):])
		}
	}

	if out.SubscriptionUserinfo != "" {
		if used, total, exp, ok := ParseUserinfo(out.SubscriptionUserinfo); ok {
			out.UsedBytes = used
			out.TotalBytes = total
			out.ExpireUnix = exp
			out.HasTrafficInfo = true
		}
	}
	return out
}

func decodeProfileTitleValue(v string) string {
	if strings.HasPrefix(strings.ToLower(v), "base64:") {
		if decoded, ok := tryDecodeBase64String(strings.TrimSpace(v[len("base64:"):])); ok {
			return strings.TrimSpace(decoded)
		}
	}
	return v
}

// ParseUserinfo parses a standard `Subscription-Userinfo` header string
// (e.g. "upload=1024; download=2048; total=10737418240; expire=1798761600")
// returning used (= upload + download), total, expire, and ok.
func ParseUserinfo(raw string) (used, total, expire int64, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, 0, 0, false
	}

	var upload, download int64
	var matched bool

	// Commas and semicolons end a counter. Within a group, whitespace
	// may separate counters or appear on either side of the equals sign.
	for group := range strings.FieldsFuncSeq(trimmed, func(r rune) bool {
		return r == ';' || r == ',' || r == '\r' || r == '\n'
	}) {
		fields := strings.Fields(group)
		for i, field := range fields {
			key, value, found := strings.Cut(field, "=")
			next := i + 1
			if !found && next < len(fields) {
				value, found = strings.CutPrefix(fields[next], "=")
				next++
			}
			if !found || key == "" {
				continue
			}
			if value == "" && next < len(fields) {
				value = fields[next]
			}
			val, numOK := parseFlexibleInt64(strings.Trim(value, `"'`))
			if !numOK {
				continue
			}
			switch strings.ToLower(key) {
			case "upload":
				if val > 0 {
					upload = val
				}
				matched = true
			case "download":
				if val > 0 {
					download = val
				}
				matched = true
			case "total":
				if val > 0 {
					total = val
				}
				matched = true
			case "expire":
				if val > 0 {
					expire = val
				}
				matched = true
			}
		}
	}

	if !matched {
		return 0, 0, 0, false
	}
	return addTraffic(upload, download), total, expire, true
}

func parseFlexibleInt64(s string) (int64, bool) {
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v, true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && f >= -0x1p63 && f < 0x1p63 {
		return int64(f), true
	}
	return 0, false
}

func addTraffic(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// MergeProfiles merges multiple parsed upstream profiles into a single unified IR Profile.
// It concatenates nodes in order, resolves DNS precedence by pool type, and
// aggregates SourceMeta (SourceCount, traffic counters, format, titles, and warnings).
func MergeProfiles(profiles []ir.Profile) ir.Profile {
	if len(profiles) == 0 {
		return ir.Profile{}
	}

	var merged ir.Profile
	staticHosts := make(map[string]string)
	var hostConflicts int
	var hasDirectOnly bool
	var droppedWithoutResolvers int
	var droppedResolversWithoutResolvers bool
	var lostFinalWithoutResolvers bool
	var trafficSources int
	var firstUserinfo string
	var firstTrafficUserinfo string

	for sourceIndex, p := range profiles {
		merged.RejectedCount += p.RejectedCount
		room := ir.MaxNodeDiagnostics - len(merged.Rejected)
		merged.Rejected = append(merged.Rejected, p.Rejected[:min(room, len(p.Rejected))]...)
		// Aggregate nodes (deep-copy slices/maps via cloneProxyNode)
		nameCounts := make(map[string]int, len(p.Nodes))
		for _, n := range p.Nodes {
			nameCounts[n.Name]++
		}
		for _, n := range p.Nodes {
			cloned := cloneProxyNode(n)
			cloned.SourceIndex = sourceIndex + 1
			cloned.SourcePosition = len(merged.Nodes) + 1
			if nameCounts[n.Name] == 1 {
				cloned.SourceName = n.Name
			}
			merged.Nodes = append(merged.Nodes, cloned)
		}

		// Static answers are independent of the resolver pool and its node tags.
		for host, value := range p.DNS.Hosts {
			if previous, exists := staticHosts[host]; !exists {
				staticHosts[host] = value
			} else if previous != value {
				hostConflicts++
			}
		}
		hasDirectOnly = hasDirectOnly || dnsDirectOnly(p.DNS)
		hasResolvers := hasDNSResolvers(p.DNS)
		// A source with only static answers or an unusable final can still
		// lose resolvers. Preserve this even if another source supplies DNS.
		if !hasResolvers && p.DNS.DroppedResolvers {
			droppedResolversWithoutResolvers = true
		}
		complete := hasGeneralDNSResolvers(p.DNS)
		hostsOnly := len(p.DNS.Hosts) > 0 && !hasResolvers && len(p.DNS.RawMihomoDNS) == 0 && len(p.DNS.NativeDirectServers) == 0
		switch {
		case !hasResolvers && (p.DNS.DroppedPolicies > 0 || p.DNS.LostFinalResolver):
			// A lost final or a rule without servers must not mask a later pool.
			droppedWithoutResolvers += p.DNS.DroppedPolicies
			lostFinalWithoutResolvers = lostFinalWithoutResolvers || p.DNS.LostFinalResolver
		case p.DNS.HasSourceDNS && !hostsOnly && (!merged.DNS.HasSourceDNS ||
			merged.DNS.DefaultsOnly && !p.DNS.DefaultsOnly || dnsDirectOnly(merged.DNS) && complete):
			merged.DNS = cloneSemanticDNS(p.DNS)
			merged.DNS.SourceIndex = sourceIndex + 1
			if merged.DNS.SourceNodeCounts == nil && (len(merged.DNS.RawMihomoDNS) > 0 || len(merged.DNS.SourceDNSGroups) > 0) {
				merged.DNS.SourceNodeCounts = nameCounts
			}
		case p.DNS.HasSourceDNS && complete && hasDNSResolvers(merged.DNS) && !hasGeneralDNSResolvers(merged.DNS):
			// Keep the existing precedence of standalone bootstrap/proxy pools.
			merged.DNS.RetainedAuxiliaryOnly = true
		}

		// Aggregate SourceMeta
		sc := p.Meta.SourceCount
		if sc <= 0 {
			sc = 1
		}
		merged.Meta.SourceCount += sc

		if p.Meta.Format != "" {
			if merged.Meta.Format == "" {
				merged.Meta.Format = p.Meta.Format
			} else if merged.Meta.Format != p.Meta.Format {
				merged.Meta.Format = "mixed"
			}
		}

		if merged.Meta.ProfileTitle == "" && p.Meta.ProfileTitle != "" {
			merged.Meta.ProfileTitle = p.Meta.ProfileTitle
		}
		if merged.Meta.ProfileUpdateInterval == "" && p.Meta.ProfileUpdateInterval != "" {
			merged.Meta.ProfileUpdateInterval = p.Meta.ProfileUpdateInterval
		}
		if merged.Meta.ContentDisposition == "" && p.Meta.ContentDisposition != "" {
			merged.Meta.ContentDisposition = p.Meta.ContentDisposition
		}

		hasTraffic := p.Meta.HasTrafficInfo
		pUsed, pTotal, pExpire := p.Meta.UsedBytes, p.Meta.TotalBytes, p.Meta.ExpireUnix
		if !hasTraffic && p.Meta.SubscriptionUserinfo != "" {
			if u, t, e, ok := ParseUserinfo(p.Meta.SubscriptionUserinfo); ok {
				pUsed, pTotal, pExpire = u, t, e
				hasTraffic = true
			}
		}
		if hasTraffic {
			trafficSources++
			if firstTrafficUserinfo == "" && p.Meta.SubscriptionUserinfo != "" {
				firstTrafficUserinfo = p.Meta.SubscriptionUserinfo
			}
			if firstUserinfo == "" && p.Meta.SubscriptionUserinfo != "" {
				firstUserinfo = p.Meta.SubscriptionUserinfo
			}
			merged.Meta.HasTrafficInfo = true
			merged.Meta.UsedBytes = addTraffic(merged.Meta.UsedBytes, pUsed)
			merged.Meta.TotalBytes = addTraffic(merged.Meta.TotalBytes, pTotal)
			if pExpire > 0 && (merged.Meta.ExpireUnix == 0 || pExpire < merged.Meta.ExpireUnix) {
				merged.Meta.ExpireUnix = pExpire
			}
		} else if firstUserinfo == "" && p.Meta.SubscriptionUserinfo != "" {
			firstUserinfo = p.Meta.SubscriptionUserinfo
		}

		source := 0
		if len(profiles) > 1 {
			source = sourceIndex + 1
		}
		merged.Meta.MergeWarnings(p.Meta, source)
	}

	if hostConflicts > 0 {
		merged.Meta.Warnings = append(merged.Meta.Warnings, fmt.Sprintf("多个来源的 hosts 有 %d 条映射冲突，已保留各域名首次出现的值", hostConflicts))
	}
	merged.DNS.ReplacedDirectOnly = hasDirectOnly && hasGeneralDNSResolvers(merged.DNS)
	merged.DNS.DroppedPolicies += droppedWithoutResolvers
	if droppedResolversWithoutResolvers {
		merged.DNS.HasSourceDNS = true
		merged.DNS.DroppedResolvers = true
	}
	if lostFinalWithoutResolvers {
		merged.DNS.HasSourceDNS = true
		merged.DNS.LostFinalResolver = true
	}
	if len(staticHosts) > 0 {
		merged.DNS.Hosts = staticHosts
		merged.DNS.HasSourceDNS = true
	}

	if trafficSources == 1 && firstTrafficUserinfo != "" {
		merged.Meta.SubscriptionUserinfo = firstTrafficUserinfo
	} else if trafficSources > 0 {
		merged.Meta.SubscriptionUserinfo = fmt.Sprintf(
			"upload=0; download=%d; total=%d; expire=%d",
			merged.Meta.UsedBytes,
			merged.Meta.TotalBytes,
			merged.Meta.ExpireUnix,
		)
	} else if firstUserinfo != "" {
		merged.Meta.SubscriptionUserinfo = firstUserinfo
	}

	merged.Meta.FinalizeWarnings()
	return merged
}

// Bootstrap/proxy pools carry settings even when they cannot resolve general queries.
func hasDNSResolvers(d ir.SemanticDNS) bool {
	return len(d.BootstrapServers)+len(d.ProxyServers) > 0 || hasGeneralDNSResolvers(d)
}

func hasGeneralDNSResolvers(d ir.SemanticDNS) bool {
	return len(d.DirectServers)+len(d.RemoteServers)+len(d.Policies)+len(d.ProxyPolicies) > 0
}

// Use this broader definition for merging only. Single-source conversion
// must still honor any accompanying bootstrap or proxy settings.
func dnsDirectOnly(d ir.SemanticDNS) bool {
	return d.NativeDirectOnly || len(d.NativeDirectServers) > 0 && !hasGeneralDNSResolvers(d)
}

func isSingBoxJSON(ctx context.Context, data []byte) bool {
	var probe map[string]json.RawMessage
	if err := json.NewDecoder(subscriptionReader{ctx, bytes.NewReader(data)}).Decode(&probe); err != nil {
		return false
	}
	if _, ok := probe["outbounds"]; ok {
		return true
	}
	for _, key := range []string{"proxies", "proxy-groups", "proxy-providers"} {
		if _, present := probe[key]; present {
			return false
		}
	}
	if _, hasEndpoints := probe["endpoints"]; hasEndpoints {
		return true
	}
	raw := probe["dns"]
	if len(raw) == 0 || raw[0] != '{' {
		return false
	}
	var dns map[string]json.RawMessage
	if err := json.NewDecoder(subscriptionReader{ctx, bytes.NewReader(raw)}).Decode(&dns); err != nil {
		return false
	}
	servers := dns["servers"]
	return len(servers) > 0 && servers[0] == '[' || dns["rules"] != nil || dns["final"] != nil
}

func isSurgeINI(ctx context.Context, text string) bool {
	section := ""
	for line := range strings.SplitSeq(text, "\n") {
		if ctx.Err() != nil {
			return false
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(trimmed), "#!MANAGED-CONFIG") {
			return true
		}
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			if section == "proxy" {
				return true
			}
			continue
		}
		if section == "general" {
			key, value, ok := strings.Cut(trimmed, "=")
			if !ok || strings.TrimSpace(value) == "" {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "dns-server", "encrypted-dns-server", "doh-server", "doq-server", "doh3-server":
				return true
			}
		}
	}
	return false
}

func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneAnyValue(v)
	}
	return out
}

func cloneAnyValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return cloneAnyMap(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneAnyValue(item)
		}
		return out
	case []string:
		return append([]string(nil), v...)
	default:
		return value
	}
}

func cloneProxyNode(n ir.ProxyNode) ir.ProxyNode {
	cp := n
	if n.TLS.ALPN != nil {
		cp.TLS.ALPN = append([]string(nil), n.TLS.ALPN...)
	}
	if n.TLS.CertPublicKeySHA256 != nil {
		cp.TLS.CertPublicKeySHA256 = append([]string(nil), n.TLS.CertPublicKeySHA256...)
	}
	if n.Transport.Headers != nil {
		cp.Transport.Headers = cloneStringMap(n.Transport.Headers)
	}
	cp.Transport.HTTPPaths = slices.Clone(n.Transport.HTTPPaths)
	if n.Transport.HTTPHeaders != nil {
		cp.Transport.HTTPHeaders = make(map[string][]string, len(n.Transport.HTTPHeaders))
		for key, values := range n.Transport.HTTPHeaders {
			cp.Transport.HTTPHeaders[key] = slices.Clone(values)
		}
	}
	if n.Transport.XHTTPExtra != nil {
		cp.Transport.XHTTPExtra = cloneAnyMap(n.Transport.XHTTPExtra)
	}
	if n.PluginOpts != nil {
		cp.PluginOpts = cloneAnyMap(n.PluginOpts)
	}
	if n.LocalAddresses != nil {
		cp.LocalAddresses = append([]string(nil), n.LocalAddresses...)
	}
	cp.FlatAllowedIPs = slices.Clone(n.FlatAllowedIPs)
	if n.Reserved != nil {
		cp.Reserved = append([]uint8(nil), n.Reserved...)
	}
	if n.Peers != nil {
		cp.Peers = make([]ir.WireGuardPeer, len(n.Peers))
		for i, peer := range n.Peers {
			pcp := peer
			if peer.AllowedIPs != nil {
				pcp.AllowedIPs = slices.Clone(peer.AllowedIPs)
			}
			if peer.Reserved != nil {
				pcp.Reserved = append([]uint8(nil), peer.Reserved...)
			}
			cp.Peers[i] = pcp
		}
	}
	if n.ExtraMihomo != nil {
		cp.ExtraMihomo = cloneAnyMap(n.ExtraMihomo)
	}
	return cp
}

func cloneSemanticDNS(d ir.SemanticDNS) ir.SemanticDNS {
	cp := d
	cp.SourceGroupNames = maps.Clone(d.SourceGroupNames)
	cp.SourceNodeCounts = maps.Clone(d.SourceNodeCounts)
	cp.NestedDNSGroups = maps.Clone(d.NestedDNSGroups)
	for name, g := range d.NestedDNSGroups {
		g.Proxies = slices.Clone(g.Proxies)
		cp.NestedDNSGroups[name] = g
	}
	cp.SourceDNSGroups = slices.Clone(d.SourceDNSGroups)
	for i, g := range d.SourceDNSGroups {
		cp.SourceDNSGroups[i].Proxies = slices.Clone(g.Proxies)
	}
	cp.DNSGroupTargets = maps.Clone(d.DNSGroupTargets)
	cp.DNSDialers = maps.Clone(d.DNSDialers)
	if d.FinalServer != nil {
		server := *d.FinalServer
		cp.FinalServer = &server
	}
	if d.BootstrapServers != nil {
		cp.BootstrapServers = append([]ir.DNSServer(nil), d.BootstrapServers...)
	}
	if d.DirectServers != nil {
		cp.DirectServers = append([]ir.DNSServer(nil), d.DirectServers...)
	}
	if d.RemoteServers != nil {
		cp.RemoteServers = append([]ir.DNSServer(nil), d.RemoteServers...)
	}
	cp.Nameservers = slices.Clone(d.Nameservers)
	cp.Fallback = slices.Clone(d.Fallback)
	cp.ProxyServers = slices.Clone(d.ProxyServers)
	cp.NativeDirectServers = slices.Clone(d.NativeDirectServers)
	clonePolicies := func(policies []ir.DNSPolicyRule) []ir.DNSPolicyRule {
		cloned := slices.Clone(policies)
		for i := range cloned {
			cloned[i].Servers = slices.Clone(policies[i].Servers)
		}
		return cloned
	}
	cp.Policies = clonePolicies(d.Policies)
	cp.ProxyPolicies = clonePolicies(d.ProxyPolicies)
	if d.Hosts != nil {
		cp.Hosts = cloneStringMap(d.Hosts)
	}
	if d.FakeIPFilter != nil {
		cp.FakeIPFilter = append([]string(nil), d.FakeIPFilter...)
	}
	if d.RawMihomoDNS != nil {
		cp.RawMihomoDNS = cloneAnyMap(d.RawMihomoDNS)
	}
	return cp
}
