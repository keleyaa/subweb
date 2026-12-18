package renderer

import (
	"bytes"
	"context"
	"errors"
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
		if nodes > 4_000_000 || size > 32<<20 || depth > 64 {
			return ErrRenderLimit
		}
		if !v.IsValid() {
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
	if size > 32<<20 {
		return ErrRenderLimit
	}
	return ctx.Err()
}

type renderWriter struct {
	ctx context.Context
	buf bytes.Buffer
}

func (w *renderWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > maxRenderBytes-w.buf.Len() {
		return 0, ErrRenderLimit
	}
	return w.buf.Write(p)
}
