// Package ir defines the high-fidelity Intermediate Representation (IR) shared across
// all parsers, node pipelines, rule compilers, cross-kernel DNS/ECH translators,
// client renderers, and X-ray diagnostics.
package ir

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ValidGEOIPIdentifier limits identifiers used as a single rule-set path component.
func ValidGEOIPIdentifier(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || i > 0 && r == '-') {
			return false
		}
	}
	return true
}

// Protocol identifies a proxy outbound protocol.
type Protocol string

const (
	ProtoSS        Protocol = "ss"
	ProtoSSR       Protocol = "ssr"
	ProtoVMess     Protocol = "vmess"
	ProtoVLESS     Protocol = "vless"
	ProtoTrojan    Protocol = "trojan"
	ProtoHysteria2 Protocol = "hysteria2"
	ProtoHysteria  Protocol = "hysteria"
	ProtoTUIC      Protocol = "tuic"
	ProtoAnyTLS    Protocol = "anytls"
	ProtoWireGuard Protocol = "wireguard"
	ProtoSOCKS4    Protocol = "socks4"
	ProtoSOCKS4A   Protocol = "socks4a"
	ProtoSOCKS5    Protocol = "socks5"
	ProtoHTTP      Protocol = "http"
	ProtoSnell     Protocol = "snell"
	ProtoMieru     Protocol = "mieru"
)

// Target identifies one of the 14 supported client output targets.
type Target string

const (
	TargetClash        Target = "clash"
	TargetStash        Target = "stash"
	TargetSurge6       Target = "surge6"
	TargetQuanX        Target = "quanx"
	TargetLoon         Target = "loon"
	TargetSingBox      Target = "singbox"
	TargetSurfboard    Target = "surfboard"
	TargetShadowrocket Target = "shadowrocket"
	TargetV2RayN       Target = "v2rayn"
	TargetV2RayNG      Target = "v2rayng"
	TargetMixed        Target = "mixed"
	TargetClashR       Target = "clashr"
	TargetQuan         Target = "quan"
	TargetSurge4       Target = "surge4"
)

// ParseTarget normalizes query target + optional ver into a canonical Target.
func ParseTarget(rawTarget, ver string) (Target, bool) {
	t := strings.ToLower(strings.TrimSpace(rawTarget))
	v := strings.TrimSpace(ver)
	if strings.Contains(t, "&ver=") {
		parts := strings.SplitN(t, "&ver=", 2)
		t = parts[0]
		if v == "" {
			v = parts[1]
		}
	}
	switch t {
	case "clash":
		return TargetClash, true
	case "stash":
		return TargetStash, true
	case "surge":
		switch v {
		case "", "6":
			return TargetSurge6, true
		case "4":
			return TargetSurge4, true
		default:
			return "", false
		}
	case "surge6":
		return TargetSurge6, true
	case "surge4":
		return TargetSurge4, true
	case "quanx":
		return TargetQuanX, true
	case "loon":
		return TargetLoon, true
	case "singbox", "sing-box":
		return TargetSingBox, true
	case "surfboard":
		return TargetSurfboard, true
	case "shadowrocket":
		return TargetShadowrocket, true
	case "v2rayn":
		return TargetV2RayN, true
	case "v2rayng":
		return TargetV2RayNG, true
	case "mixed":
		return TargetMixed, true
	case "clashr":
		return TargetClashR, true
	case "quan":
		return TargetQuan, true
	default:
		return "", false
	}
}

// IsURIListTarget reports whether the target outputs share-link URIs rather than a full profile.
func IsURIListTarget(t Target) bool {
	switch t {
	case TargetShadowrocket, TargetV2RayN, TargetV2RayNG, TargetMixed, TargetQuan:
		return true
	default:
		return false
	}
}

// SupportsDialerProxy reports whether the renderer can preserve an outbound chain.
func SupportsDialerProxy(target Target) bool {
	return target == TargetClash || target == TargetSingBox
}

// SupportsProtocol reports whether target natively supports proto, returning a human-readable reason if not.
func SupportsProtocol(target Target, proto Protocol) (bool, string) {
	if (proto == ProtoSOCKS4 || proto == ProtoSOCKS4A) && target != TargetSingBox {
		return false, string(target) + " 暂不输出 " + string(proto) + " 节点"
	}
	switch target {
	case TargetClash:
		return true, ""
	case TargetSingBox:
		switch proto {
		case ProtoSSR, ProtoMieru:
			return false, "sing-box 原生不支持 " + string(proto) + " 协议"
		default:
			return true, ""
		}
	case TargetStash:
		switch proto {
		case ProtoMieru:
			return false, "Stash 暂不支持 mieru 协议"
		default:
			return true, ""
		}
	case TargetSurge6:
		switch proto {
		case ProtoVLESS:
			return false, "当前 Surge 6 转换不输出 VLESS / REALITY 节点"
		case ProtoSSR, ProtoMieru:
			return false, "Surge 6 不支持 " + string(proto) + " 协议"
		case ProtoHysteria, ProtoWireGuard:
			return false, "当前 Surge 6 转换不输出 " + string(proto) + " 节点"
		default:
			return true, ""
		}
	case TargetSurge4:
		switch proto {
		case ProtoSS, ProtoVMess, ProtoTrojan, ProtoSOCKS5, ProtoHTTP, ProtoSnell:
			return true, ""
		default:
			return false, "Surge 4 兼容格式不支持现代 " + string(proto) + " 协议"
		}
	case TargetSurfboard:
		switch proto {
		case ProtoSS, ProtoVMess, ProtoTrojan, ProtoSOCKS5, ProtoHTTP, ProtoHysteria2, ProtoSnell:
			return true, ""
		case ProtoWireGuard:
			return false, "当前 Surfboard 转换不输出 WireGuard 节点"
		default:
			return false, "Surfboard 不支持 " + string(proto) + " 协议"
		}
	case TargetLoon:
		switch proto {
		case ProtoHysteria, ProtoWireGuard:
			return false, "当前 Loon 转换不输出 " + string(proto) + " 节点"
		default:
			return true, ""
		}
	case TargetQuanX:
		switch proto {
		case ProtoSS, ProtoSSR, ProtoVMess, ProtoVLESS, ProtoTrojan, ProtoSOCKS5, ProtoHTTP:
			return true, ""
		default:
			return false, "Quantumult X 暂不支持 " + string(proto) + " 协议"
		}
	case TargetQuan:
		switch proto {
		case ProtoSS, ProtoSSR, ProtoVMess, ProtoHTTP:
			return true, ""
		default:
			return false, "Quantumult 旧版不支持 " + string(proto) + " 协议"
		}
	case TargetClashR:
		switch proto {
		case ProtoSS, ProtoSSR, ProtoVMess, ProtoTrojan, ProtoSOCKS5, ProtoHTTP:
			return true, ""
		default:
			return false, "ClashR 兼容格式不支持 " + string(proto) + " 协议"
		}
	case TargetShadowrocket, TargetV2RayN, TargetV2RayNG, TargetMixed:
		switch proto {
		case ProtoSnell, ProtoMieru:
			return false, "通用 URI 分享链接不支持 " + string(proto) + " 协议"
		default:
			return true, ""
		}
	default:
		return false, "未知目标客户端"
	}
}

// SourceMeta holds subscription-level metadata extracted from upstream headers & body.
type SourceMeta struct {
	Format                string   `json:"format"` // "mihomo", "singbox", "surge", "uri"
	SubscriptionUserinfo  string   `json:"subscriptionUserinfo,omitempty"`
	ProfileUpdateInterval string   `json:"profileUpdateInterval,omitempty"`
	ProfileTitle          string   `json:"profileTitle,omitempty"`
	ContentDisposition    string   `json:"contentDisposition,omitempty"`
	SourceCount           int      `json:"sourceCount"`
	UsedBytes             int64    `json:"usedBytes,omitempty"`
	TotalBytes            int64    `json:"totalBytes,omitempty"`
	ExpireUnix            int64    `json:"expireUnix,omitempty"`
	HasTrafficInfo        bool     `json:"hasTrafficInfo,omitempty"`
	Warnings              []string `json:"warnings,omitempty"`
	DNSRuleSetDropped     bool     `json:"-"`
	warningLog            *warningLog
}

// ECHConfig models Encrypted Client Hello settings across Mihomo, sing-box, Surge, and URIs.
type ECHConfig struct {
	// ImpliedTLS distinguishes an ECH-only Mihomo switch from TLS on the
	// actual transport. Surge cannot add TLS to a plain proxy line.
	ImpliedTLS      bool   `json:"-"`
	HasConfigPath   bool   `json:"-"` // Do not read or forward a local path from an upstream.
	ConfigSet       bool   `json:"-"` // Distinguish an empty static value from DNS discovery.
	Enabled         bool   `json:"enabled"`
	Config          string `json:"config,omitempty"`          // Raw base64 ECHConfigList or PEM block
	QueryServerName string `json:"queryServerName,omitempty"` // Domain for DNS HTTPS record dynamic discovery
}

