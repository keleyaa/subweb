package ir

import (
	"errors"
	"reflect"
	"strings"
)

const (
	MaxNodePortRanges       = 64
	MaxNodeECHConfigBytes   = 16 << 10
	MaxNodeALPN             = 32
	MaxNodeHeaders          = 64
	MaxNodeHTTPPaths        = 64
	MaxNodeAddresses        = 16
	MaxNodePeers            = 256
	MaxNodeExtraNodes       = 512
	MaxNodeExtraBytes       = 64 << 10
	MaxNodeCertPins         = 32
	MaxNodePeerAllowedIPs   = 1024
	MaxNodeHTTPHeaderValues = 256
	MaxConversionNodeBytes  = 16 << 20
	MaxConversionNodeItems  = 200000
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
	if n.AnyTLSIdle.ScalarBytes() > MaxNodeExtraBytes {
		return ErrNodeFieldLimit
	}
	if err := n.SingBox.CheckLimits(); err != nil {
		return err
	}
	if len(n.TLS.CertPublicKeySHA256) > MaxNodeCertPins || len(n.TLS.ECH.Config) > MaxNodeECHConfigBytes || strings.Count(n.Ports, ",") >= MaxNodePortRanges {
		return ErrNodeFieldLimit
	}
	values, ips := 0, 0
	if len(n.TLS.ALPN) > MaxNodeALPN || len(tr.Headers) > MaxNodeHeaders || len(tr.HTTPHeaders) > MaxNodeHeaders || len(tr.HTTPPaths) > MaxNodeHTTPPaths || len(n.PluginOpts) > MaxNodeHeaders || len(n.LocalAddresses) > MaxNodeAddresses || len(n.Peers) > MaxNodePeers || len(n.FlatAllowedIPs) > MaxNodePeers {
		return ErrNodeFieldLimit
	}
	if (tr.Network == "h2" || tr.Network == "http") && strings.Count(tr.Host, ",") >= MaxNodeHTTPPaths {
		return ErrNodeFieldLimit
	}
	for _, v := range tr.HTTPHeaders {
		values += len(v)
		if values > MaxNodeHTTPHeaderValues {
			return ErrNodeFieldLimit
		}
		if len(v) > MaxNodeALPN {
			return ErrNodeFieldLimit
		}
	}
	for _, p := range n.Peers {
		ips += len(p.AllowedIPs)
		if ips > MaxNodePeerAllowedIPs {
			return ErrNodeFieldLimit
		}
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

// CheckNodesBudget charges repeated strings and nested collection elements
// before constructing target trees. It includes private sing-box options.
func CheckNodesBudget(nodes []ProxyNode) error {
	size, items := 0, 0
	for i := range nodes {
		n := &nodes[i]
		size += NodeScalarBytes(*n)
		items += NodeCollectionItems(*n)
		if size > MaxConversionNodeBytes || items > MaxConversionNodeItems {
			return ErrNodeFieldLimit
		}
	}
	return CheckNodeExtras(nodes)
}

// NodeCollectionItems charges every repeated collection value before target
// DOM construction, including nested extra data and private source options.
func NodeCollectionItems(n ProxyNode) int {
	items := len(n.TLS.ALPN) + len(n.TLS.CertPublicKeySHA256) + len(n.LocalAddresses) + len(n.FlatAllowedIPs) + len(n.Reserved) + len(n.Peers) + len(n.Transport.Headers) + len(n.Transport.HTTPPaths)
	if n.Ports != "" {
		items += 1 + strings.Count(n.Ports, ",")
	}
	if n.Transport.Host != "" && (n.Transport.Network == "h2" || n.Transport.Network == "http") {
		items += 1 + strings.Count(n.Transport.Host, ",")
	}
	items += n.TLS.ECH.pemLineBudget()
	for _, v := range n.Transport.HTTPHeaders {
		items += 1 + len(v)
	}
	for _, p := range n.Peers {
		items += len(p.AllowedIPs) + len(p.Reserved)
	}
	items += extraCollectionItems(reflect.ValueOf(n.PluginOpts), 0)
	items += extraCollectionItems(reflect.ValueOf(n.Transport.XHTTPExtra), 0)
	items += extraCollectionItems(reflect.ValueOf(n.ExtraMihomo), 0)
	if o := n.SingBox; o != nil {
		items += extraCollectionItems(reflect.ValueOf(o.outbound), 0) + extraCollectionItems(reflect.ValueOf(o.tls), 0) + extraCollectionItems(reflect.ValueOf(o.transport), 0) + len(o.omitted)
	}
	if o := n.AnyTLSIdle; o != nil {
		items += extraCollectionItems(reflect.ValueOf(o.values), 0)
	}
	return items
}
func extraCollectionItems(v reflect.Value, depth int) int {
	if !v.IsValid() {
		return 0
	}
	if depth > 32 {
		return MaxConversionNodeItems + 1
	}
	items := 0
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if !v.IsNil() {
			return extraCollectionItems(v.Elem(), depth+1)
		}
	case reflect.Map:
		items = v.Len()
		if items > MaxConversionNodeItems {
			return items
		}
		it := v.MapRange()
		for it.Next() {
			items += extraCollectionItems(it.Value(), depth+1)
			if items > MaxConversionNodeItems {
				return items
			}
		}
	case reflect.Slice, reflect.Array:
		items = v.Len()
		if items > MaxConversionNodeItems {
			return items
		}
		for i := 0; i < v.Len(); i++ {
			items += extraCollectionItems(v.Index(i), depth+1)
			if items > MaxConversionNodeItems {
				return items
			}
		}
	}
	return items
}

// DialerGroupCost charges the source-local copy of members and validated
// native options before plans retain them across multiple subscriptions.
func DialerGroupCost(g ProxyGroup) (items, size int) {
	items = len(g.Proxies)
	size = len(g.Name) + len(g.Type) + len(g.URL) + len(g.Strategy) + len(g.Default)
	for _, member := range g.Proxies {
		size += len(member)
	}
	m := g.Mihomo
	size += len(m.InvalidField) + len(m.DirectDialer) + len(m.EmptyFallback) + len(m.ExcludeFilter) + len(m.ExcludeType) + len(m.HashKey) + len(m.Filter)
	for _, s := range []*string{m.ExpectedStatus, m.Icon, m.Interface} {
		if s != nil {
			size += len(*s)
		}
	}
	if sb := g.SingBox; sb != nil {
		size += len(sb.Invalid) + len(sb.MihomoLoss) + len(sb.SingBoxLoss)
		for _, fields := range []map[string]any{sb.Options, sb.MihomoDirect} {
			items += extraCollectionItems(reflect.ValueOf(fields), 0)
			size += extraScalarBytes(fields, 0)
		}
		if d := sb.Resolver; d != nil {
			size += len(d.Raw) + len(d.Type) + len(d.Host) + len(d.Path) + len(d.RawQuery) + len(d.Detour) +
				len(d.DetourTag) + len(d.UnresolvedTag) + len(d.ClientSubnet)
		}
	}
	return items, size
}

// CheckSourceGroupOptions charges raw group content and retained native
// fields before parser expansion. A comma list is charged by the parser.
func CheckSourceGroupOptions(raw []any) error {
	if extraCollectionItems(reflect.ValueOf(raw), 0) > 55000 || extraScalarBytes(raw, 0) > 4<<20 {
		return ErrNodeFieldLimit
	}
	return nil
}
