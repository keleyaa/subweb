package parser

import (
	"bytes"
	"context"
	"errors"
)

const (
	maxYAMLFlowCollections = 100_000
	maxYAMLFlowCommas      = 150_000
	maxYAMLBlockEntries    = 150_000
	maxYAMLLines           = 300_000
)

var errYAMLStructure = errors.New("YAML structure too complex")

// yaml.v3 also treats NEL, LS and PS as line breaks.
func yamlLineBreak(r rune) bool {
	return r == '\n' || r == '\r' || r == '\u0085' || r == '\u2028' || r == '\u2029'
}

// Count dense forms before yaml.v3 allocates nodes. This is not a syntax
// validator. The AST still determines exact node, depth and alias counts.
func precheckYAML(ctx context.Context, data []byte) error {
	if len(data) <= min(maxYAMLFlowCollections, maxYAMLFlowCommas, maxYAMLBlockEntries, maxYAMLLines) {
		return ctx.Err()
	}
	var b yamlBudget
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
	collections, commas, entries, lines int
	flow, literalIndent, plainIndent    int
	quote                               byte
	plain                               bool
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
	b.lines++
	if b.lines > maxYAMLLines {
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
		if property == '!' || property == '&' && c != ',' && c != ']' && c != '}' && c != ':' && c != '?' {
			continue
		}
		property = 0
		blankAfter := i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t'
		switch {
		case c == '#' && (!b.plain || i == indent || line[i-1] == ' ' || line[i-1] == '\t'):
			return nil
		case c == ':' && (blankAfter || b.flow > 0 && !b.plain):
			b.plain = false
			b.plainIndent = column
		case b.flow > 0 && c == ',':
			b.commas++
			if b.commas > maxYAMLFlowCommas {
				return errYAMLStructure
			}
			b.plain = false
		case b.flow > 0 && (c == ']' || c == '}'):
			b.flow--
			b.plain = false
		case (c == '[' || c == '{') && (b.flow > 0 || !b.plain):
			b.collections++
			if b.collections > maxYAMLFlowCollections {
				return errYAMLStructure
			}
			b.flow++
			b.plain = false
		case b.plain:
			// An apostrophe in don't is not the start of a quoted scalar.
			// Likewise, commas and brackets are plain text in block rules.
		case c == '\'' || c == '"':
			b.quote = c
		case c == '&' || c == '!':
			property = c
		case c == '-' && blankAfter:
			b.entries++
			if b.entries > maxYAMLBlockEntries {
				return errYAMLStructure
			}
			b.plainIndent = i
			column = len(line) - len(bytes.TrimLeft(line[i+1:], " \t"))
		case c == '?' && (blankAfter || b.flow > 0):
		case b.flow == 0 && (c == '|' || c == '>'):
			b.literalIndent = b.plainIndent + 1
			return nil
		default:
			b.plain = true
		}
	}
	return nil
}