func (e ECHConfig) validMihomoConfig() bool {
	if strings.TrimSpace(e.Config) == "" {
		return !e.ConfigSet || strings.TrimSpace(e.QueryServerName) != ""
	}
	if strings.Contains(e.Config, "-----BEGIN") && !e.validSingBoxConfig() {
		return false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(e.ToBase64())
	return err == nil && len(raw) > 0
}

const echPEMType = "ECH CONFIGS"

func decodeECHPEM(raw string) []byte {
	const begin = "-----BEGIN " + echPEMType + "-----"
	if !strings.HasPrefix(raw, begin) || strings.Contains(raw[len(begin):], "-----BEGIN") {
		return nil
	}
	block, rest := pem.Decode([]byte(raw))
	if block == nil || block.Type != echPEMType || len(bytes.TrimSpace(rest)) != 0 {
		return nil
	}
	return block.Bytes
}

// ToBase64 normalizes a PEM block or raw Base64 ECHConfigList.
func (e ECHConfig) ToBase64() string {
	if len(e.Config) > MaxNodeECHConfigBytes {
		return ""
	}
	raw := strings.TrimSpace(e.Config)
	if strings.Contains(raw, "-----BEGIN") {
		return base64.StdEncoding.EncodeToString(decodeECHPEM(raw))
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, raw)
}

func (e ECHConfig) configBytes() []byte {
	if len(e.Config) > MaxNodeECHConfigBytes {
		return nil
	}
	if raw := strings.TrimSpace(e.Config); strings.Contains(raw, "-----BEGIN") {
		return decodeECHPEM(raw)
	}
	b64 := e.ToBase64()
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(b64)
	}
	if err != nil {
		return nil
	}
	return raw
}

// ToPEMLines emits a canonical PEM block with 64 Base64 characters per line.
// Empty configuration enables discovery via DNS, so it has no lines.
func (e ECHConfig) ToPEMLines() []string {
	raw := e.configBytes()
	if len(raw) == 0 {
		return nil
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: echPEMType, Bytes: raw})
	return strings.Split(strings.TrimSpace(string(encoded)), "\n")
}

// Charge an upper bound on canonical PEM lines without decoding or
// allocating. PEM delimiters and padding can only overestimate the cost.
func (e ECHConfig) pemLineBudget() int {
	if e.Config == "" {
		return 0
	}
	size := 0
	for _, r := range e.Config {
		if !unicode.IsSpace(r) {
			size++
		}
	}
	return (size+3+63)/64 + 2
}

type RealityConfig struct {
	MissingKey bool   `json:"-"`
	Enabled    bool   `json:"enabled"`
	PublicKey  string `json:"publicKey,omitempty"`
	ShortID    string `json:"shortId,omitempty"`
	SpiderX    string `json:"spiderX,omitempty"`
}

// RequestedReality keeps a malformed request distinguishable from plain
// TLS so the pipeline can explain a filtered node even in a URI list.
func RequestedReality(key, shortID, spiderX string) RealityConfig {
	key = strings.TrimSpace(key)
	return RealityConfig{Enabled: key != "", MissingKey: key == "", PublicKey: key, ShortID: shortID, SpiderX: spiderX}
}

func (r RealityConfig) keyError() string {
	if r.MissingKey || r.Enabled && strings.TrimSpace(r.PublicKey) == "" {
		return "REALITY 缺少公钥（pbk / public_key / public-key）"
	}
	if !r.Enabled {
		return ""
	}
	if !validEncodedKey(base64.RawURLEncoding, r.PublicKey, 32) {
		return "REALITY 公钥无效（public-key / pbk / public_key）"
	}
	if len(r.ShortID) > 16 || len(r.ShortID)%2 != 0 {
		return "REALITY 短标识必须是至多 16 位的偶数长度十六进制串（short-id / sid / short_id）"
	}
	if _, err := hex.DecodeString(r.ShortID); err != nil {
		return "REALITY 短标识无效（short-id / sid / short_id）"
	}
	return ""
}

func validEncodedKey(encoding *base64.Encoding, key string, size int) bool {
	if len(key) != encoding.EncodedLen(size) {
		return false
	}
	raw, err := encoding.DecodeString(key)
	return err == nil && len(raw) == size
}

type CamouflageConfig struct {
	Kind     string `json:"kind,omitempty"` // "shadow-tls", "restls"
	Password string `json:"password,omitempty"`
	Version  int    `json:"version,omitempty"`
	Host     string `json:"host,omitempty"`
}

type TLSConfig struct {
	Enabled               bool             `json:"enabled"`
	SNI                   string           `json:"sni,omitempty"`
	ALPN                  []string         `json:"alpn,omitempty"`
	SkipCertVerify        bool             `json:"skipCertVerify,omitempty"`
	SkipCertVerifySet     bool             `json:"-"`
	ClientFingerprint     string           `json:"clientFingerprint,omitempty"`
	LoonProfile           string           `json:"-"` // Original INI profile, distinct from cross-client fingerprints.
	CertFingerprintSHA256 string           `json:"certFingerprintSha256,omitempty"`
	CertPublicKeySHA256   []string         `json:"certPublicKeySha256,omitempty"`
	ECH                   ECHConfig        `json:"ech,omitempty"`
	Reality               RealityConfig    `json:"reality,omitempty"`
	Camouflage            CamouflageConfig `json:"camouflage,omitempty"`
}

type TransportConfig struct {
	Network         string              `json:"network,omitempty"` // "tcp", "ws", "grpc", "h2", "http", "httpupgrade", "xhttp", "quic"
	Path            string              `json:"path,omitempty"`
	Host            string              `json:"host,omitempty"`
	Headers         map[string]string   `json:"headers,omitempty"`
	HTTPPaths       []string            `json:"-"`
	HTTPHeaders     map[string][]string `json:"-"`
	HTTPMethod      string              `json:"-"`
	VMessHeaderType string              `json:"-"`
	ServiceName     string              `json:"serviceName,omitempty"`
	XHTTPMode       string              `json:"xhttpMode,omitempty"`
	XHTTPExtra      map[string]any      `json:"xhttpExtra,omitempty"`

	// LiteralWSPath identifies clients whose WS path is not a URL reference.
	LiteralWSPath            bool   `json:"-"`
	MaxEarlyData             uint32 `json:"maxEarlyData,omitempty"`
	EarlyDataHeaderName      string `json:"earlyDataHeaderName,omitempty"`
	V2RayHTTPUpgradeFastOpen bool   `json:"-"`
}

type MuxConfig struct {
	OnlyTCP        bool   `json:"onlyTCP,omitempty"`
	Enabled        bool   `json:"enabled"`
	Protocol       string `json:"protocol,omitempty"` // "smux", "yamux", "h2mux"
	MaxConnections int    `json:"maxConnections,omitempty"`
	MinStreams     int    `json:"minStreams,omitempty"`
	MaxStreams     int    `json:"maxStreams,omitempty"`
	Padding        bool   `json:"padding,omitempty"`
}

type WireGuardPeer struct {
	Server       string   `json:"server"`
	Port         int      `json:"port"`
	PublicKey    string   `json:"publicKey"`
	PreSharedKey string   `json:"preSharedKey,omitempty"`
	AllowedIPs   []string `json:"allowedIps,omitempty"`
	Reserved     []uint8  `json:"reserved,omitempty"`
}

