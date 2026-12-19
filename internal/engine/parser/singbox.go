package parser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

var singboxProxyTypes = map[string]ir.Protocol{
	"shadowsocks": ir.ProtoSS, "vmess": ir.ProtoVMess, "vless": ir.ProtoVLESS, "trojan": ir.ProtoTrojan,
	"hysteria2": ir.ProtoHysteria2, "hysteria": ir.ProtoHysteria, "tuic": ir.ProtoTUIC, "anytls": ir.ProtoAnyTLS,
	"snell": ir.ProtoSnell, "wireguard": ir.ProtoWireGuard, "socks": ir.ProtoSOCKS5, "http": ir.ProtoHTTP,
}

var largeSubscriptionJSONSlots = make(chan struct{}, 1)

type singBoxOutbounds []any

func (out *singBoxOutbounds) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() != '[' {
		return dec.SkipValue()
	}
	return jsonv2.UnmarshalDecode(dec, (*[]any)(out))
}

type singBoxDNSFields struct {
	values     map[string]any
	hasUnknown bool
}

func (d *singBoxDNSFields) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() != '{' {
		return dec.SkipValue()
	}
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	d.values = make(map[string]any, 4)
	for dec.PeekKind() != '}' {
		key, err := dec.ReadToken()
		if err != nil {
			return err
		}
		name := key.String()
		switch name {
		case "servers", "rules", "final", "strategy":
			var value any
			if err := jsonv2.UnmarshalDecode(dec, &value); err != nil {
				return err
			}
			d.values[name] = value
		default:
			d.hasUnknown = true
			if err := dec.SkipValue(); err != nil {
				return err
			}
		}
	}
	_, err := dec.ReadToken()
	return err
}

