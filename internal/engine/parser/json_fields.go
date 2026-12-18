package parser

import (
	"context"
	"encoding/json/jsontext"
	"io"
	"strings"
)

type jsonFieldFrame struct {
	kind      byte
	key, last string
	count     int
}
type jsonFieldCheck struct {
	frames                  []jsonFieldFrame
	extraDepth, extraTokens int
}

func (c *jsonFieldCheck) token(tok jsontext.Token, depth int) error {
	kind := byte(tok.Kind())
	if kind == '}' || kind == ']' {
		if len(c.frames) > 0 {
			c.frames = c.frames[:len(c.frames)-1]
		}
		if depth < c.extraDepth {
			c.extraDepth = 0
		}
		return nil
	}
	key := ""
	if len(c.frames) > 0 {
		f := &c.frames[len(c.frames)-1]
		if f.kind == '{' && f.count%2 == 0 {
			f.count++
			f.last = tok.String()
			if limit := nodeFieldLimit(f.key); limit > 0 && (f.count+1)/2 > limit {
				return errNodeFields
			}
			return nil
		}
		f.count++
		if f.kind == '{' {
			key = f.last
		} else {
			key = f.key
			if limit := nodeFieldLimit(key); limit > 0 && f.count > limit {
				return errNodeFields
			}
		}
		if len(c.frames) > 1 {
			parent := c.frames[len(c.frames)-2]
			if parent.key == "headers" || parent.key == "http_headers" || parent.key == "ws-headers" {
				if f.kind == '[' && f.count > 32 {
					return errNodeFields
				}
			}
		}
	}
	if c.extraDepth > 0 {
		c.extraTokens++
		if depth-c.extraDepth > 16 || c.extraTokens > 2048 {
			return errNodeFields
		}
	}
	if kind == '[' || kind == '{' {
		if c.extraDepth == 0 && (key == "extra" || key == "plugin_opts" || key == "plugin-opts") {
			c.extraDepth = depth
			c.extraTokens = 1
		}
		c.frames = append(c.frames, jsonFieldFrame{kind: kind, key: key})
		return nil
	}
	if kind == '"' {
		return checkNodeScalar(key, tok.String())
	}
	return nil
}
func scanExtraJSON(ctx context.Context, raw string) error {
	if len(raw) > 64<<10 {
		return errNodeFields
	}
	d := jsontext.NewDecoder(strings.NewReader(raw))
	containers := 0
	for tokens := 1; ; tokens++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, err := d.ReadToken()
		if err != nil {
			return err
		}
		if t.Kind() == '{' || t.Kind() == '[' {
			containers++
		}
		if containers > 256 || tokens > 2048 || d.StackDepth() > 16 {
			return errNodeFields
		}
		if d.StackDepth() == 0 {
			_, err = d.ReadToken()
			if err != io.EOF {
				return errJSONStructure
			}
			return nil
		}
	}
}