// ProxyNode is the unified, lossless representation of a single proxy outbound.
type ProxyNode struct {
	Name             string   `json:"name"`
	Protocol         Protocol `json:"protocol"`
	Server           string   `json:"server"`
	Port             int      `json:"port"`
	Ports            string   `json:"ports,omitempty"` // Port-hopping expression e.g. "443,5000-6000"
	UDP              bool     `json:"udp"`
	UDPSet           bool     `json:"-"`
	MihomoUDPDefault bool     `json:"-"` // Preserve an omitted native switch unless the caller overrides it.
	TFO              bool     `json:"tfo,omitempty"`
	TFOSet           bool     `json:"-"`
	MPTCP            bool     `json:"mptcp,omitempty"`
	MPTCPSet         bool     `json:"-"`
	IPVersion        string   `json:"ipVersion,omitempty"`
	DialerProxy      string   `json:"dialerProxy,omitempty"`
	DialerProxyNode  bool     `json:"-"` // The reference is a source outbound tag, including reserved names.
	SourceIndex      int      `json:"-"` // Identifies the subscription that supplied this node.
	SourceName       string   `json:"-"` // Identifies this node before pipeline renaming.
	SourcePosition   int      `json:"-"` // One-based merged input position, including duplicate names.
	InvalidField     string   `json:"-"` // Source field path only. Keep the node for strict filtering and inspection.

	UDPOverTCPVersion uint8 `json:"udpOverTCPVersion,omitempty"` // 0 is disabled. Resolve source defaults during parsing.

	// Common credentials
	UUID              string `json:"uuid,omitempty"`
	Password          string `json:"password,omitempty"`
	Username          string `json:"username,omitempty"`
	Cipher            string `json:"cipher,omitempty"`
	AlterID           int    `json:"alterId,omitempty"`
	Flow              string `json:"flow,omitempty"`
	PacketEncoding    string `json:"packetEncoding,omitempty"`
	PacketEncodingSet bool   `json:"-"` // sing-box distinguishes a string from an absent or null value.

	// SS / SSR plugins & obfuscation
	Plugin            string         `json:"plugin,omitempty"`
	PluginOpts        map[string]any `json:"pluginOpts,omitempty"`
	PluginRawOptions  string         `json:"-"`
	PluginFromSingBox bool           `json:"-"`
	PluginFromSIP003  bool           `json:"-"`
	SSRProtocol       string         `json:"ssrProtocol,omitempty"`
	SSRProtocolParam  string         `json:"ssrProtocolParam,omitempty"`
	SSRObfs           string         `json:"ssrObfs,omitempty"`
	SSRObfsParam      string         `json:"ssrObfsParam,omitempty"`

	SingBox    *SingBoxOptions    `json:"-"`
	AnyTLSIdle *AnyTLSIdleOptions `json:"-"`

	// Hysteria / Hysteria2 / TUIC
	HopInterval         string `json:"hopInterval,omitempty"` // Exact duration, including sub-second precision.
	HopIntervalMax      string `json:"hopIntervalMax,omitempty"`
	InvalidGeckoSize    string `json:"-"` // Name of a malformed packet size, never its value.
	GeckoMinPacketSize  int    `json:"geckoMinPacketSize,omitempty"`
	GeckoMaxPacketSize  int    `json:"geckoMaxPacketSize,omitempty"`
	UpBandwidthSource   string `json:"-"` // Retain spelling and explicit zero separately from the normalized value.
	DownBandwidthSource string `json:"-"`
	HopIntervalSeconds  int    `json:"hopIntervalSeconds,omitempty"`
	UpMbps              int    `json:"upMbps,omitempty"`
	DownMbps            int    `json:"downMbps,omitempty"`
	UpBandwidth         string `json:"upBandwidth,omitempty"`
	DownBandwidth       string `json:"downBandwidth,omitempty"`
	Obfs                string `json:"obfs,omitempty"` // "salamander", "gecko"
	ObfsPassword        string `json:"obfsPassword,omitempty"`
	AuthString          string `json:"authString,omitempty"`
	AuthBase64          string `json:"authBase64,omitempty"` // Non-UTF-8 Hysteria v1 auth bytes.
	CongestionControl   string `json:"congestionControl,omitempty"`
	UDPRelayMode        string `json:"udpRelayMode,omitempty"`
	ZeroRTTHandshake    bool   `json:"zeroRttHandshake,omitempty"`
	ZeroRTTSet          bool   `json:"-"`
	Heartbeat           string `json:"heartbeat,omitempty"`
	Token               string `json:"token,omitempty"`

	// WireGuard
	PrivateKey     string          `json:"privateKey,omitempty"`
	PublicKey      string          `json:"publicKey,omitempty"`
	PreSharedKey   string          `json:"preSharedKey,omitempty"`
	LocalAddresses []string        `json:"localAddresses,omitempty"`
	FlatAllowedIPs []string        `json:"flatAllowedIps,omitempty"` // Mihomo flat peer only, nil means absent.
	Reserved       []uint8         `json:"reserved,omitempty"`
	MTU            int             `json:"mtu,omitempty"`
	Peers          []WireGuardPeer `json:"peers,omitempty"`

	// Snell / Mieru
	SnellVersion        int    `json:"snellVersion,omitempty"`
	SnellDefaultV1      bool   `json:"-"` // Preserve an omitted version when returning to Mihomo.
	SnellObfsURI        string `json:"-"`
	SnellMode           string `json:"-"`
	SnellUserKey        string `json:"-"`
	SnellReuse          bool   `json:"-"`
	MieruHandshakeMode  string `json:"-"`
	MieruTrafficPattern string `json:"-"`
	MieruTransport      string `json:"mieruTransport,omitempty"`
	Multiplexing        string `json:"multiplexing,omitempty"`

	TLS       TLSConfig       `json:"tls"`
	Transport TransportConfig `json:"transport"`
	Mux       MuxConfig       `json:"mux"`

	// ExtraMihomo preserves additional sanitized Mihomo-specific keys on Mihomo round-trips.
	ExtraMihomo map[string]any `json:"-"`
}

// DNSServer represents a parsed upstream DNS server endpoint.
type DNSServer struct {
	Raw      string `json:"raw"`
	Type     string `json:"type"` // "udp", "tcp", "tls", "https", "quic", "h3", "local"
	Host     string `json:"host"`
	Port     int    `json:"port,omitempty"`
	Path     string `json:"path,omitempty"` // URL-escaped HTTP path
	RawQuery string `json:"rawQuery,omitempty"`
	IsIP     bool   `json:"isIp"`
	Detour   string `json:"detour,omitempty"` // "direct" or "proxy"
	// DetourTag retains an explicitly named sing-box outbound for same-client rendering.
	DetourTag string `json:"detourTag,omitempty"`
	// DetourNode marks references to source outbounds that must survive filtering.
	DetourNode bool `json:"-"`
	// DetourGroup marks a source group mapped to a member or rendered group.
	DetourGroup bool `json:"-"`
	// UnresolvedTag retains a native Mihomo fragment without a source node or group.
	UnresolvedTag string `json:"-"`
	// ECS is scoped to one resolver, including when two entries share an address.
	ClientSubnet         string `json:"-"`
	OverrideClientSubnet bool   `json:"-"`
}

// HasNonDirectFragment reports any resolver fragment beyond a standalone
// DIRECT marker. Some options exist only in the raw address.
func (s DNSServer) HasNonDirectFragment() bool {
	_, fragment, ok := strings.Cut(s.Raw, "#")
	if !ok || fragment == "" {
		return false
	}
	decoded, err := url.PathUnescape(fragment)
	return err != nil || s.Detour != "direct" || !strings.EqualFold(strings.TrimSpace(decoded), "DIRECT")
}

// DNSPolicyRule maps a domain pattern or geosite/rule-set to direct/remote/custom DNS servers.
type DNSPolicyRule struct {
	MatchType string      `json:"matchType"` // "domain", "domain_suffix", "domain_keyword", "geosite"
	Pattern   string      `json:"pattern"`
	Servers   []DNSServer `json:"servers"`
}

// DNSProxyTag is the native proxy keyword when no source node or group owns it.
const DNSProxyTag = "PROXY"

// MaxDNSGroupDepth counts the DNS-referenced root as the first level.
const MaxDNSGroupDepth = 8

// DNSGroupActions records lossy group conversions without exposing source names.
type DNSGroupActions struct {
	LostOptions   string // Fixed, deduplicated field names only, never option values.
	Rebuilt       bool
	Single        bool
	Primary       bool
	Direct        bool
	DepthFallback bool
}

// DNSDialerTarget binds an explicit DNS detour to a concrete
// control outbound from the selected source. Invalid never includes values.
type DNSDialerTarget struct {
	SystemOnly bool // Referenced only by sing-box local transports.
	Standalone bool // Referenced by a Mihomo resolver outside of any group.
	Name       string
	Invalid    string
}

// SemanticDNS holds the extracted and validated private/encrypted DNS topology from the source profile.
type SemanticDNS struct {
	HasSourceDNS       bool                       `json:"hasSourceDns"`
	NativeRCode        bool                       `json:"-"` // A native rcode:// response must not turn into an upstream query.
	DroppedPolicies    int                        `json:"-"`
	InvalidPolicyNames int                        `json:"-"` // Native rendering diagnoses these on the raw keys.
	DroppedResolvers   bool                       `json:"-"`
	LostNameservers    bool                       `json:"-"` // An explicit primary pool lost every entry.
	EmptyNameserver    bool                       `json:"-"` // Omit an empty primary list when enabling native DNS.
	LostFinalResolver  bool                       `json:"-"` // A selected sing-box server cannot be used as a global resolver.
	SourceIndex        int                        `json:"-"`
	SourceNodeCounts   map[string]int             `json:"-"`
	SourceGroupNames   map[string]bool            `json:"-"`
	SourceDNSGroups    []ProxyGroup               `json:"-"`
	DNSDialers         map[string]DNSDialerTarget `json:"-"`
	// NestedDNSGroups holds descendants reachable within MaxDNSGroupDepth.
	NestedDNSGroups map[string]ProxyGroup `json:"-"`
	// DNSGroupTargets maps source group names to restored selectors or unique leaves.
	DNSGroupTargets map[string]string `json:"-"`
	GroupActions    DNSGroupActions   `json:"-"`
	ProxySelector   string            `json:"-"`
	Strategy        string            `json:"strategy,omitempty"`
	UnknownStrategy bool              `json:"-"`
	IPv6            bool              `json:"-"`
	IPv6Set         bool              `json:"-"`
	// Settings-only sources must not mask a later resolver pool.
	DefaultsOnly bool `json:"-"`
	// Keep original pool roles independent of direct/remote classification.
	Nameservers      []DNSServer       `json:"-"`
	Fallback         []DNSServer       `json:"-"`
	FakeIPRange6     string            `json:"-"`
	FakeIPFilterMode string            `json:"-"`
	ProxyServers     []DNSServer       `json:"-"`
	ProxyPolicies    []DNSPolicyRule   `json:"-"`
	BootstrapServers []DNSServer       `json:"bootstrapServers,omitempty"`
	DirectServers    []DNSServer       `json:"directServers,omitempty"`
	RemoteServers    []DNSServer       `json:"remoteServers,omitempty"`
	FinalServer      *DNSServer        `json:"finalServer,omitempty"`
	Policies         []DNSPolicyRule   `json:"policies,omitempty"`
	Hosts            map[string]string `json:"hosts,omitempty"`
	EnhancedMode     string            `json:"enhancedMode,omitempty"`
	FakeIPRange      string            `json:"fakeIpRange,omitempty"`
	FakeIPFilter     []string          `json:"fakeIpFilter,omitempty"`
	RespectRules     bool              `json:"respectRules,omitempty"`
	RawMihomoDNS     map[string]any    `json:"-"`
	// Resolver options can differ between entries in the same semantic pool.
	HasMihomoOptions         bool `json:"-"`
	InvalidMihomoECS         bool `json:"-"`
	UnsupportedMihomoOptions bool `json:"-"`
	// Native direct-nameserver entries are scoped to Mihomo's direct traffic.
	NativeDirectServers   []DNSServer `json:"-"`
	NativeDirectOnly      bool        `json:"-"` // Prefer a complete DNS source when merging subscriptions.
	ReplacedDirectOnly    bool        `json:"-"` // A complete source superseded a direct-only pool.
	RetainedAuxiliaryOnly bool        `json:"-"` // Earlier bootstrap/proxy pool kept over a later general resolver.
}