func parseSingBox(ctx context.Context, data []byte, meta ir.SourceMeta) (ir.Profile, error) {
	if len(data) >= 128<<10 {
		select {
		case largeSubscriptionJSONSlots <- struct{}{}:
			defer func() { <-largeSubscriptionJSONSlots }()
		case <-ctx.Done():
			return ir.Profile{}, ctx.Err()
		}
	}
	ok, err := isSingBoxJSON(ctx, data)
	if err != nil {
		return ir.Profile{}, err
	}
	if !ok {
		return ir.Profile{}, errNotSingBoxJSON
	}
	data = validUTF8Bytes(data)
	// Route and other unsupported top-level sections are structurally checked
	// by isSingBoxJSON. Decode only the sections consumed below so a large
	// ignored route cannot retain tens of thousands of generic maps.
	var doc struct {
		Outbounds singBoxOutbounds `json:"outbounds"`
		Endpoints singBoxOutbounds `json:"endpoints"`
		DNS       singBoxDNSFields `json:"dns"`
	}
	if err := jsonv2.UnmarshalRead(subscriptionReader{ctx, bytes.NewReader(data)}, &doc); err != nil {
		return ir.Profile{}, fmt.Errorf("invalid sing-box JSON: %w", err)
	}
	meta.Format = "singbox"
	prof := ir.Profile{Meta: meta}
	outbounds, endpoints := []any(doc.Outbounds), []any(doc.Endpoints)
	items := slices.Concat(outbounds, endpoints)
	// Explicit tags win, even when declared later. Count duplicate explicit
	// names so an ambiguous detour cannot be resolved by traversal order.
	tagCounts := make(map[string]int, len(items))
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return ir.Profile{}, err
		}
		if tag := scalarText(asMap(item)["tag"]); tag != "" {
			tagCounts[tag]++
		}
	}
	plainDirect := make(map[string]bool)
	implicit := make([]bool, len(items))
	for i, item := range items {
		if err := ctx.Err(); err != nil {
			return ir.Profile{}, err
		}
		outbound := asMap(item)
		if outbound == nil {
			continue
		}
		tag := scalarText(outbound["tag"])
		if outbound["tag"] == nil || outbound["tag"] == "" {
			// Keep the native per-array index whenever it is unambiguous.
			// For two implicit indices the outbound keeps the numeric tag.
			kind, index := "outbound-", i
			if i >= len(outbounds) {
				kind, index = "endpoint-", i-len(outbounds)
			}
			tag = strconv.Itoa(index)
			if tagCounts[tag] > 0 {
				base := kind + tag
				tag = base
				for suffix := 2; tagCounts[tag] > 0; suffix++ {
					tag = base + "-" + strconv.Itoa(suffix)
				}
			}
			implicit[i] = true
			outbound["tag"] = tag
			tagCounts[tag]++
		}
		if tag != "" && scalarText(outbound["type"]) == "direct" {
			// Normalize before both plain-direct detection and DNS parsing.
			omitEmptyDirectOptions(outbound)
			plainDirect[tag] = len(outbound) == 2
		}
	}
	for i, it := range items {
		if err := ctx.Err(); err != nil {
			return ir.Profile{}, err
		}
		m := asMap(it)
		n, ok := singboxOutboundToNode(m)
		if !ok {
			// Keep anonymous failures aggregatable even though detours use
			// numeric array indices. Never echo arbitrary type values.
			name := firstNonEmpty(n.Name, scalarText(m["tag"]))
			if implicit[i] {
				name = ""
			}
			typ := strings.ToLower(scalarText(m["type"]))
			switch typ {
			case "direct", "block", "dns", "selector", "urltest":
				if i < len(outbounds) {
					continue
				}
			case "ssh", "tor", "shadowtls", "shadowsocksr", "naive", "bridge",
				"tailscale", "openconnect", "openvpn", "openvpn-client", "openvpn-server":
				prof.RejectNode(name, "", "暂不支持 sing-box 节点类型 "+typ)
				continue
			}
			if n.InvalidField == "" {
				n.InvalidField = "outbound"
				if _, supported := singboxProxyTypes[typ]; !supported {
					n.InvalidField = "type"
				}
			}
			prof.RejectNode(name, n.Protocol, "sing-box 节点的 "+n.InvalidField+" 类型或值无效")
			continue
		}
		if n.DialerProxyNode && tagCounts[n.DialerProxy] > 1 {
			prof.RejectNode(n.Name, n.Protocol, "sing-box outbound has an ambiguous detour")
			continue
		}
		if n.DialerProxyNode && tagCounts[n.DialerProxy] == 1 && plainDirect[n.DialerProxy] {
			// A direct outbound with no additional dial options is equivalent to the default dialer.
			n.DialerProxy = ""
			n.DialerProxyNode = false
		}
		if nodeLimitExceeded(&prof) {
			break
		}
		validatePeerPrefixes(n.Peers, &prof.Meta)
		if (n.Protocol == ir.ProtoVMess || n.Protocol == ir.ProtoVLESS) && m["packet_encoding"] != nil && !n.PacketEncodingSet {
			prof.Meta.AddWarning("已省略 " + string(n.Protocol) + " 节点非字符串的 packetEncoding 值")
		}
		prof.Nodes = append(prof.Nodes, n)
	}
	d := doc.DNS.values
	nodeChains := slices.ContainsFunc(prof.Nodes, func(n ir.ProxyNode) bool { return n.DialerProxyNode })
	dnsTags := make(map[string]bool)
	if servers, ok := d["servers"].([]any); ok {
		for _, server := range servers {
			if tag := scalarText(asMap(server)["detour"]); tag != "" {
				dnsTags[tag] = true
			}
		}
	}
	if !nodeChains && len(dnsTags) != 0 {
		// A DNS edge may reach a direct or block through static groups.
		// Only collect the reachable controls, without recursive expansion.
		children := make(map[string][]any)
		for _, item := range outbounds {
			m := asMap(item)
			if m["type"] == "selector" || m["type"] == "urltest" {
				children[scalarText(m["tag"])], _ = m["outbounds"].([]any)
			}
		}
		var queue []string
		for name := range dnsTags {
			queue = append(queue, name)
		}
		for i := 0; i < len(queue); i++ {
			for _, child := range children[queue[i]] {
				if name := scalarText(child); name != "" && !dnsTags[name] {
					dnsTags[name] = true
					queue = append(queue, name)
				}
			}
		}
	}
	if nodeChains || len(dnsTags) != 0 {
		for _, item := range outbounds {
			if err := ctx.Err(); err != nil {
				return ir.Profile{}, err
			}
			m := asMap(item)
			typ := scalarText(m["type"])
			switch typ {
			case "selector", "urltest":
				if !nodeChains {
					continue
				}
			case "direct", "block":
				if !nodeChains && !dnsTags[scalarText(m["tag"])] {
					continue
				}
			default:
				continue
			}
			prof.DialerGroups = append(prof.DialerGroups, singBoxDialerGroup(m, typ, tagCounts))
		}
	}
	if d != nil {
		dns, err := parseSingBoxDNS(ctx, d, doc.DNS.hasUnknown, items, &prof.Meta, prof.DialerGroups)
		if err != nil {
			return ir.Profile{}, err
		}
		prof.DNS = dns
	}
	// A rules-only source can still contribute diagnostics to a merged profile.
	rules, _ := d["rules"].([]any)
	if len(prof.Nodes) == 0 && prof.RejectedCount == 0 && !prof.DNS.HasSourceDNS && len(rules) == 0 {
		return ir.Profile{}, ErrUnrecognizedFormat
	}
	return prof, nil
}

