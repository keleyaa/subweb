package ir

import (
	"errors"
	"reflect"
	"strings"
)

const (
	MaxNodeALPN       = 32
	MaxNodeHeaders    = 64
	MaxNodeHTTPPaths  = 64
	MaxNodeAddresses  = 16
	MaxNodePeers      = 256
	MaxNodeExtraNodes = 512
	MaxNodeExtraBytes = 64 << 10
)

var ErrNodeFieldLimit = errors.New("node field collection limit exceeded")

func CheckExtraLimits(value any) error {
	nodes, size := 0, 0
	var walk func(any, int) error
	walk = func(v any, depth int) error {
		nodes++
		if nodes > MaxNodeExtraNodes || depth > 16 {
			return ErrNodeFieldLimit
		}
		switch x := v.(type) {
		case string:
			size += len(x)
		case map[string]any:
			for k, c := range x {
				size += len(k)
				if err := walk(c, depth+1); err != nil {
					return err
				}
			}
		case []any:
			for _, c := range x {
				if err := walk(c, depth+1); err != nil {
					return err
				}
			}
		default:
			rv := reflect.ValueOf(v)
			if rv.IsValid() {
				switch rv.Kind() {
				case reflect.Slice, reflect.Array:
					if rv.Len() > MaxNodeExtraNodes {
						return ErrNodeFieldLimit
					}
					for i := 0; i < rv.Len(); i++ {
						if err := walk(rv.Index(i).Interface(), depth+1); err != nil {
							return err
						}
					}
				case reflect.Map:
					if rv.Len() > MaxNodeExtraNodes || rv.Type().Key().Kind() != reflect.String {
						return ErrNodeFieldLimit
					}
					it := rv.MapRange()
					for it.Next() {
						size += len(it.Key().String())
						if err := walk(it.Value().Interface(), depth+1); err != nil {
							return err
						}
					}
				}
			}
		}
		if size > MaxNodeExtraBytes {
			return ErrNodeFieldLimit
		}
		return nil
	}
	return walk(value, 0)
}
func (n ProxyNode) CheckFieldLimits() error {
	tr := n.Transport
	if len(n.TLS.ALPN) > MaxNodeALPN || len(tr.Headers) > MaxNodeHeaders || len(tr.HTTPHeaders) > MaxNodeHeaders || len(tr.HTTPPaths) > MaxNodeHTTPPaths || len(n.PluginOpts) > MaxNodeHeaders || len(n.LocalAddresses) > MaxNodeAddresses || len(n.Peers) > MaxNodePeers || len(n.FlatAllowedIPs) > MaxNodePeers {
		return ErrNodeFieldLimit
	}
	if (tr.Network == "h2" || tr.Network == "http") && strings.Count(tr.Host, ",") >= MaxNodeHTTPPaths {
		return ErrNodeFieldLimit
	}
	for _, v := range tr.HTTPHeaders {
		if len(v) > MaxNodeALPN {
			return ErrNodeFieldLimit
		}
	}
	for _, p := range n.Peers {
		if len(p.AllowedIPs) > MaxNodePeers {
			return ErrNodeFieldLimit
		}
	}
	if err := CheckExtraLimits(tr.XHTTPExtra); err != nil {
		return err
	}
	return CheckExtraLimits(n.PluginOpts)
}

const MaxConversionExtraBytes = 8 << 20

// CheckNodeExtras bounds repeatedly referenced extra values across all sources.
func CheckNodeExtras(nodes []ProxyNode) error {
	total := 0
	var walk func(reflect.Value, int) error
	walk = func(v reflect.Value, depth int) error {
		if !v.IsValid() {
			return nil
		}
		if depth > 32 {
			return ErrNodeFieldLimit
		}
		switch v.Kind() {
		case reflect.Interface, reflect.Pointer:
			if !v.IsNil() {
				return walk(v.Elem(), depth+1)
			}
		case reflect.String:
			total += v.Len()
		case reflect.Map:
			it := v.MapRange()
			for it.Next() {
				if err := walk(it.Key(), depth+1); err != nil {
					return err
				}
				if err := walk(it.Value(), depth+1); err != nil {
					return err
				}
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				if err := walk(v.Index(i), depth+1); err != nil {
					return err
				}
			}
		}
		if total > MaxConversionExtraBytes {
			return ErrNodeFieldLimit
		}
		return nil
	}
	for _, n := range nodes {
		if err := walk(reflect.ValueOf(n.Transport.XHTTPExtra), 0); err != nil {
			return err
		}
		if err := walk(reflect.ValueOf(n.PluginOpts), 0); err != nil {
			return err
		}
	}
	return nil
}