// HasUnmappedMihomoECS covers options outside the translated resolver pools.
func (dns *SemanticDNS) HasUnmappedMihomoECS() bool {
	return dns.InvalidMihomoECS || slices.ContainsFunc(dns.NativeDirectServers, func(s DNSServer) bool {
		return s.ClientSubnet != ""
	})
}

func mihomoBuiltinDNSOption(part string) bool {
	key, _, ok := strings.Cut(part, "=")
	if !ok || strings.Contains(part, "&") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "h3", "ecs", "ecs-override", "skip-cert-verify":
		return true
	}
	return false
}

// IsMihomoLiteralDetour recognizes source names containing option separators.
// Built-in resolver options keep their meaning even beside a namesake node.
func (dns *SemanticDNS) IsMihomoLiteralDetour(fragment string) bool {
	return strings.ContainsAny(fragment, "&=") &&
		(dns.SourceNodeCounts[fragment] > 0 || dns.SourceGroupNames[fragment]) &&
		!mihomoBuiltinDNSOption(fragment)
}

const MaxDNSServerBytes = 4096

func ValidMihomoDNSFragment(decoded string) bool {
	return len(decoded) <= MaxDNSServerBytes && strings.Count(decoded, "&") <= 64
}

// SplitMihomoDNSFragment separates a literal source name from the remaining
// options. Both semantic parsing and native rewriting use the same boundaries.
func (dns *SemanticDNS) SplitMihomoDNSFragment(decoded string) (string, []string) {
	if !ValidMihomoDNSFragment(decoded) {
		return "", nil
	}
	decoded = strings.TrimSpace(decoded)
	if dns != nil && dns.IsMihomoLiteralDetour(decoded) {
		return decoded, nil
	}
	parts := strings.Split(decoded, "&")
	if dns == nil || len(parts) < 2 {
		return "", parts
	}
	// Strip built-ins first so a name like HK&TW=one stays intact.
	// Then try other surrounding key=value options in a second linear pass.
	isOption := func(part string) bool {
		return strings.Contains(part, "=") && !dns.IsMihomoLiteralDetour(strings.TrimSpace(part))
	}
	start, end := 0, len(parts)
	for _, option := range []func(string) bool{mihomoBuiltinDNSOption, isOption} {
		previous := end - start
		for start < end && option(parts[start]) {
			start++
		}
		for end > start && option(parts[end-1]) {
			end--
		}
		if start == end || end-start == previous {
			continue
		}
		name := strings.TrimSpace(strings.Join(parts[start:end], "&"))
		if dns.IsMihomoLiteralDetour(name) {
			return name, append(parts[:start], parts[end:]...)
		}
	}
	return "", parts
}

// MaxNodeDiagnostics bounds retained details independently of the input count.
const MaxNodeDiagnostics = 100

// Profile is the parsed representation of one or more merged upstream subscriptions.
type Profile struct {
	// DialerAdapterTypes includes known adapters rejected before target filtering.
	DialerAdapterTypes map[string]string `json:"-"`
	// Retain names needed for dependency resolution beyond the sample limit.
	// INI records only the names referenced by an underlying-proxy.
	RejectedDialerNames []string       `json:"-"`
	DialerGroups        []ProxyGroup   `json:"-"` // Source-local dialer groups, independent of DNS selection.
	Meta                SourceMeta     `json:"meta"`
	Nodes               []ProxyNode    `json:"nodes"`
	DNS                 SemanticDNS    `json:"dns"`
	RejectedCount       int            `json:"-"`
	Rejected            []FilteredNode `json:"-"`
}

// NodeLossWarning quotes a bounded name and never includes raw field values.
func NodeLossWarning(name, reason string) string {
	if name == "" {
		name = "(未命名)"
	}
	return fmt.Sprintf("已跳过节点 %.64q，%s", name, reason)
}

// RejectNode keeps parser failures out of rendering but visible to inspection
// and strict mode. Reasons contain field paths, never untrusted field values.
func (p *Profile) RejectNode(name string, protocol Protocol, reason string) {
	p.Meta.AddWarning(NodeLossWarning(name, reason))
	p.RejectedCount++
	if len(p.Rejected) < MaxNodeDiagnostics {
		p.Rejected = append(p.Rejected, FilteredNode{Name: name, Protocol: protocol, Reason: reason, StrictIncompatible: true})
	} else if name != "" && (p.Meta.Format == "mihomo" || p.Meta.Format == "singbox") {
		p.RejectedDialerNames = append(p.RejectedDialerNames, name)
	}
}

// MihomoGroupOptions holds validated options for source dialer and DNS groups.
// Explicit false and zero must survive a conversion.
type MihomoGroupOptions struct {
	InvalidField   string // Only known group option names, never raw field values.
	DirectDialer   string // Native dialer-proxy on a named direct adapter.
	EmptyFallback  string
	ExcludeFilter  string
	ExcludeType    string
	HashKey        string
	DisableUDP     *bool
	ExpectedStatus *string
	MaxFailedTimes *int
	Hidden         *bool
	Icon           *string
	// Expand only within the selected DNS source, before renaming nodes.
	IncludeAllProxies bool
	Filter            string
	// Kept for native round trips. These are not per-node dial options.
	TFO, MPTCP  *bool
	Interface   *string
	RoutingMark *int
}

// SingBoxDialerOptions distinguishes literal source tags from built-ins.
// Options holds only validated dialer fields. Resolver is resolved locally
// before merging sources so equal DNS tags cannot cross subscription boundaries.
type SingBoxDialerOptions struct {
	Options     map[string]any
	Resolver    *DNSServer
	Invalid     string
	MihomoLoss  string
	SingBoxLoss string // Native Mihomo option outside the representable sing-box range.
	// MihomoDirect contains only equivalent fields of a native direct proxy.
	MihomoDirect map[string]any
}

// ProxyGroup represents a compiled client policy group.
type ProxyGroup struct {
	Name        string                `json:"name"`
	Type        string                `json:"type"` // "select" (default), "url-test", "fallback", "load-balance"
	Proxies     []string              `json:"proxies"`
	URL         string                `json:"url,omitempty"`
	Interval    int                   `json:"interval,omitempty"`
	Timeout     int                   `json:"timeout,omitempty"`
	Tolerance   int                   `json:"tolerance,omitempty"`
	Strategy    string                `json:"strategy,omitempty"`
	Lazy        bool                  `json:"lazy,omitempty"`
	LazySet     bool                  `json:"-"`
	UseProvider bool                  `json:"-"`
	Default     string                `json:"-"`
	Mihomo      MihomoGroupOptions    `json:"-"`
	SingBox     *SingBoxDialerOptions `json:"-"`
	// CustomSelection marks source selector settings lost when rebuilding a DNS group.
	CustomSelection bool `json:"-"`
}

// HasSelectionOptions distinguishes a real singleton from a selector
// whose effective members, default or behavior depend on source options.
func (g ProxyGroup) HasSelectionOptions() bool {
	return g.Default != "" || g.Mihomo != (MihomoGroupOptions{}) || g.URL != "" ||
		g.Interval != 0 || g.LazySet || g.Timeout != 0 || g.SingBox != nil && len(g.SingBox.Options) > 0
}

// Rule represents a single compiled routing rule.
type Rule struct {
	Type      string `json:"type"` // "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "IP-CIDR", "IP-CIDR6", "GEOIP", "RULE-SET", "PROCESS-NAME", "DST-PORT", "MATCH"
	Payload   string `json:"payload,omitempty"`
	Target    string `json:"target"`
	NoResolve bool   `json:"noResolve,omitempty"`
}

// RemoteRuleSet represents a binary/remote rule-set reference (.mrs / .srs / RULE-SET URL).
type RemoteRuleSet struct {
	Tag        string `json:"tag"`
	Behavior   string `json:"behavior"` // "domain", "ipcidr", "classical"
	MihomoURL  string `json:"mihomoUrl,omitempty"`
	SingBoxURL string `json:"singBoxUrl,omitempty"`
	SurgeURL   string `json:"surgeUrl,omitempty"`
	Target     string `json:"target"`
}

// CompiledPlan is the complete, target-ready plan combining filtered nodes, DNS, groups, and rules.
type CompiledPlan struct {
	Target         Target          `json:"target"`
	Meta           SourceMeta      `json:"meta"`
	Nodes          []ProxyNode     `json:"nodes"`
	FilteredOut    []FilteredNode  `json:"filteredOut,omitempty"`
	DNS            SemanticDNS     `json:"dns"`
	DNSPreserved   bool            `json:"dnsPreserved"`
	ECHNodeCount   int             `json:"echNodeCount"`
	Groups         []ProxyGroup    `json:"groups"`
	Rules          []Rule          `json:"rules"`
	RemoteRuleSets []RemoteRuleSet `json:"remoteRuleSets,omitempty"`
	ProviderMode   bool            `json:"providerMode,omitempty"`
	ProviderURLs   []string        `json:"providerUrls,omitempty"`
	PrimaryGroup   string          `json:"primaryGroup,omitempty"`
}

// FilteredNode records a node omitted due to target protocol incompatibility.
type FilteredNode struct {
	Name               string   `json:"name"`
	Protocol           Protocol `json:"protocol"`
	Reason             string   `json:"reason"`
	Code               string   `json:"code,omitempty"`
	StrictIncompatible bool     `json:"-"`
	DialerLoss         bool     `json:"-"`
}