func singboxOutboundToNode(m map[string]any) (ir.ProxyNode, bool) {
	typ := strings.ToLower(scalarText(m["type"]))
	proto, ok := singboxProxyTypes[typ]
	if !ok {
		return ir.ProxyNode{}, false
	}
	if proto == ir.ProtoSOCKS5 {
		switch m["version"] {
		case nil, "", "5":
		case "4":
			proto = ir.ProtoSOCKS4
		case "4a":
			proto = ir.ProtoSOCKS4A
		default:
			return ir.ProxyNode{Name: scalarText(m["tag"]), Protocol: proto, InvalidField: "version"}, false
		}
	}
	n := ir.ProxyNode{
		Name: scalarText(m["tag"]), Protocol: proto, Server: scalarText(m["server"]), Port: asInt(m["server_port"]),
		UUID: scalarText(m["uuid"]), Password: scalarText(m["password"]), Username: scalarText(m["username"]),
		Cipher: firstNonEmpty(scalarText(m["method"]), scalarText(m["security"])), Flow: scalarText(m["flow"]),
		AlterID: asInt(m["alter_id"]), UDP: true,
	}
	n.PacketEncoding, n.PacketEncodingSet = m["packet_encoding"].(string)
	if proto == ir.ProtoVMess {
		n.Cipher = scalarText(m["security"])
		if _, ok := m["security"].(string); !ok && m["security"] != nil {
			n.InvalidField = "security"
		}
	}
	if detour := scalarText(m["detour"]); detour != "" {
		n.DialerProxy = detour
		n.DialerProxyNode = true
	}
	n.MPTCP, n.MPTCPSet = flexibleBool(m["tcp_multi_path"])
	n.TFO, n.TFOSet = flexibleBool(m["tcp_fast_open"])
	if iface, ok := m["bind_interface"].(string); ok {
		n.ExtraMihomo = map[string]any{"interface-name": iface}
	} else if m["bind_interface"] != nil {
		n.InvalidField = "bind_interface"
	}
	if proto == ir.ProtoAnyTLS {
		n.AnyTLSIdle = ir.ReadAnyTLSIdle(m, ir.TargetSingBox)
	}
	if proto == ir.ProtoSnell {
		n.Password, n.SnellVersion = scalarText(m["psk"]), asInt(m["version"])
		n.SnellUserKey, n.SnellMode = scalarText(m["userkey"]), scalarText(m["mode"])
		n.SnellReuse, _ = flexibleBool(m["reuse"])
		n.Plugin = strings.ToLower(scalarText(m["obfs_mode"]))
		if n.Plugin == "http" || n.Plugin == "tls" {
			n.PluginOpts = map[string]any{"mode": n.Plugin, "host": firstNonEmpty(scalarText(m["obfs_host"]), "bing.com")}
		}
	}
	if proto == ir.ProtoHTTP {
		n.Transport.Path = scalarText(m["path"])
		if !parseRequestHeaders(&n.Transport, m["headers"]) {
			return n, false
		}
	}
	if typ == "socks" || proto == ir.ProtoSS {
		enabled := m["udp_over_tcp"]
		var version any
		if opts := asMap(enabled); opts != nil {
			enabled, version = opts["enabled"], opts["version"]
		}
		n.UDPOverTCPVersion, ok = parseUDPOverTCP(enabled, version, 2)
		if !ok {
			return n, false
		}
	}
	if proto == ir.ProtoSS {
		n.Plugin = scalarText(m["plugin"])
		if n.Plugin != "" {
			n.PluginFromSingBox = true
			n.PluginRawOptions = scalarText(m["plugin_opts"])
			raw := n.PluginRawOptions
			if strings.Count(raw, ";") > ir.MaxNodeHeaders {
				return n, false
			}
			if n.Plugin == "v2ray-plugin" {
				// Some exporters include the plugin name in plugin_opts.
				raw = strings.TrimPrefix(raw, "v2ray-plugin;")
			}
			options, ok := parseSIP003Options(raw)
			if n.Plugin == "v2ray-plugin" {
				// Keep malformed options identifiable for a field-specific diagnostic.
				if _, text := m["plugin_opts"].(string); ok && (m["plugin_opts"] == nil || text) {
					n.PluginOpts = singBoxV2RayPlugin(options)
				}
			} else if !ok {
				return n, false
			}
			if n.Plugin == "obfs-local" {
				n.Plugin = "obfs"
				mode, exists := options["obfs"]
				if !exists {
					mode = "http"
				}
				n.PluginOpts = map[string]any{"mode": mode, "host": options["obfs-host"]}
				for k, v := range options {
					if k != "obfs" && k != "obfs-host" {
						n.PluginOpts["sip003:"+k] = v
					}
				}
			}
		}
	}
	network, networkOK := asStrListLimit(m["network"], 4)
	if !networkOK {
		return n, false
	}
	if len(network) > 0 {
		var tcp, udp bool
		for _, name := range network {
			switch strings.TrimSpace(name) {
			case "tcp":
				tcp = true
			case "udp":
				udp = true
			default:
				return n, false
			}
		}
		if !tcp {
			// The intermediate representation cannot express UDP-only nodes.
			return n, false
		}
		n.UDP, n.UDPSet = udp, true
	}
	// sing-box does not use the multiplex dialer with UDP over TCP.
	if mux := asMap(m["multiplex"]); mux != nil && n.UDPOverTCPVersion == 0 {
		if enabled, _ := flexibleBool(mux["enabled"]); enabled {
			n.Mux = ir.MuxConfig{
				Enabled: true, Protocol: scalarText(mux["protocol"]), MaxConnections: asInt(mux["max_connections"]),
				MinStreams: asInt(mux["min_streams"]), MaxStreams: asInt(mux["max_streams"]),
			}
			n.Mux.Padding, _ = flexibleBool(mux["padding"])
			if _, ok := mux["protocol"].(string); !ok && mux["protocol"] != nil {
				n.InvalidField = "multiplex.protocol"
			}
		}
	}
	if value := m["server_port"]; value != nil {
		port, ok := parsePort(value)
		if !ok && scalarText(value) != "0" {
			n.InvalidField = "server_port"
			return n, false
		}
		n.Port = port
	}
	if proto == ir.ProtoWireGuard {
		n.PrivateKey = scalarText(m["private_key"])
		var addressesOK bool
		n.LocalAddresses, addressesOK = asStrListLimit(m["address"], ir.MaxNodeAddresses)
		if !addressesOK {
			n.InvalidField = "address"
			return n, false
		}
		if len(n.LocalAddresses) == 0 {
			n.LocalAddresses, addressesOK = asStrListLimit(m["local_address"], ir.MaxNodeAddresses)
			if !addressesOK {
				n.InvalidField = "local_address"
				return n, false
			}
		}
		n.MTU = asInt(m["mtu"])
		n.PublicKey = scalarText(m["peer_public_key"])
		n.PreSharedKey = scalarText(m["pre_shared_key"])
		reserved, ok := parseWireGuardReserved(m["reserved"])
		if !ok {
			n.InvalidField = "reserved"
			return n, false
		}
		n.Reserved = reserved
		if peers, ok := m["peers"].([]any); ok {
			if len(peers) > ir.MaxNodePeers {
				n.InvalidField = "peers"
				return n, false
			}
			allowedCount := 0
			for _, item := range peers {
				p := asMap(item)
				if p == nil {
					continue
				}
				reserved, ok := parseWireGuardReserved(p["reserved"])
				if !ok {
					n.InvalidField = "peers.reserved"
					return n, false
				}
				allowed, ok := peerAllowedIPs(p, "allowed_ips")
				allowedCount += len(allowed)
				if !ok || allowedCount > ir.MaxNodePeerAllowedIPs {
					n.InvalidField = "peers.allowed_ips"
					return n, false
				}
				peer := ir.WireGuardPeer{
					Server:    firstNonEmpty(scalarText(p["address"]), scalarText(p["server"])),
					PublicKey: scalarText(p["public_key"]), PreSharedKey: scalarText(p["pre_shared_key"]),
					AllowedIPs: allowed, Reserved: reserved,
				}
				value, field := p["port"], "port"
				if value == nil {
					value, field = p["server_port"], "server_port"
				}
				if value != nil {
					port, ok := parsePort(value)
					if !ok && scalarText(value) != "0" {
						n.InvalidField = "peers." + field
						return n, false
					}
					peer.Port = port
				}
				n.Peers = append(n.Peers, peer)
			}
			if len(n.Peers) > 0 {
				first := &n.Peers[0]
				// A top-level PSK belongs to its associated public key. Do not
				// silently attach it to a different explicitly supplied peer key.
				sameKey := first.PublicKey == "" || n.PublicKey == "" || first.PublicKey == n.PublicKey
				first.Server = firstNonEmpty(first.Server, n.Server)
				if first.Port == 0 {
					first.Port = n.Port
				}
				first.PublicKey = firstNonEmpty(first.PublicKey, n.PublicKey)
				if sameKey {
					first.PreSharedKey = firstNonEmpty(first.PreSharedKey, n.PreSharedKey)
				}
				if len(first.Reserved) == 0 {
					first.Reserved = append([]uint8(nil), n.Reserved...)
				}
				n.Server, n.Port = first.Server, first.Port
				n.PublicKey = first.PublicKey
				if first.PreSharedKey != "" {
					n.PreSharedKey = first.PreSharedKey
				}
				n.Reserved = append([]uint8(nil), first.Reserved...)
			}
		}
	}
	if proto == ir.ProtoHysteria || proto == ir.ProtoHysteria2 {
		if proto == ir.ProtoHysteria2 {
			if raw, ok := m["hop_interval_max"]; ok {
				n.HopIntervalMax, _ = raw.(string)
				if _, err := ir.ParseSingBoxDuration(n.HopIntervalMax); err != nil {
					n.InvalidField = "hop_interval_max"
				}
			}
			if o := asMap(m["obfs"]); o == nil && m["obfs"] != nil {
				n.InvalidField = "obfs"
			} else if len(o) != 0 {
				n.Obfs, _ = o["type"].(string)
				n.ObfsPassword, _ = o["password"].(string)
				if n.Obfs == "" {
					n.InvalidField = "obfs.type"
				}
				if n.GeckoMinPacketSize, ok = geckoPacketSize(o["min_packet_size"]); !ok {
					n.InvalidGeckoSize = "min_packet_size"
				} else if n.GeckoMaxPacketSize, ok = geckoPacketSize(o["max_packet_size"]); !ok {
					n.InvalidGeckoSize = "max_packet_size"
				}
			}
		}
		if raw, ok := m["hop_interval"]; ok {
			n.HopInterval, _ = raw.(string)
			if dur, err := ir.ParseSingBoxDuration(n.HopInterval); err != nil {
				n.InvalidField = "hop_interval"
			} else if dur%time.Second == 0 && int64(int(dur/time.Second)) == int64(dur/time.Second) {
				n.HopIntervalSeconds = int(dur / time.Second)
			}
		}
		up, down := scalarText(m["up_mbps"]), scalarText(m["down_mbps"])
		if proto == ir.ProtoHysteria {
			up = firstNonEmpty(strings.TrimSpace(scalarText(m["up"])), up)
			down = firstNonEmpty(strings.TrimSpace(scalarText(m["down"])), down)
		}
		if parseHysteriaRates(&n, up, down) != nil {
			return n, false
		}
		if value := m["server_ports"]; value != nil {
			items, ok := value.([]any)
			if single, isString := value.(string); isString {
				items = []any{single}
			} else if !ok {
				n.InvalidField = "server_ports"
				return n, false
			}
			if len(items) > ir.MaxNodePortRanges {
				n.InvalidField = "server_ports"
				return n, false
			}
			parts := make([]string, 0, len(items))
			for _, item := range items {
				port, first, valid := singboxPortRange(item)
				if !valid {
					n.InvalidField = "server_ports"
					return n, false
				}
				if n.Port == 0 {
					n.Port = first
				}
				parts = append(parts, port)
			}
			n.Ports = strings.Join(parts, ",")
		}
	}
	if proto == ir.ProtoHysteria {
		// sing-box uses a nonempty auth_str before auth, unlike Mihomo.
		n.AuthString = scalarText(m["auth_str"])
		if n.AuthString == "" && m["auth"] != nil {
			switch value := m["auth"].(type) {
			case string:
				if !decodeHysteriaAuth(&n, value) {
					n.InvalidField = "auth"
					return n, false
				}
			case []any:
				raw := make([]byte, len(value))
				for i, item := range value {
					num, ok := item.(float64)
					if !ok || num < 0 || num > 255 || float64(byte(num)) != num {
						n.InvalidField = fmt.Sprintf("auth[%d]", i)
						return n, false
					}
					raw[i] = byte(num)
				}
				setHysteriaAuth(&n, raw)
			default:
				n.InvalidField = "auth"
				return n, false
			}
		}
		n.Obfs = scalarText(m["obfs"])
	}
	if proto == ir.ProtoTUIC {
		n.Token = scalarText(m["token"])
		n.CongestionControl = scalarText(m["congestion_control"])
		n.UDPRelayMode = scalarText(m["udp_relay_mode"])
		n.ZeroRTTHandshake, n.ZeroRTTSet = flexibleBool(m["zero_rtt_handshake"])
		n.Heartbeat = scalarText(m["heartbeat"])
	}
	tlsOptions := asMap(m["tls"])
	switch proto {
	case ir.ProtoHysteria, ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoAnyTLS:
		if tlsOptions == nil {
			return n, false
		}
		if value, exists := tlsOptions["enabled"]; exists {
			if enabled, ok := flexibleBool(value); !ok || !enabled {
				return n, false
			}
		}
		// Repair an omitted switch when the source supplies a TLS block.
		n.TLS.Enabled = true
	}
	if v, _ := flexibleBool(tlsOptions["enabled"]); v {
		n.TLS.Enabled = true
	}
	if t := tlsOptions; n.TLS.Enabled {
		n.TLS.SNI = scalarText(t["server_name"])
		alpn, ok := asStrListLimit(t["alpn"], ir.MaxNodeALPN)
		if !ok {
			n.InvalidField = "tls.alpn"
			return n, false
		}
		n.TLS.ALPN = alpn
		var pinsOK bool
		n.TLS.CertPublicKeySHA256, pinsOK = asStrListLimit(t["certificate_public_key_sha256"], ir.MaxNodeCertPins)
		if !pinsOK {
			n.InvalidField = "tls.certificate_public_key_sha256"
			return n, false
		}
		if v, ok := flexibleBool(t["insecure"]); ok {
			n.TLS.SkipCertVerify, n.TLS.SkipCertVerifySet = v, true
		}
		if u := asMap(t["utls"]); u != nil {
			if enabled, _ := flexibleBool(u["enabled"]); enabled {
				// sing-box uses HelloChrome_Auto when uTLS is enabled without a name.
				n.TLS.ClientFingerprint = firstNonEmpty(scalarText(u["fingerprint"]), "chrome")
			}
		}
		if r := asMap(t["reality"]); r != nil {
			if v, _ := flexibleBool(r["enabled"]); v {
				n.TLS.Reality = ir.RequestedReality(scalarText(r["public_key"]), scalarText(r["short_id"]), "")
			}
		}
		if e := asMap(t["ech"]); e != nil {
			if v, _ := flexibleBool(e["enabled"]); v {
				configs, ok := asStrListLimit(e["config"], (ir.MaxNodeECHConfigBytes+63)/64+2)
				if !ok {
					return n, false
				}
				cfg := strings.Join(configs, "\n")
				if l, ok := e["config"].([]any); ok {
					var ls []string
					for _, x := range l {
						ls = append(ls, scalarText(x))
					}
					cfg = strings.Join(ls, "\n")
				}
				n.TLS.ECH = ir.ECHConfig{Enabled: true, Config: cfg, QueryServerName: scalarText(e["query_server_name"]), HasConfigPath: e["config_path"] != nil && e["config_path"] != ""}
				_, n.TLS.ECH.ConfigSet = e["config"]
			}
		}
	}
	if t := asMap(m["transport"]); t != nil {
		n.Transport.Network = scalarText(t["type"])
		if n.Transport.Network == "http" || n.Transport.Network == "h2" {
			n.Transport.HTTPMethod = scalarText(t["method"])
		}
		n.Transport.Path = scalarText(t["path"])
		n.Transport.LiteralWSPath = n.Transport.Network == "ws"
		n.Transport.ServiceName = scalarText(t["service_name"])
		if !parseRequestHeaders(&n.Transport, t["headers"]) {
			return n, false
		}
		if n.Transport.Network == "ws" && !parseEarlyData(&n.Transport, t["max_early_data"], t["early_data_header_name"]) {
			return n, false
		}
		hosts, ok := asStrListLimit(t["host"], ir.MaxNodeHTTPPaths)
		if !ok {
			n.InvalidField = "transport.host"
			return n, false
		}
		if len(hosts) > 0 {
			n.Transport.Host = strings.Join(hosts, ",")
			if n.Transport.Network == "http" || n.Transport.Network == "h2" || n.Transport.Network == "httpupgrade" {
				delete(n.Transport.Headers, "Host")
				delete(n.Transport.HTTPHeaders, "Host")
			}
		}
	}
	n.SingBox = ir.ReadSingBoxOptions(n, m, tlsOptions, asMap(m["transport"]))
	if n.Transport.Network == "" {
		switch proto {
		case ir.ProtoHysteria, ir.ProtoHysteria2, ir.ProtoTUIC, ir.ProtoAnyTLS, ir.ProtoWireGuard:
		default:
			n.Transport.Network = "tcp"
		}
	}
	if n.Name == "" || (n.Server == "" && proto != ir.ProtoWireGuard) {
		n.InvalidField = "tag/server"
		return n, false
	}
	if (n.Port < 1 && proto != ir.ProtoWireGuard) || n.Port > 65535 || (n.Ports != "" && !ir.ValidPortList(n.Ports)) {
		n.InvalidField = "server_port/server_ports"
		return n, false
	}
	return n, n.CheckFieldLimits() == nil
}

