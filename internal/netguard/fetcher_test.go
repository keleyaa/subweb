package netguard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/parser"
	"github.com/keleyaa/subweb/internal/submeta"
)

func TestFetcherSubscriptionUserinfoCharacters(t *testing.T) {
	const value = "upload=3, download=123,total=1e+09; expire=1893456000"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Subscription-Userinfo", value)
		_, _ = w.Write([]byte("fixture"))
	}))
	defer srv.Close()
	got, err := NewFetcher(Options{AllowLoopbackHTTP: true, MaxResponse: 1024}).Fetch(t.Context(), srv.URL, "")
	if err != nil || got.SubscriptionUserinfo != value {
		t.Fatalf("response header dropped: %v", err)
	}
	used, total, expire, ok := parser.ParseUserinfo(got.SubscriptionUserinfo)
	if !ok || used != 126 || total != 1_000_000_000 || expire != 1893456000 {
		t.Errorf("incorrect counters: %d / %d / %d", used, total, expire)
	}
}

func TestUserinfoStillRejectsInvalidCharacters(t *testing.T) {
	for _, value := range []string{"\r\n", ";X-Extra: value", "\x00", "\x1f", "\x7f", "\n", "\u2028", `"`, "#", "&", strings.Repeat("0", 257)} {
		if submeta.Userinfo("total=1e+09,"+value) != "" {
			t.Errorf("accepted invalid suffix %q", value)
		}
	}
}
