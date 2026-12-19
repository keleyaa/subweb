package renderer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"iter"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Also provide Asia/Shanghai in minimal runtime images.
	"unicode"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func b2s(b bool) string { return strconv.FormatBool(b) }

func qstr(s string) string {
	return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(s) + "\""
}

func quoteSurgeField(s string) string {
	if ir.InvalidTextToken(s) || strings.Contains(s, "\\") || strings.TrimSpace(s) != s {
		return qstr(s)
	}
	return s
}

func quoteSurgePositionalField(s string) string {
	if strings.Contains(s, "=") {
		return qstr(s)
	}
	return quoteSurgeField(s)
}

func cleanName(s string) string {
	s = strings.ReplaceAll(s, "//", " ")
	return strings.Map(func(r rune) rune {
		switch r {
		case '=':
			return '-'
		case ',', '#', ';', '[', ']', '"', '\\':
			return ' '
		}
		if ir.InvalidTextRune(r) {
			return ' '
		}
		return r
	}, s)
}

func validateTextFields(plan ir.CompiledPlan, opts ir.ConversionOptions) error {
	for _, n := range plan.Nodes {
		if reason := ir.TextNodeFieldIncompatibility(plan.Target, n); reason != "" {
			return fmt.Errorf("%w: %s in proxy %q", ErrTextField, reason, n.Name)
		}
	}
	if opts.NodeListOnly {
		return nil
	}
	for _, g := range plan.Groups {
		if ir.InvalidRawTextField(g.URL) {
			return fmt.Errorf("%w: invalid health-check URL in group %q", ErrTextField, g.Name)
		}
	}
	if plan.ProviderMode && plan.Target == ir.TargetSurge6 && len(plan.ProviderURLs) > 0 && ir.InvalidRawTextField(plan.ProviderURLs[0]) {
		return fmt.Errorf("%w: invalid provider URL", ErrTextField)
	}
	for _, r := range plan.Rules {
		var invalidPayload bool
		if strings.EqualFold(r.Type, "URL-REGEX") {
			invalidPayload = strings.ContainsFunc(r.Payload, ir.InvalidTextRune)
		} else {
			invalidPayload = ir.InvalidTextToken(r.Payload)
		}
		if ir.InvalidTextToken(r.Type) || invalidPayload {
			return fmt.Errorf("%w: invalid rule field", ErrRuleIncompatible)
		}
	}
	for _, rs := range plan.RemoteRuleSets {
		if ir.InvalidRawTextField(rs.SurgeURL) {
			return fmt.Errorf("%w: invalid remote rule URL", ErrRuleIncompatible)
		}
	}
	if opts.Preserve && plan.DNSPreserved {
		for _, s := range TextSourceDNS(plan.DNS, plan.Target) {
			if ir.InvalidRawTextField(s) {
				return fmt.Errorf("%w: invalid encrypted DNS address", ErrTextField)
			}
		}
	}
	return nil
}

// Text formats use commas and equals signs as delimiters. Renaming must be
// done once for the whole plan: sanitizing independently can merge distinct
// policies and silently route a rule to the wrong proxy.
func normalizeTextNames(plan ir.CompiledPlan) ir.CompiledPlan {
	result, _ := normalizeTextNamesContext(context.Background(), plan)
	return result
}
func normalizeTextNamesContext(ctx context.Context, plan ir.CompiledPlan) (ir.CompiledPlan, error) {
	if err := ctx.Err(); err != nil {
		return ir.CompiledPlan{}, err
	}
	plan.Nodes = append([]ir.ProxyNode(nil), plan.Nodes...)
	plan.Groups = append([]ir.ProxyGroup(nil), plan.Groups...)
	plan.Rules = append([]ir.Rule(nil), plan.Rules...)
	used := make(map[string]bool, len(plan.Nodes)+len(plan.Groups)+1)
	used["REJECT-IMG"] = plan.Target == ir.TargetLoon
	groups := make(map[string]string, len(plan.Groups))
	nodes := make(map[string]string, len(plan.Nodes))
	nextIdx := make(map[string]int)
	canonical := make(map[string]string)
	allocate := func(original string) string {
		// Removing suffix delimiters first avoids retaining a new copy of a
		// long unchanged base for every collision.
		original = strings.TrimRightFunc(original, func(r rune) bool {
			return unicode.IsSpace(r) || ir.InvalidTextRune(r) || strings.ContainsRune(",#;[]\"\\", r)
		})
		base := strings.TrimSpace(cleanName(original))
		if base == "" {
			base = "Proxy"
		}
		key, ok := canonical[base]
		if !ok {
			key = strings.ToUpper(base)
			canonical[base] = key
		}
		candidate, candidateKey := base, key
		i := max(2, nextIdx[key])
		if ir.ReservedPolicyName(key) || used[candidateKey] {
			for {
				suffix := " " + strconv.Itoa(i)
				i++
				candidateKey = key + suffix
				if !used[candidateKey] {
					candidate = base + suffix
					break
				}
			}
		}
		nextIdx[key] = i
		used[candidateKey] = true
		return candidate
	}
	for i, group := range plan.Groups {
		if err := ctx.Err(); err != nil {
			return ir.CompiledPlan{}, err
		}
		name := allocate(group.Name)
		groups[group.Name] = name
		plan.Groups[i].Name = name
	}
	for i, node := range plan.Nodes {
		if err := ctx.Err(); err != nil {
			return ir.CompiledPlan{}, err
		}
		name := allocate(node.Name)
		nodes[node.Name] = name
		plan.Nodes[i].Name = name
	}
	lookup := func(name string) string {
		switch name {
		case "DIRECT", "REJECT", "REJECT-DROP", "REJECT-TINYGIF", "BLOCK":
			return name
		}
		if group, ok := groups[name]; ok {
			return group
		}
		if node, ok := nodes[name]; ok {
			return node
		}
		if isDirectTarget(name) || isRejectTarget(name) {
			return strings.ToUpper(strings.TrimSpace(name))
		}
		return cleanName(name)
	}
	for i := range plan.Groups {
		if err := ctx.Err(); err != nil {
			return ir.CompiledPlan{}, err
		}
		plan.Groups[i].Proxies = append([]string(nil), plan.Groups[i].Proxies...)
		for j, member := range plan.Groups[i].Proxies {
			if err := ctx.Err(); err != nil {
				return ir.CompiledPlan{}, err
			}
			plan.Groups[i].Proxies[j] = lookup(member)
		}
	}
	for i := range plan.Rules {
		if err := ctx.Err(); err != nil {
			return ir.CompiledPlan{}, err
		}
		plan.Rules[i].Target = lookup(plan.Rules[i].Target)
	}
	plan.PrimaryGroup = lookup(plan.PrimaryGroup)
	return plan, ctx.Err()
}

func policyTarget(name string, target ir.Target) string {
	if !isRejectTarget(name) {
		return cleanName(name)
	}
	policy := strings.ToUpper(strings.TrimSpace(name))
	switch target {
	case ir.TargetSurge6, ir.TargetSurge4:
		if policy == "REJECT-DROP" || policy == "REJECT-TINYGIF" {
			return policy
		}
	case ir.TargetSurfboard:
		if policy == "REJECT-TINYGIF" {
			return policy // Accepted syntax, implemented as REJECT. Warn below.
		}
	case ir.TargetLoon:
		switch policy {
		case "REJECT-DROP":
			return policy
		case "REJECT-TINYGIF":
			return "REJECT-IMG"
		}
	case ir.TargetQuanX:
		return "reject"
	}
	return "REJECT"
}

// RejectPolicyError contains only a position and a built-in policy name.
// Never include a rule payload, group name or URL in the API error.
type RejectPolicyError struct {
	index  int
	policy string
}

func (e RejectPolicyError) Error() string {
	if e.index > 0 {
		return fmt.Sprintf("目标客户端无法保留第 %d 条规则的 %s 拒绝策略", e.index, e.policy)
	}
	return "目标客户端无法保留策略组中的 " + e.policy + " 拒绝策略"
}

func (e RejectPolicyError) Unwrap() error { return ErrRuleIncompatible }

