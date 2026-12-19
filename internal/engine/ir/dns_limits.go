package ir

import (
	"fmt"
	"reflect"
	"strings"
)

// Count patterns across both policy maps, before any deduplication. A single
// pattern can also repeat a whole resolver list (including long DoH paths).
const (
	MaxRawMihomoDNSNodes      = 40000
	MaxRawMihomoDNSContainers = 5000
	MaxRawMihomoDNSBytes      = 8 << 20
	// Match the input YAML depth, including legitimate preserved DNS extensions.
	MaxRawMihomoDNSDepth = 64
	MaxDNSPolicies       = 4096
	MaxDNSHostBytes      = 4 << 20
	MaxDNSHostEntries    = 20000
	MaxDNSFakeIPFilters  = 20000
	MaxDNSPolicyTargets  = 4 * MaxDNSPolicies
	MaxDNSPolicyBytes    = 8 << 20
)

// DNSLimitError contains only fixed, client-safe diagnostics.
type DNSLimitError string

func (e DNSLimitError) Error() string { return string(e) }

var (
	ErrRawMihomoDNSLimit  = DNSLimitError("raw Mihomo DNS exceeds size or complexity limit")
	ErrTooManyDNSPolicies = DNSLimitError(fmt.Sprintf("DNS 策略数量超过上限 %d", MaxDNSPolicies))
	ErrTooManyDNSHosts    = DNSLimitError(fmt.Sprintf("DNS hosts 条目超过上限 %d", MaxDNSHostEntries))
	ErrTooManyDNSFilters  = DNSLimitError(fmt.Sprintf("DNS fake-ip-filter 条目超过上限 %d", MaxDNSFakeIPFilters))
	ErrTooManyDNSTargets  = DNSLimitError(fmt.Sprintf("DNS 策略与解析器组合超过上限 %d", MaxDNSPolicyTargets))
	ErrDNSPolicyBytes     = DNSLimitError(fmt.Sprintf("DNS 策略展开内容超过上限 %d 字节", MaxDNSPolicyBytes))
)

// CheckLimits is shared by input parsing, the merged plan and direct render
// calls. Check fan-out before cloning the per-policy server slices.
func (d *SemanticDNS) CheckLimits() error {
	if err := CheckRawMihomoDNS(d.RawMihomoDNS); err != nil {
		return err
	}
	if len(d.Policies)+len(d.ProxyPolicies) > MaxDNSPolicies {
		return ErrTooManyDNSPolicies
	}
	filters := len(d.FakeIPFilter)
	if filters > MaxDNSFakeIPFilters {
		return ErrTooManyDNSFilters
	}
	// Domain-mode filters can also expand a leading comma list. Commas
	// inside rule-mode expressions belong to that one expression.
	if strings.EqualFold(strings.TrimSpace(d.EnhancedMode), "fake-ip") && !strings.EqualFold(d.FakeIPFilterMode, "rule") {
		for _, filter := range d.FakeIPFilter {
			if kind, names := MihomoDNSReference(filter, true); kind != "" {
				filters += strings.Count(names, ",")
				if filters > MaxDNSFakeIPFilters {
					return ErrTooManyDNSFilters
				}
			}
		}
	}
	if hosts, hostBytes := DNSHostCost(d.Hosts); hosts > MaxDNSHostEntries || hostBytes > MaxDNSHostBytes {
		return ErrTooManyDNSHosts
	}
	var targets, size int
	for _, policies := range [][]DNSPolicyRule{d.Policies, d.ProxyPolicies} {
		for _, policy := range policies {
			targets += len(policy.Servers)
			if targets > MaxDNSPolicyTargets {
				return ErrTooManyDNSTargets
			}
			for _, server := range policy.Servers {
				size += len(server.Raw) + len(policy.Pattern) + len(server.Host) + len(server.Path) + len(server.RawQuery) + len(server.DetourTag)
				if size > MaxDNSPolicyBytes {
					return ErrDNSPolicyBytes
				}
			}
		}
	}
	return nil
}

// DNSHostCost counts both stored aliases and their comma-separated addresses.
func DNSHostCost(hosts map[string]string) (entries, size int) {
	for host, addresses := range hosts {
		size += len(host) + len(addresses)
		entries += 1 + strings.Count(addresses, ",")
	}
	return entries, size
}

// CheckRawMihomoDNS bounds retained native DNS before cloning it.
func CheckRawMihomoDNS(value any) error {
	nodes, containers, size := 0, 0, 0
	var walk func(reflect.Value, int) error
	walk = func(v reflect.Value, depth int) error {
		if !v.IsValid() {
			return nil
		}
		if v.Kind() == reflect.Interface {
			if v.IsNil() {
				return nil
			}
			return walk(v.Elem(), depth)
		}
		nodes++
		if nodes > MaxRawMihomoDNSNodes || containers > MaxRawMihomoDNSContainers || size > MaxRawMihomoDNSBytes || depth > MaxRawMihomoDNSDepth {
			return ErrRawMihomoDNSLimit
		}
		switch v.Kind() {
		case reflect.String:
			size += v.Len()
		case reflect.Map:
			containers++
			if containers > MaxRawMihomoDNSContainers || v.Len() > MaxRawMihomoDNSNodes {
				return ErrRawMihomoDNSLimit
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
		case reflect.Slice, reflect.Array:
			containers++
			if containers > MaxRawMihomoDNSContainers || v.Len() > MaxRawMihomoDNSNodes {
				return ErrRawMihomoDNSLimit
			}
			for i := 0; i < v.Len(); i++ {
				if err := walk(v.Index(i), depth+1); err != nil {
					return err
				}
			}
		}
		if size > MaxRawMihomoDNSBytes {
			return ErrRawMihomoDNSLimit
		}
		return nil
	}
	return walk(reflect.ValueOf(value), 0)
}
