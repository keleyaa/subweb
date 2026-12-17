package parser

import (
	"errors"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

var (
	mihomoBandwidthPattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*(?:([kKmMgGtT]?)([Bb])[pP][sS])?$`)
	secondsPattern         = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)
	errBandwidth           = errors.New("invalid Hysteria bandwidth")
)

// Integer Mbps fields cannot represent all source rates. Convert decimals
// exactly, keeping integer units accepted by both Hysteria v1 parsers.
// Prefixes are case-insensitive. Uppercase B still denotes bytes.
func parseMihomoBandwidth(value any) (int, string, error) {
	raw := strings.TrimSpace(scalarText(value))
	if raw == "" {
		return 0, "", nil
	}
	if len(raw) > 64 {
		return 0, "", errBandwidth
	}
	parts := mihomoBandwidthPattern.FindStringSubmatch(raw)
	if parts == nil {
		return 0, "", errBandwidth
	}
	rate, ok := new(big.Rat).SetString(parts[1])
	if !ok {
		return 0, "", errBandwidth
	}
	unit := strings.ToUpper(parts[2])
	if parts[3] == "" {
		unit = "M"
	}
	scale := int64(1)
	if unit != "" {
		for _, prefix := range []string{"K", "M", "G", "T"} {
			scale *= 1000
			if unit == prefix {
				break
			}
		}
	}
	if parts[3] == "B" {
		scale *= 8
	}
	rate.Mul(rate, big.NewRat(scale, 1))
	if !rate.IsInt() || !rate.Num().IsInt64() {
		return 0, "", errBandwidth
	}
	bits := rate.Num().Int64()
	if bits%1_000_000 == 0 {
		mbps := bits / 1_000_000
		if int64(int(mbps)) != mbps {
			return 0, "", errBandwidth
		}
		return int(mbps), "", nil
	}
	if parts[3] != "" && unit != "" && !strings.Contains(parts[1], ".") {
		return 0, parts[1] + " " + unit + parts[3] + "ps", nil
	}
	if bits%1000 == 0 {
		return 0, strconv.FormatInt(bits/1000, 10) + " Kbps", nil
	}
	if bits%8 == 0 {
		return 0, strconv.FormatInt(bits/8, 10) + " Bps", nil
	}
	return 0, strconv.FormatInt(bits, 10) + " bps", nil
}

func parseHysteriaRates(n *ir.ProxyNode, up, down any) error {
	n.UpBandwidthSource = strings.TrimSpace(scalarText(up))
	n.DownBandwidthSource = strings.TrimSpace(scalarText(down))
	var err error
	n.UpMbps, n.UpBandwidth, err = parseMihomoBandwidth(n.UpBandwidthSource)
	if err != nil {
		return errors.New("up")
	}
	n.DownMbps, n.DownBandwidth, err = parseMihomoBandwidth(n.DownBandwidthSource)
	if err != nil {
		return errors.New("down")
	}
	return nil
}

// sing-box JSON numbers arrive as float64. Do not truncate fractional
// packet lengths or let another JSON type silently select the default.
func geckoPacketSize(value any) (int, bool) {
	if value == nil {
		return 0, true
	}
	size, ok := value.(float64)
	if !ok || size < 0 || size > 2048 || size != float64(int(size)) {
		return 0, false
	}
	return int(size), true
}

// Bare Clash and Surge values use seconds. Keep the duration string for
// sing-box and set the legacy integer field only for exact whole seconds.
func parseHopInterval(n *ir.ProxyNode, minimum, maximum string) bool {
	parse := func(raw string) (string, time.Duration, bool) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return "", 0, true
		}
		if len(raw) > 64 {
			return "", 0, false
		}
		if secondsPattern.MatchString(raw) {
			raw += "s"
		}
		dur, err := time.ParseDuration(raw)
		return raw, dur, err == nil && dur >= 0
	}
	minRaw, minDur, ok := parse(minimum)
	if !ok {
		return false
	}
	maxRaw, _, ok := parse(maximum)
	if !ok {
		return false
	}
	n.HopInterval, n.HopIntervalMax = minRaw, maxRaw
	if minDur%time.Second == 0 && int64(int(minDur/time.Second)) == int64(minDur/time.Second) {
		n.HopIntervalSeconds = int(minDur / time.Second)
	}
	return true
}