// Report the rule index and type without copying private rule URLs or payloads.
func checkTextPolicies(plan ir.CompiledPlan, meta *ir.SourceMeta, strict bool) error {
	check := func(name, kind string, index int) error {
		if name != "REJECT-DROP" && name != "REJECT-TINYGIF" {
			return nil
		}
		mapped := policyTarget(name, plan.Target)
		if plan.Target == ir.TargetSurfboard && name == "REJECT-TINYGIF" {
			mapped = "REJECT"
		}
		if mapped == name {
			return nil
		}
		if strict && mapped != "REJECT-IMG" {
			return RejectPolicyError{index: index, policy: name}
		}
		where := "策略组 " + kind
		if index > 0 {
			where = fmt.Sprintf("第 %d 条 %s 规则", index, kind)
		}
		meta.AddEngineWarning(fmt.Sprintf("%s 的 %s 在 %s 中按 %s 处理", where, name, plan.Target, mapped))
		return nil
	}
	for i, r := range plan.Rules {
		if err := check(r.Target, r.Type, i+1); err != nil {
			return err
		}
	}
	for _, g := range plan.Groups {
		for _, p := range g.Proxies {
			if err := check(p, g.Name, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateTextCertificatePins(nodes []ir.ProxyNode, target ir.Target) error {
	for _, n := range nodes {
		if reason := ir.CertificatePinIncompatibility(target, n); reason != "" {
			return fmt.Errorf("%w: %s", ErrNodeIncompatible, reason)
		}
	}
	return nil
}

// TextDropsECS identifies text targets that omit per-resolver client subnets.
func TextDropsECS(target ir.Target) bool {
	return ir.IsTextTarget(target)
}

func textDropsDNSDetour(s ir.DNSServer) bool {
	if s.Detour == "proxy" || (s.DetourTag != "" && s.Detour != "direct") || s.UnresolvedTag != "" {
		return true
	}
	_, fragment, found := strings.Cut(s.Raw, "#")
	if !found {
		return false
	}
	decoded, err := url.PathUnescape(fragment)
	if err != nil {
		return true
	}
	for part := range strings.SplitSeq(decoded, "&") {
		part = strings.TrimSpace(part)
		if part == "" || strings.EqualFold(part, "DIRECT") {
			continue
		}
		key, _, option := strings.Cut(part, "=")
		// HTTP/3 and ECS have their own client-specific loss reporting.
		if !option || !(strings.EqualFold(strings.TrimSpace(key), "h3") || key == "ecs" || key == "ecs-override") {
			return true
		}
	}
	return false
}

// DoH3Change counts resolvers using a global HTTP/3 preference or omitted
// from the output, without exposing their addresses in diagnostics.
type DoH3Change struct {
	Preferred    int
	Omitted      int
	OtherOmitted int
	OverridesUDP bool
}

func (c DoH3Change) Approximated() bool {
	return c.Preferred > 0 || c.Omitted > 0
}

func QuanXDoH3Change(plan ir.CompiledPlan, opts ir.ConversionOptions) DoH3Change {
	if effectiveTarget(plan, opts) != ir.TargetQuanX || !opts.Preserve || opts.NodeListOnly || !plan.DNSPreserved {
		return DoH3Change{}
	}
	return quanXDoH3(plan.DNS)
}

func textDNSPools(dns ir.SemanticDNS) (remote, direct []ir.DNSServer) {
	// A sing-box final resolver is the only global default. Other servers
	// may be scoped to individual DNS rules.
	if dns.FinalServer == nil {
		return dns.RemoteServers, dns.DirectServers
	}
	final := []ir.DNSServer{*dns.FinalServer}
	if dns.FinalServer.Detour == "proxy" {
		return final, nil
	}
	return nil, final
}

func quanXDoH3(dns ir.SemanticDNS) DoH3Change {
	var change DoH3Change
	// Bootstrap and direct-only servers cannot become global DoH endpoints.
	for _, pool := range [][]ir.DNSServer{dns.BootstrapServers, dns.NativeDirectServers} {
		for _, server := range pool {
			if normalizeDNSServer(server).Type == "h3" {
				change.Omitted++
			}
		}
	}
	remote, direct := textDNSPools(dns)
	var h3 int
	var hasDoH, hasUDP bool
	for _, pool := range []struct {
		servers []ir.DNSServer
		direct  bool
	}{{remote, false}, {direct, true}} {
		for _, server := range pool.servers {
			n := normalizeDNSServer(server)
			switch {
			case n.Type == "h3":
				h3++
			case n.Type == "https" && !hasDoH:
				hasDoH = true
			case n.Type == "udp" && pool.direct && n.IsIP:
				hasUDP = true
			default:
				change.OtherOmitted++
			}
		}
	}
	// prefer-doh3 affects every DoH URL and DoH overrides UDP. Keep the
	// existing first DoH URL or direct UDP pool when either is available.
	if hasDoH || hasUDP {
		change.Omitted += h3
		change.OverridesUDP = hasDoH && hasUDP
	} else {
		change.Preferred = h3
	}
	return change
}

// TextSourceDNS lists the source resolvers representable in a text profile.
func TextSourceDNS(dns ir.SemanticDNS, target ir.Target) []string {
	preferH3 := target == ir.TargetQuanX && quanXDoH3(dns).Preferred > 0
	return textEncryptedDNS(dns, target, preferH3)
}

func textEncryptedDNS(dns ir.SemanticDNS, target ir.Target, preferH3 bool) []string {
	remote, direct := textDNSPools(dns)
	var servers []string
	for _, group := range [][]ir.DNSServer{remote, direct} {
		for _, server := range group {
			n := normalizeDNSServer(server)
			switch target {
			case ir.TargetSurge6:
				switch n.Type {
				case "https", "h3", "quic", "tls":
				default:
					continue
				}
			case ir.TargetLoon:
				if n.Type != "https" && n.Type != "quic" && n.Type != "h3" {
					continue
				}
				if n.Type == "quic" {
					servers = append(servers, "quic://"+formatHostPortForURL(n.Host, n.Port))
					continue
				}
			case ir.TargetQuanX:
				if n.Type == "https" {
					return []string{formatCleanDNSURI(n)}
				}
				if n.Type != "h3" || !preferH3 {
					continue
				}
				n.Type = "https"
			default:
				return nil
			}
			servers = append(servers, formatCleanDNSURI(n))
		}
	}
	return servers
}

// TextResolverLoss describes unsupported protocols without exposing resolver addresses.
type TextResolverLoss struct {
	Count    int
	Reasons  []string
	Replaced bool
}

func textDNSOmission(n ir.DNSServer, target ir.Target, remote bool) string {
	switch {
	case n.Type == "local":
		return "无法保留系统 DNS"
	case target == ir.TargetSurge4 || target == ir.TargetSurfboard:
		return "目标格式无法保留源解析器"
	case remote && (n.Type == "udp" || n.Type == "tcp"):
		return "无法保留远程 " + strings.ToUpper(n.Type) + " 解析器的作用范围"
	case n.Type == "udp" && !n.IsIP:
		return "UDP 需要 IP 地址"
	case n.Type == "tcp" && target != ir.TargetSurge6:
		return "不支持 TCP DNS"
	case n.Type == "tls" && target != ir.TargetSurge6:
		return "不支持 DoT"
	case n.Type == "quic" && target == ir.TargetQuanX:
		return "不支持 DoQ"
	}
	return ""
}

func TextDNSLoss(plan ir.CompiledPlan, opts ir.ConversionOptions) TextResolverLoss {
	var loss TextResolverLoss
	target := effectiveTarget(plan, opts)
	if !opts.Preserve || opts.NodeListOnly || !plan.DNSPreserved {
		return loss
	}
	switch target {
	case ir.TargetSurge6, ir.TargetSurge4, ir.TargetSurfboard, ir.TargetLoon, ir.TargetQuanX:
	default:
		return loss
	}
	seenDoH := false
	checkPool := func(servers []ir.DNSServer, remote bool) {
		for _, server := range servers {
			n := normalizeDNSServer(server)
			reason := textDNSOmission(n, target, remote)
			if target == ir.TargetQuanX && n.Type == "https" {
				if seenDoH {
					reason = "仅保留首个普通 DoH 解析器"
				}
				seenDoH = true
			}
			if reason == "" {
				continue
			}
			loss.Count++
			if !slices.Contains(loss.Reasons, reason) {
				loss.Reasons = append(loss.Reasons, reason)
			}
		}
	}
	remote, direct := textDNSPools(plan.DNS)
	checkPool(remote, true)
	checkPool(direct, false)
	if loss.Count > 0 {
		plain, _ := TextPlainSourceDNS(plan.DNS, target)
		loss.Replaced = len(plain) == 0 && len(TextSourceDNS(plan.DNS, target)) == 0
	}
	return loss
}

// TextPlainSourceDNS formats the source's direct plain DNS servers.
func TextPlainSourceDNS(dns ir.SemanticDNS, target ir.Target) ([]string, error) {
	switch target {
	case ir.TargetSurge6, ir.TargetLoon, ir.TargetQuanX:
	default:
		return nil, nil
	}
	var servers []string
	_, direct := textDNSPools(dns)
	for _, server := range direct {
		n := normalizeDNSServer(server)
		if n.Type != "udp" && n.Type != "tcp" {
			continue
		}
		address := formatCleanDNSURI(n)
		if n.Host == "" || n.Port > 65535 || ir.InvalidRawTextField(address) {
			return nil, fmt.Errorf("%w: invalid plain DNS address", ErrDNSIncompatible)
		}
		if textDNSOmission(n, target, false) == "" {
			servers = append(servers, address)
		}
	}
	return servers, nil
}

func textBootstrapDNS(plan ir.CompiledPlan, opts ir.ConversionOptions) ([]string, error) {
	if opts.Preserve && plan.DNSPreserved {
		servers, err := TextPlainSourceDNS(plan.DNS, plan.Target)
		if err != nil || len(servers) > 0 {
			return servers, err
		}
	}
	if plan.Target == ir.TargetQuanX {
		return defaultBootstrapDNSIPs[:1], nil
	}
	return defaultBootstrapDNSIPs, nil
}

// ---------- Surge / Surge4 / Surfboard ----------

// SurgeUDPOption returns whether the target takes an explicit udp-relay
// option, and a diagnostic when an explicit request cannot be honored.
func SurgeUDPOption(n ir.ProxyNode, target ir.Target) (write bool, warning string) {
	if target != ir.TargetSurge6 && target != ir.TargetSurge4 && target != ir.TargetSurfboard {
		return false, ""
	}
	// Preserve existing Shadowsocks output and leave other client defaults
	// alone when neither the source nor the user specified UDP.
	if n.Protocol == ir.ProtoSS {
		return true, ""
	}
	if !n.UDPSet && !n.MihomoUDPDefault {
		return false, ""
	}
	switch n.Protocol {
	case ir.ProtoSOCKS5:
		return true, ""
	case ir.ProtoHTTP:
		if n.UDP {
			return false, "HTTP 和 HTTPS 代理不支持 UDP 转发，已忽略开启请求"
		}
	case ir.ProtoVMess, ir.ProtoTrojan, ir.ProtoHysteria2:
		if target == ir.TargetSurfboard {
			return true, ""
		}
		fallthrough
	case ir.ProtoSnell, ir.ProtoTUIC, ir.ProtoAnyTLS:
		if n.Protocol == ir.ProtoSnell && n.SurgeSnellVersion() < 3 && !n.UDP {
			return false, ""
		}
		if target == ir.TargetSurfboard && n.Protocol == ir.ProtoSnell {
			return n.SnellVersion == 0 || n.SnellVersion >= 3, ""
		}
		if !n.UDP {
			return false, "Surge 的 " + string(n.Protocol) + " 节点无法通过 udp-relay 关闭 UDP 转发"
		}
	}
	return false, ""
}

func surgeProxyLine(n ir.ProxyNode, target ir.Target) (string, bool) {
	var ech string
	if target == ir.TargetSurge6 {
		var valid bool
		ech, valid = n.SurgeECH()
		if !valid {
			return "", false
		}
	}
	name := cleanName(n.Name)
	host := stripIPv6Brackets(n.Server)
	var parts []string
	tlsExtras := func() {
		if pin := n.INICertificatePin(target); pin != "" {
			parts = append(parts, pin)
		}
		if n.TLS.SNI != "" {
			parts = append(parts, "sni="+n.TLS.SNI)
		}
		if n.TLS.SkipCertVerify {
			parts = append(parts, "skip-cert-verify=true")
		}
		if protocols := n.SurgeALPN(target); len(protocols) > 0 {
			value := protocols[0]
			if len(protocols) > 1 {
				value = quoteSurgeField(strings.Join(protocols, ","))
			}
			parts = append(parts, "alpn="+value)
		}
		if ech != "" {
			parts = append(parts, "ech-config="+quoteSurgeField(ech))
		}
	}
	wsExtras := func() {
		if n.Transport.Network == "ws" {
			parts = append(parts, "ws=true")
			if n.Transport.Path != "" {
				parts = append(parts, "ws-path="+n.Transport.Path)
			}
			if n.Transport.Host != "" {
				parts = append(parts, "ws-headers=Host:"+n.Transport.Host)
			}
		}
		if n.TLS.Enabled {
			parts = append(parts, "tls=true")
		}
	}
	switch n.Protocol {
	case ir.ProtoSS:
		parts = []string{"ss", host, strconv.Itoa(n.Port), "encrypt-method=" + n.Cipher, "password=" + quoteSurgeField(n.Password)}
		if n.Plugin == "obfs" {
			parts = append(parts, "obfs="+asString(n.PluginOpts["mode"]))
			if h := n.ObfsHost(); h != "" {
				parts = append(parts, "obfs-host="+h)
			}
		}
	case ir.ProtoVMess:
		parts = []string{"vmess", host, strconv.Itoa(n.Port), "username=" + n.UUID, "vmess-aead=" + b2s(n.AlterID == 0)}
		switch method := n.VMessSecurity(); method {
		case "auto", "aes-128-gcm", "none":
			parts = append(parts, "encrypt-method="+method)
		case "zero":
			parts = append(parts, "encrypt-method=none")
		case "chacha20-poly1305":
			parts = append(parts, "encrypt-method=chacha20-ietf-poly1305")
		default:
			return "", false
		}
		wsExtras()
		if n.TLS.Enabled {
			tlsExtras()
		}
	case ir.ProtoTrojan:
		parts = []string{"trojan", host, strconv.Itoa(n.Port), "password=" + quoteSurgeField(n.Password)}
		wsExtras()
		tlsExtras()
	case ir.ProtoHysteria2:
		parts = []string{"hysteria2", host, strconv.Itoa(n.Port), "password=" + quoteSurgeField(n.Password)}
		if n.Ports != "" {
			parts = append(parts, "port-hopping="+quoteSurgeField(strings.ReplaceAll(n.Ports, ",", ";")))
			if n.HopIntervalSeconds > 0 {
				parts = append(parts, "port-hopping-interval="+strconv.Itoa(n.HopIntervalSeconds))
			}
		}
		if n.DownMbps > 0 {
			parts = append(parts, "download-bandwidth="+strconv.Itoa(n.DownMbps))
		}
		tlsExtras()
	case ir.ProtoTUIC:
		parts = []string{"tuic-v5", host, strconv.Itoa(n.Port), "password=" + quoteSurgeField(n.Password), "uuid=" + n.UUID}
		tlsExtras()
	case ir.ProtoAnyTLS:
		parts = []string{"anytls", host, strconv.Itoa(n.Port), "password=" + quoteSurgeField(n.Password)}
		tlsExtras()
	case ir.ProtoSnell:
		parts = []string{"snell", host, strconv.Itoa(n.Port), "psk=" + quoteSurgeField(n.Password), "version=" + strconv.Itoa(n.SurgeSnellVersion())}
		if n.Plugin == "http" || n.Plugin == "tls" {
			parts = append(parts, "obfs="+n.Plugin)
			if h := n.ObfsHost(); h != "" {
				parts = append(parts, "obfs-host="+h)
			}
		}
	case ir.ProtoSOCKS5, ir.ProtoHTTP:
		kind := string(n.Protocol)
		if n.TLS.Enabled {
			switch n.Protocol {
			case ir.ProtoSOCKS5:
				kind = "socks5-tls"
			case ir.ProtoHTTP:
				kind = "https"
			}
		}
		parts = []string{kind, host, strconv.Itoa(n.Port)}
		if n.Username != "" || n.Password != "" {
			parts = append(parts, quoteSurgePositionalField(n.Username), quoteSurgePositionalField(n.Password))
		}
		if n.TLS.Enabled {
			tlsExtras()
		}
	default:
		return "", false
	}
	if write, _ := SurgeUDPOption(n, target); write {
		parts = append(parts, "udp-relay="+b2s(n.UDP))
	}
	if n.TFO || n.TFOSet {
		parts = append(parts, "tfo="+b2s(n.TFO))
	}
	return name + " = " + strings.Join(parts, ", "), true
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func writePolicies(w *renderWriter, plan ir.CompiledPlan, typeMap func(string) string, valid map[string]bool, extra func(g ir.ProxyGroup) []string) {
	for i, g := range plan.Groups {
		if w.check(0) != nil {
			return
		}
		if i > 0 {
			w.WriteByte('\n')
		}
		w.WriteString(cleanName(g.Name))
		w.WriteString(" = ")
		w.WriteString(typeMap(g.Type))
		members := 0
		for _, p := range g.Proxies {
			var name string
			if isRejectTarget(p) {
				name = policyTarget(p, plan.Target)
			} else if isDirectTarget(p) {
				name = "DIRECT"
			} else if valid[p] {
				name = cleanName(p)
			} else {
				continue
			}
			if w.check(0) != nil {
				return
			}
			w.WriteString(", ")
			w.WriteString(name)
			members++
		}
		if members == 0 && !(plan.ProviderMode && len(plan.ProviderURLs) > 0 && g.UseProvider) {
			w.WriteString(", REJECT")
		}
		if extra != nil {
			for _, field := range extra(g) {
				w.WriteString(", ")
				w.WriteString(field)
			}
		}
	}
}

func writeProxyLines(w *renderWriter, nodes []ir.ProxyNode, line func(ir.ProxyNode) (string, bool), accepted ...func(string)) {
	first := true
	for _, n := range nodes {
		if w.check(0) != nil {
			return
		}
		if text, ok := line(n); ok {
			if !first {
				w.WriteByte('\n')
			}
			first = false
			w.WriteString(text)
			if w.err != nil {
				return
			}
			for _, record := range accepted {
				record(n.Name)
			}
		}
	}
}

func validNames(plan ir.CompiledPlan, okFn func(ir.ProxyNode) bool) map[string]bool {
	v := map[string]bool{}
	for _, n := range plan.Nodes {
		if okFn(n) {
			v[n.Name] = true
		}
	}
	for _, g := range plan.Groups {
		v[g.Name] = true
	}
	return v
}

var privateLANIPv6CIDRs = []string{"fc00::/7", "fe80::/10", "::1/128"}
var privateLANIPv4CIDRs = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "100.64.0.0/10"}

func remoteSetsByTag(sets []ir.RemoteRuleSet) map[string][]ir.RemoteRuleSet {
	index := make(map[string][]ir.RemoteRuleSet, len(sets))
	for _, set := range sets {
		index[set.Tag] = append(index[set.Tag], set)
	}
	return index
}

func surgeRules(plan ir.CompiledPlan, ruleSetURL func(ir.RemoteRuleSet) string) iter.Seq[string] {
	sets := remoteSetsByTag(plan.RemoteRuleSets)
	return func(yield func(string) bool) {
		for _, r := range plan.Rules {
			tgt := policyTarget(r.Target, plan.Target)
			rt := strings.ToUpper(r.Type)
			switch rt {
			case "MATCH", "FINAL":
				if !yield("FINAL," + tgt) {
					return
				}
			case "RULE-SET":
				for _, rs := range sets[r.Payload] {
					if u := ruleSetURL(rs); u != "" && !yield("RULE-SET,"+u+","+tgt) {
						return
					}
				}
			case "GEOIP":
				p := strings.ToUpper(strings.TrimSpace(r.Payload))
				if p == "LAN" || p == "PRIVATE" {
					for _, cidr := range privateLANIPv4CIDRs {
						if !yield("IP-CIDR," + cidr + "," + tgt + ",no-resolve") {
							return
						}
					}
					for _, cidr := range privateLANIPv6CIDRs {
						if !yield("IP-CIDR6," + cidr + "," + tgt + ",no-resolve") {
							return
						}
					}
				} else {
					line := "GEOIP," + p + "," + tgt
					if r.NoResolve {
						line += ",no-resolve"
					}
					if !yield(line) {
						return
					}
				}
			default:
				if rt == "DST-PORT" {
					rt = "DEST-PORT"
				}
				line := rt + "," + r.Payload + "," + tgt
				if r.NoResolve && strings.HasPrefix(rt, "IP-CIDR") {
					line += ",no-resolve"
				}
				if !yield(line) {
					return
				}
			}
		}
	}
}

func renderSurgeFamily(plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	return renderSurgeFamilyContext(context.Background(), plan, opts)
}

func renderSurgeFamilyContext(ctx context.Context, plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	if err := validateTextCertificatePins(plan.Nodes, plan.Target); err != nil {
		return nil, err
	}
	target := plan.Target
	okNodes := map[string]bool{}
	sb := renderWriter{ctx: ctx}
	if !opts.NodeListOnly {
		sb.WriteString(header(plan, "Surge"))
	}
	if opts.NodeListOnly {
		writeProxyLines(&sb, plan.Nodes, func(n ir.ProxyNode) (string, bool) { return surgeProxyLine(n, target) })
		sb.WriteByte('\n')
		return sb.result()
	}
	sb.WriteString("[General]\nloglevel = notify\nipv6 = true\nskip-proxy = 127.0.0.1, 192.168.0.0/16, 10.0.0.0/8, 172.16.0.0/12, localhost, *.local\n")
	dns, err := textBootstrapDNS(plan, opts)
	if err != nil {
		return nil, err
	}
	dnsLine := "dns-server = " + strings.Join(dns, ", ")
	sb.WriteString(dnsLine + "\n")
	if opts.Preserve && plan.DNSPreserved {
		if enc := TextSourceDNS(plan.DNS, target); len(enc) > 0 {
			sb.WriteString("encrypted-dns-server = " + strings.Join(enc, ", ") + "\n")
		}
	}
	sb.WriteString("\n[Proxy]\nDIRECT = direct\n")
	writeProxyLines(&sb, plan.Nodes, func(n ir.ProxyNode) (string, bool) { return surgeProxyLine(n, target) }, func(name string) { okNodes[name] = true })
	sb.WriteString("\n\n[Proxy Group]\n")
	valid := map[string]bool{}
	for k := range okNodes {
		valid[k] = true
	}
	for _, g := range plan.Groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		valid[g.Name] = true
	}
	tm := func(t string) string {
		switch t {
		case "url-test":
			return "url-test"
		case "fallback":
			return "fallback"
		case "load-balance":
			return "load-balance"
		}
		return "select"
	}
	writePolicies(&sb, plan, tm, valid, func(g ir.ProxyGroup) []string {
		var extra []string
		if plan.ProviderMode && len(plan.ProviderURLs) > 0 && target == ir.TargetSurge6 && g.UseProvider {
			extra = append(extra, "policy-path="+plan.ProviderURLs[0])
		}
		if g.Type != "select" && g.Type != "" {
			interval := g.Interval
			if interval <= 0 {
				interval = 300
			}
			extra = append(extra, "url="+firstStr(g.URL, defaultHealthCheckURL), "interval="+strconv.Itoa(interval))
			if g.Type == "url-test" && g.Tolerance > 0 {
				extra = append(extra, "tolerance="+strconv.Itoa(g.Tolerance))
			}
		}
		return extra
	})
	sb.WriteString("\n\n[Rule]\n")
	for line := range surgeRules(plan, func(rs ir.RemoteRuleSet) string { return rs.SurgeURL }) {
		if sb.check(0) != nil {
			break
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	return sb.result()
}

func header(plan ir.CompiledPlan, client string) string {
	if client == "Surge" && plan.Meta.ProfileUpdateInterval != "" {
		if h, err := strconv.Atoi(plan.Meta.ProfileUpdateInterval); err == nil && h > 0 && h <= math.MaxInt/3600 {
			return "#!MANAGED-CONFIG interval=" + strconv.Itoa(h*3600) + "\n\n"
		}
	}
	return ""
}

// ---------- Loon ----------

func loonProxyLine(n ir.ProxyNode) (string, bool) {
	name := cleanName(n.Name)
	host := stripIPv6Brackets(n.Server)
	port := strconv.Itoa(n.Port)
	var f []string
	tlsF := func(explicitTransport bool) {
		if explicitTransport && !n.TLS.Enabled {
			return
		}
		if pin := n.INICertificatePin(ir.TargetLoon); pin != "" {
			f = append(f, pin)
		}
		if profile := n.LoonTLSProfile(); profile != "" {
			f = append(f, "tls-profile="+profile)
		}
		if explicitTransport {
			f = append(f, "over-tls=true")
		}
		if n.TLS.SNI != "" {
			f = append(f, "sni="+n.TLS.SNI)
		}
		if n.TLS.SkipCertVerifySet {
			f = append(f, "skip-cert-verify="+b2s(n.TLS.SkipCertVerify))
		}
	}
	transport := func() {
		switch n.Transport.Network {
		case "ws", "http":
			f = append(f, "transport="+n.Transport.Network, "path="+firstStr(n.Transport.Path, "/"))
			if n.Transport.Host != "" {
				f = append(f, "host="+n.Transport.Host)
			}
		default:
			f = append(f, "transport=tcp")
		}
	}
	switch n.Protocol {
	case ir.ProtoSS:
		f = []string{"Shadowsocks", host, port, n.Cipher, qstr(n.Password)}
		if n.Plugin == "obfs" {
			f = append(f, "obfs-name="+asString(n.PluginOpts["mode"]))
			if host := n.ObfsHost(); host != "" {
				f = append(f, "obfs-host="+host)
			}
		}
	case ir.ProtoSSR:
		f = []string{"ShadowsocksR", host, port, n.Cipher, qstr(n.Password), "protocol=" + n.SSRProtocol, "protocol-param=" + n.SSRProtocolParam, "obfs=" + n.SSRObfs, "obfs-param=" + n.SSRObfsParam}
	case ir.ProtoVMess:
		f = []string{"vmess", host, port, n.VMessSecurity(), qstr(n.UUID)}
		if n.AlterID != 0 {
			f = append(f, "alterId="+strconv.Itoa(n.AlterID))
		}
		transport()
		tlsF(true)
	case ir.ProtoVLESS:
		f = []string{"VLESS", host, port, qstr(n.UUID)}
		transport()
		tlsF(true)
		if n.TLS.Reality.Enabled {
			f = append(f, "public-key="+qstr(n.TLS.Reality.PublicKey), "short-id="+n.TLS.Reality.ShortID)
		}
		if n.Flow != "" {
			f = append(f, "flow="+ir.CanonicalVisionFlow(n.Flow))
		}
	case ir.ProtoTrojan:
		f = []string{"trojan", host, port, qstr(n.Password)}
		if n.Transport.Network != "" {
			transport()
		}
		tlsF(false)
	case ir.ProtoHysteria2:
		f = []string{"Hysteria2", host, port, qstr(n.Password)}
		if len(n.TLS.ALPN) > 0 {
			f = append(f, "alpn="+quoteSurgeField(strings.Join(n.TLS.ALPN, ",")))
		}
		if n.DownMbps > 0 {
			f = append(f, "download-bandwidth="+strconv.Itoa(n.DownMbps))
		}
		if n.HopIntervalSeconds > 0 {
			f = append(f, "hop-interval="+strconv.Itoa(n.HopIntervalSeconds))
		}
		tlsF(false)
		if n.Ports != "" {
			// Loon documents "20000:20100" for a range and "443,8443-8450" for a list.
			ports := n.Ports
			if !strings.Contains(ports, ",") {
				ports = strings.Replace(ports, "-", ":", 1)
			}
			f = append(f, "server-ports="+qstr(ports))
		}
	case ir.ProtoTUIC:
		alpn := firstStr(strings.Join(n.TLS.ALPN, ","), "h3")
		f = []string{"TUIC", host, port, qstr(n.Password), "uuid=" + n.UUID, "alpn=" + quoteSurgeField(alpn)}
		tlsF(false)
	case ir.ProtoSnell:
		f = []string{"Snell", host, port, qstr(n.Password), "version=" + strconv.Itoa(n.SnellVersion)}
		if n.Plugin == "http" {
			f = append(f, "obfs=http", "obfs-host="+firstStr(n.ObfsHost(), host))
			if n.SnellObfsURI != "" {
				f = append(f, "obfs-uri="+n.SnellObfsURI)
			}
		}
	case ir.ProtoMieru:
		f = []string{"mieru", host, port, qstr(n.Username), qstr(n.Password)}
		if n.MieruHandshakeMode != "" {
			f = append(f, "handshake-mode="+n.MieruHandshakeMode)
		}
		if n.MieruTrafficPattern != "" {
			f = append(f, "traffic-pattern="+n.MieruTrafficPattern)
		}
	case ir.ProtoAnyTLS:
		f = []string{"anytls", host, port, qstr(n.Password)}
		tlsF(false)
	case ir.ProtoWireGuard:
		return "", false
	case ir.ProtoSOCKS5:
		f = []string{"socks5", host, port}
		if n.Username != "" || n.Password != "" {
			f = append(f, qstr(n.Username), qstr(n.Password))
		}
		if n.TLS.Enabled {
			tlsF(true)
		}
	case ir.ProtoHTTP:
		kind := "http"
		if n.TLS.Enabled {
			kind = "https"
		}
		f = []string{kind, host, port}
		if n.Username != "" || n.Password != "" {
			f = append(f, qstr(n.Username), qstr(n.Password))
		}
		if n.TLS.Enabled {
			tlsF(false)
		}
	default:
		return "", false
	}
	if n.TFO || n.TFOSet {
		f = append(f, "fast-open="+b2s(n.TFO))
	}
	f = append(f, "udp="+b2s(n.UDP))
	return name + " = " + strings.Join(f, ","), true
}

func renderLoon(plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	return renderLoonContext(context.Background(), plan, opts)
}

func renderLoonContext(ctx context.Context, plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	if err := validateTextCertificatePins(plan.Nodes, plan.Target); err != nil {
		return nil, err
	}
	valid := map[string]bool{}
	if opts.NodeListOnly {
		sb := renderWriter{ctx: ctx}
		writeProxyLines(&sb, plan.Nodes, loonProxyLine)
		sb.WriteByte('\n')
		return sb.result()
	}
	for _, g := range plan.Groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		valid[g.Name] = true
	}
	sb := renderWriter{ctx: ctx}
	sb.WriteString("[General]\nip-mode = dual\nskip-proxy = 192.168.0.0/16,10.0.0.0/8,172.16.0.0/12,localhost,*.local\n")
	dns, err := textBootstrapDNS(plan, opts)
	if err != nil {
		return nil, err
	}
	sb.WriteString("dns-server = " + strings.Join(dns, ",") + "\n")
	if opts.Preserve && plan.DNSPreserved {
		var doh, doq, doh3 []string
		for _, address := range TextSourceDNS(plan.DNS, ir.TargetLoon) {
			switch {
			case strings.HasPrefix(address, "https://"):
				doh = append(doh, address)
			case strings.HasPrefix(address, "quic://"):
				doq = append(doq, address)
			case strings.HasPrefix(address, "h3://"):
				doh3 = append(doh3, address)
			}
		}
		if len(doh) > 0 {
			sb.WriteString("doh-server = " + strings.Join(doh, ",") + "\n")
		}
		if len(doq) > 0 {
			sb.WriteString("doq-server = " + strings.Join(doq, ",") + "\n")
		}
		if len(doh3) > 0 {
			sb.WriteString("doh3-server = " + strings.Join(doh3, ",") + "\n")
		}
	}
	sb.WriteString("\n[Proxy]\n")
	writeProxyLines(&sb, plan.Nodes, loonProxyLine, func(name string) { valid[name] = true })
	sb.WriteString("\n\n[Proxy Group]\n")
	writePolicies(&sb, plan, func(t string) string {
		if t == "url-test" || t == "fallback" {
			return t
		}
		return "select"
	}, valid, func(g ir.ProxyGroup) []string {
		if g.Type == "url-test" || g.Type == "fallback" {
			interval := g.Interval
			if interval <= 0 {
				interval = 300
			}
			return []string{"url=" + firstStr(g.URL, defaultHealthCheckURL), "interval=" + strconv.Itoa(interval)}
		}
		return nil
	})
	sb.WriteString("\n\n[Remote Rule]\n")
	sets := remoteSetsByTag(plan.RemoteRuleSets)
	for _, r := range plan.Rules {
		if sb.err != nil {
			return nil, sb.err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.EqualFold(r.Type, "RULE-SET") {
			for _, rs := range sets[r.Payload] {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if rs.SurgeURL != "" {
					sb.WriteString(rs.SurgeURL + ", policy=" + policyTarget(r.Target, plan.Target) + ", tag=" + cleanName(rs.Tag) + ", enabled=true\n")
				}
			}
		}
	}
	sb.WriteString("\n[Rule]\n")
	for l := range surgeRules(plan, func(ir.RemoteRuleSet) string { return "" }) {
		if sb.check(0) != nil {
			break
		}
		sb.WriteString(l)
		sb.WriteByte('\n')
	}
	return sb.result()
}

// ---------- Quantumult X ----------

func quanxProxyLine(n ir.ProxyNode) (string, bool) {
	hp := formatHostPort(n.Server, n.Port)
	tag := "tag=" + cleanName(n.Name)
	var f []string
	optional := func(key, value string) {
		if value != "" {
			f = append(f, key+"="+value)
		}
	}
	switch n.Protocol {
	case ir.ProtoSS:
		f = []string{"shadowsocks=" + hp, "method=" + n.Cipher, "password=" + n.Password}
		if n.Plugin == "obfs" {
			f = append(f, "obfs="+asString(n.PluginOpts["mode"]))
			optional("obfs-host", n.ObfsHost())
		}
	case ir.ProtoSSR:
		f = []string{"shadowsocks=" + hp, "method=" + n.Cipher, "password=" + n.Password, "ssr-protocol=" + n.SSRProtocol}
		optional("ssr-protocol-param", n.SSRProtocolParam)
		optional("obfs", n.SSRObfs)
		optional("obfs-host", n.SSRObfsParam)
	case ir.ProtoVMess, ir.ProtoVLESS:
		kind := "vmess"
		method := n.VMessSecurity()
		if method == "auto" {
			method = "chacha20-poly1305"
		}
		if n.Protocol == ir.ProtoVLESS {
			kind, method = "vless", "none"
		}
		f = []string{kind + "=" + hp, "method=" + method, "password=" + n.UUID}
		if n.Protocol == ir.ProtoVMess && n.AlterID > 0 {
			f = append(f, "aead=false")
		}
		switch {
		case n.Transport.Network == "ws" && n.TLS.Enabled:
			f = append(f, "obfs=wss", "obfs-uri="+firstStr(n.Transport.Path, "/"))
			optional("obfs-host", firstStr(n.Transport.Host, n.TLS.SNI))
		case n.Transport.Network == "ws":
			f = append(f, "obfs=ws", "obfs-uri="+firstStr(n.Transport.Path, "/"))
			optional("obfs-host", n.Transport.Host)
		case n.TLS.Enabled:
			f = append(f, "obfs=over-tls")
			optional("obfs-host", n.TLS.SNI)
		}
		if n.TLS.Reality.Enabled {
			f = append(f, "reality-base64-pubkey="+n.TLS.Reality.PublicKey)
			optional("reality-hex-shortid", n.TLS.Reality.ShortID)
		}
		if n.Flow != "" {
			f = append(f, "vless-flow="+ir.CanonicalVisionFlow(n.Flow))
		}
	case ir.ProtoTrojan:
		f = []string{"trojan=" + hp, "password=" + n.Password}
	case ir.ProtoSOCKS5, ir.ProtoHTTP:
		f = []string{string(n.Protocol) + "=" + hp}
		optional("username", n.Username)
		optional("password", n.Password)
	default:
		return "", false
	}
	if n.Protocol == ir.ProtoTrojan || n.TLS.Enabled && (n.Protocol == ir.ProtoHTTP || n.Protocol == ir.ProtoSOCKS5) {
		f = append(f, "over-tls=true", "tls-host="+firstStr(n.TLS.SNI, stripIPv6Brackets(n.Server)))
	}
	if n.TLS.SkipCertVerifySet && (n.TLS.Enabled || n.Protocol.RequiresTLS()) && n.Protocol != ir.ProtoSS && n.Protocol != ir.ProtoSSR {
		f = append(f, "tls-verification="+b2s(!n.TLS.SkipCertVerify))
	}
	f = append(f, "fast-open="+b2s(n.TFO), "udp-relay="+b2s(n.UDP), tag)
	return strings.Join(f, ", "), true
}

func renderQuanX(plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	return renderQuanXContext(context.Background(), plan, opts)
}

func renderQuanXContext(ctx context.Context, plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	if err := validateTextCertificatePins(plan.Nodes, plan.Target); err != nil {
		return nil, err
	}
	valid := map[string]bool{}
	if opts.NodeListOnly {
		sb := renderWriter{ctx: ctx}
		writeProxyLines(&sb, plan.Nodes, quanxProxyLine)
		sb.WriteByte('\n')
		return sb.result()
	}
	for _, n := range plan.Nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if quanxSupportsNode(n) {
			valid[n.Name] = true
		}
	}
	for _, g := range plan.Groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		valid[g.Name] = true
	}
	sb := renderWriter{ctx: ctx}
	sb.WriteString("[general]\nexcluded_routes=192.168.0.0/16, 172.16.0.0/12, 10.0.0.0/8\n\n[dns]\n")
	dns, err := textBootstrapDNS(plan, opts)
	if err != nil {
		return nil, err
	}
	for _, s := range dns {
		sb.WriteString("server=" + s + "\n")
	}
	if opts.Preserve && plan.DNSPreserved {
		preferH3 := quanXDoH3(plan.DNS).Preferred > 0
		if preferH3 {
			sb.WriteString("prefer-doh3\n")
		}
		if doh := textEncryptedDNS(plan.DNS, ir.TargetQuanX, preferH3); len(doh) > 0 {
			sb.WriteString("doh-server=" + strings.Join(doh, ", ") + "\n")
		}
	}
	sb.WriteString("\n[policy]\n")
	for _, g := range plan.Groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		kind := "static"
		if g.Type == "url-test" || g.Type == "load-balance" {
			kind = "url-latency-benchmark"
		} else if g.Type == "fallback" {
			kind = "available"
		}
		sb.WriteString(kind + "=" + cleanName(g.Name) + ", ")
		members := 0
		for _, p := range g.Proxies {
			if sb.check(0) != nil {
				return sb.result()
			}
			var member string
			if isRejectTarget(p) {
				member = policyTarget(p, plan.Target)
			} else if isDirectTarget(p) {
				member = "direct"
			} else if valid[p] {
				member = cleanName(p)
			} else {
				continue
			}
			if members > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(member)
			members++
		}
		if members == 0 {
			sb.WriteString("reject")
		}
		sb.WriteByte('\n')
	}
	sb.WriteString("\n[server_local]\n")
	writeProxyLines(&sb, plan.Nodes, quanxProxyLine)
	sb.WriteString("\n\n[filter_remote]\n")
	localStart := 0
	for pass := 0; pass < 2; pass++ {
		if pass == 1 {
			sb.WriteString("\n[filter_local]\n")
			localStart = sb.Len()
		}
		sets := remoteSetsByTag(plan.RemoteRuleSets)
		for _, r := range plan.Rules {
			if sb.check(0) != nil {
				return sb.result()
			}
			if (strings.EqualFold(r.Type, "RULE-SET")) != (pass == 0) {
				continue
			}
			if err := sb.check(0); err != nil {
				return nil, err
			}
			tgt := policyTarget(r.Target, plan.Target)
			if isDirectTarget(r.Target) {
				tgt = "direct"
			} else if !isRejectTarget(r.Target) {
				tgt = cleanName(tgt)
			}
			t := strings.ToUpper(r.Type)
			switch t {
			case "RULE-SET":
				for _, rs := range sets[r.Payload] {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					if rs.SurgeURL != "" {
						sb.WriteString(rs.SurgeURL + ", tag=" + cleanName(rs.Tag) + ", force-policy=" + tgt + ", enabled=true\n")
					}
				}
			case "MATCH", "FINAL":
				sb.WriteString("final, " + tgt)
				sb.WriteByte('\n')
			case "GEOIP":
				p := strings.ToUpper(strings.TrimSpace(r.Payload))
				if p == "LAN" || p == "PRIVATE" {
					for _, cidr := range privateLANIPv4CIDRs {
						sb.WriteString("ip-cidr, " + cidr + ", " + tgt)
						sb.WriteByte('\n')
					}
					for _, cidr := range privateLANIPv6CIDRs {
						sb.WriteString("ip6-cidr, " + cidr + ", " + tgt)
						sb.WriteByte('\n')
					}
				} else {
					sb.WriteString("geoip, " + p + ", " + tgt)
					sb.WriteByte('\n')
				}
			default:
				kind := map[string]string{"DOMAIN": "host", "DOMAIN-SUFFIX": "host-suffix", "DOMAIN-KEYWORD": "host-keyword", "IP-CIDR": "ip-cidr", "IP-CIDR6": "ip6-cidr"}[t]
				if kind != "" {
					sb.WriteString(kind + ", " + r.Payload + ", " + tgt)
					sb.WriteByte('\n')
				}
			}
		}
	}
	if sb.Len() == localStart {
		sb.WriteByte('\n')
	}
	return sb.result()
}

// ---------- Quantumult (legacy) & URI lists ----------

func renderQuan(plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	return renderQuanContext(context.Background(), plan, opts)
}

func renderQuanContext(ctx context.Context, plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	return renderURIListContext(ctx, plan, opts)
}

var expiryLocation, expiryLocationErr = time.LoadLocation("Asia/Shanghai")

func renderURIList(plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	return renderURIListContext(context.Background(), plan, opts)
}

func renderURIListContext(ctx context.Context, plan ir.CompiledPlan, opts ir.ConversionOptions) ([]byte, error) {
	if err := validateTextCertificatePins(plan.Nodes, plan.Target); err != nil {
		return nil, err
	}
	encoded := renderWriter{ctx: ctx}
	// Large VMess lists may approach the maximum response size after two
	// encoding layers. Measure them before allocating the output once.
	scalarBytes := 0
	for i := range plan.Nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if n := &plan.Nodes[i]; n.Protocol == ir.ProtoVMess {
			scalarBytes += len(n.Name) + len(n.Transport.Path) + len(n.Transport.Host) + len(n.Transport.ServiceName) + len(n.TLS.SNI)
		}
	}
	if scalarBytes >= 2<<20 {
		m := renderMeasurement{ctx: ctx, limit: (maxRenderBytes / 4) * 3}
		if err := writeShareLines(ctx, plan, &m); err != nil {
			return nil, err
		}
		encoded.data = make([]byte, 0, base64.StdEncoding.EncodedLen(m.size))
	}
	base64Writer := base64.NewEncoder(base64.StdEncoding, &encoded)
	if err := writeShareLines(ctx, plan, base64Writer); err != nil {
		return nil, err
	}
	if err := base64Writer.Close(); err != nil {
		return nil, err
	}
	return encoded.result()
}

func writeShareLines(ctx context.Context, plan ir.CompiledPlan, dst io.Writer) error {
	var vmessJSON jsontext.Encoder
	var chunk [16 << 10]byte
	var wroteLine bool
	writeString := func(s string) error {
		// Copy fixed-size chunks without allocating a second copy of the line.
		for len(s) > 0 {
			n := copy(chunk[:], s)
			if _, err := dst.Write(chunk[:n]); err != nil {
				return err
			}
			s = s[n:]
		}
		return nil
	}
	newline := func() error {
		wroteLine = true
		chunk[0] = '\n'
		_, err := dst.Write(chunk[:1])
		return err
	}
	add := func(s string) error {
		if err := writeString(s); err != nil {
			return err
		}
		return newline()
	}
	if plan.Target == ir.TargetShadowrocket && plan.Meta.HasTrafficInfo {
		status := fmt.Sprintf("STATUS=🚀↑:0GB,↓:%.2fGB,TOT:%.2fGB", float64(plan.Meta.UsedBytes)/1e9, float64(plan.Meta.TotalBytes)/1e9)
		if plan.Meta.ExpireUnix > 0 {
			if expiryLocationErr != nil {
				return fmt.Errorf("load subscription expiry time zone: %w", expiryLocationErr)
			}
			status += "💡Expires:" + time.Unix(plan.Meta.ExpireUnix, 0).In(expiryLocation).Format(time.DateOnly)
		}
		if err := add(status); err != nil {
			return err
		}
		title := strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
				return ' '
			}
			return r
		}, plan.Meta.ProfileTitle))
		if title != "" {
			if err := add("REMARKS=" + title); err != nil {
				return err
			}
		}
	}
	for _, n := range plan.Nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !ir.ValidShareServer(n.Server) {
			return fmt.Errorf("%w: invalid share server", ErrNodeIncompatible)
		}
		if reason := ir.ShareTLSIncompatibility(n); reason != "" {
			return fmt.Errorf("%w: %s", ErrNodeIncompatible, reason)
		}
		if reason := ir.WireGuardShareIncompatibility(n); reason != "" {
			return fmt.Errorf("%w: %s", ErrNodeIncompatible, reason)
		}
		if n.TLS.Camouflage.Kind != "" {
			return fmt.Errorf("%w: share links cannot preserve %s transport", ErrNodeIncompatible, n.TLS.Camouflage.Kind)
		}
		if n.Protocol == ir.ProtoVMess {
			if !shareURIEncodable(n) {
				continue
			}
			if err := writeString("vmess://"); err != nil {
				return err
			}
			inner := base64.NewEncoder(base64.StdEncoding, dst)
			vmessJSON.Reset(compactJSONWriter{inner}, json.DefaultOptionsV1())
			if err := jsonv2.MarshalEncode(&vmessJSON, vmessShareFields(n, shareTransportPath(n))); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return err
			}
			if err := inner.Close(); err != nil {
				return err
			}
			if err := newline(); err != nil {
				return err
			}
		} else if u, ok := EncodeShareURI(n); ok {
			if err := add(u); err != nil {
				return err
			}
		}
	}
	if !wroteLine {
		return newline()
	}
	return ctx.Err()
}

