package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
)

type nonPublicR38 struct{}

func (nonPublicR38) Fetch(context.Context, string, string) (netguard.FetchResult, error) {
	return netguard.FetchResult{}, netguard.Error{Code: "dns_non_public", Status: http.StatusForbidden, Detail: "resolved non-public IP"}
}
func TestR38DNSFailurePrivacy(t *testing.T) {
	s := newTestServer(t)
	var log bytes.Buffer
	s.log = slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f := nonPublicR38{}
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	rr := do(s, "GET", "api.example.com", "/sub?target=clash&url=https%3A%2F%2Fexample.com%2Fsecret-token", "", nil)
	if rr.Code != 403 || !strings.Contains(rr.Body.String(), "dns_non_public") {
		t.Fatalf("response %d %s", rr.Code, rr.Body.String())
	}
	for _, v := range []string{"dns_non_public", "resolved non-public IP"} {
		if !strings.Contains(log.String(), v) {
			t.Errorf("debug log missing %s", v)
		}
	}
	if strings.Contains(log.String(), "secret-token") || strings.Contains(log.String(), "example.com") {
		t.Error("debug log leaked upstream URL")
	}
	log.Reset()
	query := "/sub?target=clash&url=" + url.QueryEscape("trojan://sample@node.example:443#ok") + "&config=" + url.QueryEscape("https://example.com/secret-token")
	rr = do(s, "GET", "api.example.com", query, "", nil)
	if rr.Code != 403 || !strings.Contains(rr.Body.String(), "dns_non_public") {
		t.Errorf("rule source response %d %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(log.String(), "dns_non_public") || !strings.Contains(log.String(), "resolved non-public IP") || strings.Contains(log.String(), "secret-token") {
		t.Error("rule source diagnostic missing or unsafe")
	}
}
