package ruleset

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
)

var (
	clashPayloadKey = regexp.MustCompile(`(?m)^\s*\{?\s*["']?payload["']?\s*:`)
	// Shared across compilers. Only the YAML tree build and extraction need
	// serialization; downloads and subsequent rule compilation stay parallel.
	largeClashDecodes = make(chan struct{}, 1)
)

const largeClashPayload = 128 << 10

// One URL can feed several groups. Keep decoded values only until their
// final reference, but never refund their work from the compile budget.
type payloadKey struct{ kind, src string }

type rulePayloads struct {
	lastUse      map[payloadKey]int
	decoded      map[payloadKey][]string
	items, bytes int
}

func newRulePayloads(rulesets []iniRuleset) *rulePayloads {
	p := &rulePayloads{lastUse: make(map[payloadKey]int), decoded: make(map[payloadKey][]string)}
	for i, rs := range rulesets {
		if rs.kind != "literal" {
			p.lastUse[payloadKey{rs.kind, rs.src}] = i
		}
	}
	return p
}

func (p *rulePayloads) apply(ctx context.Context, i int, rs iniRuleset, body []byte, skip bool, addRule func(ir.Rule) error) error {
	key := payloadKey{rs.kind, rs.src}
	decoded, cached := p.decoded[key]
	last := p.lastUse[key] == i
	if last {
		delete(p.decoded, key)
	}
	if skip {
		return nil
	}

	var items iter.Seq[string]
	if rs.kind == "list" {
		items = ruleLines(body)
	} else {
		if !cached {
			var err error
			decoded, err = parseClashPayloadItems(ctx, body)
			if err != nil {
				return err
			}
			if len(decoded) > maxTotalRuleItems-p.items {
				return ruleItemLimit(maxTotalRuleItems)
			}
		}
		items = slices.Values(decoded)
	}
	count := 0
	for item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		if rs.kind == "list" && (strings.HasPrefix(item, ";") || strings.HasPrefix(item, "//")) {
			continue
		}
		if !cached {
			count++
			p.items++
			p.bytes += len(item)
			if count > maxRuleListItems {
				return ruleItemLimit(maxRuleListItems)
			}
			if p.items > maxTotalRuleItems {
				return ruleItemLimit(maxTotalRuleItems)
			}
			if p.bytes > maxRuleBodyBytes {
				return Error{http.StatusBadRequest, "config_invalid", "远程规则集展开内容合计超过 32 MiB 上限"}
			}
		}
		// Charge the full decoded scalar before trimming. YAML aliases can
		// repeat padding as well as the effective rule text.
		if rs.kind != "list" {
			item = strings.Trim(strings.TrimSpace(item), `"'`)
		}
		if item != "" {
			if err := addRemoteRule(item, rs, addRule); err != nil {
				return err
			}
		}
	}
	if !cached && !last {
		// A nil entry records an already-counted streaming text list.
		p.decoded[key] = decoded
	}
	return ctx.Err()
}

func ruleItemLimit(limit int) Error {
	field := "单个远程规则集"
	if limit == maxTotalRuleItems {
		field = "远程规则集合计"
	}
	return Error{http.StatusBadRequest, "config_invalid", fmt.Sprintf("%s条目超过上限 %d", field, limit)}
}

// Count common dense block and flow forms before yaml.v3 allocates its tree.
// This is a coarse guard, not a YAML decoder. Leave exact counts, including
// empty entries and aliases, to the sequence check below. Commas in classic
// rules, quoted scalars, and comments are not flow separators.
func precheckClashPayload(ctx context.Context, body []byte) error {
	if len(body) < 2*maxRuleListItems {
		return nil
	}
	var block, flow, separators int
	for line := range bytes.FieldsFuncSeq(body, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if err := ctx.Err(); err != nil {
			return err
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		if line[0] == '-' && (len(line) == 1 || line[1] == ' ' || line[1] == '\t') {
			block++
			if block > maxRuleListItems {
				return ruleItemLimit(maxRuleListItems)
			}
		}
		if flow == 0 && !bytes.ContainsAny(line, "[{") {
			continue
		}
		var quote byte
		for i := 0; i < len(line); i++ {
			ch := line[i]
			if quote != 0 {
				if ch == '\\' && quote == '"' {
					i++
				} else if ch == quote {
					quote = 0
				}
				continue
			}
			if ch == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
				break
			}
			switch ch {
			case '\'', '"':
				quote = ch
			case '[', '{':
				flow++
			case ']', '}':
				if flow > 0 {
					flow--
				}
			case ',':
				if flow > 0 {
					separators++
					// Allow metadata outside the payload sequence and a trailing comma.
					if separators > 2*maxRuleListItems {
						return ruleItemLimit(maxRuleListItems)
					}
				}
			}
		}
	}
	return nil
}

