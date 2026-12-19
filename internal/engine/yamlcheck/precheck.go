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

// ErrLineBOMStructure identifies structural rejection after an interior
// line-leading BOM. Its message and underlying structure error are preserved.
var ErrLineBOMStructure = errors.Join(errYAMLStructure)

const utf8BOM = "\uFEFF"

// TrimStreamBOMs removes consecutive UTF-8 BOMs at the start of a stream.
func TrimStreamBOMs(data []byte) []byte {
	for bytes.HasPrefix(data, []byte(utf8BOM)) {
		data = data[len(utf8BOM):]
	}
	return data
}

// yaml.v3 also treats NEL, LS and PS as line breaks.
func yamlLineBreak(r rune) bool {
	return r == '\n' || r == '\r' || r == '\u0085' || r == '\u2028' || r == '\u2029'
}

// Count dense forms before yaml.v3 allocates nodes. This is not a syntax
// validator. The AST still determines exact node, depth and alias counts.
func Precheck(ctx context.Context, data []byte, limits PrecheckLimits) error {
	// Count structure after stream-leading BOMs. Interior lines still reach
	// the scanner unchanged so their indentation and comments stay aligned.
	data = TrimStreamBOMs(data)
	b := yamlBudget{limits: limits}
	lineBOM := false
	checkLine := func(line []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		lineBOM = lineBOM || bytes.HasPrefix(line, []byte(utf8BOM))
		err := b.line(ctx, line)
		if err == errYAMLStructure && lineBOM {
			return ErrLineBOMStructure
		}
		return err
	}
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		// Most YAML lines contain only LF separators. Avoid decoding every
		// ASCII rune before the structural scan can reject a dense line.
		if bytes.IndexByte(line, '\r') >= 0 || bytes.IndexByte(line, 0xc2) >= 0 || bytes.IndexByte(line, 0xe2) >= 0 {
			for part := range bytes.FieldsFuncSeq(line, yamlLineBreak) {
				if err := checkLine(part); err != nil {
					return err
				}
			}
			continue
		}
		if err := checkLine(line); err != nil {
			return err
		}
	}
	if b.quote != 0 {
		return errYAMLStructure
	}
	return ctx.Err()
}

type yamlBudget struct {
	collections, commas, entries, mappings, lines int
	limits                                        PrecheckLimits
	flow, literalIndent, plainIndent              int
	quote                                         byte
	literalAuto                                   bool
	quotedCommas, quotedCollections, quoteIndent  int
	blockColumns                                  []int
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

// Block indicators register the column of their owning sequence item or
// mapping key. A value on a later line can be indented differently.
func (b *yamlBudget) block(column int) {
	if len(b.blockColumns) == 0 || column > b.blockColumns[len(b.blockColumns)-1] {
		b.blockColumns = append(b.blockColumns, column)
	}
}

func (b *yamlBudget) line(ctx context.Context, line []byte) error {
	indent := len(line) - len(bytes.TrimLeft(line, " \t"))
	if indent == len(line) {
		if b.literalAuto {
			b.literalIndent = max(b.literalIndent, len(bytes.TrimRight(line, "\t")))
		}
		return nil
	}
	if b.literalIndent > 0 {
		contentIndent := len(line) - len(bytes.TrimLeft(line, " "))
		if b.literalAuto {
			b.literalAuto = false
			b.literalIndent = max(b.literalIndent, contentIndent)
		}
		if contentIndent >= b.literalIndent {
			return nil
		}
		b.literalIndent = 0
	}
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
	documentMarker := indent == 0 && len(line) >= 3 &&
		(bytes.HasPrefix(line, []byte("---")) || bytes.HasPrefix(line, []byte("..."))) &&
		(len(line) == 3 || line[3] == ' ' || line[3] == '\t')
	if documentMarker {
		if b.quote != 0 {
			return errYAMLStructure
		}
		b.blockColumns = b.blockColumns[:0]
		b.plain, b.fieldValue = false, false
		b.field = ""
		indent = 3
	} else if b.flow == 0 && b.quote == 0 {
		for len(b.blockColumns) > 0 && b.blockColumns[len(b.blockColumns)-1] > indent {
			b.blockColumns = b.blockColumns[:len(b.blockColumns)-1]
		}
	}
	// After a compact sequence indicator, a mapping's key can start at
	// a deeper column than the dash (e.g. "- name: value").
	column := indent
	// A dedented mapping or sequence-looking line is a potential flow
	// structure hidden by a scanner desynchronization. Arbitrary punctuation
	// in indented multiline scalars does not count as structure.
	suspectQuote := b.quote != 0 && indent <= b.quoteIndent &&
		bytes.Contains(line[indent:], []byte(":"))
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
			// A desynchronized quote must not hide a dense flow structure.
			// Single-line scalars and ordinary multiline text are unaffected.
			if suspectQuote {
				switch c {
				case ',':
					b.quotedCommas++
				case '[', '{':
					b.quotedCollections++
				}
				if b.quotedCommas > b.limits.Commas || b.quotedCollections > b.limits.Collections {
					return errYAMLStructure
				}
			}
			switch {
			case c == '\\' && b.quote == '"':
				i++
			case c == '\'' && b.quote == '\'' && i+1 < len(line) && line[i+1] == '\'':
				i++
			case c == b.quote:
				b.quote = 0
				suspectQuote = false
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
				b.block(column)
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
				if limit = b.limits.NodeFieldLimits[b.field]; limit > 0 {
					limit = max(limit, 1024)
				}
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
			b.quoteIndent = column
			b.fieldValue = false
		case c == '&' || c == '!':
			property = c
		case c == '-' && blankAfter:
			b.block(i)
			b.entries++
			if b.entries > b.limits.Entries {
				return errYAMLStructure
			}
			b.plainIndent = i
			column = len(line) - len(bytes.TrimLeft(line[i+1:], " \t"))
		case c == '?' && (blankAfter || b.flow > 0):
			if b.flow == 0 {
				b.block(i)
				b.entries++
				if b.entries > b.limits.Entries {
					return errYAMLStructure
				}
				b.plainIndent = i
				column = len(line) - len(bytes.TrimLeft(line[i+1:], " \t"))
			}
		case b.flow == 0 && (c == '|' || c == '>'):
			if digit, ok := blockHeader(line[i+1:]); ok {
				parent := 0
				if len(b.blockColumns) > 0 {
					parent = b.blockColumns[len(b.blockColumns)-1]
				}
				b.literalAuto = digit == 0
				b.literalIndent = parent + max(1, digit)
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
