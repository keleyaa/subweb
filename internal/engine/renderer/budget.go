package renderer

import (
	"bytes"
	"context"
	"errors"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"reflect"
)

const maxRenderBytes = 64 << 20

var ErrRenderLimit = errors.New("render complexity or output limit exceeded")

// Charge retained scalar bytes and object count before building target trees.
// The count permits the supported 60,000 rules and 500,000 group members.
func checkRenderBudget(ctx context.Context, value any) error {
	nodes, size := 0, 0
	var walk func(reflect.Value, int) error
	walk = func(v reflect.Value, depth int) error {
		nodes++
		if nodes%256 == 1 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if nodes > 2_000_000 || size > maxRenderBytes || depth > 160 {
			return ErrRenderLimit
		}
		if !v.IsValid() {
			return nil
		}
		if v.IsValid() && v.Type() == reflect.TypeFor[*ir.SingBoxOptions]() && !v.IsNil() {
			o := v.Interface().(*ir.SingBoxOptions)
			if err := o.CheckLimits(); err != nil {
				return ErrRenderLimit
			}
			size += o.ScalarBytes()
			return nil
		}
		switch v.Kind() {
		case reflect.Interface, reflect.Pointer:
			if !v.IsNil() {
				return walk(v.Elem(), depth+1)
			}
		case reflect.String:
			size += v.Len()
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					if err := walk(v.Field(i), depth+1); err != nil {
						return err
					}
				}
			}
		case reflect.Slice, reflect.Array:
			if v.Len() > 1_000_000 {
				return ErrRenderLimit
			}
			for i := 0; i < v.Len(); i++ {
				if err := walk(v.Index(i), depth+1); err != nil {
					return err
				}
			}
		case reflect.Map:
			if v.Len() > 200_000 {
				return ErrRenderLimit
			}
			it := v.MapRange()
			for it.Next() {
				if err := walk(it.Key(), depth+1); err != nil {
					return err
				}
				if err := walk(it.Value(), depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(reflect.ValueOf(value), 0); err != nil {
		return err
	}
	if size > maxRenderBytes {
		return ErrRenderLimit
	}
	return ctx.Err()
}

type renderWriter struct {
	ctx   context.Context
	buf   bytes.Buffer
	limit int
	err   error
}

func (w *renderWriter) check(size int) error {
	if w.err != nil {
		return w.err
	}
	if err := w.ctx.Err(); err != nil {
		w.err = err
		return err
	}
	limit := w.limit
	if limit <= 0 {
		limit = maxRenderBytes
	}
	if size > limit-w.buf.Len() {
		w.err = ErrRenderLimit
		return w.err
	}
	return nil
}
func (w *renderWriter) Write(p []byte) (int, error) {
	if err := w.check(len(p)); err != nil {
		return 0, err
	}
	return w.buf.Write(p)
}
func (w *renderWriter) WriteString(s string) (int, error) {
	if err := w.check(len(s)); err != nil {
		return 0, err
	}
	return w.buf.WriteString(s)
}
func (w *renderWriter) WriteByte(b byte) error {
	if err := w.check(1); err != nil {
		return err
	}
	return w.buf.WriteByte(b)
}
func (w *renderWriter) lines(lines []string, sep string) {
	for i, s := range lines {
		if i > 0 {
			w.WriteString(sep)
		}
		w.WriteString(s)
		if w.err != nil {
			return
		}
	}
}
func (w *renderWriter) result() ([]byte, error) {
	if err := w.check(0); err != nil {
		return nil, err
	}
	return w.buf.Bytes(), nil
}
