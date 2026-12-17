package parser

import (
	"fmt"
	"strconv"
	"strings"
)

// Each field has one decoding rule. Keeping the fields ordered also keeps
// diagnostics deterministic when more than one value has the wrong type.
type mihomoFields struct {
	block                       string
	text, integer, flags, lists []string
}

func mihomoSchema(block, text, integer, flags, lists string) mihomoFields {
	return mihomoFields{block, strings.Fields(text), strings.Fields(integer), strings.Fields(flags), strings.Fields(lists)}
}

var mihomoNodeFields = []mihomoFields{
	mihomoSchema("",
		"name type server username password uuid cipher sni servername peer psk private-key public-key pre-shared-key token obfs-password flow dialer-proxy client-fingerprint fingerprint server-cert-fingerprint "+
			"ports plugin network protocol protocol-param obfs obfs-param packet-encoding auth auth-str auth_str congestion-controller udp-relay-mode ip ipv6 port-range transport multiplexing traffic-pattern handshake-mode ip-version interface-name congestion-controller-type up down hop-interval",
		"alterId mtu version heartbeat-interval udp-over-tcp-version routing-mark max-open-streams initial-stream-receive-window",
		"udp tfo tls skip-cert-verify reduce-rtt udp-over-tcp mptcp disable-sni", "alpn allowed-ips"),
	mihomoSchema("ech-opts", "config query-server-name", "", "enable", ""),
	mihomoSchema("reality-opts", "public-key short-id spider-x", "", "", ""),
	mihomoSchema("shadow-tls-opts", "password host", "version", "", ""),
	mihomoSchema("ws-opts", "path early-data-header-name", "max-early-data", "v2ray-http-upgrade v2ray-http-upgrade-fast-open", ""),
	mihomoSchema("http-opts", "method", "", "", "path"),
	mihomoSchema("h2-opts", "path method", "", "", "host"),
	mihomoSchema("grpc-opts", "grpc-service-name", "", "", ""),
	mihomoSchema("xhttp-opts", "path method host mode", "", "", ""),
	mihomoSchema("smux", "", "max-connections min-streams max-streams", "enabled padding only-tcp", ""),
	mihomoSchema("plugin-opts", "mode host path fingerprint password", "version", "tls mux skip-cert-verify", ""),
	mihomoSchema("obfs-opts", "mode host uri", "", "", ""),
}

var mihomoPeerFields = mihomoSchema("", "server public-key pre-shared-key", "port", "", "allowed-ips")

// Mihomo's YAML decoder accepts integer switches, but not quoted strings.
// Normalize before forwarding plugin options or extra fields to a renderer.
func mihomoBool(value any) (bool, bool) {
	switch v := value.(type) {
	case bool:
		return v, true
	case int:
		return v != 0, true
	case int64:
		return v != 0, true
	case uint64:
		return v != 0, true
	}
	return false, false
}

func validMihomoList(value any) bool {
	switch list := value.(type) {
	case []any:
		for _, item := range list {
			if _, ok := asStr(item); !ok {
				return false
			}
		}
		return true
	case []string:
		return true
	}
	return false
}

func (s mihomoFields) validate(m map[string]any, prefix string) error {
	for _, key := range s.text {
		if v := m[key]; v != nil {
			if _, ok := asStr(v); !ok {
				return invalidMihomoField(prefix + key)
			}
		}
	}
	for _, key := range s.integer {
		if v := m[key]; v != nil {
			if _, err := strconv.Atoi(scalarText(v)); err != nil {
				return invalidMihomoField(prefix + key)
			}
		}
	}
	for _, key := range s.flags {
		if v := m[key]; v != nil {
			b, ok := mihomoBool(v)
			if !ok {
				return invalidMihomoField(prefix + key)
			}
			m[key] = b
		}
	}
	for _, key := range s.lists {
		if v := m[key]; v != nil && !validMihomoList(v) {
			return invalidMihomoField(prefix + key)
		}
	}
	if raw := m["headers"]; raw != nil {
		headers := asMap(raw)
		if headers == nil {
			return invalidMihomoField(prefix + "headers")
		}
		for _, value := range headers {
			_, scalar := asStr(value)
			switch s.block {
			case "http-opts":
				if !validMihomoList(value) {
					return invalidMihomoField(prefix + "headers")
				}
			case "ws-opts", "xhttp-opts":
				if !scalar {
					return invalidMihomoField(prefix + "headers")
				}
			default:
				if !scalar && !validMihomoList(value) {
					return invalidMihomoField(prefix + "headers")
				}
			}
		}
	}
	return nil
}

func validateMihomoScalars(m map[string]any) error {
	for _, schema := range mihomoNodeFields {
		fields, prefix := m, ""
		if schema.block != "" {
			if m[schema.block] == nil {
				continue
			}
			fields = asMap(m[schema.block])
			// Older Snell sources can use the mode alone.
			if schema.block == "obfs-opts" && fields == nil {
				if _, ok := asStr(m[schema.block]); ok {
					continue
				}
			}
			if fields == nil {
				return invalidMihomoField(schema.block)
			}
			prefix = schema.block + "."
		}
		if err := schema.validate(fields, prefix); err != nil {
			return err
		}
	}
	if extra := asMap(m["xhttp-opts"])["extra"]; extra != nil && asMap(extra) == nil {
		return invalidMihomoField("xhttp-opts.extra")
	}
	if value := m["port"]; value != nil {
		if _, ok := asStr(value); !ok {
			return invalidMihomoField("port")
		}
	}

	if raw := m["peers"]; raw != nil {
		peers, ok := raw.([]any)
		if !ok {
			return invalidMihomoField("peers")
		}
		for i, p := range peers {
			peer := asMap(p)
			prefix := fmt.Sprintf("peers[%d]", i)
			if peer == nil {
				return invalidMihomoField(prefix)
			}
			if err := mihomoPeerFields.validate(peer, prefix+"."); err != nil {
				return err
			}
		}
	}
	if strings.EqualFold(scalarText(m["type"]), "anytls") {
		for _, key := range []string{"idle-session-check-interval", "idle-session-timeout", "min-idle-session"} {
			if value := m[key]; value != nil {
				if _, ok := asStr(value); !ok {
					return invalidMihomoField(key)
				}
			}
		}
	}
	// An enabled mux needs a protocol name, never a coerced number.
	mux := asMap(m["smux"])
	if v := mux["protocol"]; v != nil {
		_, text := v.(string)
		_, scalar := asStr(v)
		if !scalar || mux["enabled"] == true && !text {
			return invalidMihomoField("smux.protocol")
		}
	}
	return nil
}
