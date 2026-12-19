package parser

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"iter"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
)

const (
	maxYAMLNodes = 400000
	maxYAMLDepth = 64
)

func parseMihomoSubscription(ctx context.Context, raw, cleaned []byte, meta ir.SourceMeta) (ir.Profile, error) {
	release, err := yamlcheck.AcquireLargeParse(ctx, max(len(raw), len(cleaned)))
	if err != nil {
		return ir.Profile{}, err
	}
	defer release()
	root, err := subscriptionYAML(ctx, raw, cleaned)
	if err != nil {
		return ir.Profile{}, err
	}
	if !hasMihomoRootKeys(root) {
		return ir.Profile{}, ErrUnrecognizedFormat
	}
	return parseMihomoYAML(ctx, root, meta)
}

func looksLikeYAMLConfig(ctx context.Context, text string) bool {
	for line := range strings.FieldsFuncSeq(text, yamlLineBreak) {
		if ctx.Err() != nil {
			return false
		}
		line = strings.TrimSpace(line)
		if hasKnownScheme(line) || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.Contains(line, "proxies:") || strings.Contains(line, "proxy-providers:") ||
			strings.Contains(line, "dns:") || strings.Contains(line, "hosts:") || strings.Contains(line, "port:") ||
			strings.Contains(line, `"proxies":`) || strings.Contains(line, `'proxies':`) ||
			strings.Contains(line, `"proxy-providers":`) || strings.Contains(line, `'proxy-providers':`) ||
			strings.Contains(line, `"dns":`) || strings.Contains(line, `'dns':`) ||
			strings.Contains(line, `"hosts":`) || strings.Contains(line, `'hosts':`) {
			return true
		}
	}
	return false
}

// subscriptionYAML preserves a leading U+FEFF in a scalar unless stripping
// line BOMs also repairs the document structure. Both trees must pass the
// same limits. With no stripped BOM, the normal path needs just one decode.
func subscriptionYAML(ctx context.Context, raw, cleaned []byte) (*yaml.Node, error) {
	raw = yamlcheck.TrimStreamBOMs(raw)
	cleaned = yamlcheck.TrimStreamBOMs(cleaned)
	if len(bytes.Trim(raw, "\r\n")) == len(cleaned) {
		return validateYAMLAST(ctx, cleaned)
	}
	// Check both representations before building either tree. A budget
	// failure is not a syntax error that BOM removal may repair.
	if err := precheckYAML(ctx, raw); err != nil {
		return nil, err
	}
	// A tab before a BOM is a paste artifact, never legal YAML indentation.
	// Keep actual spaces so uniformly indented documents stay aligned.
	repaired, err := validateYAMLAST(ctx, bytes.TrimLeft(cleaned, "\t"))
	if err != nil {
		return nil, err
	}
	original, originalErr := decodeYAMLAST(ctx, raw)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A key violation in a parsed original is not a repairable syntax error.
	if originalErr == yamlcheck.ErrDuplicateKey || originalErr == yamlcheck.ErrComplexKey {
		return nil, originalErr
	}
	if originalErr == nil && sameYAMLStructure(original, repaired) {
		return original, nil
	}
	return repaired, nil
}

func sameYAMLStructure(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || len(a.Content) != len(b.Content) || a.Tag != b.Tag || a.Anchor != b.Anchor ||
		a.HeadComment != b.HeadComment || a.LineComment != b.LineComment || a.FootComment != b.FootComment {
		return false
	}
	// Compare mapping keys, but not scalar values. Never follow Alias links.
	for i, child := range a.Content {
		other := b.Content[i]
		if a.Kind == yaml.MappingNode && i%2 == 0 && child.Value != other.Value {
			return false
		}
		if !sameYAMLStructure(child, other) {
			return false
		}
	}
	return true
}

// validateYAMLAST checks structure, alias limits and mapping keys before Node.Decode.
func validateYAMLAST(ctx context.Context, data []byte) (*yaml.Node, error) {
	data = yamlcheck.TrimStreamBOMs(data)
	if err := precheckYAML(ctx, data); err != nil {
		return nil, err
	}
	return decodeYAMLAST(ctx, data)
}

// Both subscriptionYAML and validateYAMLAST precheck the exact input first.
func decodeYAMLAST(ctx context.Context, data []byte) (*yaml.Node, error) {
	data = yamlcheck.TrimStreamBOMs(data)
	data = validUTF8Bytes(data)
	var root yaml.Node
	decoder := yaml.NewDecoder(subscriptionReader{ctx, bytes.NewReader(data)})
	if err := decoder.Decode(&root); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("YAML subscriptions must contain one document")
	}
	count, aliases := 0, 0
	var walk func(n *yaml.Node, depth int) error
	walk = func(n *yaml.Node, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		count++
		if count > maxYAMLNodes || depth > maxYAMLDepth {
			return fmt.Errorf("YAML too complex")
		}
		if n.Kind == yaml.AliasNode {
			aliases++
			if aliases > 2000 {
				return fmt.Errorf("YAML has too many aliases")
			}
		}
		for _, c := range n.Content {
			if err := walk(c, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(&root, 0); err != nil {
		return nil, err
	}
	if err := yamlcheck.CheckKeys(ctx, &root); err != nil {
		return nil, err
	}
	return &root, nil
}

func hasMihomoRootKeys(root *yaml.Node) bool {
	m := rootMap(root)
	if m == nil {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		switch m.Content[i].Value {
		case "proxies", "proxy-providers", "dns", "hosts":
			return true
		}
	}
	return false
}

func rootMap(root *yaml.Node) *yaml.Node {
	n := root
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	if n.Kind != yaml.MappingNode {
		return nil
	}
	return n
}

func asStr(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case int:
		return strconv.Itoa(t), true
	case int64:
		return strconv.FormatInt(t, 10), true
	case uint64:
		return strconv.FormatUint(t, 10), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	}
	return "", false
}

// scalarText is for optional fields where absent values use a default.
// Typed Mihomo fields are checked before decoding them.
func scalarText(v any) string {
	s, _ := asStr(v)
	return s
}

func asInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case uint64:
		return int(t)
	case float64:
		return int(t)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.ToLower(t), "mbps")))
		return n
	}
	return 0
}