// ConversionOptions specifies all user-controlled parameters for a /sub request.
type ConversionOptions struct {
	Target         Target
	SourceURLs     []string // HTTP(S) subscription URLs or inline share URIs
	ConfigURL      string   // Optional remote .ini URL
	Include        string
	Exclude        string
	Emoji          bool
	UDP            *bool
	SkipCertVerify *bool
	TFO            *bool
	Sort           bool
	NodeListOnly   bool
	AppendType     bool
	Preserve       bool // Default true: preserve/translate airport private DNS & ECH
	StrictDNS      bool // strict=1: reject dropped source DNS policies for text profiles
	ProviderMode   bool // mode=provider: emit client-direct proxy-providers / policy-path wrapper
	RuleSetMode    bool // rule_set=1: emit modern .mrs / .srs binary rule-set references when using default rules
	Filename       string
}

// ShareTLSIncompatibility describes TLS settings that portable proxy URLs omit.
func ShareTLSIncompatibility(n ProxyNode) string {
	if !n.TLS.Enabled {
		return ""
	}
	switch n.Protocol {
	case ProtoSOCKS5:
		return "SOCKS5 分享链接无法保留 TLS"
	case ProtoHTTP:
		if (n.TLS.SNI != "" && !strings.EqualFold(n.TLS.SNI, n.Server)) || n.TLS.SkipCertVerify ||
			n.TLS.ClientFingerprint != "" || len(n.TLS.ALPN) != 0 || n.TLS.ECH.Enabled || n.TLS.Reality.Enabled {
			return "HTTPS 代理分享链接无法保留自定义 TLS 设置"
		}
	}
	return ""
}

// PacketEncodingDisabled reports an explicit opt-out of sing-box VLESS's XUDP default.
func (n *ProxyNode) PacketEncodingDisabled() bool {
	return n.Protocol == ProtoVLESS && n.PacketEncodingSet && n.PacketEncoding == ""
}

// CanonicalPacketEncoding maps Mihomo's packet alias to the spelling used
// by sing-box and share links. Empty and unknown values are never emitted.
func (n *ProxyNode) CanonicalPacketEncoding() string {
	switch n.PacketEncoding {
	case "xudp", "packetaddr":
		return n.PacketEncoding
	case "packet":
		return "packetaddr"
	default:
		return ""
	}
}

// WireGuardShareIncompatibility reports endpoint settings that the supported
// WireGuard share-link representation cannot encode.
func WireGuardShareIncompatibility(n ProxyNode) string {
	if n.Protocol != ProtoWireGuard {
		return ""
	}
	if len(n.Peers) > 1 || WireGuardHost(n.Server) == "" || n.Port < 1 || n.Port > 65535 {
		return "分享链接需要单个完整的 WireGuard 对端地址"
	}
	if len(n.Reserved) != 0 {
		return "WireGuard 分享链接无法保留 reserved 字节"
	}
	if n.FlatAllowedIPs != nil {
		return "WireGuard 分享链接无法保留顶层 allowed-ips"
	}
	if len(n.Peers) == 1 {
		peer := n.Peers[0]
		if len(peer.AllowedIPs) != 0 || len(peer.Reserved) != 0 {
			return "WireGuard 分享链接无法保留对端的 allowed-ips 或 reserved"
		}
		if WireGuardHost(peer.Server) != WireGuardHost(n.Server) || peer.Port != n.Port || peer.PublicKey != n.PublicKey || peer.PreSharedKey != n.PreSharedKey {
			return "WireGuard 分享链接无法保留与顶层不同的对端参数"
		}
	}
	return ""
}

const InvalidWireGuardAllowedIPs = "WireGuard 对端 allowed-ips 没有有效前缀，已跳过该节点"

func (n ProxyNode) wireGuardEndpointPeers() []WireGuardPeer {
	if len(n.Peers) != 0 {
		return n.Peers
	}
	return []WireGuardPeer{{Server: n.Server, Port: n.Port, PublicKey: n.PublicKey, PreSharedKey: n.PreSharedKey}}
}

func (n ProxyNode) wireGuardKeyError() string {
	if !validEncodedKey(base64.StdEncoding, n.PrivateKey, 32) {
		return "WireGuard 私钥无效（private-key / private_key）"
	}
	for _, peer := range n.wireGuardEndpointPeers() {
		if !validEncodedKey(base64.StdEncoding, peer.PublicKey, 32) {
			return "WireGuard 对端公钥无效（public-key / public_key）"
		}
		if peer.PreSharedKey != "" && !validEncodedKey(base64.StdEncoding, peer.PreSharedKey, 32) {
			return "WireGuard 对端预共享密钥无效（pre-shared-key / pre_shared_key）"
		}
	}
	return ""
}

// WireGuardEndpointIncompatibility checks the peer information needed by a client.
func WireGuardEndpointIncompatibility(n ProxyNode) string {
	if n.Protocol != ProtoWireGuard {
		return ""
	}
	if why := n.wireGuardKeyError(); why != "" {
		return why
	}
	for _, peer := range n.wireGuardEndpointPeers() {
		if peer.AllowedIPs != nil && len(peer.AllowedIPs) == 0 {
			return InvalidWireGuardAllowedIPs
		}
		for _, prefix := range peer.AllowedIPs {
			if _, err := netip.ParsePrefix(prefix); err != nil {
				return "WireGuard 对端 allowed-ips 包含无效前缀"
			}
		}
		if WireGuardHost(peer.Server) == "" || peer.Port < 1 || peer.Port > 65535 {
			return "WireGuard 需要完整的对端地址和端口"
		}
	}
	return ""
}

// RealityIncompatibility only permits formats that carry the REALITY key
// and short ID for the given protocol. Ordinary TLS is not interchangeable.
func RealityIncompatibility(target Target, n ProxyNode) string {
	if reason := n.TLS.Reality.keyError(); reason != "" {
		return reason
	}
	if !n.TLS.Reality.Enabled {
		return ""
	}
	switch target {
	case TargetClash, TargetStash, TargetSingBox:
		if n.Protocol == ProtoVMess || n.Protocol == ProtoVLESS || n.Protocol == ProtoTrojan {
			return ""
		}
	case TargetQuanX:
		if n.Protocol == ProtoVMess || n.Protocol == ProtoVLESS {
			return ""
		}
	case TargetLoon:
		if n.Protocol == ProtoVLESS {
			return ""
		}
	case TargetMixed, TargetShadowrocket, TargetV2RayN, TargetV2RayNG:
		if n.Protocol == ProtoVLESS || n.Protocol == ProtoTrojan {
			return ""
		}
	}
	return string(target) + " 无法保留 " + string(n.Protocol) + " 的 REALITY 设置"
}

// UDPOverTCPEnabled respects a TCP-only source and explicit user overrides.
func (n *ProxyNode) UDPOverTCPEnabled() bool {
	return n.UDPOverTCPVersion != 0 && (!n.UDPSet || n.UDP)
}

// Request options can also be present on an HTTP proxy without a V2Ray transport.
func requestIncompatibility(target Target, n *ProxyNode) string {
	tr := n.Transport
	shareEarlyData := IsURIListTarget(target) && tr.Network == "ws" &&
		(tr.EarlyDataHeaderName == "" || strings.EqualFold(tr.EarlyDataHeaderName, "Sec-WebSocket-Protocol"))
	if tr.MaxEarlyData > 0 && !(shareEarlyData || target == TargetClash && (tr.Network == "ws" || tr.Network == "httpupgrade") ||
		target == TargetSingBox && tr.Network == "ws") {
		return string(target) + " 无法等价保留 WebSocket 首包设置"
	}
	yaml := target == TargetClash || target == TargetStash || target == TargetClashR
	methodSupported := tr.Network == "http" && (yaml || target == TargetSingBox) ||
		tr.Network == "h2" && target == TargetSingBox
	if tr.HTTPMethod != "" && !strings.EqualFold(tr.HTTPMethod, "GET") && !methodSupported {
		if yaml && tr.Network == "h2" {
			return string(target) + " 无法等价保留 H2 请求方法（h2-opts.method）"
		}
		return string(target) + " 无法等价保留 HTTP 请求方法"
	}
	if tr.Network == "xhttp" && target != TargetClash && (len(tr.Headers) > 0 || len(tr.HTTPHeaders) > 0) {
		return string(target) + " 无法等价保留 xhttp 自定义请求头"
	}
	if target == TargetSingBox {
		return ""
	}
	if n.Protocol == ProtoHTTP && tr.Path != "" {
		return string(target) + " 无法等价保留 HTTP 代理请求路径"
	}
	headerReason := " 无法等价保留自定义请求头"
	if yaml && tr.Network == "h2" {
		headerReason = " 无法等价保留 H2 自定义请求头（h2-opts.headers）"
	}
	if tr.Network == "h2" || !yaml && (n.Protocol == ProtoHTTP || tr.Network == "ws" || tr.Network == "http" || tr.Network == "httpupgrade") {
		for key := range tr.Headers {
			if n.Protocol == ProtoHTTP || !strings.EqualFold(key, "host") {
				return string(target) + headerReason
			}
		}
	}
	if !(yaml && tr.Network == "http") {
		for key, values := range tr.HTTPHeaders {
			if tr.Network == "h2" && !strings.EqualFold(key, "host") && len(values) > 0 {
				return string(target) + headerReason
			}
			if len(values) > 1 {
				return string(target) + " 无法等价保留多值请求头"
			}
		}
	}
	return ""
}

func quicTLSIncompatibility(target Target, n ProxyNode) string {
	if n.Transport.Network == "quic" && (target == TargetSingBox || IsURIListTarget(target)) &&
		!n.TLS.Enabled && !n.TLS.Reality.Enabled {
		return string(target) + " quic 传输需要 TLS"
	}
	return ""
}

