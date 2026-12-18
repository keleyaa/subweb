package parser

import (
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestR47InlineMetadataLimits(t *testing.T) {
	const prefix = "# subscription-userinfo: "
	const valid = "upload=3,\tdownload=2; total=1e+09"
	limit := valid + strings.Repeat(" ", 255-len(valid)) + "a"
	m := normalizeSourceMeta(ir.SourceMeta{}, []byte(prefix+"\t"+limit+" \r\n// Profile-Update-Interval: 12345678\r\n"))
	if m.SubscriptionUserinfo != limit || !m.HasTrafficInfo || m.UsedBytes != 5 || m.TotalBytes != 1e9 || m.ProfileUpdateInterval != "12345678" {
		t.Fatalf("valid boundary: %+v", m)
	}
	for _, invalid := range []string{limit + "a", valid + "; 中文", valid + "; \"foo\"", valid + "\x00", valid + "\x7f", valid + "\v", valid + "\u2028", valid + "; X: bad"} {
		m := normalizeSourceMeta(ir.SourceMeta{}, []byte(prefix+invalid+"\n"))
		if m.SubscriptionUserinfo != "" || m.HasTrafficInfo || m.TotalBytes != 0 || m.UsedBytes != 0 {
			t.Errorf("retained invalid value %q", invalid)
		}
	}
	for _, invalid := range []string{"-1", "123456789", "1.5", "2h", "１２", "24\x00", "24\v"} {
		m := normalizeSourceMeta(ir.SourceMeta{}, []byte("// profile-update-interval: "+invalid+"\n"))
		if m.ProfileUpdateInterval != "" {
			t.Errorf("accepted interval %q", invalid)
		}
	}
	for _, field := range []string{prefix + "total=20", "# profile-update-interval: 24"} {
		line := strings.Repeat(" ", 4096-len(field)) + field
		m := normalizeSourceMeta(ir.SourceMeta{}, []byte(line+"!\n"))
		if m.SubscriptionUserinfo != "" || m.HasTrafficInfo || m.ProfileUpdateInterval != "" {
			t.Errorf("truncated value accepted: %+v", m)
		}
	}
}

func TestR47MergeOnlyValidMetadata(t *testing.T) {
	first := ir.Profile{Meta: ir.SourceMeta{SubscriptionUserinfo: "total=80; x=\"unsafe\"", ProfileUpdateInterval: "2h"}}
	second := ir.Profile{Meta: ir.SourceMeta{SubscriptionUserinfo: "upload=2; total=45", ProfileUpdateInterval: "12"}}
	third := ir.Profile{Meta: ir.SourceMeta{SubscriptionUserinfo: "download=4; total=25", ProfileUpdateInterval: "6"}}
	if m := MergeProfiles([]ir.Profile{first}).Meta; m.SubscriptionUserinfo != "" || m.ProfileUpdateInterval != "" || m.HasTrafficInfo {
		t.Errorf("invalid fallback: %+v", m)
	}
	if m := MergeProfiles([]ir.Profile{first, second}).Meta; m.SubscriptionUserinfo != second.Meta.SubscriptionUserinfo || m.TotalBytes != 45 || m.ProfileUpdateInterval != "12" {
		t.Errorf("first valid source: %+v", m)
	}
	if m := MergeProfiles([]ir.Profile{first, second, third}).Meta; m.SubscriptionUserinfo != "upload=0; download=6; total=70; expire=0" || m.TotalBytes != 70 || m.ProfileUpdateInterval != "12" {
		t.Errorf("combined: %+v", m)
	}
}