func flexibleBool(v any) (bool, bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		if t == "true" {
			return true, true
		}
		if t == "false" {
			return false, true
		}
	}
	return false, false
}

func asMap(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[scalarText(k)] = val
		}
		return out
	}
	return nil
}

func asStrListLimit(v any, maxItems int) ([]string, bool) {
	if s, ok := v.(string); ok && strings.Count(s, ",") >= maxItems {
		return nil, false
	}
	if a, ok := v.([]any); ok && len(a) > maxItems {
		return nil, false
	}
	var out []string
	for s := range strList(v) {
		if len(out) >= maxItems {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}
func hasStrList(v any) bool {
	for range strList(v) {
		return true
	}
	return false
}
func checkMihomoGroups(raw []any) error {
	if len(raw) > 1024 {
		return errNodeFields
	}
	memberCount := 0
	for _, item := range raw {
		m := asMap(item)
		members, ok := asStrListLimit(m["proxies"], 50000-memberCount)
		if !ok {
			return errNodeFields
		}
		memberCount += len(members)
	}
	if err := ir.CheckSourceGroupOptions(raw); err != nil {
		return errNodeFields
	}
	return nil
}

// Stream comma-separated scalars as well as arrays so callers with a budget
// can stop without allocating a second full list.
func strList(v any) iter.Seq[string] {
	return func(yield func(string) bool) {
		switch t := v.(type) {
		case []any:
			for _, item := range t {
				if s := strings.TrimSpace(scalarText(item)); s != "" && !yield(s) {
					return
				}
			}
		case string:
			for part := range strings.SplitSeq(t, ",") {
				if s := strings.TrimSpace(part); s != "" && !yield(s) {
					return
				}
			}
		}
	}
}

// A missing list permits the client's default. An explicitly empty list must
// remain non-nil so a malformed restriction cannot turn into a default route.
func peerAllowedIPs(peer map[string]any, key string) ([]string, bool) {
	if v, present := peer[key]; present {
		values, ok := asStrListLimit(v, ir.MaxNodePeers)
		if ok && values == nil {
			values = []string{}
		}
		return values, ok
	}
	return nil, true
}

func validWireGuardPrefixes(values []string, meta *ir.SourceMeta, emptyWarning string) []string {
	if values == nil {
		return nil
	}
	valid := slices.DeleteFunc(values, func(s string) bool {
		_, err := netip.ParsePrefix(s)
		return err != nil
	})
	switch {
	case len(valid) == 0:
		meta.AddWarning(emptyWarning)
	case len(valid) < len(values):
		meta.AddWarning("已省略 WireGuard 对端 allowed-ips 中的无效前缀")
	}
	return valid
}

func validatePeerPrefixes(peers []ir.WireGuardPeer, meta *ir.SourceMeta) {
	for i := range peers {
		peers[i].AllowedIPs = validWireGuardPrefixes(peers[i].AllowedIPs, meta, ir.InvalidWireGuardAllowedIPs)
	}
}

func mihomoSourceGroups(rawGroups []any) []ir.ProxyGroup {
	groups := make([]ir.ProxyGroup, 0, len(rawGroups))
	for _, raw := range rawGroups {
		group := asMap(raw)
		g := ir.ProxyGroup{Name: scalarText(group["name"]), Type: scalarText(group["type"]), Proxies: mihomoMembers(group["proxies"])}
		if g.Type == "url-test" || g.Type == "fallback" || g.Type == "load-balance" {
			g.URL = scalarText(group["url"])
			if raw := group["interval"]; raw != nil {
				n, ok := groupInt(raw)
				if !ok {
					g.CustomSelection = true
					g.Mihomo.InvalidField = "interval"
				} else {
					g.Interval = n
				}
			}
			if raw := group["tolerance"]; g.Type == "url-test" && raw != nil {
				n, ok := groupTolerance(raw)
				if !ok {
					g.CustomSelection = true
					g.Mihomo.InvalidField = "tolerance"
				} else {
					g.Tolerance = n
				}
			}
		}
		groups = append(groups, g)
	}
	return groups
}

func parseMihomoYAML(ctx context.Context, root *yaml.Node, meta ir.SourceMeta) (ir.Profile, error) {
	rejected, err := filterYAMLNodeFields(ctx, root)
	if err != nil {
		return ir.Profile{}, err
	}
	doc, err := yamlcheck.DecodeMap(ctx, root, yamlcheck.Limits{MaxExpandedNodes: maxYAMLNodes, MaxExpandedBytes: 16 << 20, MaxDepth: maxYAMLDepth})
	if err != nil {
		return ir.Profile{}, fmt.Errorf("invalid YAML: %w", err)
	}
	meta.Format = "mihomo"
	prof := ir.Profile{Meta: meta}
	for _, key := range []string{"tun", "sniffer", "listeners", "experimental", "sub-rules", "profile"} {
		if _, present := doc[key]; present {
			prof.Meta.AddWarning("已省略完整配置中的客户端段落 " + key)
		}
	}
	rawGroups, _ := doc["proxy-groups"].([]any)
	if err := checkMihomoGroups(rawGroups); err != nil {
		return ir.Profile{}, err
	}
	if slices.ContainsFunc(rawGroups, func(item any) bool {
		return scalarText(asMap(item)["exclude-type"]) != ""
	}) {
		prof.DialerAdapterTypes = make(map[string]string)
		for _, raw := range rawGroups {
			group := asMap(raw)
			typ := scalarText(group["type"])
			if typ == "select" {
				typ = "selector"
			}
			prof.DialerAdapterTypes[scalarText(group["name"])] = strings.ReplaceAll(typ, "-", "")
		}
	}
	var directs []map[string]any
	list, hasList := doc["proxies"].([]any)
	if hasList {
		for i, item := range list {
			if err := ctx.Err(); err != nil {
				return ir.Profile{}, err
			}
			if item == nil {
				continue // Null padding is not a node.
			}
			m := asMap(item)
			if rejected[i] {
				prof.RejectNode(mihomoReference(m["name"]), diagnosticProtocol(strings.ToLower(scalarText(m["type"]))), errNodeFields.Error())
				continue
			}
			if m == nil {
				prof.RejectNode("", "", invalidMihomoField("proxies[]").Error())
				continue
			}
			if m["type"] == "direct" && len(m) > 2 && mihomoReference(m["name"]) != "" {
				directs = append(directs, m)
				continue
			}
			node, err := mihomoProxyToNode(m)
			if prof.DialerAdapterTypes != nil {
				if typ := mihomoAdapterType(node.Protocol, m); typ != "" {
					prof.DialerAdapterTypes[mihomoReference(m["name"])] = typ
				}
			}
			if err != nil {
				prof.RejectNode(mihomoReference(m["name"]), node.Protocol, err.Error())
				continue
			}
			if nodeLimitExceeded(&prof) {
				break
			}
			validatePeerPrefixes(node.Peers, &prof.Meta)
			node.FlatAllowedIPs = validWireGuardPrefixes(node.FlatAllowedIPs, &prof.Meta, "WireGuard 顶层 allowed-ips 没有有效前缀")
			prof.Nodes = append(prof.Nodes, node)
		}
	}
	if slices.ContainsFunc(prof.Nodes, func(n ir.ProxyNode) bool { return n.DialerProxy != "" }) ||
		slices.ContainsFunc(directs, func(m map[string]any) bool { return mihomoReference(m["dialer-proxy"]) != "" }) {
		prof.DialerGroups = mihomoSourceGroups(rawGroups)
		for i, raw := range rawGroups {
			group := asMap(raw)
			g := &prof.DialerGroups[i]
			if !parseDialerOptions(group, g) {
				g.CustomSelection = true
			}
		}
	}
	if d := asMap(doc["dns"]); d != nil {
		var err error
		prof.DNS, err = parseMihomoDNS(ctx, d, prof.Nodes, doc, directs...)
		if err != nil {
			return ir.Profile{}, err
		}
	}
	retainMihomoDirects(&prof, directs)
	if err := addMihomoHosts(ctx, &prof.DNS, asMap(doc["hosts"])); err != nil {
		return ir.Profile{}, err
	}
	if len(prof.DNS.Hosts) > 0 {
		prof.DNS.HasSourceDNS = true
	}
	if len(prof.Nodes) == 0 && !prof.DNS.HasSourceDNS && !hasList {
		return ir.Profile{}, ErrUnrecognizedFormat
	}
	return prof, nil
}

type invalidMihomoField string

func (field invalidMihomoField) Error() string {
	return fmt.Sprintf("Mihomo 节点的 %s 类型或值无效", string(field))
}

func unsupportedMihomoAdapter(typ string) bool {
	switch typ {
	// Top-level types in Mihomo v1.19.32 adapter.ParseProxy. Transport
	// options such as restls, jls and tlsmirror are not proxy types.
	case "ssh", "gost-relay", "shadowquic", "masque", "openvpn", "tailscale", "zerotier", "sudoku", "trusttunnel",
		"direct", "reject", "dns", "rematch", "easytier":
		return true
	}
	return false
}

func mihomoProxyToNode(m map[string]any) (ir.ProxyNode, error) {
	if err := validateMihomoScalars(m); err != nil {
		return ir.ProxyNode{}, err
	}
	typ := strings.ToLower(scalarText(m["type"]))
	if unsupportedMihomoAdapter(typ) {
		return ir.ProxyNode{}, fmt.Errorf("暂不支持 Mihomo 节点类型 %s", typ)
	}
	n := ir.ProxyNode{
		Name: mihomoReference(m["name"]), Server: scalarText(m["server"]), Port: asInt(m["port"]),
		UUID: scalarText(m["uuid"]), Password: scalarText(m["password"]), Username: scalarText(m["username"]),
		Cipher: scalarText(m["cipher"]), Flow: scalarText(m["flow"]), PacketEncoding: scalarText(m["packet-encoding"]),
		AlterID: asInt(m["alterId"]),
	}
	if value := m["port"]; value != nil {
		port, ok := parsePort(value)
		if !ok && scalarText(value) != "0" {
			return n, invalidMihomoField("port")
		}
		n.Port = port
	}
	if n.Name == "" || !utf8.ValidString(n.Name) {
		return n, invalidMihomoField("name")
	}
	if n.Server == "" && typ != "wireguard" {
		return n, invalidMihomoField("server")
	}
	if v, ok := mihomoBool(m["udp"]); ok {
		n.UDP, n.UDPSet = v, true
	} else {
		// The optional UDP switch on these adapters defaults to false.
		// Keep its absence distinct from an explicit override (also for UOT).
		switch typ {
		case "ss", "ssr", "trojan", "vmess", "vless", "socks5", "snell", "anytls", "mieru", "wireguard":
			n.MihomoUDPDefault = true
		default:
			n.UDP = true
		}
	}
	n.TFO, n.TFOSet = mihomoBool(m["tfo"])
	n.MPTCP, n.MPTCPSet = mihomoBool(m["mptcp"])
	n.DialerProxy = mihomoReference(m["dialer-proxy"])
	switch typ {
	case "ss":
		n.Protocol = ir.ProtoSS
		version, ok := parseUDPOverTCP(m["udp-over-tcp"], m["udp-over-tcp-version"], 1)
		if !ok {
			return n, invalidMihomoField("udp-over-tcp-version")
		}
		n.UDPOverTCPVersion = version
		n.Plugin = scalarText(m["plugin"])
		n.PluginOpts = asMap(m["plugin-opts"])
		if mode, ok := n.PluginOpts["mode"].(string); ok && (n.Plugin == "obfs" || n.Plugin == "v2ray-plugin") {
			n.PluginOpts = maps.Clone(n.PluginOpts)
			n.PluginOpts["mode"] = strings.ToLower(mode)
		}
	case "ssr":
		n.Protocol = ir.ProtoSSR
		n.SSRProtocol, n.SSRProtocolParam = scalarText(m["protocol"]), scalarText(m["protocol-param"])
		n.SSRObfs, n.SSRObfsParam = scalarText(m["obfs"]), scalarText(m["obfs-param"])
	case "vmess":
		n.Protocol = ir.ProtoVMess
	case "vless":
		n.Protocol = ir.ProtoVLESS
	case "trojan":
		n.Protocol = ir.ProtoTrojan
	case "hysteria2", "hy2":
		n.Protocol = ir.ProtoHysteria2
		n.Ports = scalarText(m["ports"])
		n.Obfs, n.ObfsPassword = scalarText(m["obfs"]), scalarText(m["obfs-password"])
	case "hysteria":
		n.Protocol = ir.ProtoHysteria
		n.Ports = scalarText(m["ports"])
		// Mihomo gives the encoded field priority over auth-str.
		if encoded := scalarText(m["auth"]); encoded != "" {
			if !decodeHysteriaAuth(&n, encoded) {
				return n, invalidMihomoField("auth")
			}
		} else {
			n.AuthString = firstNonEmpty(scalarText(m["auth-str"]), scalarText(m["auth_str"]))
		}
		n.Obfs, n.ObfsPassword = scalarText(m["obfs"]), scalarText(m["obfs-password"])
	case "tuic":
		n.Protocol = ir.ProtoTUIC
		n.Token = scalarText(m["token"])
		n.CongestionControl = scalarText(m["congestion-controller"])
		n.UDPRelayMode = scalarText(m["udp-relay-mode"])
		n.Heartbeat = scalarText(m["heartbeat-interval"])
		n.ZeroRTTHandshake, n.ZeroRTTSet = mihomoBool(m["reduce-rtt"])
	case "anytls":
		n.Protocol = ir.ProtoAnyTLS
		n.AnyTLSIdle = ir.ReadAnyTLSIdle(m, ir.TargetClash)
	case "wireguard":
		n.Protocol = ir.ProtoWireGuard
		n.PrivateKey, n.PublicKey, n.PreSharedKey = scalarText(m["private-key"]), scalarText(m["public-key"]), scalarText(m["pre-shared-key"])
		n.MTU = asInt(m["mtu"])
		for _, k := range []string{"ip", "ipv6"} {
			if s := scalarText(m[k]); s != "" {
				n.LocalAddresses = append(n.LocalAddresses, s)
			}
		}
		reserved, ok := parseWireGuardReserved(m["reserved"])
		if !ok {
			return n, invalidMihomoField("reserved")
		}
		n.Reserved = reserved
		if peersRaw, ok := m["peers"].([]any); ok {
			for peerIndex, pr := range peersRaw {
				pm := asMap(pr)
				if pm == nil {
					continue
				}
				peer := ir.WireGuardPeer{
					Server:       scalarText(pm["server"]),
					Port:         asInt(pm["port"]),
					PublicKey:    scalarText(pm["public-key"]),
					PreSharedKey: scalarText(pm["pre-shared-key"]),
				}
				allowed, ok := peerAllowedIPs(pm, "allowed-ips")
				if !ok {
					return n, invalidMihomoField("peers.allowed-ips")
				}
				peer.AllowedIPs = allowed
				if value := pm["port"]; value != nil {
					port, ok := parsePort(value)
					if !ok {
						return n, invalidMihomoField(fmt.Sprintf("peers[%d].port", peerIndex))
					}
					peer.Port = port
				}
				reserved, ok := parseWireGuardReserved(pm["reserved"])
				if !ok {
					return n, invalidMihomoField(fmt.Sprintf("peers[%d].reserved", peerIndex))
				}
				peer.Reserved = reserved
				n.Peers = append(n.Peers, peer)
			}
			if n.Server == "" && len(n.Peers) > 0 {
				p0 := n.Peers[0]
				n.Server, n.Port = p0.Server, p0.Port
				if n.PublicKey == "" {
					n.PublicKey = p0.PublicKey
				}
				if n.PreSharedKey == "" {
					n.PreSharedKey = p0.PreSharedKey
				}
				if len(n.Reserved) == 0 && len(p0.Reserved) > 0 {
					n.Reserved = p0.Reserved
				}
			}
		}
		if len(n.Peers) == 0 {
			allowed, ok := peerAllowedIPs(m, "allowed-ips")
			if !ok {
				return n, invalidMihomoField("allowed-ips")
			}
			n.FlatAllowedIPs = allowed
		}
	case "socks5":
		n.Protocol = ir.ProtoSOCKS5
	case "http":
		n.Protocol = ir.ProtoHTTP
		if !parseRequestHeaders(&n.Transport, m["headers"]) {
			return n, invalidMihomoField("headers")
		}
	case "snell":
		n.Protocol = ir.ProtoSnell
		n.Password = firstNonEmpty(scalarText(m["psk"]), n.Password)
		n.SnellVersion = asInt(m["version"])
		if n.SnellVersion == 0 {
			n.SnellVersion, n.SnellDefaultV1 = 1, true
		}
		mode := scalarText(m["obfs-opts"])
		if opts := asMap(m["obfs-opts"]); opts != nil {
			mode = scalarText(opts["mode"])
			n.PluginOpts = maps.Clone(opts)
		}
		n.Plugin = strings.ToLower(strings.TrimSpace(mode))
		n.Obfs = n.Plugin
		if n.Plugin != "" && n.Plugin != "none" {
			if n.PluginOpts == nil {
				n.PluginOpts = make(map[string]any)
			}
			n.PluginOpts["mode"] = n.Plugin
		} else {
			n.PluginOpts = nil
		}
	case "mieru":
		n.Protocol = ir.ProtoMieru
		n.Ports = scalarText(m["port-range"])
		n.MieruTransport = scalarText(m["transport"])
		n.MieruTrafficPattern = scalarText(m["traffic-pattern"])
		n.MieruHandshakeMode = scalarText(m["handshake-mode"])
		n.Multiplexing = scalarText(m["multiplexing"])
	default:
		return n, invalidMihomoField("type")
	}
	if n.Protocol == ir.ProtoHysteria || n.Protocol == ir.ProtoHysteria2 {
		if err := parseHysteriaRates(&n, m["up"], m["down"]); err != nil {
			return n, invalidMihomoField(err.Error())
		}
		minimum, maximum, ranged := strings.Cut(strings.TrimSpace(scalarText(m["hop-interval"])), "-")
		if ranged && (minimum == "" || maximum == "" || n.Protocol != ir.ProtoHysteria2) || !parseHopInterval(&n, minimum, maximum) {
			return n, invalidMihomoField("hop-interval")
		}
	}

	// TLS
	if v, ok := mihomoBool(m["tls"]); ok && v {
		n.TLS.Enabled = true
	}
	if n.Protocol.RequiresTLS() {
		n.TLS.Enabled = true
	}
	n.TLS.SNI = firstNonEmpty(scalarText(m["sni"]), scalarText(m["servername"]), scalarText(m["peer"]))
	n.TLS.ClientFingerprint = scalarText(m["client-fingerprint"])
	alpn, ok := asStrListLimit(m["alpn"], ir.MaxNodeALPN)
	if !ok {
		return n, invalidMihomoField("alpn")
	}
	n.TLS.ALPN = alpn
	n.TLS.CertFingerprintSHA256 = ir.CanonicalCertificatePin(firstNonEmpty(scalarText(m["fingerprint"]), scalarText(m["server-cert-fingerprint"])))
	if v, ok := mihomoBool(m["skip-cert-verify"]); ok {
		n.TLS.SkipCertVerify, n.TLS.SkipCertVerifySet = v, true
	}
	if r := asMap(m["reality-opts"]); r != nil {
		n.TLS.Reality = ir.RequestedReality(scalarText(r["public-key"]), scalarText(r["short-id"]), scalarText(r["spider-x"]))
		n.TLS.Enabled = n.TLS.Enabled || n.TLS.Reality.Enabled
	}
	if e := asMap(m["ech-opts"]); e != nil {
		// Mihomo ignores residual ECH parameters unless explicitly enabled.
		if enabled, _ := mihomoBool(e["enable"]); enabled {
			n.TLS.ECH = ir.ECHConfig{Enabled: true, ImpliedTLS: !n.TLS.Enabled, Config: scalarText(e["config"]), QueryServerName: scalarText(e["query-server-name"])}
			_, n.TLS.ECH.ConfigSet = e["config"]
			n.TLS.Enabled = true
		}
	}
	if st := asMap(m["shadow-tls-opts"]); st != nil {
		n.TLS.Camouflage = ir.CamouflageConfig{Kind: "shadow-tls", Password: scalarText(st["password"]), Version: asInt(st["version"]), Host: scalarText(st["host"])}
	}

	// Transport
	switch n.Protocol {
	case ir.ProtoHysteria:
		n.Transport.Network = strings.ToLower(strings.TrimSpace(scalarText(m["protocol"])))
	case ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoAnyTLS, ir.ProtoWireGuard:
	default:
		n.Transport.Network = firstNonEmpty(strings.ToLower(strings.TrimSpace(scalarText(m["network"]))), "tcp")
	}
	if o := asMap(m["ws-opts"]); o != nil && (n.Transport.Network == "ws" || n.Transport.Network == "httpupgrade") {
		if upgrade, _ := mihomoBool(o["v2ray-http-upgrade"]); upgrade && n.Transport.Network == "ws" {
			n.Transport.Network = "httpupgrade"
		}
		n.Transport.V2RayHTTPUpgradeFastOpen, _ = mihomoBool(o["v2ray-http-upgrade-fast-open"])
		n.Transport.Path = scalarText(o["path"])
		if !parseRequestHeaders(&n.Transport, o["headers"]) {
			return n, invalidMihomoField("ws-opts.headers")
		}
		if !parsePathEarlyData(&n.Transport, o) {
			if _, size := ir.SplitPathEarlyData(n.Transport.Path); size != "" {
				return n, invalidMihomoField("ws-opts.path")
			}
			if _, ok := o["early-data-header-name"].(string); !ok && o["early-data-header-name"] != nil {
				return n, invalidMihomoField("ws-opts.early-data-header-name")
			}
			return n, invalidMihomoField("ws-opts.max-early-data")
		}
	}
	if o := asMap(m["grpc-opts"]); o != nil && n.Transport.Network == "grpc" {
		n.Transport.ServiceName = scalarText(o["grpc-service-name"])
	}
	if o := asMap(m["h2-opts"]); o != nil && n.Transport.Network == "h2" {
		n.Transport.Path = scalarText(o["path"])
		n.Transport.HTTPMethod = scalarText(o["method"])
		if !parseRequestHeaders(&n.Transport, o["headers"]) {
			return n, invalidMihomoField("h2-opts.headers")
		}
		hosts, ok := asStrListLimit(o["host"], ir.MaxNodeHTTPPaths)
		if !ok {
			return n, invalidMihomoField("h2-opts.host")
		}
		if len(hosts) == 0 {
			hosts = n.Transport.HTTPHeaders["Host"]
		}
		n.Transport.Host = strings.Join(hosts, ",")
		delete(n.Transport.Headers, "Host")
		delete(n.Transport.HTTPHeaders, "Host")
	}
	if o := asMap(m["http-opts"]); n.Transport.Network == "http" && o != nil {
		n.Transport.HTTPMethod = scalarText(o["method"])
		paths, ok := asStrListLimit(o["path"], ir.MaxNodeHTTPPaths)
		if !ok {
			return n, invalidMihomoField("http-opts.path")
		}
		n.Transport.HTTPPaths = paths
		if len(n.Transport.HTTPPaths) > 0 {
			n.Transport.Path = n.Transport.HTTPPaths[0]
		}
		if !parseRequestHeaders(&n.Transport, o["headers"]) {
			return n, invalidMihomoField("http-opts.headers")
		}
	}
	if o := asMap(m["xhttp-opts"]); len(o) > 0 && (m["network"] == nil || n.Transport.Network == "xhttp") {
		n.Transport.Network = "xhttp"
		n.Transport.Path = scalarText(o["path"])
		n.Transport.HTTPMethod = scalarText(o["method"])
		if !parseRequestHeaders(&n.Transport, o["headers"]) {
			return n, invalidMihomoField("xhttp-opts.headers")
		}
		if host := scalarText(o["host"]); host != "" {
			n.Transport.Host = host
			delete(n.Transport.Headers, "Host")
			delete(n.Transport.HTTPHeaders, "Host")
		}
		n.Transport.XHTTPMode = scalarText(o["mode"])
		n.Transport.XHTTPExtra = asMap(o["extra"])
	}
	if o := asMap(m["smux"]); o != nil {
		if enabled, _ := mihomoBool(o["enabled"]); enabled {
			padding, _ := mihomoBool(o["padding"])
			n.Mux = ir.MuxConfig{
				Enabled: true, Protocol: scalarText(o["protocol"]), MaxConnections: asInt(o["max-connections"]),
				MinStreams: asInt(o["min-streams"]), MaxStreams: asInt(o["max-streams"]), Padding: padding,
			}
			n.Mux.OnlyTCP, _ = mihomoBool(o["only-tcp"])
			// A full SingMux wrapper advertises UDP even when the inner
			// adapter defaults to TCP. Native export still omits the switch.
			if n.MihomoUDPDefault && !n.Mux.OnlyTCP {
				n.UDP = true
			}
		}
	}
	// Preserve unknown extra keys for Mihomo round-trips (only clean scalar keys).
	n.ExtraMihomo = map[string]any{}
	for _, k := range []string{"ip-version", "interface-name", "routing-mark", "disable-sni", "max-open-streams", "initial-stream-receive-window", "congestion-controller-type"} {
		if v := m[k]; v != nil {
			n.ExtraMihomo[k] = v
		}
	}
	if len(n.ExtraMihomo) == 0 {
		n.ExtraMihomo = nil
	}
	if n.Port < 0 || n.Port > 65535 || (n.Port == 0 && n.Ports == "" && n.Protocol != ir.ProtoWireGuard) {
		return n, invalidMihomoField("port")
	}
	if n.Protocol == ir.ProtoSS || n.Protocol == ir.ProtoTrojan {
		// Empty and null decode to a zero value. A missing key is distinct.
		if _, present := m["password"]; !present || n.Protocol == ir.ProtoSS && n.Cipher != "none" && n.Password == "" {
			return n, invalidMihomoField("password")
		}
	}
	if n.Ports != "" && !ir.ValidPortList(n.Ports) {
		if n.Protocol == ir.ProtoMieru {
			return n, invalidMihomoField("port-range")
		}
		return n, invalidMihomoField("ports")
	}
	if n.Port == 0 && (n.Protocol == ir.ProtoHysteria || n.Protocol == ir.ProtoHysteria2) {
		// Non-hopping targets need a concrete endpoint for a range-only source.
		first, _, _ := strings.Cut(n.Ports, ",")
		first, _, _ = strings.Cut(first, "-")
		n.Port, _ = strconv.Atoi(strings.TrimSpace(first))
	}
	if n.Protocol == ir.ProtoWireGuard && len(n.Peers) == 0 {
		if n.Server == "" {
			return n, invalidMihomoField("server")
		}
		if n.Port == 0 {
			return n, invalidMihomoField("port")
		}
	}
	return n, n.CheckFieldLimits()
}

// A null YAML key supplies no entries. Inside an explicit list, keep null
// and other invalid items as empty strings so omissions are reported.
func mihomoResolverEntries(value any) []string {
	switch v := value.(type) {
	case nil:
		return nil
	case []any:
		entries := make([]string, len(v))
		for i, item := range v {
			entries[i], _ = item.(string)
		}
		return entries
	case []string:
		return v
	case string:
		// Policy scalars are one resolver, even when a DoH query contains commas.
		return []string{v}
	default:
		return []string{""}
	}
}

// Both DNS-local and top-level hosts may supply several answers per name.
// The top-level value takes precedence, including at the budget boundary.
func addMihomoHosts(ctx context.Context, dns *ir.SemanticDNS, hosts map[string]any) error {
	if len(hosts) == 0 {
		return nil
	}
	if len(hosts) > ir.MaxDNSHostEntries {
		return ir.ErrTooManyDNSHosts
	}
	if dns.Hosts == nil {
		dns.Hosts = make(map[string]string, len(hosts))
	}
	entries, size := ir.DNSHostCost(dns.Hosts)
	for name, v := range hosts {
		if err := ctx.Err(); err != nil {
			return err
		}
		var values []string
		nextEntries, nextSize := entries, size
		if old, present := dns.Hosts[name]; present {
			nextEntries -= 1 + strings.Count(old, ",")
			nextSize -= len(name) + len(old)
		}
		nextSize += len(name)
		for item := range strList(v) {
			nextEntries += 1 + strings.Count(item, ",")
			nextSize += len(item)
			if len(values) > 0 {
				nextSize++
			}
			if nextEntries > ir.MaxDNSHostEntries || nextSize > ir.MaxDNSHostBytes {
				return ir.ErrTooManyDNSHosts
			}
			values = append(values, item)
		}
		if len(values) > 0 {
			dns.Hosts[name] = strings.Join(values, ",")
			entries, size = nextEntries, nextSize
		}
	}
	return nil
}

func parseMihomoDNS(ctx context.Context, d map[string]any, nodes []ir.ProxyNode, doc map[string]any, directs ...map[string]any) (ir.SemanticDNS, error) {
	groups, _ := doc["proxy-groups"].([]any)
	out := ir.SemanticDNS{HasSourceDNS: true}
	out.SourceNodeCounts = make(map[string]int, len(nodes))
	for _, node := range nodes {
		out.SourceNodeCounts[node.Name]++
	}
	// Include concrete controls before parsing the fragment, so even a
	// DNS-only reference has an unambiguous source identity.
	directTags := make(map[string]bool, len(directs))
	for _, m := range directs {
		name := mihomoReference(m["name"])
		out.SourceNodeCounts[name]++
		directTags[name] = true
	}
	out.SourceGroupNames = make(map[string]bool, len(groups))
	for _, group := range groups {
		if name := scalarText(asMap(group)["name"]); name != "" {
			out.SourceGroupNames[name] = true
		}
	}
	if entries, ok := d["fake-ip-filter"].([]any); ok && len(entries) > ir.MaxDNSFakeIPFilters {
		return ir.SemanticDNS{}, ir.ErrTooManyDNSFilters
	}
	// Hosts are extracted into the separately bounded structured hosts map.
	rawBudget := make(map[string]any, len(d))
	for k, v := range d {
		if k != "hosts" {
			rawBudget[k] = v
		}
	}
	if err := ir.CheckRawMihomoDNS(rawBudget); err != nil {
		return ir.SemanticDNS{}, err
	}
	rawHosts := d["hosts"]
	if rawHosts != nil {
		if h, ok := rawHosts.(map[string]any); ok {
			if err := addMihomoHosts(ctx, &out, h); err != nil {
				return ir.SemanticDNS{}, err
			}
		} else {
			return ir.SemanticDNS{}, ir.ErrRawMihomoDNSLimit
		}
	}
	if err := out.CheckLimits(); err != nil {
		return ir.SemanticDNS{}, err
	}
	d = cloneAnyMap(rawBudget)
	out.IPv6, out.IPv6Set = flexibleBool(d["ipv6"])
	out.EnhancedMode = scalarText(d["enhanced-mode"])
	out.FakeIPRange6 = scalarText(d["fake-ip-range6"])
	out.FakeIPFilterMode = scalarText(d["fake-ip-filter-mode"])
	out.FakeIPRange = scalarText(d["fake-ip-range"])
	// Native DNS renders the original list. Retain empty entries and
	// whitespace so validation sees precisely what the client will read.
	if entries, ok := d["fake-ip-filter"].([]any); ok {
		for _, entry := range entries {
			out.FakeIPFilter = append(out.FakeIPFilter, scalarText(entry))
		}
	} else {
		for item := range strList(d["fake-ip-filter"]) {
			if len(out.FakeIPFilter) >= ir.MaxDNSFakeIPFilters {
				return ir.SemanticDNS{}, ir.ErrTooManyDNSFilters
			}
			out.FakeIPFilter = append(out.FakeIPFilter, item)
		}
	}
	if v, ok := flexibleBool(d["respect-rules"]); ok {
		out.RespectRules = v
	}
	if v, ok := flexibleBool(d["follow-rule"]); ok && v {
		out.RespectRules = true
	}
	direct := make(map[ir.DNSServer]struct{})
	nativeDirect := make(map[ir.DNSServer]struct{})
	remote := make(map[ir.DNSServer]struct{})
	bootstrap := make(map[ir.DNSServer]struct{})
	proxy := make(map[ir.DNSServer]struct{})
	remaining := maxDNSServers
	// Keep the native map and the cross-client resolver pools in sync when
	// an entry cannot be parsed. Leave valid scalar/list representations intact.
	parseList := func(mapping map[string]any, key string, bootstrapOnly bool) ([]ir.DNSServer, bool, error) {
		entries := mihomoResolverEntries(mapping[key])
		var servers []ir.DNSServer
		normalized := false
		for _, raw := range entries {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			remaining--
			if remaining < 0 {
				return nil, false, errTooManyDNSServers
			}
			if scheme, _, ok := strings.Cut(raw, "://"); ok && strings.EqualFold(scheme, "rcode") {
				// Mihomo checks u.Host exactly. Its rcode client never dials a
				// proxy, so a fragment must not participate in detour rebinding.
				u, err := url.Parse(raw)
				if err != nil || bootstrapOnly {
					continue
				}
				switch u.Host {
				case "success", "format_error", "server_failure", "name_error", "not_implemented", "refused":
					value := "rcode://" + u.Host
					normalized = normalized || value != raw
					out.NativeRCode = true
					servers = append(servers, ir.DNSServer{Type: "rcode", Host: u.Host, Raw: value})
				}
				continue
			}
			if srv, ok := parseDNSServerString(raw, &out, directTags); ok {
				if tag := srv.DetourTag; directTags[tag] {
					bindDNSControl(&out, tag, out.SourceNodeCounts[tag], false)
					control := out.DNSDialers[tag]
					control.Standalone = true
					out.DNSDialers[tag] = control
				}
				// Record options before canonicalDNSKey discards the raw address.
				out.HasMihomoOptions = out.HasMihomoOptions || srv.HasNonDirectFragment()
				normalized = normalized || srv.Raw != raw
				servers = append(servers, srv)
			}
		}
		dropped := len(servers) != len(entries)
		out.DroppedResolvers = out.DroppedResolvers || dropped
		if _, scalar := mapping[key].(string); normalized && !dropped && scalar && len(servers) == 1 {
			mapping[key] = servers[0].Raw
		} else if dropped || normalized {
			valid := make([]string, len(servers))
			for i, server := range servers {
				valid[i] = server.Raw
			}
			mapping[key] = valid
		}
		return servers, dropped, nil
	}
	for _, key := range []string{"default-nameserver", "nameserver", "fallback", "proxy-server-nameserver", "direct-nameserver"} {
		// Unlike policy values, every top-level resolver pool is a sequence.
		var size int
		switch entries := d[key].(type) {
		case nil:
			delete(d, key)
			continue
		case []any:
			size = len(entries)
		case []string:
			size = len(entries)
		default:
			out.DroppedResolvers = true
			if key == "nameserver" {
				out.LostNameservers = true
			}
			delete(d, key)
			continue
		}
		if key == "nameserver" && size == 0 {
			out.EmptyNameserver = true
			delete(d, key)
			continue
		}
		servers, dropped, err := parseList(d, key, key == "default-nameserver")
		if err != nil {
			return ir.SemanticDNS{}, err
		}
		if dropped && len(servers) == 0 {
			delete(d, key)
			if key == "nameserver" {
				// A fallback pool must not silently take over primary queries.
				out.LostNameservers = true
			}
		}
		switch key {
		case "nameserver":
			out.Nameservers = servers
		case "fallback":
			out.Fallback = servers
		}
		for _, srv := range servers {
			switch key {
			case "direct-nameserver":
				out.NativeDirectServers = appendUniqueDNSServer(out.NativeDirectServers, nativeDirect, srv)
			case "proxy-server-nameserver":
				out.ProxyServers = appendUniqueDNSServer(out.ProxyServers, proxy, srv)
			case "default-nameserver":
				out.BootstrapServers = appendUniqueDNSServer(out.BootstrapServers, bootstrap, srv)
			default:
				if classifyDNSServer(srv, key == "fallback") {
					out.RemoteServers = appendUniqueDNSServer(out.RemoteServers, remote, srv)
				} else {
					out.DirectServers = appendUniqueDNSServer(out.DirectServers, direct, srv)
				}
			}
		}
	}
	policyRoom := ir.MaxDNSPolicies
	for _, key := range []string{"nameserver-policy", "proxy-server-nameserver-policy"} {
		pol := asMap(d[key])
		if pol == nil {
			if d[key] != nil {
				out.DroppedResolvers = true
			}
			delete(d, key)
			continue
		}
		if len(pol) > ir.MaxDNSPolicies {
			return ir.SemanticDNS{}, ir.ErrTooManyDNSPolicies
		}
		var policies []ir.DNSPolicyRule
		for _, k := range slices.Sorted(maps.Keys(pol)) {
			if pol[k] == nil {
				delete(pol, k)
				continue
			}
			parsed, _, err := parseList(pol, k, false)
			if err != nil {
				return ir.SemanticDNS{}, err
			}
			var servers []ir.DNSServer
			seen := make(map[ir.DNSServer]struct{})
			for _, srv := range parsed {
				servers = appendUniqueDNSServer(servers, seen, srv)
			}
			patterns, invalid, err := parseMihomoPolicyPatterns(k, policyRoom)
			if err != nil {
				return ir.SemanticDNS{}, err
			}
			policyRoom -= len(patterns) + invalid
			out.InvalidPolicyNames += invalid
			for _, mp := range patterns {
				policies = append(policies, ir.DNSPolicyRule{MatchType: mp[0], Pattern: mp[1], Servers: servers})
			}
		}
		// asMap may have normalized non-string YAML keys into a new map.
		if len(pol) == 0 {
			delete(d, key)
		} else {
			d[key] = pol
		}
		priority := map[string]int{"domain": 0, "domain_suffix": 1, "domain_keyword": 2, "geosite": 3, "rule_set": 4}
		slices.SortStableFunc(policies, func(a, b ir.DNSPolicyRule) int {
			return cmp.Or(cmp.Compare(priority[a.MatchType], priority[b.MatchType]),
				cmp.Compare(len(b.Pattern), len(a.Pattern)), cmp.Compare(a.Pattern, b.Pattern))
		})
		if key == "nameserver-policy" {
			out.Policies = policies
		} else {
			out.ProxyPolicies = policies
		}
	}
	if h := asMap(d["hosts"]); h != nil {
		if err := addMihomoHosts(ctx, &out, h); err != nil {
			return ir.SemanticDNS{}, err
		}
		// The renderer writes the merged mappings at the top level.
		delete(d, "hosts")
	}
	out.RawMihomoDNS = d
	if err := out.CheckLimits(); err != nil {
		return ir.SemanticDNS{}, err
	}
	// Only claim a source DNS topology if it actually carries information.
	if !hasDNSResolvers(out) && !out.DroppedResolvers {
		out.NativeDirectOnly = len(out.NativeDirectServers) > 0
		if !out.NativeDirectOnly && !out.RespectRules {
			out.DefaultsOnly = len(d) > 0 || out.EmptyNameserver
			out.HasSourceDNS = len(out.Hosts) > 0 || out.DefaultsOnly
		}
	}
	out.RawMihomoDNS = d
	retainMihomoDNSGroups(&out, groups, directTags, len(asMap(doc["proxy-providers"])) != 0)
	return out, nil
}

func retainMihomoDNSGroups(dns *ir.SemanticDNS, rawGroups []any, directTags map[string]bool, providers bool) {
	if len(dns.RawMihomoDNS) > 0 {
		counts := dns.SourceNodeCounts
		referenced := make(map[string]bool)
		mark := func(servers []ir.DNSServer) {
			for i := range servers {
				srv := &servers[i]
				tag := srv.DetourTag
				if tag == "" {
					continue
				}
				srv.DetourGroup = dns.SourceGroupNames[tag] && counts[tag] == 0
				if srv.DetourGroup {
					referenced[tag] = true
				}
				srv.DetourNode = counts[tag] == 1 && !dns.SourceGroupNames[tag]
				if counts[tag] == 0 && !srv.DetourGroup {
					srv.UnresolvedTag = tag
					if strings.EqualFold(tag, ir.DNSProxyTag) {
						srv.DetourTag = ir.DNSProxyTag
						dns.ProxySelector = ir.DNSProxyTag
					}
				}
			}
		}
		mark(dns.Nameservers)
		mark(dns.Fallback)
		mark(dns.DirectServers)
		mark(dns.NativeDirectServers)
		mark(dns.RemoteServers)
		mark(dns.BootstrapServers)
		mark(dns.ProxyServers)
		for _, policy := range dns.ProxyPolicies {
			mark(policy.Servers)
		}
		for _, policy := range dns.Policies {
			mark(policy.Servers)
		}
		if len(referenced) > 0 {
			groups := mihomoSourceGroups(rawGroups)
			for i := range groups {
				raw := asMap(rawGroups[i])
				group := &groups[i]
				if !parseDialerOptions(raw, group) {
					group.CustomSelection = true
				}
				if group.UseProvider {
					// A provider cannot be fetched or replaced with an unrelated
					// output provider. A static proxy list can be expanded locally.
					all, _ := mihomoBool(raw["include-all"])
					allProviders, _ := mihomoBool(raw["include-all-providers"])
					if hasStrList(raw["use"]) || providers && (all || allProviders) {
						group.CustomSelection = true
					}
					group.UseProvider = false
				}
			}
			retainDNSGroups(dns, groups, referenced, directTags, counts)
		}
	}
}
