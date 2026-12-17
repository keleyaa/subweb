package ir

import (
	"strconv"
	"strings"
	"time"
)

// MihomoHopInterval returns an integer or, for Hysteria2, an integer range.
// Never silently round either bound to an integer number of seconds.
func (n ProxyNode) MihomoHopInterval() any {
	if n.HopIntervalSeconds <= 0 {
		return nil
	}
	if n.HopIntervalMax == "" {
		return n.HopIntervalSeconds
	}
	upper, err := ParseSingBoxDuration(n.HopIntervalMax)
	if n.Protocol != ProtoHysteria2 || err != nil || upper < 0 || upper%time.Second != 0 {
		return nil
	}
	// sing-quic uses the minimum as a fixed interval for a zero maximum.
	if upper == 0 {
		return n.HopIntervalSeconds
	}
	return strconv.Itoa(n.HopIntervalSeconds) + "-" + strconv.FormatInt(int64(upper/time.Second), 10)
}

func hysteriaIncompatibility(target Target, n ProxyNode) string {
	// Mihomo ignores an orphan password. A sing-box obfs block needs a type.
	if n.Protocol == ProtoHysteria2 && (n.Obfs != "" || target == TargetSingBox && n.ObfsPassword != "") {
		if n.Obfs != "gecko" && n.Obfs != "salamander" || n.ObfsPassword == "" {
			return "Hysteria2 需要有效的 obfs.type 和 obfs.password"
		}
	}
	if n.InvalidGeckoSize != "" {
		return "Gecko 的 " + n.InvalidGeckoSize + " 必须为 0 至 2048 的整数，0 表示使用默认值"
	}
	minimum, maximum := time.Duration(n.HopIntervalSeconds)*time.Second, time.Duration(0)
	if n.HopInterval != "" {
		minimum, _ = ParseSingBoxDuration(n.HopInterval)
	}
	if n.HopIntervalMax != "" {
		maximum, _ = ParseSingBoxDuration(n.HopIntervalMax)
		if maximum > 0 && (minimum <= 0 || minimum > maximum) {
			return "Hysteria2 的 hop_interval_max 需要有效且不大于上限的 hop_interval"
		}
	}
	// sing-quic validates this when hopping starts. Other targets omit
	// the unrepresentable range and report it in Hysteria2Omissions.
	if maximum < 0 && target == TargetSingBox && n.Ports != "" {
		return "sing-box 启用跳端口时 hop_interval_max 不能为负值"
	}
	if target != TargetSingBox {
		return ""
	}
	if n.Ports != "" && minimum != 0 && minimum < 5*time.Second {
		return "sing-box 启用跳端口时 hop_interval 不能小于 5 秒"
	}
	if n.Protocol == ProtoHysteria {
		if !singBoxV1Rate(n.UpBandwidth) {
			return "sing-box Hysteria 上行带宽（UpBandwidth）无法精确表示或低于 16384 Bps"
		}
		if !singBoxV1Rate(n.DownBandwidth) {
			return "sing-box Hysteria 下行带宽（DownBandwidth）无法精确表示或低于 16384 Bps"
		}
		return ""
	}
	if n.GeckoMinPacketSize != 0 || n.GeckoMaxPacketSize != 0 {
		lo, hi := n.GeckoMinPacketSize, n.GeckoMaxPacketSize
		if lo == 0 {
			lo = 512
		}
		if hi == 0 {
			hi = 1200
		}
		if n.Obfs != "gecko" || lo <= 0 || hi < lo || hi > 2048 {
			return "sing-box Gecko 的 min_packet_size 和 max_packet_size 必须在 1 至 2048 内且下限不超过上限"
		}
	}
	return ""
}

// The parser reduces non-integral Mbps values to integer Kbps, KBps, Bps
// or bps. sing-box v1 accepts only the first three and checks bytes/s.
func singBoxV1Rate(rate string) bool {
	if rate == "" {
		return true
	}
	raw, unit, _ := strings.Cut(rate, " ")
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return false
	}
	switch unit {
	case "Bps":
		return value >= 16384
	case "KBps":
		return value >= 17
	case "Kbps":
		return value >= 132
	}
	return false
}

// Hysteria2Omissions also covers Hysteria v1, which shares the bandwidth
// and port-hopping fields. Report losses for both skipped and kept nodes.
func Hysteria2Omissions(target Target, n ProxyNode) string {
	if n.Protocol != ProtoHysteria && n.Protocol != ProtoHysteria2 {
		return ""
	}
	v2 := n.Protocol == ProtoHysteria2
	native := target == TargetClash || target == TargetStash
	sing := target == TargetSingBox
	share := IsURIListTarget(target) || target == TargetQuanX
	text := target == TargetLoon || target == TargetSurge6 || target == TargetSurfboard
	precision := native || sing && !v2
	var fields []string
	if n.UpBandwidth != "" && !precision || v2 && (share || text) && (n.UpMbps != 0 || n.UpBandwidthSource != "") {
		fields = append(fields, "上行带宽（UpBandwidth/UpMbps）")
	}
	if n.DownBandwidth != "" && !precision || v2 && share && (n.DownMbps != 0 || n.DownBandwidthSource != "") {
		fields = append(fields, "下行带宽（DownBandwidth/DownMbps）")
	}
	if !sing {
		whole := n.HopIntervalSeconds > 0
		carriesMin := native && n.MihomoHopInterval() != nil || v2 && whole && text && (target == TargetLoon || n.Ports != "")
		if (n.HopInterval != "" || whole) && !carriesMin {
			fields = append(fields, "跳端口间隔（hop_interval/HopIntervalSeconds）")
		}
		if n.HopIntervalMax != "" && !(native && carriesMin) {
			fields = append(fields, "跳端口间隔上限（hop_interval_max/hop-interval）")
		}
		if n.GeckoMinPacketSize != 0 {
			fields = append(fields, "Gecko min_packet_size")
		}
		if n.GeckoMaxPacketSize != 0 {
			fields = append(fields, "Gecko max_packet_size")
		}
	}
	if len(fields) == 0 {
		return ""
	}
	name := "Hysteria"
	if v2 {
		name = "Hysteria2"
	}
	return "目标配置已省略 " + name + " " + strings.Join(fields, "、")
}
