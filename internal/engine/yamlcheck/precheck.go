package yamlcheck

import (
	"bytes"
	"context"
	"errors"
)

type PrecheckLimits struct {
	Collections, Commas, Entries, Mappings, Lines, Depth int
	NodeFieldLimits                                      map[string]int
}

var errYAMLStructure = errors.New("YAML structure too complex")

// yaml.v3 also treats NEL, LS and PS as line breaks.
func yamlLineBreak(r rune) bool {
	return r == '\n' || r == '\r' || r == '\u0085' || r == '\u2028' || r == '\u2029'
}

// Count dense forms before yaml.v3 allocates nodes. This is not a syntax
// validator. The AST still determines exact node, depth and alias counts.
func Precheck(ctx context.Context, data []byte, limits PrecheckLimits) error {
	b := yamlBudget{limits: limits}
	for line := range bytes.FieldsFuncSeq(data, yamlLineBreak) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := b.line(ctx, bytes.TrimPrefix(line, []byte("\uFEFF"))); err != nil {
			return err
		}
	}
	return ctx.Err()
}

type yamlBudget struct {
	collections, commas, entries, mappings, lines int
	limits                                        PrecheckLimits
	flow, literalIndent, plainIndent              int
	quote                                         byte
	plain                                         bool
	field                                         string
	fieldValue                                    bool
	nodeBlock                                     bool
	nodeIndent                                    int
	frames                                        [65]flowBudget
}

type flowBudget struct {
	nodes, next, root bool
	items, limit      int
}

func (b *yamlBudget) fieldName(raw []byte) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 1 && (raw[0] == '\'' || raw[0] == '"') && raw[len(raw)-1] == raw[0] {
		raw = raw[1 : len(raw)-1]
	}
	if bytes.Equal(raw, []byte("proxies")) {
		return "proxies"
	}
	if len(raw) <= 64 && b.limits.NodeFieldLimits[string(raw)] > 0 {
		return string(raw)
	}
	return ""
}