// Each server_ports element describes exactly one port or inclusive range.
// Accept the native colon separator and the legacy hyphen spelling.
func singboxPortRange(value any) (string, int, bool) {
	raw, ok := value.(string)
	if !ok {
		return "", 0, false
	}
	start, end, ranged := strings.Cut(strings.Replace(raw, ":", "-", 1), "-")
	from, err := strconv.ParseUint(strings.TrimSpace(start), 10, 16)
	if err != nil || from == 0 {
		return "", 0, false
	}
	ports := strconv.Itoa(int(from))
	if ranged {
		to, err := strconv.ParseUint(strings.TrimSpace(end), 10, 16)
		if err != nil || to < from {
			return "", 0, false
		}
		if to != from {
			ports += "-" + strconv.Itoa(int(to))
		}
	}
	return ports, int(from), true
}

// sing-box treats tls as a presence flag, including tls=0. Its mux
// switch is an integer, enabled by default for WebSocket transport.
func singBoxV2RayPlugin(options map[string]string) map[string]any {
	opts := map[string]any{"mode": "websocket", "host": "cloudfront.com", "path": "/", "tls": false, "mux": true}
	for key, val := range options {
		switch key {
		case "tls":
			opts[key] = true
		case "mux":
			if num, err := strconv.Atoi(val); err == nil {
				opts[key] = num > 0
			} else {
				opts[key] = val
			}
		default:
			opts[key] = val
		}
	}
	return opts
}