// A streaming jsontext encoder terminates its top-level value with LF.
// A VMess share URI encodes the compact JSON value without that delimiter.
type compactJSONWriter struct{ io.Writer }

func (w compactJSONWriter) Write(p []byte) (int, error) {
	if len(p) > 0 && p[len(p)-1] == '\n' {
		n, err := w.Writer.Write(p[:len(p)-1])
		if err == nil {
			n++
		}
		return n, err
	}
	return w.Writer.Write(p)
}

func shareURIEncodable(n ir.ProxyNode) bool {
	if n.CheckFieldLimits() != nil || ir.NodeCollectionItems(n) > ir.MaxConversionNodeItems {
		return false
	}
	// Bound all scalar material before per-node JSON and URL escaping.
	if scalarNodeBytes(n) > 1<<20 {
		return false
	}
	if !ir.ValidShareServer(n.Server) || ir.TransportIncompatibility(ir.TargetMixed, n) != "" || ir.PreservationIncompatibility(ir.TargetMixed, n) != "" {
		return false
	}
	if n.Protocol == ir.ProtoTUIC && n.Token != "" {
		return false
	}
	if ir.ShareTLSIncompatibility(n) != "" || ir.RealityIncompatibility(ir.TargetMixed, n) != "" {
		return false
	}
	if ir.WireGuardShareIncompatibility(n) != "" || n.TLS.Camouflage.Kind != "" {
		return false
	}
	if n.TLS.Enabled && (len(n.TLS.CertPublicKeySHA256) > 0 ||
		(n.TLS.CertFingerprintSHA256 != "" && n.Protocol != ir.ProtoHysteria2)) {
		return false
	}
	return true
}

