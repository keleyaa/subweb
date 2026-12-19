package renderer

import (
	"context"
	"errors"
	"reflect"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const maxRenderBytes = 64 << 20

var ErrRenderLimit = errors.New("render complexity or output limit exceeded")

// Charge retained scalar bytes and object count before building target trees.
// The count permits the supported 60,000 rules and 500,000 group members.
func checkRenderBudget(ctx context.Context, value any) error {
	nodes, size := 0, 0
	if err := ctx.Err(); err != nil {
		return err
	}
	var walk func(reflect.Value, int) error
	walk = func(v reflect.Value, depth int) error {
		nodes++
		if depth < 4 || nodes%256 == 1 {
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
		switch v.Type() {
		case reflect.TypeFor[ir.ProxyNode]():
			n := v.Interface().(ir.ProxyNode)
			nodes += ir.NodeCollectionItems(n)
			size += ir.NodeScalarBytes(n)
			if nodes > 2_000_000 || size > maxRenderBytes {
				return ErrRenderLimit
			}
			return ctx.Err()
		case reflect.TypeFor[*ir.SingBoxOptions]():
			o := v.Interface().(*ir.SingBoxOptions)
			if err := o.CheckLimits(); err != nil {
				return ErrRenderLimit
			}
			size += o.ScalarBytes()
			return nil
		case reflect.TypeFor[*ir.AnyTLSIdleOptions]():
			size += v.Interface().(*ir.AnyTLSIdleOptions).ScalarBytes()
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
	data  []byte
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
	if size > w.maxBytes()-len(w.data) {
		w.err = ErrRenderLimit
		return w.err
	}
	return nil
}
func (w *renderWriter) maxBytes() int {
	if w.limit > 0 {
		return w.limit
	}
	return maxRenderBytes
}

func (w *renderWriter) Len() int { return len(w.data) }

func (w *renderWriter) reserve(size int) error {
	if err := w.check(size); err != nil {
		return err
	}
	if needed := len(w.data) + size; needed > cap(w.data) {
		next := min(w.maxBytes(), max(512, 2*cap(w.data), needed))
		data := make([]byte, len(w.data), next)
		copy(data, w.data)
		w.data = data
	}
	return nil
}

func (w *renderWriter) Write(p []byte) (int, error) {
	if err := w.reserve(len(p)); err != nil {
		return 0, err
	}
	w.data = append(w.data, p...)
	return len(p), nil
}
func (w *renderWriter) WriteString(s string) (int, error) {
	if err := w.reserve(len(s)); err != nil {
		return 0, err
	}
	w.data = append(w.data, s...)
	return len(s), nil
}
func (w *renderWriter) WriteByte(b byte) error {
	if err := w.reserve(1); err != nil {
		return err
	}
	w.data = append(w.data, b)
	return nil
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
	return w.data, nil
}

// renderMeasurement counts emitted bytes and observes the same cancellation
// and size limits as the output buffer. It retains no response data.
type renderMeasurement struct {
	ctx         context.Context
	size, limit int
	err         error
}

func (m *renderMeasurement) Write(p []byte) (int, error) {
	if m.err == nil {
		m.err = m.ctx.Err()
	}
	limit := m.limit
	if limit <= 0 {
		limit = maxRenderBytes
	}
	if m.err == nil && len(p) > limit-m.size {
		m.err = ErrRenderLimit
	}
	if m.err != nil {
		return 0, m.err
	}
	m.size += len(p)
	return len(p), nil
}
