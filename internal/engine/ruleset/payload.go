package ruleset

import (
	"bytes"
	"context"
	"encoding/base64"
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
	if err := yamlcheck.Precheck(ctx, body, yamlcheck.PrecheckLimits{Collections: 75000, Commas: 2 * maxRuleListItems, Entries: maxRuleListItems, Mappings: 75000, Lines: 150000, Depth: 64}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ruleItemLimit(maxRuleListItems)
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
		if err := yamlcheck.CheckAST(ctx, &root, 150000, 64, 2000); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, invalid
		}
		if err := yamlcheck.CheckKeys(ctx, &root); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, invalid
		}

		payload, err := findClashPayload(ctx, root.Content[0])
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, invalid
		}
		if payload != nil && payload.Kind == yaml.AliasNode {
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

		remaining := MaxRuleListBytes
		items := make([]string, 0, len(payload.Content))
		for _, item := range payload.Content {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if item.Kind == yaml.AliasNode {
				item = item.Alias
			}
			if item == nil || item.Kind != yaml.ScalarNode {
				return nil, invalid
			}
			size := len(item.Value)
			if item.ShortTag() == "!!binary" {
				size = base64.StdEncoding.DecodedLen(size)
			}
			if size > remaining {
				return nil, Error{http.StatusBadRequest, "config_invalid", "Clash payload 展开内容超过 4 MiB 上限"}
			}
			remaining -= size
			text := item.Value
			switch item.ShortTag() {
			case "!!null":
				text = ""
			case "!!binary":
				v, err := yamlcheck.Decode(ctx, item, yamlcheck.Limits{MaxExpandedBytes: max(size, 1)})
				if err != nil {
					return nil, invalid
				}
				text = v.(string)
			}
			items = append(items, text)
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

// Search only merge sources and mapping keys. Unknown values are never decoded.
func findClashPayload(ctx context.Context, root *yaml.Node) (*yaml.Node, error) {
	count := 0
	stack := make(map[*yaml.Node]bool)
	var find func(*yaml.Node, int) (*yaml.Node, error)
	find = func(n *yaml.Node, depth int) (*yaml.Node, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		count++
		if n == nil || depth > 64 || count > 400000 || stack[n] {
			return nil, yamlcheck.ErrComplexity
		}
		stack[n] = true
		defer delete(stack, n)
		if n.Kind == yaml.AliasNode {
			return find(n.Alias, depth+1)
		}
		if n.Kind == yaml.SequenceNode {
			for _, source := range n.Content {
				v, err := find(source, depth+1)
				if err != nil || v != nil {
					return v, err
				}
			}
			return nil, nil
		}
		if n.Kind != yaml.MappingNode {
			return nil, yamlcheck.ErrValue
		}
		var merge *yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			count++
			if count > 400000 {
				return nil, yamlcheck.ErrComplexity
			}
			key, err := yamlcheck.ScalarKey(n.Content[i])
			if err != nil {
				return nil, err
			}
			if key == "payload" {
				return n.Content[i+1], nil
			}
			if key == "<<" && n.Content[i].ShortTag() == "!!merge" {
				merge = n.Content[i+1]
			}
		}
		if merge != nil {
			return find(merge, depth+1)
		}
		return nil, nil
	}
	return find(root, 0)
}
