package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/store"
)

func TestSurge6ECHFieldValidation(t *testing.T) {
	for _, cfg := range []string{"AAEC,extra=yes", "AAEC\x01", "AAEC;tail", "AAEC#tail", "AAEC\"", "AAEC=", "AA-_"} {
		get := sourceDNSRequest(t, "surge6", "trojan://pw@node.example:443?ech="+url.QueryEscape(cfg)+"#node")
		out := get("&scv=0&preserve=1&list=1")
		if out.Code != http.StatusUnprocessableEntity || !strings.Contains(out.Body.String(), "text_field_invalid") {
			t.Errorf("cfg %q: %d %s", cfg, out.Code, out.Body)
		}
		out = get("&scv=0&preserve=1&list=1&strict=1")
		if out.Code != http.StatusUnprocessableEntity || !strings.Contains(out.Body.String(), "node_incompatible") || !strings.Contains(out.Body.String(), "ECH") {
			t.Errorf("strict ECH validation %d %s", out.Code, out.Body)
		}
		out = get("&scv=0&preserve=0&list=1")
		if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), "node.example") || strings.Contains(out.Body.String(), "ech-config=") || strings.Contains(out.Body.String(), "skip-cert-verify=true") {
			t.Errorf("preserve=0, cfg %q: %d %s", cfg, out.Code, out.Body)
		}
	}
	for cfg, want := range map[string]string{"AQID": "AQID", "AQI=": "AQI=", "AQI": "AQI", "-----BEGIN ECH CONFIGS-----\nAQI=\n-----END ECH CONFIGS-----": "AQI="} {
		get := sourceDNSRequest(t, "surge6", "trojan://pw@node.example:443?ech="+url.QueryEscape(cfg)+"#node")
		out := get("&scv=0&preserve=1&list=1")
		if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), "ech-config="+want) {
			t.Errorf("cfg %q: %d %s", cfg, out.Code, out.Body)
		}
	}
}

func TestShortResolveLegacyTargets(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"javascript:void(0)", ""}, {"data:text/plain,hello", ""}, {"file:///temp", ""}, {"//other.example", ""},
		{"https:///path", ""}, {"https://:443", ""}, {"https://[", ""}, {"https://example.com/\r\n", ""}, {"https://example.com/?a=\x7f", ""},
		{" https://example.com/path?x=1 ", "https://example.com/path?x=1"}, {"HtTp://example.com/", "http://example.com/"},
		{"https://example.com/sub#legacy", "https://example.com/sub#legacy"},
	} {
		s := newTestServer(t)
		if count, err := s.db.ImportLegacyLinks([]store.LegacyLinkEntry{{Code: "legacy", URL: tc.raw}}); err != nil || count != 1 {
			t.Fatalf("import: %v %d", err, count)
		}
		for _, method := range []string{"GET", "HEAD"} {
			out := do(s, method, "s.example.com", "/legacy", "", nil)
			wantStatus := http.StatusNotFound
			if tc.want != "" {
				wantStatus = http.StatusFound
			}
			if out.Code != wantStatus || out.Header().Get("Location") != tc.want || strings.Contains(out.Header().Get("Content-Type"), "text/html") || out.Header().Get("X-Content-Type-Options") != "nosniff" || tc.want != "" && out.Body.Len() != 0 {
				t.Errorf("%s %q: status=%d location=%q type=%q len=%d", method, tc.raw, out.Code, out.Header().Get("Location"), out.Header().Get("Content-Type"), out.Body.Len())
			}
		}
	}
}

func TestShortRedirectClientFollowsSerializedQuery(t *testing.T) {
	s := newTestServer(t)
	s.cfg.APIURL = "http://api.example.com"
	ts := httptest.NewServer(s)
	defer ts.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, ts.Listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	const base = "http://api.example.com/sub?target=surge&ver=6&url=https%3A%2F%2Fsource.example%2Fsub&filename="
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	for raw, escaped := range map[string]string{`a <b>"`: "a%20%3Cb%3E%22", "中文": "%E4%B8%AD%E6%96%87", "O'Neil%20test": "O%27Neil%20test"} {
		body, _ := json.Marshal(map[string]string{"url": base + raw})
		out := do(s, "POST", "app.example.com", "/short-api/links", string(body), hdr)
		var result struct{ Code string }
		if out.Code != 201 || json.Unmarshal(out.Body.Bytes(), &result) != nil {
			t.Fatalf("short create: %s", out.Body)
		}
		link, err := s.db.ResolveShortLink(result.Code)
		if err != nil || link.URL != base+escaped {
			t.Errorf("stored %s %v", link.URL, err)
		}
		legacy, err := s.db.CreateShortLinkContext(t.Context(), base+raw, "", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		for _, code := range []string{result.Code, legacy.Code} {
			resp, err := client.Get("http://s.example.com/" + code)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 200 || resp.Request.URL.String() != base+escaped {
				t.Errorf("redirect: %d %s", resp.StatusCode, resp.Request.URL)
			}
		}
	}
	long := base + strings.Repeat("中", 930)
	body, _ := json.Marshal(map[string]string{"url": long})
	if out := do(s, "POST", "app.example.com", "/short-api/links", string(body), hdr); out.Code != 400 || !strings.Contains(out.Body.String(), "invalid_url") {
		t.Errorf("encoded URL length limit: %d", out.Code)
	}
	for raw, want := range map[string]string{"https://example.com/a b?q=%20": "https://example.com/a%20b?q=%20", "https://example.com/a%2Fb?q=1&q=2": "https://example.com/a%2Fb?q=1&q=2"} {
		if u, valid := canonicalShortURL(raw, true); !valid || u.String() != want {
			t.Errorf("path encoding %v", u)
		}
	}
}