func shareTransportPath(n ir.ProxyNode) string {
	transportPath := n.Transport.URLPath()
	if n.Transport.Network == "ws" && n.Transport.MaxEarlyData > 0 {
		path, fragment, hasFragment := strings.Cut(transportPath, "#")
		// Only the first question mark separates the path. Any later one
		// is data. A trailing ampersand denotes an empty parameter.
		base, query, _ := strings.Cut(path, "?")
		if query != "" {
			query += "&"
		}
		transportPath = base + "?" + query + "ed=" + strconv.FormatUint(uint64(n.Transport.MaxEarlyData), 10)
		if hasFragment {
			transportPath += "#" + fragment
		}
	}
	return transportPath
}

func vmessShareFields(n ir.ProxyNode, transportPath string) map[string]any {
	network := firstStr(n.Transport.Network, "tcp")
	header := firstStr(n.Transport.VMessHeaderType, "none")
	if network == "http" {
		network, header = "tcp", "http"
	}
	m := map[string]any{"v": "2", "ps": n.Name, "add": stripIPv6Brackets(n.Server), "port": strconv.Itoa(n.Port), "id": n.UUID,
		"aid": strconv.Itoa(n.AlterID), "scy": n.VMessSecurity(), "net": network,
		"type": header, "host": n.Transport.Host, "path": firstStr(transportPath, n.Transport.ServiceName),
		"tls": map[bool]string{true: "tls", false: ""}[n.TLS.Enabled], "sni": n.TLS.SNI, "fp": n.TLS.ClientFingerprint}
	if encoding := n.CanonicalPacketEncoding(); encoding != "" {
		m["packetEncoding"] = encoding
	}
	if len(n.TLS.ALPN) > 0 {
		m["alpn"] = strings.Join(n.TLS.ALPN, ",")
	}
	if n.TLS.Enabled && (n.TLS.SkipCertVerifySet || n.TLS.SkipCertVerify) {
		if n.TLS.SkipCertVerify {
			m["insecure"] = "1"
		} else {
			m["insecure"] = "0"
		}
	}
	return m
}

