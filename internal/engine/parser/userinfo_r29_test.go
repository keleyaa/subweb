package parser

import (
	"math"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestTrafficCounterWhitespace(t *testing.T) {
	for _, tc := range []struct {
		raw                 string
		used, total, expire int64
		ok                  bool
	}{
		{"upload = 12; download= 88; total =1000; expire = 1900000000", 100, 1000, 1900000000, true},
		{"UPLOAD\t=\t'12' Download = \"88\" total=1e3,expire=120", 100, 1000, 120, true},
		{"upload= download=23 total = ; expire=45", 23, 0, 45, true},
		{"unknown = 100 upload=23 download=4, total=78", 27, 78, 0, true},
		{"upload=9223372036854775807 download = 1", math.MaxInt64, 0, 0, true},
		{"upload=; total=invalid, download==4 expire = 99999999999999999999", 0, 0, 0, false},
		{"upl oad=45 total2 = 45", 0, 0, 0, false},
	} {
		used, total, expire, ok := ParseUserinfo(tc.raw)
		if used != tc.used || total != tc.total || expire != tc.expire || ok != tc.ok {
			t.Errorf("%q: %d %d %d %v", tc.raw, used, total, expire, ok)
		}
	}
}
func TestMergeTrafficWithWhitespace(t *testing.T) {
	first := normalizeSourceMeta(ir.SourceMeta{}, []byte("# Subscription-Userinfo: upload = 12; download= 88; total =1000; expire = 1900000000\n"))
	if !first.HasTrafficInfo || first.UsedBytes != 100 {
		t.Error(first)
	}
	merged := MergeProfiles([]ir.Profile{{Meta: first}, {Meta: ir.SourceMeta{SubscriptionUserinfo: "upload=2 download = 3 total = 200 expire=1800000000"}}})
	if merged.Meta.SubscriptionUserinfo != "upload=0; download=105; total=1200; expire=1800000000" {
		t.Error(merged.Meta)
	}
}
