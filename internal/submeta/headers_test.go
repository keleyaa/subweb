package submeta

import (
	"strings"
	"testing"
)

func TestR47HeaderValueLimits(t *testing.T) {
	allowed := "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_;,=+ \t.-"
	boundary := allowed + strings.Repeat("1", 256-len(allowed))
	if Userinfo(" \t"+boundary+"  ") != boundary || Userinfo(boundary+"1") != "" {
		t.Fatal("subscription userinfo must allow 256 trimmed ASCII characters")
	}
	if Interval("\t00000123 ") != "00000123" || Interval("0") != "0" || Interval("000001234") != "" {
		t.Fatal("update interval must preserve one to eight digits")
	}
	for _, suffix := range []string{"\x00", "\n", "\r", "\v", "\u00a0", "\u2028", "\x7f", "\"", "'", ":", "/", "%", "非"} {
		if Userinfo("total=1"+suffix) != "" || Interval("1"+suffix) != "" {
			t.Errorf("accepted invalid suffix %q", suffix)
		}
	}
}