// TransportIncompatibility reports transport settings the target cannot encode.
func TransportIncompatibility(target Target, n ProxyNode) string {
	network := n.Transport.Network
	if n.Protocol == ProtoMieru && target == TargetLoon &&
		(n.Port <= 0 || n.Ports != "" || n.MieruTransport != "" && !strings.EqualFold(n.MieruTransport, "tcp")) {
		return "Loon Mieru 仅支持单个 TCP 端口"
	}
	if why := quicTLSIncompatibility(target, n); why != "" {
		return why
	}
	if n.UDPOverTCPEnabled() {
		if target == TargetSingBox && n.Mux.Enabled {
			return "sing-box 无法同时保留 UDP over TCP 与 multiplex"
		}
		socks := n.Protocol == ProtoSOCKS5 || n.Protocol == ProtoSOCKS4 || n.Protocol == ProtoSOCKS4A
		supported := target == TargetSingBox && (n.Protocol == ProtoSS || socks) || target == TargetClash && n.Protocol == ProtoSS
		if n.UDPOverTCPVersion > 2 || !supported {
			return string(target) + " 无法等价保留该节点的 UDP over TCP 设置"
		}
	}
	if reason := requestIncompatibility(target, &n); reason != "" {
		return reason
	}
	if n.Protocol == ProtoHysteria && n.AuthBase64 != "" && target != TargetSingBox && target != TargetClash {
		return string(target) + " 无法等价保留 Hysteria 二进制认证字段"
	}
	if n.Protocol == ProtoTUIC && n.Heartbeat != "" && target == TargetSingBox {
		if _, ok := SingBoxTUICHeartbeat(n.Heartbeat); !ok {
			return "sing-box 的 TUIC 心跳间隔需要为有效的正时长"
		}
	}
	if n.Transport.VMessHeaderType != "" && !IsURIListTarget(target) {
		return string(target) + " 无法等价保留 VMess 传输头设置"
	}
	if network == "" || network == "tcp" && n.Protocol != ProtoHysteria {
		return ""
	}
	if n.Protocol == ProtoHysteria {
		if network == "udp" || (target == TargetClash || target == TargetStash || IsURIListTarget(target)) && (network == "faketcp" || network == "wechat-video") {
			return ""
		}
		return string(target) + " 无法等价保留 " + string(n.Protocol) + " 的 " + network + " 传输"
	}
	isV2Ray := n.Protocol == ProtoVMess || n.Protocol == ProtoVLESS || n.Protocol == ProtoTrojan
	switch target {
	case TargetClash, TargetStash, TargetClashR, TargetSingBox:
		if isV2Ray {
			switch network {
			case "ws", "h2", "http":
				return ""
			case "quic":
				if target == TargetSingBox {
					return ""
				}
			case "grpc", "httpupgrade":
				if target != TargetClashR {
					return ""
				}
			case "xhttp":
				if target == TargetClash {
					return ""
				}
			}
		}
	case TargetSurge6, TargetSurge4, TargetSurfboard:
		if network == "ws" && (n.Protocol == ProtoVMess || n.Protocol == ProtoTrojan) {
			return ""
		}
	case TargetLoon:
		if (network == "ws" || network == "http") && (n.Protocol == ProtoVMess || n.Protocol == ProtoVLESS || n.Protocol == ProtoTrojan) {
			return ""
		}
	case TargetQuanX:
		if network == "ws" && (n.Protocol == ProtoVMess || n.Protocol == ProtoVLESS) {
			return ""
		}
	case TargetShadowrocket, TargetV2RayN, TargetV2RayNG, TargetMixed:
		if isV2Ray && (network != "xhttp" || n.Protocol != ProtoVMess) {
			return ""
		}
	case TargetQuan:
		if isV2Ray && network != "xhttp" {
			return ""
		}
	default:
		return ""
	}
	return string(target) + " 无法等价保留 " + string(n.Protocol) + " 的 " + network + " 传输"
}

// ObfsHost returns the effective simple-obfs host for structured output.
func (n ProxyNode) ObfsHost() string {
	if host, exists := n.PluginOpts["host"]; exists {
		if host == nil {
			return ""
		}
		return fmt.Sprint(host)
	}
	if n.PluginFromSIP003 {
		return "cloudfront.net"
	}
	return ""
}

// SurgeSnellVersion is the explicit version emitted in Surge-style INI
// profiles. The converter historically treats an unspecified INI version
// as v4. The Mihomo parser already resolves its own default to v1.
func (n ProxyNode) SurgeSnellVersion() int {
	if n.SnellVersion == 0 {
		return 4
	}
	return n.SnellVersion
}

func snellIncompatibility(target Target, n ProxyNode) string {
	if target == TargetSurge6 || target == TargetSurge4 || target == TargetSurfboard {
		if n.SnellVersion < 0 || n.SnellVersion > 6 {
			return string(target) + " 不支持此 Snell 版本"
		}
	}
	if target == TargetClash || target == TargetStash {
		if n.SnellVersion < 0 || n.SnellVersion >= 6 {
			return string(target) + " 不支持该 Snell 版本，仅支持缺省或版本 1 至 5"
		}
		if n.SnellVersion < 3 && n.UDPSet && n.UDP {
			return string(target) + " 的 Snell 缺省版本、v1 和 v2 不支持 UDP"
		}
	}
	if n.Password == "" {
		return "Snell 缺少 PSK"
	}
	switch n.Plugin {
	case "", "none", "http", "tls":
	default:
		return "Snell 混淆模式 obfs_mode 无效"
	}
	if target != TargetSingBox && (n.SnellUserKey != "" || n.SnellMode != "") {
		return string(target) + " 无法保留 sing-box Snell 的用户密钥或流量整形设置"
	}
	if target != TargetLoon && n.SnellObfsURI != "" && n.SnellObfsURI != "/" {
		return string(target) + " 无法保留 Snell HTTP 混淆路径"
	}
	if target == TargetSurfboard {
		if n.SnellVersion == 5 && n.Plugin == "tls" {
			return "Surfboard 无法保留此 Snell 版本或混淆方式"
		}
		if n.SnellVersion == 6 && (len(n.Password) < 12 || len(n.Password) > 255 || n.Plugin != "" && n.Plugin != "none") {
			return "Surfboard Snell v6 需要 12 至 255 字节的 PSK 且不支持混淆"
		}
	}
	if target != TargetSingBox && target != TargetLoon {
		return ""
	}
	if n.TLS.Enabled {
		return string(target) + " 无法保留 Snell 的额外 TLS 设置"
	}
	if n.SnellVersion == 6 && target == TargetSingBox {
		if len(n.Password) < 12 || len(n.Password) > 255 || (n.Plugin != "" && n.Plugin != "none") {
			return "sing-box Snell v6 需要 12 至 255 字节的 PSK 且不支持 HTTP 混淆"
		}
		switch n.SnellMode {
		case "", "default", "unshaped", "unsafe-raw":
			return ""
		default:
			return "sing-box 无法识别 Snell v6 流量整形模式"
		}
	}
	if (n.SnellVersion != 4 && n.SnellVersion != 5) || n.SnellMode != "" {
		return string(target) + " 无法保留此 Snell 版本或流量整形模式"
	}
	if n.Plugin == "tls" && target != TargetSingBox {
		return string(target) + " 仅支持 Snell HTTP 混淆"
	}
	if n.SnellObfsURI != "" && !strings.HasPrefix(n.SnellObfsURI, "/") {
		return "Snell HTTP 混淆路径必须以 / 开头"
	}
	return ""
}

// RequiresTLS identifies protocols for which share links cannot opt out of TLS.
func (p Protocol) RequiresTLS() bool {
	switch p {
	case ProtoTrojan, ProtoHysteria, ProtoHysteria2, ProtoTUIC, ProtoAnyTLS:
		return true
	}
	return false
}

// SingBoxSupportsTLS reports which outbound schemas have a top-level tls field.
// TLS inside a Shadowsocks plugin is independent of this field.
func SingBoxSupportsTLS(protocol Protocol) bool {
	switch protocol {
	case ProtoHTTP, ProtoVMess, ProtoVLESS:
		return true
	}
	return protocol.RequiresTLS()
}

// SingBoxTUICHeartbeat preserves sub-millisecond durations and gives bare
// millisecond counts a unit before checking the time.Duration range.
func SingBoxTUICHeartbeat(raw string) (string, bool) {
	if _, err := strconv.ParseInt(raw, 10, 64); err == nil {
		raw += "ms"
	}
	d, err := ParseSingBoxDuration(raw)
	return raw, err == nil && d > 0
}

// TUICHeartbeatMillis accepts the integer milliseconds used by Mihomo and
// sing-box durations that can be represented without rounding.
func TUICHeartbeatMillis(raw string) (int64, bool) {
	if ms, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return ms, ms > 0
	}
	d, err := ParseSingBoxDuration(raw)
	if err != nil || d <= 0 || d%time.Millisecond != 0 {
		return 0, false
	}
	return d.Milliseconds(), true
}

// ShareCarriesECH follows the URI protocols that write both ECH parameters.
// An enabled switch without a config or a query name has no URI equivalent.
func ShareCarriesECH(n ProxyNode) bool {
	if !n.TLS.ECH.Enabled || (n.TLS.ECH.ToBase64() == "" && strings.TrimSpace(n.TLS.ECH.QueryServerName) == "") {
		return false
	}
	switch n.Protocol {
	case ProtoVLESS, ProtoTrojan, ProtoHysteria, ProtoHysteria2, ProtoTUIC, ProtoAnyTLS:
		return true
	}
	return false
}