// Stream plain text without copying an entire body to remove CRs.
func ruleLines(body []byte) iter.Seq[string] {
	return func(yield func(string) bool) {
		for raw := range bytes.SplitSeq(body, []byte{'\n'}) {
			line := trimRuleLine(strings.ReplaceAll(string(bytes.TrimSuffix(raw, []byte{'\r'})), "\r", ""))
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if !yield(line) {
				return
			}
		}
	}
}

type rulesetReader struct {
	ctx context.Context
	r   *bytes.Reader
}

func (r rulesetReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func parseClashPayloadItems(ctx context.Context, body []byte) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	body = bytes.TrimPrefix(body, []byte("\uFEFF"))
	if err := precheckClashPayload(ctx, body); err != nil {
		return nil, err
	}
	if len(body) >= largeClashPayload {
		select {
		case largeClashDecodes <- struct{}{}:
			defer func() { <-largeClashDecodes }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	invalid := Error{http.StatusBadRequest, "config_invalid", "invalid Clash ruleset payload"}
	var root yaml.Node
	decoder := yaml.NewDecoder(rulesetReader{ctx, bytes.NewReader(body)})
	err := decoder.Decode(&root)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil && len(root.Content) > 0 && root.Content[0].Kind == yaml.MappingNode {
		if err := yamlcheck.CheckKeys(ctx, &root); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, invalid
		}
		var doc struct {
			Payload yaml.Node `yaml:"payload"`
		}
		if err := root.Decode(&doc); err != nil {
			return nil, invalid
		}
		payload := &doc.Payload
		if payload.Kind == yaml.AliasNode {
			payload = payload.Alias
		}
		if payload == nil || payload.Kind != yaml.SequenceNode {
			return nil, invalid
		}
		if len(payload.Content) > maxRuleListItems {
			return nil, ruleItemLimit(maxRuleListItems)
		}
		var extra yaml.Node
		if nextErr := decoder.Decode(&extra); nextErr != io.EOF {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, Error{http.StatusBadRequest, "config_invalid", "Clash ruleset must contain a single YAML document"}
		}
		// Resolve only scalar aliases. Charge their expanded bytes before
		// decoding so repeated long values cannot bypass the download cap.
		remaining := MaxRuleListBytes
		for _, item := range payload.Content {
			if item.Kind == yaml.AliasNode {
				item = item.Alias
			}
			if item == nil || item.Kind != yaml.ScalarNode {
				return nil, invalid
			}
			remaining -= len(item.Value)
			if remaining < 0 {
				return nil, Error{http.StatusBadRequest, "config_invalid", "Clash payload 展开内容超过 4 MiB 上限"}
			}
		}
		var items []string
		if err := payload.Decode(&items); err != nil {
			return nil, invalid
		}
		// yaml.v3 discards nulls in []string. Keep them in the raw count.
		for len(items) < len(payload.Content) {
			items = append(items, "")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return items, nil
	}
	if clashPayloadKey.Match(body) || bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		return nil, invalid
	}
	var out []string
	for line := range ruleLines(body) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.HasPrefix(line, "payload:") {
			continue
		}
		line = strings.TrimPrefix(line, "-")
		if line != "" {
			if len(out) >= maxRuleListItems {
				return nil, ruleItemLimit(maxRuleListItems)
			}
			out = append(out, line)
		}
	}
	return out, nil
}
