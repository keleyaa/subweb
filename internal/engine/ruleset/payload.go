package ruleset

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/yamlcheck"
)

var clashPayloadKey = regexp.MustCompile(`(?m)^\s*\{?\s*["']?payload["']?\s*:`)

// One URL can feed several groups. Keep decoded values only until their
// final reference, but never refund their work from the compile budget.
type payloadKey struct{ kind, src string }

type ruleScanCost struct {
	lines, bytes int
}

type decodedRulePayload struct {
	rules        []ir.Rule
	items, bytes int
	scan         ruleScanCost
}

type rulePayloads struct {
	lastUse                                            map[payloadKey]int
	decoded                                            map[payloadKey]decodedRulePayload
	items, bytes                                       int
	scanLines, scanBytes, evaluationBytes, uniqueItems int
}

func newRulePayloads(rulesets []iniRuleset) *rulePayloads {
	p := &rulePayloads{lastUse: make(map[payloadKey]int), decoded: make(map[payloadKey]decodedRulePayload)}
	for i, rs := range rulesets {
		if rs.kind != "literal" {
			p.lastUse[payloadKey{rs.kind, rs.src}] = i
		}
	}
	return p
}

func (p *rulePayloads) apply(ctx context.Context, i int, rs iniRuleset, body []byte, skip bool, addRule func(ir.Rule) error) error {
	key := payloadKey{rs.kind, rs.src}
	payload, cached := p.decoded[key]
	last := p.lastUse[key] == i
	if last {
		delete(p.decoded, key)
	}
	if skip {
		return nil
	}
	if !cached {
		beforeLines := p.scanLines
		if err := checkRuleScan(ctx, body, p); err != nil {
			return err
		}
		payload.scan = ruleScanCost{lines: p.scanLines - beforeLines, bytes: len(body)}
		var decoded []string
		var err error
		if rs.kind == "list" {
			err = ruleLines(ctx, body, true, func(line string) error {
				if len(decoded) >= maxRuleListItems {
					return ruleItemLimit(maxRuleListItems)
				}
				decoded = append(decoded, line)
				return nil
			})
		} else {
			decoded, err = parseClashPayloadItems(ctx, body)
		}
		if err != nil {
			return err
		}
		payload.items = len(decoded)
		p.uniqueItems += payload.items
		if p.uniqueItems > maxTotalRuleItems {
			return ruleItemLimit(maxTotalRuleItems)
		}
		payload.rules = make([]ir.Rule, 0, len(decoded))
		for _, item := range decoded {
			if err := ctx.Err(); err != nil {
				return err
			}
			payload.bytes += len(item)
			p.bytes += len(item)
			if p.bytes > maxRuleBodyBytes {
				return Error{http.StatusBadRequest, "config_invalid", "远程规则集展开内容合计超过 32 MiB 上限"}
			}
			if rs.kind != "list" {
				item = strings.Trim(strings.TrimSpace(item), `"'`)
			}
			if item != "" {
				// Normalize a shared payload once. Each replay still pays its
				// complete scan, item and byte costs and runs ordering checks.
				err := addRemoteRule(item, rs, func(r ir.Rule) error {
					r.Target = ""
					payload.rules = append(payload.rules, r)
					return nil
				})
				if err != nil {
					return err
				}
			}
		}
		if !last {
			p.decoded[key] = payload
		}
	} else if err := chargeRuleScan(ctx, p, payload.scan); err != nil {
		return err
	}
	p.items += payload.items
	if p.items > 2*maxTotalRuleItems {
		return Error{http.StatusBadRequest, "config_invalid", "远程规则集评估条目超过上限"}
	}
	p.evaluationBytes += payload.bytes
	if p.evaluationBytes > 2*maxRuleBodyBytes {
		return Error{http.StatusBadRequest, "config_invalid", "远程规则集评估内容合计超过 64 MiB 上限"}
	}
	for _, rule := range payload.rules {
		if err := ctx.Err(); err != nil {
			return err
		}
		rule.Target = rs.group
		if err := addRule(rule); err != nil {
			return err
		}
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

// Charge every line, including comments and empty entries, before decoding.
func checkRuleScan(ctx context.Context, body []byte, budget *rulePayloads) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	lines := bytes.Count(body, []byte{'\n'})
	if len(body) > 0 && body[len(body)-1] != '\n' {
		lines++
	}
	if lines > 4*maxRuleListItems {
		return ruleItemLimit(maxRuleListItems)
	}
	if budget != nil {
		return chargeRuleScan(ctx, budget, ruleScanCost{lines: lines, bytes: len(body)})
	}
	return ctx.Err()
}

func chargeRuleScan(ctx context.Context, budget *rulePayloads, cost ruleScanCost) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	budget.scanLines += cost.lines
	budget.scanBytes += cost.bytes
	if budget.scanLines > 4*maxTotalRuleItems || budget.scanBytes > 2*maxRuleBodyBytes {
		return ruleItemLimit(maxTotalRuleItems)
	}
	return ctx.Err()
}

func ruleLines(ctx context.Context, body []byte, skipComments bool, add func(string) error) error {
	for raw := range bytes.SplitSeq(body, []byte{'\n'}) {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(raw), []byte("\uFEFF")))
		if len(raw) == 0 || raw[0] == '#' ||
			skipComments && (raw[0] == ';' || bytes.HasPrefix(raw, []byte("//"))) {
			continue
		}
		line := trimRuleLine(strings.ReplaceAll(string(raw), "\r", ""))
		if err := add(line); err != nil {
			return err
		}
	}
	return ctx.Err()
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
	// Use the same input for the precheck, YAML decoder and text fallback.
	body = yamlcheck.TrimStreamBOMs(body)
	if err := precheckClashPayload(ctx, body); err != nil {
		return nil, err
	}
	release, err := yamlcheck.AcquireLargeParse(ctx, len(body))
	if err != nil {
		return nil, err
	}
	defer release()
	invalid := Error{http.StatusBadRequest, "config_invalid", "invalid Clash ruleset payload"}
	var root yaml.Node
	decoder := yaml.NewDecoder(rulesetReader{ctx, bytes.NewReader(body)})
	err = decoder.Decode(&root)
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
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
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
	if err := checkRuleScan(ctx, body, nil); err != nil {
		return nil, err
	}
	var out []string
	err = ruleLines(ctx, body, false, func(line string) error {
		if strings.HasPrefix(line, "payload:") {
			return nil
		}
		if line = strings.TrimPrefix(line, "-"); line != "" {
			if len(out) >= maxRuleListItems {
				return ruleItemLimit(maxRuleListItems)
			}
			out = append(out, line)
		}
		return nil
	})
	if err != nil {
		return nil, err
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