// parseSIP003Options parses the first value for each option, matching the
// SIP003 plugin API used by sing-box. Reserved characters may be escaped.
func parseSIP003Options(raw string) (map[string]string, bool) {
	if len(raw) > ir.MaxNodeExtraBytes || strings.Count(raw, ";") > ir.MaxNodeHeaders {
		return nil, false
	}
	options := make(map[string]string)
	if !ir.WalkSIP003(raw, func(key, value, _ string) {
		if _, exists := options[key]; !exists {
			options[key] = value
		}
	}) {
		return nil, false
	}
	return options, true
}

func parseWireGuardReserved(value any) ([]uint8, bool) {
	if value == nil {
		return nil, true
	}
	if raw, ok := value.(string); ok {
		if len(raw) != 4 {
			return nil, false
		}
		b, err := base64.StdEncoding.Strict().DecodeString(raw)
		if err != nil || len(b) != 3 {
			return nil, false
		}
		return b, true
	}
	items, ok := value.([]any)
	if !ok || len(items) != 0 && len(items) != 3 {
		return nil, false
	}
	reserved := make([]uint8, 0, len(items))
	for _, item := range items {
		v, err := strconv.Atoi(scalarText(item))
		if err != nil || v < 0 || v > 255 {
			return nil, false
		}
		reserved = append(reserved, uint8(v))
	}
	return reserved, true
}

