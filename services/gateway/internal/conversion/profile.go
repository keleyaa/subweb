package conversion

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/url"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v3"
)

const maxProfileBytes = 512 << 10

// profile holds evidence for one document, never serialized as an HTTP result.
type profile struct {
	kind, family string
	root         map[string]any
	dns, rules   any
	nodes        []map[string]any
	nodeCount    *int
	deferred     bool
	echUnknown   bool
}

type profileComparison struct {
	DNS          string `json:"dns"`
	ECH          string `json:"ech"`
	Rules        string `json:"rules"`
	MissingNodes *int   `json:"missingNodes,omitempty"`
}

func parseProfile(body []byte) profile {
	if len(body) == 0 || len(body) > maxProfileBytes {
		return profile{}
	}
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	if nodes, ok := parseNodeList(body); ok {
		return nodes
	}
	if surge, ok := parseSurgeProfile(body); ok {
		return surge
	}
	root, ok := decodeProfileMap(body)
	if !ok {
		return profile{}
	}
	result := profile{root: root}
	switch {
	case hasKey(root, "proxies", "Proxy", "proxy-providers") && !hasKey(root, "outbounds", "inbounds"):
		// 两种拼写并存时，不猜测客户端会选择哪一组数据。
		for _, keys := range [][2]string{{"Proxy", "proxies"}, {"Rule", "rules"}, {"Proxy Group", "proxy-groups"}} {
			if hasKey(root, keys[0]) && hasKey(root, keys[1]) {
				return profile{}
			}
		}
		result.family, result.kind = "mihomo", "nodes"
		result.dns, result.rules = root["dns"], root["rules"]
		if hasKey(root, "Rule") {
			result.rules = root["Rule"]
		}
		if hasKey(root, "dns", "rules", "Rule", "Proxy Group", "proxy-groups", "mixed-port", "port", "tun", "mode") {
			result.kind = "mihomo"
		}
		if value, found := root["proxy-providers"]; found {
			providers, ok := value.(map[string]any)
			if !ok {
				return profile{}
			}
			if len(providers) > 0 {
				result.deferred, result.kind = true, "provider"
			}
		}
		nodes := root["proxies"]
		if hasKey(root, "Proxy") {
			nodes = root["Proxy"]
		}
		if !result.readNodes(nodes) {
			return profile{}
		}
	case hasKey(root, "outbounds") && !hasKey(root, "proxies", "Proxy", "proxy-providers"):
		result.family, result.kind = "singbox", "singbox"
		if !hasKey(root, "inbounds", "route", "dns", "experimental") {
			result.kind = "nodes"
		}
		result.dns, result.rules = root["dns"], root["route"]
		if !result.readNodes(root["outbounds"]) {
			return profile{}
		}
		actual := result.nodes[:0]
		for _, node := range result.nodes {
			switch node["type"] {
			case "selector", "urltest", "direct", "block", "dns":
			default:
				actual = append(actual, node)
			}
		}
		result.nodes, result.nodeCount = actual, intPointer(len(actual))
	default:
		return profile{}
	}
	return result
}

// Reject ambiguous, recursive and non-JSON-like YAML before decoding values.
// Mapping keys must be strings so typed keys cannot collide after conversion.
func decodeProfileMap(body []byte) (map[string]any, bool) {
	decoder := yaml.NewDecoder(bytes.NewReader(body))
	var doc, extra yaml.Node
	if decoder.Decode(&doc) != nil || len(doc.Content) != 1 || decoder.Decode(&extra) != io.EOF {
		return nil, false
	}
	var visited int
	var valid func(*yaml.Node, int) bool
	valid = func(node *yaml.Node, depth int) bool {
		visited++
		if depth > 32 || visited > 40000 || node.Anchor != "" || node.Kind == yaml.AliasNode || node.Style&yaml.TaggedStyle != 0 {
			return false
		}
		switch node.Kind {
		case yaml.MappingNode:
			keys := make(map[string]bool, len(node.Content)/2)
			for i := 0; i < len(node.Content); i += 2 {
				key := node.Content[i]
				if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || keys[key.Value] {
					return false
				}
				keys[key.Value] = true
			}
		case yaml.SequenceNode:
		case yaml.ScalarNode:
			switch node.Tag {
			case "!!str", "!!null", "!!bool", "!!int", "!!float":
			default:
				return false
			}
		default:
			return false
		}
		for _, child := range node.Content {
			if !valid(child, depth+1) {
				return false
			}
		}
		return true
	}
	if doc.Content[0].Kind != yaml.MappingNode || !valid(doc.Content[0], 0) {
		return nil, false
	}
	var result map[string]any
	if doc.Content[0].Decode(&result) != nil {
		return nil, false
	}
	return result, true
}

func hasKey(mapping map[string]any, keys ...string) bool {
	for _, key := range keys {
		if _, found := mapping[key]; found {
			return true
		}
	}
	return false
}

func intPointer(value int) *int { return &value }