func (b *yamlBudget) line(ctx context.Context, line []byte) error {
	indent := len(line) - len(bytes.TrimLeft(line, " \t"))
	if indent == len(line) {
		return nil
	}
	if b.literalIndent > 0 && indent >= b.literalIndent {
		return nil
	}
	b.literalIndent = 0
	if b.quote == 0 && line[indent] == '#' {
		return nil
	}
	if b.flow == 0 && b.nodeBlock && indent <= b.nodeIndent && line[indent] != '-' {
		b.nodeBlock = false
	}
	b.lines++
	if b.lines > b.limits.Lines {
		return errYAMLStructure
	}
	if b.flow == 0 && indent <= b.plainIndent {
		b.plain = false
	}
	// A document marker is not a plain scalar. In particular, an
	// indented flow root on the next line starts a new value.
	if b.quote == 0 && indent == 0 && bytes.HasPrefix(line, []byte("---")) &&
		(len(line) == 3 || line[3] == ' ' || line[3] == '\t') {
		indent = 3
	}
	// After a compact sequence indicator, a mapping's key can start at
	// a deeper column than the dash (e.g. "- name: value").
	column := indent
	keyStart := -1
	var property byte
	for i := indent; i < len(line); i++ {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		c := line[i]
		if b.quote != 0 {
			switch {
			case c == '\\' && b.quote == '"':
				i++
			case c == '\'' && b.quote == '\'' && i+1 < len(line) && line[i+1] == '\'':
				i++
			case c == b.quote:
				b.quote = 0
			}
			continue
		}
		if c == ' ' || c == '\t' {
			property = 0
			continue
		}
		// Tag URIs may contain commas. An anchor, unlike a tag, can
		// end immediately before a flow separator or closing delimiter.
		if property != 0 && c != '[' && c != '{' && c != ',' && c != ']' && c != '}' && c != ':' && c != '?' {
			continue
		}
		property = 0
		if c == '#' && (!b.plain || i == indent || line[i-1] == ' ' || line[i-1] == '\t') {
			return nil
		}
		if b.flow > 0 && b.flow < len(b.frames) && c != ']' && c != '}' {
			frame := &b.frames[b.flow]
			if frame.next {
				frame.items++
				frame.next = false
				if frame.limit > 0 && frame.items > frame.limit {
					return errYAMLStructure
				}
			}
		}
		blankAfter := i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t'
		switch {
		case c == ':' && (blankAfter || b.flow > 0 && !b.plain):
			b.field = ""
			b.fieldValue = true
			if keyStart >= 0 {
				b.field = b.fieldName(line[keyStart:i])
			}
			keyStart = -1
			if b.flow == 0 {
				if b.field == "proxies" && column == 0 {
					b.nodeBlock, b.nodeIndent = true, column
				}
				b.mappings++
				if b.mappings > b.limits.Mappings {
					return errYAMLStructure
				}
			}
			b.plain = false
			b.plainIndent = column
		case b.flow > 0 && c == ',':
			b.frames[b.flow].next = true
			b.field, keyStart = "", -1
			b.commas++
			if b.commas > b.limits.Commas {
				return errYAMLStructure
			}
			b.plain = false
		case b.flow > 0 && (c == ']' || c == '}'):
			b.flow--
			b.field, keyStart = "", -1
			b.plain = false
		case (c == '[' || c == '{') && (b.flow > 0 || !b.plain):
			root := b.flow == 0 && !b.fieldValue && c == '{'
			proxies := b.field == "proxies" && (b.flow == 0 && column == 0 || b.flow == 1 && b.frames[1].root)
			b.collections++
			if b.collections > b.limits.Collections {
				return errYAMLStructure
			}
			b.flow++
			if b.flow > b.limits.Depth || b.flow >= len(b.frames) {
				return errYAMLStructure
			}
			nodes := b.nodeBlock || proxies || b.flow > 1 && b.frames[b.flow-1].nodes
			limit := 0
			if nodes {
				limit = b.limits.NodeFieldLimits[b.field]
			}
			b.frames[b.flow] = flowBudget{nodes: nodes, next: true, root: root, limit: limit}
			b.field, keyStart = "", -1
			b.fieldValue = false
			b.plain = false
		case b.plain:
			// An apostrophe in don't is not the start of a quoted scalar.
			// Likewise, commas and brackets are plain text in block rules.
		case c == '\'' || c == '"':
			keyStart = i
			b.quote = c
			b.fieldValue = false
		case c == '&' || c == '!':
			property = c
		case c == '-' && blankAfter:
			b.entries++
			if b.entries > b.limits.Entries {
				return errYAMLStructure
			}
			b.plainIndent = i
			column = len(line) - len(bytes.TrimLeft(line[i+1:], " \t"))
		case c == '?' && (blankAfter || b.flow > 0):
			if b.flow == 0 {
				b.entries++
				if b.entries > b.limits.Entries {
					return errYAMLStructure
				}
				b.plainIndent = i
				column = len(line) - len(bytes.TrimLeft(line[i+1:], " \t"))
			}
		case b.flow == 0 && (c == '|' || c == '>'):
			if digit, ok := blockHeader(line[i+1:]); ok {
				b.literalIndent = max(b.plainIndent, indent) + 1
				if digit > 0 {
					b.literalIndent = max(b.literalIndent, b.plainIndent+digit)
				}
				return nil
			}
			b.plain = true
		default:
			if keyStart < 0 {
				keyStart = i
			}
			b.field = ""
			b.fieldValue = false
			b.plain = true
		}
	}
	return nil
}

// Only a syntactically valid block header may hide subsequent literal lines.
func blockHeader(tail []byte) (int, bool) {
	digit, chomp := 0, false
	for i, c := range tail {
		switch {
		case c >= '1' && c <= '9' && digit == 0:
			digit = int(c - '0')
		case (c == '+' || c == '-') && !chomp:
			chomp = true
		case c == ' ' || c == '\t':
			rest := bytes.TrimSpace(tail[i:])
			return digit, len(rest) == 0 || rest[0] == '#'
		default:
			return 0, false
		}
	}
	return digit, true
}