// Promote static answers only. A hosts file on the source machine cannot
// be carried to another client, nor can static answers serve unmatched names.
func promoteSingBoxHosts(ctx context.Context, server map[string]any, out *ir.SemanticDNS) (bool, error) {
	entries := asMap(server["predefined"])
	if len(entries) == 0 {
		return false, nil
	}
	if len(entries) > ir.MaxDNSHostEntries {
		return false, ir.ErrTooManyDNSHosts
	}
	if out.Hosts == nil {
		out.Hosts = make(map[string]string, len(entries))
	}
	complete := !hasStrList(server["path"])
	for name, value := range entries {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		items, ok := value.([]any)
		if !ok {
			items = []any{value}
		}
		if len(items) > ir.MaxDNSHostEntries {
			return false, ir.ErrTooManyDNSHosts
		}
		var ips []string
		for _, item := range items {
			raw, _ := item.(string)
			ip, err := netip.ParseAddr(strings.TrimSpace(raw))
			if err != nil || ip.Zone() != "" {
				complete = false
				continue
			}
			ips = append(ips, ip.String())
		}
		if len(ips) == 0 || strings.TrimSpace(name) == "" {
			complete = false
			continue
		}
		addresses := strings.Join(ips, ",")
		if prior, exists := out.Hosts[name]; exists && prior != addresses {
			complete = false
			continue
		}
		if len(out.Hosts) >= ir.MaxDNSHostEntries && out.Hosts[name] == "" {
			return false, ir.ErrTooManyDNSHosts
		}
		out.Hosts[name] = addresses
	}
	return complete, nil
}

// Typed DNS servers carry host and port separately. Validate them before
// constructing a URI so neither can change the path or routing options.
func typedDNSAddress(kind string, m map[string]any) string {
	host, ok := m["server"].(string)
	if !ok || strings.ContainsAny(host, "/?#@,") {
		return ""
	}
	if inner, bracketed := strings.CutPrefix(host, "["); bracketed && strings.HasSuffix(inner, "]") {
		host = ir.CanonicalDNSHost(strings.TrimSuffix(inner, "]"))
		if !isValidIP(host) {
			return ""
		}
	} else {
		host = ir.CanonicalDNSHost(host)
	}
	if !isValidIP(host) {
		if !isValidDNSHostname(strings.TrimSuffix(host, ".")) {
			return ""
		}
	}
	var port int
	if value := m["server_port"]; value != nil {
		switch value.(type) {
		case int, int64, uint64, float64:
		default:
			return ""
		}
		if scalarText(value) != "0" {
			if port, ok = parsePort(value); !ok {
				return ""
			}
		}
	}
	return formatTypedDNSRaw(kind, host, port, scalarText(m["path"]))
}