func (p *profile) readNodes(value any) bool {
	if value == nil {
		return true
	}
	items, ok := value.([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok || stringField(entry, "type") == "" {
			return false
		}
		p.nodes = append(p.nodes, entry)
	}
	p.nodeCount = intPointer(len(p.nodes))
	return true
}

func parseNodeList(body []byte) (profile, bool) {
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		decoded, err := encoding.DecodeString(string(body))
		if err == nil && len(decoded) != 0 {
			body = decoded
			break
		}
	}
	p := profile{kind: "nodes", family: "uri"}
	scanner := bufio.NewScanner(bytes.NewReader(body))
	count := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		parsed, err := url.Parse(line)
		if err != nil || !validNodeURI(line) || !strings.Contains(line, "://") {
			return profile{}, false
		}
		if _, ok := allowedNodeSchemes[parsed.Scheme]; !ok {
			return profile{}, false
		}
		if parsed.Hostname() == "" {
			return profile{}, false
		}
		entry := map[string]any{"type": parsed.Scheme, "server": parsed.Hostname(), "port": parsed.Port()}
		if parsed.Port() == "" || parsed.Scheme == "vmess" || parsed.Scheme == "ssr" || parsed.Scheme == "ssd" {
			p.echUnknown = true
		}
		for key, values := range parsed.Query() {
			if strings.Contains(strings.ToLower(key), "ech") {
				entry["ech-opts"] = values
			}
		}
		p.nodes = append(p.nodes, entry)
		count++
	}
	p.nodeCount = intPointer(count)
	return p, scanner.Err() == nil && count > 0
}

func parseSurgeProfile(body []byte) (profile, bool) {
	p := profile{kind: "surge", family: "surge"}
	var section string
	var hasGeneral, hasProxies bool
	scanner := bufio.NewScanner(bytes.NewReader(body))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(line)
			hasGeneral = hasGeneral || section == "[general]"
			hasProxies = hasProxies || section == "[proxy]"
			continue
		}
		switch section {
		case "[rule]":
			p.rules = "present"
		case "[general]":
			key, _, _ := strings.Cut(line, "=")
			if strings.Contains(strings.ToLower(key), "dns") {
				p.dns = "present"
			}
		case "[proxy group]":
			p.deferred = p.deferred || strings.Contains(strings.ToLower(line), "policy-path")
		case "[proxy]":
			_, val, ok := strings.Cut(line, "=")
			parts := strings.SplitN(val, ",", 4)
			if ok && len(parts) >= 3 {
				entry := map[string]any{"type": strings.TrimSpace(parts[0]), "server": strings.TrimSpace(parts[1]), "port": strings.TrimSpace(parts[2])}
				if len(parts) == 4 && strings.Contains(strings.ToLower(parts[3]), "ech-config") {
					entry["ech-opts"] = "present"
				}
				p.nodes = append(p.nodes, entry)
			}
		}
	}
	p.nodeCount = intPointer(len(p.nodes))
	return p, scanner.Err() == nil && hasGeneral && hasProxies
}

func compareProfiles(source, output profile) profileComparison {
	result := profileComparison{DNS: "unknown", ECH: "unknown", Rules: "unknown"}
	if source.kind == "" || output.kind == "" {
		return result
	}
	result.DNS = compareSection(source.dns, output.dns, source.family == output.family && source.root != nil)
	result.Rules = compareSection(source.rules, output.rules, source.family == output.family && source.root != nil)
	if source.deferred || output.deferred {
		return result
	}
	sourceECH, outputECH := echValues(source), echValues(output)
	if !source.echUnknown && !output.echUnknown && len(sourceECH) > 0 {
		switch {
		case len(outputECH) == 0:
			result.ECH = "dropped"
		case source.family == output.family && reflect.DeepEqual(sourceECH, outputECH):
			result.ECH = "kept"
		case source.family == output.family:
			result.ECH = "changed"
		}
	}
	if source.nodeCount != nil && output.nodeCount != nil {
		before, after := connectionCounts(source.nodes), connectionCounts(output.nodes)
		if before != nil && after != nil && (source.family == output.family || source.family == "mihomo") {
			missing := 0
			for key, count := range before {
				if count > after[key] {
					missing += count - after[key]
				}
			}
			result.MissingNodes = intPointer(missing)
		}
	}
	return result
}

func compareSection(source, output any, sameRepresentation bool) string {
	switch {
	case source == nil:
		return "unknown"
	case output == nil:
		return "dropped"
	case !sameRepresentation:
		return "unknown"
	case reflect.DeepEqual(source, output):
		return "kept"
	default:
		return "changed"
	}
}

func echValues(p profile) map[string][]any {
	values := make(map[string][]any)
	for _, node := range p.nodes {
		value := node["ech-opts"]
		if tls, ok := node["tls"].(map[string]any); ok {
			value = tls["ech"]
		}
		if value != nil {
			values[nodeIdentity(node)] = append(values[nodeIdentity(node)], value)
		}
	}
	return values
}

func connectionCounts(nodes []map[string]any) map[string]int {
	counts := make(map[string]int)
	for _, node := range nodes {
		id := nodeIdentity(node)
		if id == "" {
			return nil
		}
		counts[id]++
	}
	return counts
}

func nodeIdentity(node map[string]any) string {
	kind, host, port := stringField(node, "type"), stringField(node, "server"), node["port"]
	if port == nil {
		port = node["server_port"]
	}
	if kind == "shadowsocks" {
		kind = "ss"
	}
	if kind == "" || host == "" || port == nil || port == "" {
		return ""
	}
	if text, ok := port.(string); ok {
		port = json.Number(text)
	}
	written, err := json.Marshal([]any{kind, strings.ToLower(host), port})
	if err != nil {
		return ""
	}
	return string(written)
}

func stringField(mapping map[string]any, key string) string {
	value, _ := mapping[key].(string)
	return value
}

// IsRecognizedProfile recognizes a bounded supported shape, not client compatibility.
func IsRecognizedProfile(body []byte) bool {
	p := parseProfile(body)
	return p.kind != "" && (p.deferred || (p.nodeCount != nil && *p.nodeCount > 0))
}