// VMessSecurity returns the portable method name. Surge spells the same VMess
// method with an extra "ietf"; this is not a Shadowsocks cipher mapping.
func (n ProxyNode) VMessSecurity() string {
	switch method := strings.ToLower(n.Cipher); method {
	case "":
		return "auto"
	case "chacha20-ietf-poly1305":
		return "chacha20-poly1305"
	default:
		return method
	}
}

// CanonicalVisionFlow normalizes recognized names for YAML and INI profiles.
// Preserve extension suffixes verbatim and keep sing-box's exact match separate.
func CanonicalVisionFlow(flow string) string {
	trimmed := strings.TrimSpace(flow)
	switch lower := strings.ToLower(trimmed); lower {
	case "vision", "vision-udp443", "xtls-rprx-vision", "xtls-rprx-vision-udp443":
		return lower
	}
	return trimmed
}

// MihomoIgnoresFlow matches NewVless's byte-length check. Short spellings
// round-trip as metadata but do not activate Vision or its prerequisites.
func (n *ProxyNode) MihomoIgnoresFlow(target Target) bool {
	return (target == TargetClash || target == TargetStash) && n.Protocol == ProtoVLESS &&
		n.Flow != "" && len(CanonicalVisionFlow(n.Flow)) < len("xtls-rprx-vision")
}

func visionIncompatibility(target Target, n ProxyNode) string {
	if n.Flow == "" || n.MihomoIgnoresFlow(target) {
		return ""
	}
	switch {
	case target == TargetSingBox:
		if n.Flow != "xtls-rprx-vision" {
			return "sing-box 的 VLESS flow 仅支持空值或 xtls-rprx-vision"
		}
	case IsURIListTarget(target):
		// Share links can carry other flows without interpreting them.
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(n.Flow)), "xtls-rprx-vision") {
			return ""
		}
	default:
		flow := CanonicalVisionFlow(n.Flow)
		if flow != "vision" && flow != "vision-udp443" && !strings.HasPrefix(flow, "xtls-rprx-vision") {
			return "VLESS flow 无效，需要 xtls-rprx-vision 或兼容的 Vision 变体"
		}
	}
	if !n.TLS.Enabled && !n.TLS.Reality.Enabled {
		return "VLESS Vision 的 flow 需要 TLS 或 REALITY"
	}
	if network := strings.TrimSpace(n.Transport.Network); network != "" && !strings.EqualFold(network, "tcp") {
		return "VLESS Vision 的 flow 仅支持 TCP 传输（transport / network）"
	}
	if n.Mux.Enabled {
		return "VLESS Vision 的 flow 不支持连接复用（smux / multiplex）"
	}
	return ""
}

func nodeEnumIncompatibility(target Target, n ProxyNode) string {
	if why := n.AnyTLSIdle.incompatibility(target); why != "" {
		return why
	}
	if target == TargetClash && n.Transport.Network == "xhttp" {
		switch n.Transport.XHTTPMode {
		case "", "auto", "packet-up", "stream-up", "stream-one":
		default:
			return "Mihomo 的 xhttp mode 仅支持 auto、packet-up、stream-up 或 stream-one"
		}
	}
	if n.TLS.ECH.Enabled && n.TLS.ECH.HasConfigPath {
		return "无法安全保留本地 ECH 配置路径 ech.config_path"
	}
	if n.InvalidField != "" {
		return "节点字段 " + n.InvalidField + " 的类型或值无效"
	}
	if reason := n.TLS.Reality.keyError(); reason != "" {
		return reason
	}
	if n.Protocol == ProtoSSR && (target == TargetClash || target == TargetStash || target == TargetClashR) {
		n.NormalizeMihomoSSR()
		switch n.SSRProtocol {
		case "origin", "auth_sha1_v4", "auth_aes128_md5", "auth_aes128_sha1", "auth_chain_a", "auth_chain_b":
		default:
			return "Mihomo 不支持此 SSR protocol"
		}
		switch n.SSRObfs {
		case "plain", "http_simple", "http_post", "random_head", "tls1.2_ticket_auth", "tls1.2_ticket_fastauth":
		default:
			return "Mihomo 不支持此 SSR obfs"
		}
		switch n.Cipher {
		case "none", "dummy", "rc4-md5", "aes-128-cfb", "aes-192-cfb", "aes-256-cfb",
			"aes-128-ctr", "aes-192-ctr", "aes-256-ctr", "chacha20", "chacha20-ietf", "xchacha20":
		default:
			return "Mihomo 不支持此 SSR cipher"
		}
	}
	if n.Protocol == ProtoSS && !IsURIListTarget(target) {
		if reason := ssPluginModeIncompatibility(target, n); reason != "" {
			return reason
		}
	}
	if n.Protocol == ProtoVLESS {
		if reason := visionIncompatibility(target, n); reason != "" {
			return reason
		}
	}
	if n.Protocol == ProtoVMess {
		switch n.VMessSecurity() {
		case "auto", "none", "zero", "aes-128-cfb", "aes-128-gcm", "chacha20-poly1305":
		default:
			return "VMess 的 security / cipher 无效"
		}
	}
	if n.Mux.Enabled {
		switch n.Mux.Protocol {
		case "", "smux", "yamux", "h2mux":
		default:
			return "smux.protocol / multiplex.protocol 无效"
		}
	}
	return ""
}

// PreservationIncompatibility identifies options whose loss must also
// be reported to callers converting without a separate inspection.
func PreservationIncompatibility(target Target, n ProxyNode) string {
	invalidServerRune := func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }
	if strings.ContainsFunc(n.Server, invalidServerRune) {
		return "服务器地址 server 不能包含空白或控制字符"
	}
	for _, peer := range n.Peers {
		if strings.ContainsFunc(peer.Server, invalidServerRune) {
			return "WireGuard 对端服务器地址 server 不能包含空白或控制字符"
		}
	}
	if IsURIListTarget(target) && !ValidShareServer(n.Server) {
		return "分享链接的服务器地址无效"
	}
	if why := quicTLSIncompatibility(target, n); why != "" {
		return why
	}
	if why := wsHeaderIncompatibility(target, n); why != "" {
		return why
	}
	if n.Transport.Network == "h2" && (target == TargetClash || target == TargetStash || target == TargetClashR) {
		if why := requestIncompatibility(target, &n); why != "" {
			return why
		}
	}
	if target != TargetSingBox {
		if why := nodeEnumIncompatibility(target, n); why != "" {
			return why
		}
	}
	if n.Protocol == ProtoSS && (target == TargetClash || target == TargetStash || target == TargetClashR) && !validMihomoSS(n.Cipher, n.Password) {
		return "Shadowsocks 的 cipher / encrypt-method 不受支持或密钥格式、长度不匹配"
	}
	if n.Protocol == ProtoMieru && (target == TargetClash || target == TargetStash) {
		switch n.Multiplexing {
		case "", "MULTIPLEXING_DEFAULT", "MULTIPLEXING_OFF", "MULTIPLEXING_LOW", "MULTIPLEXING_MIDDLE", "MULTIPLEXING_HIGH":
		default:
			return "Mihomo 不支持此 Mieru multiplexing 级别"
		}
		if n.Port > 0 && n.Ports != "" {
			return "mieru 的 port 和 port-range 不能同时设置"
		}
		// Unlike port hopping, Mieru requires one contiguous start-end pair.
		if n.Ports != "" && (!strings.Contains(n.Ports, "-") || strings.ContainsAny(n.Ports, ", ") || !ValidPortList(n.Ports)) {
			return "mieru 的 port-range 需要一个起止端口范围，如 1000-2000"
		}
		if n.MieruTransport != "" && !strings.EqualFold(n.MieruTransport, "tcp") && !strings.EqualFold(n.MieruTransport, "udp") {
			return "Mieru 的 transport 仅支持 TCP 或 UDP"
		}
	}
	if n.Protocol == ProtoVMess && (target == TargetSurge6 || target == TargetSurge4 || target == TargetSurfboard) && n.VMessSecurity() == "aes-128-cfb" {
		return string(target) + " 无法保留 VMess 的 aes-128-cfb（cipher / security）"
	}
	if n.Protocol == ProtoWireGuard {
		// Zero selects Mihomo's default MTU, just like an omitted field.
		if (target == TargetClash || target == TargetStash) && n.MTU != 0 && (n.MTU < 68 || n.MTU > 65535) {
			return "WireGuard 的 mtu 必须在 68 至 65535 之间，或用 0 表示默认值"
		}
		if why := n.wireGuardKeyError(); why != "" {
			return why
		}
	}
	if n.Protocol == ProtoSS && n.PluginFromSIP003 && n.Plugin == "v2ray-plugin" {
		for _, key := range []string{"tls", "mux"} {
			if val, exists := n.PluginOpts[key]; exists {
				if _, ok := val.(bool); !ok {
					if key == "mux" && (target == TargetSingBox || IsURIListTarget(target)) {
						if _, err := strconv.Atoi(fmt.Sprint(val)); err == nil {
							continue
						}
					}
					return string(target) + " 无法识别 SIP003 v2ray-plugin " + strings.ToUpper(key) + " 选项"
				}
			}
		}
	}
	if why := singBoxPluginIncompatibility(target, n); why != "" {
		return why
	}
	if n.Protocol == ProtoHysteria || n.Protocol == ProtoHysteria2 {
		if reason := hysteriaIncompatibility(target, n); reason != "" {
			return reason
		}
	}
	if target == TargetSingBox {
		if why := SingBoxOutboundIncompatibility(n); why != "" {
			return why
		}
	}
	if n.TLS.ECH.Enabled {
		if (target == TargetClash || target == TargetStash) && !n.TLS.ECH.validMihomoConfig() {
			return "ECH 静态配置无效（ech-opts.config），需要非空的标准 Base64 或 ECH CONFIGS PEM"
		}
		if target == TargetSurge6 {
			if _, ok := n.SurgeECH(); !ok {
				return surgeECHReason
			}
		}
		if (IsURIListTarget(target) && !ShareCarriesECH(n)) || target == TargetSurfboard || target == TargetLoon || target == TargetQuanX || target == TargetSurge4 || target == TargetClashR {
			return string(target) + " 无法保留 " + string(n.Protocol) + " 的 ECH 设置"
		}
	}
	if n.Protocol == ProtoSnell {
		if n.SnellReuse && target != TargetSingBox {
			return string(target) + " 无法保留 Snell 连接复用设置 reuse=true"
		}
		switch target {
		case TargetSingBox, TargetClash, TargetStash, TargetSurge6, TargetSurge4, TargetSurfboard:
			if why := snellIncompatibility(target, n); why != "" {
				return why
			}
		}
	}
	return ""
}