func parseSingBoxDNS(ctx context.Context, d map[string]any, hasUnknown bool, outbounds []any, meta *ir.SourceMeta, dialers []ir.ProxyGroup) (ir.SemanticDNS, error) {
	out := ir.SemanticDNS{}
	strategy := scalarText(d["strategy"])
	switch strategy {
	case "", "prefer_ipv4", "prefer_ipv6", "ipv4_only", "ipv6_only":
		out.Strategy = strategy
	default:
		out.UnknownStrategy = true
	}
	legacyImplicitDetour := false
	// Only a direct without dial options is equivalent to the default dialer.
	directTags := make(map[string]bool)
	outboundCounts := make(map[string]int)
	groups := make(map[string]ir.ProxyGroup)
	var sourceGroups []ir.ProxyGroup
	referenced := make(map[string]bool)
	out.SourceGroupNames = make(map[string]bool)
	for _, item := range outbounds {
		if err := ctx.Err(); err != nil {
			return ir.SemanticDNS{}, err
		}
		outbound := asMap(item)
		tag := scalarText(outbound["tag"])
		if tag == "" {
			continue
		}
		outboundCounts[tag]++
		if scalarText(outbound["type"]) == "direct" {
			directTags[tag] = len(outbound) == 2
		}
	}
	// Count all tags first. DNS-only selectors may reference controls that
	// appear later, just like selectors used by a node detour.
	for _, item := range outbounds {
		outbound := asMap(item)
		kind := scalarText(outbound["type"])
		if kind != "selector" && kind != "urltest" {
			continue
		}
		group := singBoxDialerGroup(outbound, kind, outboundCounts)
		if group.Name == "" {
			continue
		}
		out.SourceGroupNames[group.Name] = true
		if group.SingBox.Invalid != "" {
			// Never turn a partially decoded group into a smaller selector.
			group.Proxies = nil
			group.CustomSelection = true
		}
		groups[group.Name] = group
		sourceGroups = append(sourceGroups, group)
	}
	servers, _ := d["servers"].([]any)
	direct := make(map[ir.DNSServer]struct{})
	remote := make(map[ir.DNSServer]struct{})
	serversByTag := map[string]ir.DNSServer{}
	// Bind only unambiguous, self-contained DNS transports. A second
	// server with the same tag disqualifies it even if one fails parsing.
	resolverTargets := make(map[string][]*ir.SingBoxDialerOptions)
	leaves := make(map[string]bool)
	for _, g := range dialers {
		if g.SingBoxLeaf() {
			leaves[g.Name] = true
		}
		if g.Type == "direct" && g.SingBox.Invalid == "" {
			if tag := dialResolverTag(g.SingBox.Options["domain_resolver"]); tag != "" {
				resolverTargets[tag] = append(resolverTargets[tag], g.SingBox)
			}
		}
	}
	seenResolvers := make(map[string]bool)
	final := scalarText(d["final"])
	for i, s := range servers {
		if err := ctx.Err(); err != nil {
			return ir.SemanticDNS{}, err
		}
		m := asMap(s)
		tag := scalarText(m["tag"])
		if m != nil && (m["tag"] == nil || m["tag"] == "") {
			tag = strconv.Itoa(i)
		}
		if targets := resolverTargets[tag]; len(targets) > 0 {
			if seenResolvers[tag] {
				for _, sb := range targets {
					sb.Resolver = nil
				}
				delete(resolverTargets, tag)
			}
			seenResolvers[tag] = true
		}
		selected := final == "" && i == 0 || final != "" && final == tag
		kind := strings.ToLower(scalarText(m["type"]))
		raw := ""
		legacy := false
		if a := scalarText(m["address"]); a != "" { // legacy format
			raw = a
			legacy = true
		} else if kind == "local" {
			raw = "local"
		} else if kind != "" {
			raw = typedDNSAddress(kind, m)
		}
		srv, ok := ParseDNSServerString(raw)
		if !ok {
			out.HasSourceDNS = true
			if selected {
				out.LostFinalResolver = true
			}
			if kind == "hosts" {
				complete, err := promoteSingBoxHosts(ctx, m, &out)
				if err != nil {
					return ir.SemanticDNS{}, err
				}
				if complete {
					continue
				}
				meta.AddWarning("部分 sing-box hosts 映射或本地文件无法保留")
			}
			out.DroppedResolvers = true
			continue
		}
		if detour := scalarText(m["detour"]); detour != "" {
			srv.DetourTag = detour
			if directTags[detour] && outboundCounts[detour] == 1 || detour == "direct" && outboundCounts[detour] == 0 {
				srv.DetourTag = "direct"
				srv.Detour = "direct"
			} else {
				srv.Detour = "proxy"
				srv.DetourNode = true
				if leaves[detour] {
					bindDNSControl(&out, detour, outboundCounts[detour], srv.Type == "local")
				}
				group := groups[detour]
				if members := group.Proxies; len(members) > 0 && outboundCounts[detour] == 1 {
					srv.DetourNode = false
					srv.DetourGroup = true
					for _, member := range members {
						if member == "" || outboundCounts[member] != 1 || member == detour {
							srv.DetourGroup = false
							break
						}
					}
					// A single concrete outbound can be followed through renaming.
					// Nested selectors must keep their group identity for restoration.
					plainSelector := group.Type == "select" && !group.HasSelectionOptions()
					if srv.DetourGroup && plainSelector && len(members) == 1 && !out.SourceGroupNames[members[0]] {
						member := members[0]
						if leaves[member] && !directTags[member] {
							srv.DetourTag = member
							srv.DetourGroup = group.CustomSelection
							srv.DetourNode = true
							bindDNSControl(&out, member, outboundCounts[member], srv.Type == "local")
						} else if plain, direct := directTags[member]; direct {
							srv.DetourTag = "direct"
							srv.Detour = "direct"
							// A plain selector with only the default dialer has no choice to lose.
							srv.DetourGroup = !plain || group.CustomSelection
						} else {
							srv.DetourTag = members[0]
							srv.DetourNode = true
						}
					} else if srv.DetourGroup {
						referenced[detour] = true
					}
				}
			}
		} else if legacy && srv.Type != "local" {
			legacyImplicitDetour = true
		} else {
			// Typed sing-box DNS servers use a direct dialer by default.
			srv.Detour = "direct"
		}
		if m["domain_resolver"] != nil || m["address_resolver"] != nil {
			meta.AddWarning("sing-box DNS server domain resolver is not preserved")
		}
		unsupportedOptions := false
		for key := range m {
			switch key {
			case "tag", "type", "address", "server", "server_port", "path", "detour", "domain_resolver", "address_resolver":
			default:
				unsupportedOptions = true
			}
		}
		if unsupportedOptions {
			meta.AddWarning("sing-box DNS server contains options that are not preserved")
		}
		if tag != "" {
			serversByTag[tag] = srv
			if !unsupportedOptions && srv.Detour == "direct" && !srv.DetourGroup && m["domain_resolver"] == nil && m["address_resolver"] == nil {
				for _, sb := range resolverTargets[tag] {
					sb.Resolver = &srv
				}
			}
		}
		if selected {
			out.FinalServer = &srv
		}
		out.HasSourceDNS = true
		if classifyDNSServer(srv, false) {
			out.RemoteServers = appendUniqueDNSServer(out.RemoteServers, remote, srv)
		} else {
			out.DirectServers = appendUniqueDNSServer(out.DirectServers, direct, srv)
		}
		if len(direct)+len(remote) > maxDNSServers {
			return ir.SemanticDNS{}, errTooManyDNSServers
		}
	}
	if strategy != "" && !out.HasSourceDNS {
		out.DefaultsOnly, out.HasSourceDNS = true, true
	}
	if legacyImplicitDetour {
		meta.AddWarning("legacy sing-box DNS servers without an explicit detour may use different routing after conversion")
	}
	if final != "" && out.FinalServer == nil && !out.LostFinalResolver {
		meta.AddWarning("sing-box DNS final 引用的服务器标签不存在")
		// With no surviving resolver the default must be replaced, just as
		// when final explicitly selected an unsupported server.
		if out.DroppedResolvers && len(direct)+len(remote) == 0 {
			out.LostFinalResolver = true
		}
	}
	if hasUnknown {
		meta.AddWarning("sing-box DNS settings contain options that are not preserved")
	}
	if rules, ok := d["rules"].([]any); ok {
		if len(rules) > ir.MaxDNSPolicies {
			return ir.SemanticDNS{}, ir.ErrTooManyDNSPolicies
		}
		for _, item := range rules {
			if err := ctx.Err(); err != nil {
				return ir.SemanticDNS{}, err
			}
			rule := asMap(item)
			// These actions have no resolver to look up. Report the omitted
			// action separately from routing rules that lost their server.
			switch action := scalarText(rule["action"]); action {
			case "reject", "predefined", "respond", "route-options":
				meta.AddWarning("已省略 sing-box DNS 动作 " + action + "，目标配置不会执行该动作")
				continue
			}
			serverTag := scalarText(rule["server"])
			var server ir.DNSServer
			var found bool
			if serverTag != "" {
				server, found = serversByTag[serverTag]
			}
			if !found {
				out.DroppedPolicies++
				meta.AddWarning("sing-box DNS rule could not be preserved")
				continue
			}
			// A simple match-only rule maps directly to individual semantic policies.
			// Other conditions are conjunctive and cannot be flattened safely.
			simple := true
			for key := range rule {
				switch key {
				case "server", "action", "domain", "domain_suffix", "domain_keyword":
				default:
					simple = false
				}
			}
			if action := scalarText(rule["action"]); action != "" && action != "route" {
				simple = false
			}
			if !simple {
				out.DroppedPolicies++
				meta.AddWarning("sing-box DNS rule with unsupported conditions or action was omitted")
				continue
			}
			before := len(out.Policies)
			for _, key := range []string{"domain", "domain_suffix", "domain_keyword"} {
				for pattern := range strList(rule[key]) {
					if len(out.Policies) >= ir.MaxDNSPolicies {
						return ir.SemanticDNS{}, ir.ErrTooManyDNSPolicies
					}
					out.Policies = append(out.Policies, ir.DNSPolicyRule{MatchType: key, Pattern: pattern, Servers: []ir.DNSServer{server}})
				}
			}
			if len(out.Policies) == before {
				out.DroppedPolicies++
				meta.AddWarning("sing-box DNS rule without a supported domain match was omitted")
			}
		}
	}
	retainDNSGroups(&out, sourceGroups, referenced, leaves, outboundCounts)
	return out, nil
}