// EncodeShareURI renders a node as a portable share link.
func EncodeShareURI(n ir.ProxyNode) (string, bool) {
	if !shareURIEncodable(n) {
		return "", false
	}
	frag := "#" + url.PathEscape(n.Name)
	server := n.Server
	if n.Protocol == ir.ProtoWireGuard {
		server = ir.WireGuardHost(server)
	}
	hp := formatHostForURL(server) + ":" + strconv.Itoa(n.Port)
	q := url.Values{}
	setTLS := func() {
		if n.TLS.Reality.Enabled {
			q.Set("security", "reality")
			q.Set("pbk", n.TLS.Reality.PublicKey)
			if n.TLS.Reality.ShortID != "" {
				q.Set("sid", n.TLS.Reality.ShortID)
			}
			if n.TLS.Reality.SpiderX != "" {
				q.Set("spx", n.TLS.Reality.SpiderX)
			}
		} else if n.TLS.Enabled {
			q.Set("security", "tls")
		}
		if n.TLS.SNI != "" {
			q.Set("sni", n.TLS.SNI)
		}
		if n.TLS.ClientFingerprint != "" {
			q.Set("fp", n.TLS.ClientFingerprint)
		}
		if len(n.TLS.ALPN) > 0 {
			q.Set("alpn", strings.Join(n.TLS.ALPN, ","))
		}
		if n.TLS.SkipCertVerify {
			key := "allowInsecure"
			switch n.Protocol {
			case ir.ProtoHysteria, ir.ProtoHysteria2:
				key = "insecure"
			case ir.ProtoTUIC:
				key = "allow_insecure"
			}
			q.Set(key, "1")
		}
		if n.TLS.ECH.Enabled {
			if c := n.TLS.ECH.ToBase64(); c != "" {
				q.Set("ech", c)
			}
			if n.TLS.ECH.QueryServerName != "" {
				q.Set("ech-query-server-name", n.TLS.ECH.QueryServerName)
			}
		}
	}
	transportPath := shareTransportPath(n)
	setTransport := func() {
		t := firstStr(n.Transport.Network, "tcp")
		q.Set("type", t)
		if transportPath != "" {
			q.Set("path", transportPath)
		}
		if n.Transport.Host != "" {
			q.Set("host", n.Transport.Host)
		}
		if n.Transport.ServiceName != "" {
			q.Set("serviceName", n.Transport.ServiceName)
		}
		if n.Transport.XHTTPMode != "" {
			q.Set("mode", n.Transport.XHTTPMode)
		}
		if len(n.Transport.XHTTPExtra) > 0 {
			if b, err := json.Marshal(n.Transport.XHTTPExtra); err == nil {
				q.Set("extra", string(b))
			}
		}
	}
	finish := func(scheme, userinfo string) string {
		s := scheme + "://" + userinfo + hp
		if len(q) > 0 {
			s += "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
		}
		return s + frag
	}
	switch n.Protocol {
	case ir.ProtoSS:
		ui := base64.RawURLEncoding.EncodeToString([]byte(n.Cipher + ":" + n.Password))
		s := "ss://" + ui + "@" + hp
		if n.Plugin != "" {
			plugin, options := sharePlugin(n)
			if options != "" {
				plugin += ";" + options
			}
			s += "/?plugin=" + strings.ReplaceAll(url.QueryEscape(plugin), "+", "%20")
		}
		return s + frag, true
	case ir.ProtoSSR:
		enc := func(v string) string { return base64.RawURLEncoding.EncodeToString([]byte(v)) }
		main := fmt.Sprintf("%s:%d:%s:%s:%s:%s", stripIPv6Brackets(n.Server), n.Port, n.SSRProtocol, n.Cipher, n.SSRObfs, enc(n.Password))
		main += "/?obfsparam=" + enc(n.SSRObfsParam) + "&protoparam=" + enc(n.SSRProtocolParam) + "&remarks=" + enc(n.Name)
		return "ssr://" + enc(main), true
	case ir.ProtoVMess:
		b, _ := json.Marshal(vmessShareFields(n, transportPath))
		return "vmess://" + base64.StdEncoding.EncodeToString(b), true
	case ir.ProtoVLESS:
		q.Set("encryption", "none")
		if n.Flow != "" {
			q.Set("flow", n.Flow)
		}
		if encoding := n.CanonicalPacketEncoding(); encoding != "" {
			q.Set("packetEncoding", encoding)
		}
		setTransport()
		setTLS()
		return finish("vless", url.User(n.UUID).String()+"@"), true
	case ir.ProtoTrojan:
		setTransport()
		q.Set("security", "tls")
		setTLS()
		return finish("trojan", url.User(n.Password).String()+"@"), true
	case ir.ProtoHysteria2:
		setTLS()
		delete(q, "security")
		if n.TLS.Enabled && n.TLS.CertFingerprintSHA256 != "" {
			q.Set("pinSHA256", n.TLS.CertFingerprintSHA256)
		}
		if n.Ports != "" {
			q.Set("mport", n.Ports)
		}
		if n.Obfs != "" {
			q.Set("obfs", n.Obfs)
		}
		if n.ObfsPassword != "" {
			q.Set("obfs-password", n.ObfsPassword)
		}
		return finish("hysteria2", url.User(n.Password).String()+"@"), true
	case ir.ProtoHysteria:
		setTLS()
		delete(q, "security")
		q.Set("auth", firstStr(n.AuthString, n.Password))
		if protocol := n.Transport.Network; protocol != "" && protocol != "udp" {
			q.Set("protocol", protocol)
		}
		if n.Ports != "" {
			q.Set("mport", n.Ports)
		}
		if n.Obfs != "" {
			q.Set("obfs", n.Obfs)
		}
		if n.ObfsPassword != "" {
			q.Set("obfsParam", n.ObfsPassword)
		}
		if n.UpMbps > 0 {
			q.Set("upmbps", strconv.Itoa(n.UpMbps))
		}
		if n.DownMbps > 0 {
			q.Set("downmbps", strconv.Itoa(n.DownMbps))
		}
		return finish("hysteria", ""), true
	case ir.ProtoTUIC:
		setTLS()
		delete(q, "security")
		if n.CongestionControl != "" {
			q.Set("congestion_control", n.CongestionControl)
		}
		if n.UDPRelayMode != "" {
			q.Set("udp_relay_mode", n.UDPRelayMode)
		}
		return finish("tuic", url.UserPassword(n.UUID, n.Password).String()+"@"), true
	case ir.ProtoAnyTLS:
		setTLS()
		delete(q, "security")
		return finish("anytls", url.User(n.Password).String()+"@"), true
	case ir.ProtoWireGuard:
		q.Set("publickey", n.PublicKey)
		if n.PreSharedKey != "" {
			q.Set("presharedkey", n.PreSharedKey)
		}
		if addrs := ir.WireGuardLocalAddresses(n.LocalAddresses, ir.TargetMixed).Values; len(addrs) > 0 {
			q.Set("address", strings.Join(addrs, ","))
		}
		if n.MTU > 0 {
			q.Set("mtu", strconv.Itoa(n.MTU))
		}
		return finish("wireguard", url.User(n.PrivateKey).String()+"@"), true
	case ir.ProtoSOCKS5:
		ui := ""
		if n.Username != "" || n.Password != "" {
			ui = url.UserPassword(n.Username, n.Password).String() + "@"
		}
		return finish("socks5", ui), true
	case ir.ProtoHTTP:
		ui := ""
		if n.Username != "" || n.Password != "" {
			ui = url.UserPassword(n.Username, n.Password).String() + "@"
		}
		scheme := "http"
		if n.TLS.Enabled {
			scheme = "https"
		}
		return finish(scheme, ui), true
	}
	return "", false
}

func scalarNodeBytes(n ir.ProxyNode) int { return ir.NodeScalarBytes(n) }

// This mirrors the protocol switch in quanxProxyLine without serializing fields.
func quanxSupportsNode(n ir.ProxyNode) bool {
	switch n.Protocol {
	case ir.ProtoSS, ir.ProtoSSR, ir.ProtoVMess, ir.ProtoVLESS, ir.ProtoTrojan, ir.ProtoSOCKS5, ir.ProtoHTTP:
		return true
	}
	return false
}
