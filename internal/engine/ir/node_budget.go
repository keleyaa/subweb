package ir

import "reflect"

// NodeScalarBytes counts source strings without allocating encoded JSON.
// Each reference is charged independently, including aliases reused by nodes.
func NodeScalarBytes(n ProxyNode) int {
	size := 0
	size += len(n.Name)
	size += len(n.Protocol)
	size += len(n.Server)
	size += len(n.Ports)
	size += len(n.IPVersion)
	size += len(n.DialerProxy)
	size += len(n.SourceName)
	size += len(n.InvalidField)
	size += len(n.UUID)
	size += len(n.Password)
	size += len(n.Username)
	size += len(n.Cipher)
	size += len(n.Flow)
	size += len(n.PacketEncoding)
	size += len(n.Plugin)
	size += extraScalarBytes(n.PluginOpts, 0)
	size += len(n.PluginRawOptions)
	size += len(n.SSRProtocol)
	size += len(n.SSRProtocolParam)
	size += len(n.SSRObfs)
	size += len(n.SSRObfsParam)
	size += len(n.HopInterval)
	size += len(n.HopIntervalMax)
	size += len(n.InvalidGeckoSize)
	size += len(n.UpBandwidthSource)
	size += len(n.DownBandwidthSource)
	size += len(n.UpBandwidth)
	size += len(n.DownBandwidth)
	size += len(n.Obfs)
	size += len(n.ObfsPassword)
	size += len(n.AuthString)
	size += len(n.AuthBase64)
	size += len(n.CongestionControl)
	size += len(n.UDPRelayMode)
	size += len(n.Heartbeat)
	size += len(n.Token)
	size += len(n.PrivateKey)
	size += len(n.PublicKey)
	size += len(n.PreSharedKey)
	for _, v := range n.LocalAddresses {
		size += len(v)
	}
	for _, v := range n.FlatAllowedIPs {
		size += len(v)
	}
	for _, p := range n.Peers {
		size += len(p.Server)
		size += len(p.PublicKey)
		size += len(p.PreSharedKey)
		for _, v := range p.AllowedIPs {
			size += len(v)
		}
		if size > MaxConversionNodeBytes {
			return size
		}
	}
	size += len(n.SnellObfsURI)
	size += len(n.SnellMode)
	size += len(n.SnellUserKey)
	size += len(n.MieruHandshakeMode)
	size += len(n.MieruTrafficPattern)
	size += len(n.MieruTransport)
	size += len(n.Multiplexing)
	size += len(n.TLS.SNI)
	for _, v := range n.TLS.ALPN {
		size += len(v)
	}
	size += len(n.TLS.ClientFingerprint)
	size += len(n.TLS.LoonProfile)
	size += len(n.TLS.CertFingerprintSHA256)
	for _, v := range n.TLS.CertPublicKeySHA256 {
		size += len(v)
	}
	size += len(n.TLS.ECH.Config)
	size += len(n.TLS.ECH.QueryServerName)
	if size > MaxConversionNodeBytes {
		return size
	}
	size += len(n.TLS.Reality.PublicKey)
	size += len(n.TLS.Reality.ShortID)
	size += len(n.TLS.Reality.SpiderX)
	if size > MaxConversionNodeBytes {
		return size
	}
	size += len(n.TLS.Camouflage.Kind)
	size += len(n.TLS.Camouflage.Password)
	size += len(n.TLS.Camouflage.Host)
	if size > MaxConversionNodeBytes {
		return size
	}
	size += len(n.Transport.Network)
	size += len(n.Transport.Path)
	size += len(n.Transport.Host)
	for k, v := range n.Transport.Headers {
		size += len(k) + len(v)
	}
	for _, v := range n.Transport.HTTPPaths {
		size += len(v)
	}
	for k, vs := range n.Transport.HTTPHeaders {
		size += len(k)
		for _, v := range vs {
			size += len(v)
		}
	}
	size += len(n.Transport.HTTPMethod)
	size += len(n.Transport.VMessHeaderType)
	size += len(n.Transport.ServiceName)
	size += len(n.Transport.XHTTPMode)
	size += extraScalarBytes(n.Transport.XHTTPExtra, 0)
	size += len(n.Transport.EarlyDataHeaderName)
	if size > MaxConversionNodeBytes {
		return size
	}
	size += len(n.Mux.Protocol)
	if size > MaxConversionNodeBytes {
		return size
	}
	size += extraScalarBytes(n.ExtraMihomo, 0)
	if size > MaxConversionNodeBytes {
		return size
	}
	size += n.SingBox.ScalarBytes()
	size += n.AnyTLSIdle.ScalarBytes()
	return size
}
func extraScalarBytes(value any, depth int) int {
	if depth > 32 {
		return MaxConversionNodeBytes + 1
	}
	size := 0
	switch v := value.(type) {
	case string:
		return len(v)
	case map[string]any:
		for k, c := range v {
			size += len(k) + extraScalarBytes(c, depth+1)
			if size > MaxConversionNodeBytes {
				return size
			}
		}
	case map[string]string:
		for k, c := range v {
			size += len(k) + len(c)
			if size > MaxConversionNodeBytes {
				return size
			}
		}
	case []any:
		for _, c := range v {
			size += extraScalarBytes(c, depth+1)
			if size > MaxConversionNodeBytes {
				return size
			}
		}
	case []string:
		for _, c := range v {
			size += len(c)
			if size > MaxConversionNodeBytes {
				return size
			}
		}
	default:
		return extraReflectScalarBytes(reflect.ValueOf(value), depth)
	}
	return size
}

func extraReflectScalarBytes(v reflect.Value, depth int) int {
	if !v.IsValid() {
		return 0
	}
	if depth > 32 {
		return MaxConversionNodeBytes + 1
	}
	size := 0
	switch v.Kind() {
	case reflect.String:
		return v.Len()
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			return extraReflectScalarBytes(v.Elem(), depth+1)
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			size += extraReflectScalarBytes(it.Key(), depth+1) + extraReflectScalarBytes(it.Value(), depth+1)
			if size > MaxConversionNodeBytes {
				return size
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			size += extraReflectScalarBytes(v.Index(i), depth+1)
			if size > MaxConversionNodeBytes {
				return size
			}
		}
	}
	return size
}