// SupportsNode refines SupportsProtocol with node-level transport checks.
func SupportsNode(target Target, n ProxyNode) (bool, string) {
	if n.Protocol == ProtoTUIC && n.Token != "" && target != TargetClash && target != TargetStash {
		return false, string(target) + " 不支持使用 token 的 TUIC v4 节点"
	}
	if why := PreservationIncompatibility(target, n); why != "" {
		return false, why
	}
	if reason := RealityIncompatibility(target, n); reason != "" {
		return false, reason
	}
	if ok, why := SupportsProtocol(target, n.Protocol); !ok {
		return false, why
	}
	if reason := TransportIncompatibility(target, n); reason != "" {
		return false, reason
	}
	if n.Protocol == ProtoSnell {
		if reason := snellIncompatibility(target, n); reason != "" {
			return false, reason
		}
	}
	if n.Protocol == ProtoMieru && target == TargetLoon {
		if len(n.Username) == 0 || len(n.Username) > 64 || len(n.Password) == 0 || len(n.Password) > 64 {
			return false, "Loon Mieru 的用户名和密码各需 1 至 64 字节"
		}
		if n.Multiplexing != "" || n.TLS.Enabled {
			return false, "Loon Mieru 无法等价保留多路复用或额外 TLS 设置"
		}
	}
	if n.Protocol == ProtoMieru {
		if target != TargetClash && target != TargetLoon && (n.MieruTrafficPattern != "" || n.MieruHandshakeMode != "") {
			return false, string(target) + " 无法保留 Mieru 流量模式或握手设置"
		}
		if reason := n.MieruOptionsError(); reason != "" {
			return false, reason
		}
	}
	if n.TLS.Camouflage.Kind != "" {
		if n.TLS.Camouflage.Kind != "shadow-tls" || (target != TargetClash && target != TargetStash) ||
			(n.Protocol != ProtoSS && n.Protocol != ProtoAnyTLS) || (n.Protocol == ProtoSS && n.Plugin != "") {
			return false, string(target) + " 无法等价保留 " + n.TLS.Camouflage.Kind + " 传输"
		}
	}
	if target == TargetClashR && n.Protocol == ProtoSS && n.Plugin != "" && n.Plugin != "obfs" && n.Plugin != "v2ray-plugin" {
		return false, "ClashR 无法保留 Shadowsocks 插件 " + n.Plugin
	}
	if n.Protocol == ProtoSS && n.PluginFromSingBox && target != TargetSingBox && !IsURIListTarget(target) &&
		!((n.Plugin == "obfs" || n.Plugin == "v2ray-plugin") && (target == TargetClash || target == TargetStash)) {
		return false, string(target) + " 无法等价保留 sing-box Shadowsocks 插件选项"
	}
	if n.Protocol == ProtoSS && n.PluginFromSingBox && n.Plugin == "obfs" && (target == TargetClash || target == TargetStash) {
		if n.ObfsHost() == "" {
			return false, string(target) + " 无法等价保留 Shadowsocks 混淆插件默认设置"
		}
	}
	if n.Protocol == ProtoSS && (n.PluginFromSIP003 || n.PluginFromSingBox) && target != TargetSingBox && !IsURIListTarget(target) {
		switch n.Plugin {
		case "obfs":
			if n.PluginOpts["host"] == "" {
				return false, string(target) + " 无法等价保留 SIP003 混淆选项"
			}
			for key := range n.PluginOpts {
				switch key {
				case "mode", "host", "sip003:v", "sip003:fast-open", "sip003:mptcp":
				default:
					return false, string(target) + " 无法等价保留 SIP003 混淆选项"
				}
			}
		case "v2ray-plugin":
			if target != TargetClash && target != TargetStash {
				return false, string(target) + " 无法等价保留 SIP003 v2ray-plugin 传输"
			}
			mux, hasMux := n.PluginOpts["mux"]
			if _, valid := mux.(bool); hasMux && !valid || n.PluginOpts["host"] == "" {
				return false, string(target) + " 无法等价保留 SIP003 v2ray-plugin 选项"
			}
			for key := range n.PluginOpts {
				switch key {
				case "mode", "host", "path", "tls", "mux":
				default:
					return false, string(target) + " 无法等价保留 SIP003 v2ray-plugin 选项"
				}
			}
		}
	}
	if n.Protocol == ProtoSS && n.Plugin != "" && !n.PluginFromSingBox && !n.PluginFromSIP003 {
		switch target {
		case TargetSingBox:
			switch n.Plugin {
			case "obfs":
				for k, v := range n.PluginOpts {
					if k != "mode" && k != "host" || strings.ContainsAny(fmt.Sprint(v), ";=\\") {
						return false, "sing-box 无法等价保留 Shadowsocks 混淆插件选项"
					}
				}
			case "v2ray-plugin":
				for k, v := range n.PluginOpts {
					if strings.ContainsAny(fmt.Sprint(v), ";=\\") {
						return false, "sing-box 无法等价保留 v2ray-plugin 选项"
					}
					switch k {
					case "mode", "host", "path", "tls", "mux":
					default:
						return false, "sing-box 无法等价保留 v2ray-plugin 选项"
					}
				}
				if host, ok := n.PluginOpts["host"]; ok && fmt.Sprint(host) == "" {
					return false, "sing-box 无法保留空的 v2ray-plugin Host"
				}
			default:
				return false, "sing-box 不支持 Shadowsocks 插件 " + n.Plugin
			}
		case TargetSurge6, TargetSurge4, TargetSurfboard, TargetLoon, TargetQuanX:
			if n.Plugin != "obfs" {
				return false, string(target) + " 无法保留 Shadowsocks 插件 " + n.Plugin
			}
		}
	}
	if reason := ShareTLSIncompatibility(n); IsURIListTarget(target) && reason != "" {
		return false, string(target) + " 的 " + reason
	}
	if reason := CertificatePinIncompatibility(target, n); reason != "" {
		return false, reason
	}
	if n.Protocol == ProtoHysteria2 && (n.Obfs != "" || n.ObfsPassword != "") {
		switch target {
		case TargetSurge6, TargetSurge4, TargetSurfboard, TargetLoon:
			return false, string(target) + " 无法等价保留 Hysteria2 混淆"
		}
	}
	if n.Protocol == ProtoTUIC && n.Heartbeat != "" && (target == TargetClash || target == TargetStash) {
		if _, ok := TUICHeartbeatMillis(n.Heartbeat); !ok {
			return false, string(target) + " 的 TUIC 心跳间隔需要为正整数毫秒"
		}
	}
	if target == TargetSingBox {
		if n.TLS.Enabled && !SingBoxSupportsTLS(n.Protocol) {
			return false, "sing-box " + string(n.Protocol) + " 出站不支持 TLS"
		}
		if n.Mux.Enabled {
			switch n.Protocol {
			case ProtoSS, ProtoVMess, ProtoVLESS, ProtoTrojan:
			default:
				return false, "sing-box " + string(n.Protocol) + " 出站不支持 multiplex"
			}
		}
	}
	if (n.Protocol == ProtoHysteria || n.Protocol == ProtoHysteria2) && (n.UpBandwidth != "" || n.DownBandwidth != "") {
		if target != TargetClash && target != TargetStash && !(target == TargetSingBox && n.Protocol == ProtoHysteria) {
			return false, string(target) + " 无法等价保留 Hysteria 带宽精度"
		}
	}
	if reason := WireGuardShareIncompatibility(n); IsURIListTarget(target) && reason != "" {
		return false, reason
	}
	if reason := WireGuardIncompatibility(target, n); reason != "" {
		return false, reason
	}
	return true, ""
}

// CertificatePinIncompatibility is shared by node filtering and text renderers.
func CertificatePinIncompatibility(target Target, n ProxyNode) string {
	if pin := n.TLS.CertFingerprintSHA256; pin != "" && !validCertificatePin(pin) {
		return "证书 SHA-256 指纹格式无效"
	}
	if !n.TLS.Enabled {
		return ""
	}
	if len(n.TLS.CertPublicKeySHA256) != 0 && target != TargetSingBox && n.INICertificatePin(target) == "" {
		return string(target) + " 无法等价保留证书公钥 SHA-256 校验"
	}
	if n.TLS.CertFingerprintSHA256 != "" && target != TargetClash && target != TargetStash &&
		!(IsURIListTarget(target) && n.Protocol == ProtoHysteria2) && n.INICertificatePin(target) == "" {
		return string(target) + " 无法等价保留证书 SHA-256 指纹校验"
	}
	return ""
}
