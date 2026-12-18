package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/keleyaa/subweb/internal/config"
	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
	"github.com/keleyaa/subweb/internal/ratelimit"
	"github.com/keleyaa/subweb/internal/store"
	"go.yaml.in/yaml/v3"
)

type fakeFetch struct{}

func (fakeFetch) Fetch(context.Context, string, string) (netguard.FetchResult, error) {
	return netguard.FetchResult{
		Body:                 []byte("proxies:\n  - {name: A, type: trojan, server: t.example.com, port: 443, password: p, sni: t.example.com}\n"),
		SubscriptionUserinfo: "upload=1; download=2; total=10; expire=0",
	}, nil
}

type snapshotFetch struct {
	fail atomic.Bool
}

func (f *snapshotFetch) Fetch(context.Context, string, string) (netguard.FetchResult, error) {
	if f.fail.Load() {
		return netguard.FetchResult{}, errors.New("upstream unavailable")
	}
	return netguard.FetchResult{
		Body:                  []byte("proxies:\n  - {name: A, type: trojan, server: t.example.com, port: 443, password: p}\n"),
		SubscriptionUserinfo:  "upload=1; download=2; total=10; expire=0",
		ProfileUpdateInterval: "24",
		ProfileTitle:          "Airport Example",
	}, nil
}

type okVerifier struct{}

func (okVerifier) Verify(context.Context, string, string) error { return nil }

type verifierError struct{ err error }

func (v verifierError) Verify(context.Context, string, string) error { return v.err }

func newTestServer(t *testing.T, overrides ...map[string]string) *Server {
	t.Helper()
	env := map[string]string{
		"APP_DOMAIN": "app.example.com", "API_DOMAIN": "api.example.com", "SHORT_DOMAIN": "s.example.com",
		"IP_HASH_SECRET": strings.Repeat("ab", 32), "TURNSTILE_ENABLED": "false",
		"MANAGED_SUBSCRIPTIONS_ENABLED": "true", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN": strings.Repeat("cd", 32),
	}
	for _, values := range overrides {
		for key, value := range values {
			env[key] = value
		}
	}
	cfg, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenWithOptions(filepath.Join(t.TempDir(), "t.db"), store.OpenOptions{ShortLinkMaxActive: cfg.ShortLinkMaxActive})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := fakeFetch{}
	eng := engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	static := fstest.MapFS{"index.html": {Data: []byte("<html>spa</html>")}, "robots.txt": {Data: []byte("Sitemap: __SUBWEB_PUBLIC_ORIGIN__/sitemap.xml")}}
	return New(Deps{Config: cfg, Engine: eng, Store: db, Static: static, Verifier: okVerifier{}})
}

func do(s *Server, method, host, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = host
	req.RemoteAddr = "203.0.113.9:1234"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	s.ServeHTTP(rr, req)
	return rr
}

func TestHostRouting(t *testing.T) {
	s := newTestServer(t)
	if rr := do(s, "GET", "evil.example.org", "/healthz", "", nil); rr.Code != 421 {
		t.Fatalf("want 421, got %d", rr.Code)
	}
	if rr := do(s, "GET", "app.example.com", "/healthz", "", nil); rr.Code != 200 {
		t.Fatalf("healthz %d", rr.Code)
	}
	if rr := do(s, "GET", "app.example.com", "/readyz", "", nil); rr.Code != 200 {
		t.Fatalf("readyz %d", rr.Code)
	}
}

func TestProbeMethodsAndAccessLog(t *testing.T) {
	s := newTestServer(t)
	var output bytes.Buffer
	s.log = slog.New(slog.NewJSONHandler(&output, nil))
	for _, path := range []string{"/healthz", "/readyz"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rr := do(s, method, "app.example.com", path, "", nil)
			if rr.Code != http.StatusOK || (method == http.MethodHead && rr.Body.Len() != 0) {
				t.Fatalf("%s %s: %d %q", method, path, rr.Code, rr.Body.String())
			}
		}
	}
	if output.Len() != 0 {
		t.Fatalf("successful probes generate info logs: %s", output.String())
	}
	rr := do(s, http.MethodPost, "app.example.com", "/readyz", "", nil)
	if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != "GET, HEAD" ||
		!strings.Contains(output.String(), `"status":405`) {
		t.Fatalf("invalid request was not rejected and logged: %d %s", rr.Code, output.String())
	}
}

func TestProbeHEADReturnsRepresentationHeaders(t *testing.T) {
	s := newTestServer(t)
	for _, path := range []string{"/healthz", "/readyz"} {
		get := do(s, http.MethodGet, "app.example.com", path, "", nil)
		head := do(s, http.MethodHead, "app.example.com", path, "", nil)
		for _, header := range []string{"Content-Length", "Content-Type", "Cache-Control"} {
			if got, want := head.Header().Get(header), get.Header().Get(header); got == "" || got != want {
				t.Errorf("HEAD %s %s = %q, GET returned %q", path, header, got, want)
			}
		}
		if head.Body.Len() != 0 {
			t.Errorf("HEAD %s returned a body", path)
		}
	}
}

func TestSPATrailingSlashStillRequiresCanonicalPath(t *testing.T) {
	s := newTestServer(t)
	for path, want := range map[string]int{
		"/workspace/": http.StatusOK, "/workspace//": http.StatusBadRequest,
		"/workspace/./": http.StatusBadRequest, "/": http.StatusOK,
	} {
		if rr := do(s, http.MethodGet, "app.example.com", path, "", nil); rr.Code != want {
			t.Errorf("GET %s returned %d, want %d", path, rr.Code, want)
		}
	}
}

func TestManagedRoutesRejectUnsupportedMethodsBeforeDecoding(t *testing.T) {
	s := newTestServer(t)
	for _, tc := range []struct {
		method, path, allow string
		status              int
	}{
		{http.MethodGet, "/managed-api/links", "POST, DELETE", http.StatusMethodNotAllowed},
		{http.MethodDelete, "/managed-api/links/status", "POST", http.StatusMethodNotAllowed},
		{http.MethodPost, "/managed-api/missing", "", http.StatusNotFound},
	} {
		rr := do(s, tc.method, "app.example.com", tc.path, "", map[string]string{"Origin": "https://app.example.com"})
		if rr.Code != tc.status || rr.Header().Get("Allow") != tc.allow {
			t.Errorf("%s %s: %d, Allow %q", tc.method, tc.path, rr.Code, rr.Header().Get("Allow"))
		}
	}
}

func TestShortCreateRejectsInvalidAlias(t *testing.T) {
	s := newTestServer(t)
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	for _, alias := range []string{"x", "two words", "healthz"} {
		body := fmt.Sprintf(`{"url":"https://api.example.com/sub?target=clash&url=fixture","alias":%q}`, alias)
		rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", body, hdr)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), `"invalid_alias"`) {
			t.Errorf("alias %q returned %d: %s", alias, rr.Code, rr.Body)
		}
	}
}

func TestShortCreateSeparatesVerificationTimeoutFromRejection(t *testing.T) {
	s := newTestServer(t)
	s.cfg.TurnstileEnabled = true
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	const body = `{"url":"https://api.example.com/sub?target=clash&url=fixture","turnstileToken":"fixture"}`
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{context.DeadlineExceeded, http.StatusGatewayTimeout, "turnstile_timeout"},
		{context.Canceled, 499, "client_closed"},
		{errors.New("token rejected"), http.StatusForbidden, "turnstile_failed"},
	} {
		s.verifier = verifierError{tc.err}
		rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", body, headers)
		if rr.Code != tc.status || !strings.Contains(rr.Body.String(), tc.code) {
			t.Errorf("verifier returned %v: got %d %s", tc.err, rr.Code, rr.Body)
		}
	}
	if count, err := s.db.ShortLinkCount(); err != nil || count != 0 {
		t.Fatalf("failed verification stored links: %d, %v", count, err)
	}
}

func TestSubForwardsHeaders(t *testing.T) {
	s := newTestServer(t)
	rr := do(s, "GET", "api.example.com", "/sub?target=clash&url=https%3A%2F%2Fa.example.com%2Fs", "", nil)
	if rr.Code != 200 {
		t.Fatalf("code %d: %s", rr.Code, rr.Body)
	}
	if rr.Header().Get("Subscription-Userinfo") == "" || !strings.Contains(rr.Body.String(), "proxies:") {
		t.Fatalf("bad response: %v %s", rr.Header(), rr.Body)
	}
	if rr := do(s, "GET", "api.example.com", "/sub?target=nope&url=x", "", nil); rr.Code != 400 {
		t.Fatalf("invalid target code %d", rr.Code)
	}
}

func TestSubUsesBooleanSpellingsConsistently(t *testing.T) {
	s := newTestServer(t)
	base := "/sub?target=clash&url=" + url.QueryEscape("trojan://fixture@proxy.example:443#Test")
	for _, suffix := range []string{"&list=1", "&list=TRUE"} {
		rr := do(s, http.MethodGet, "api.example.com", base+suffix, "", nil)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "proxies:") || strings.Contains(rr.Body.String(), "proxy-groups:") {
			t.Errorf("%s did not request a node-only configuration: %d, %s", suffix, rr.Code, rr.Body)
		}
	}
	for _, value := range []string{"1", "true", "TRUE"} {
		rr := do(s, http.MethodGet, "api.example.com", base+"&inspect="+value, "", nil)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"inspection": 1`) {
			t.Errorf("inspect=%s did not request a diagnostic: %d, %s", value, rr.Code, rr.Body)
		}
	}
	q, err := url.ParseQuery("target=clash&url=fixture&sort=1&append_type=TRUE&emoji=FALSE&preserve=FaLsE&rule_set=TRUE")
	if err != nil {
		t.Fatal(err)
	}
	opts, err := ParseOptions(q)
	if err != nil || !opts.Sort || !opts.AppendType || opts.Emoji || opts.Preserve || !opts.RuleSetMode {
		t.Fatalf("options did not share the same boolean semantics: %+v, %v", opts, err)
	}
}

func TestSubRateLimit(t *testing.T) {
	s := newTestServer(t)
	var last int
	for i := 0; i < 25; i++ {
		last = do(s, "GET", "api.example.com", "/sub?target=nope", "", nil).Code
	}
	if last != 429 {
		t.Fatalf("expected 429, got %d", last)
	}
}

func TestIPv6RateLimitSharesPrefixBudget(t *testing.T) {
	s := newTestServer(t)
	s.convLimit = ratelimit.NewLimiter(1, time.Minute, 2)
	for _, tc := range []struct {
		ip   string
		code int
	}{
		{"2001:db8:1::1", http.StatusBadRequest},
		{"2001:db8:1::2", http.StatusTooManyRequests},
		{"2001:db8:2::1", http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodGet, "https://api.example.com/sub?target=nope", nil)
		req.RemoteAddr = net.JoinHostPort(tc.ip, "1234")
		resp := httptest.NewRecorder()
		s.ServeHTTP(resp, req)
		if resp.Code != tc.code {
			t.Errorf("client %s got %d, want %d", tc.ip, resp.Code, tc.code)
		}
	}
}

func TestShortCreateQuotaWindows(t *testing.T) {
	for _, tc := range []struct {
		name, daily string
		allowed     int
		waitSeconds int
	}{
		{"short window with higher daily quota", "100", 10, 600},
		{"long window with lower daily quota", "2", 2, 86400},
		{"both exhausted wait for the longer window", "10", 10, 86400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t, map[string]string{"SHORT_LINK_DAILY_LIMIT": tc.daily})
			headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
			start := time.Now()
			for i := 0; i <= tc.allowed; i++ {
				body := fmt.Sprintf(`{"url":"https://api.example.com/sub?target=clash&url=fixture%d"}`, i)
				rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", body, headers)
				if i < tc.allowed {
					if rr.Code != http.StatusCreated {
						t.Fatalf("request %d got %d, want 201", i+1, rr.Code)
					}
					continue
				}
				if rr.Code != http.StatusTooManyRequests || !strings.Contains(rr.Body.String(), `"code":"rate_limited"`) {
					t.Fatalf("request %d got %d %s", i+1, rr.Code, rr.Body)
				}
				retry, err := strconv.Atoi(rr.Header().Get("Retry-After"))
				minWait := max(1, tc.waitSeconds-int(time.Since(start)/time.Second))
				if err != nil || retry < minWait || retry > tc.waitSeconds {
					t.Errorf("unexpected Retry-After %q for %ds window", rr.Header().Get("Retry-After"), tc.waitSeconds)
				}
			}
			if count, err := s.db.ShortLinkCount(); err != nil || count != tc.allowed {
				t.Fatalf("stored %d links, want %d, error %v", count, tc.allowed, err)
			}
		})
	}
}

func TestShortDailyQuotaRetainsEstablishedClientWhenAnotherClientArrives(t *testing.T) {
	s := newTestServer(t, map[string]string{"SHORT_LINK_DAILY_LIMIT": "1", "SHORT_LINK_DAILY_MAX_KEYS": "2"})
	create := func(addr string) int {
		body := `{"url":"https://api.example.com/sub?target=clash&url=https%3A%2F%2Fa.example.com%2Fs"}`
		req := httptest.NewRequest(http.MethodPost, "/short-api/links", strings.NewReader(body))
		req.Host = "app.example.com"
		req.RemoteAddr = addr + ":1234"
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		s.ServeHTTP(rr, req)
		return rr.Code
	}
	for _, addr := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
		if got := create(addr); got != http.StatusCreated {
			t.Fatalf("new client %s got %d, want 201", addr, got)
		}
	}
	if got := create("203.0.113.1"); got != http.StatusTooManyRequests {
		t.Fatalf("established client got %d, want 429", got)
	}
}

func TestShortLinkFlow(t *testing.T) {
	s := newTestServer(t)
	target := "https://api.example.com/sub?target=clash&url=https%3A%2F%2Fa.example.com%2Fs"
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	rr := do(s, "POST", "app.example.com", "/short-api/links", `{"url":"`+target+`"}`, hdr)
	if rr.Code != 201 {
		t.Fatalf("create %d %s", rr.Code, rr.Body)
	}
	code := strings.Split(strings.Split(rr.Body.String(), `"code":"`)[1], `"`)[0]
	rr = do(s, "GET", "s.example.com", "/"+code, "", nil)
	if rr.Code != 302 || rr.Header().Get("Location") != target {
		t.Fatalf("resolve %d %v", rr.Code, rr.Header())
	}
	if rrHead := do(s, "HEAD", "s.example.com", "/"+code, "", nil); rrHead.Code != 302 || rrHead.Header().Get("Location") != target {
		t.Fatalf("HEAD resolve %d %v", rrHead.Code, rrHead.Header())
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		if app := do(s, method, "app.example.com", "/"+code, "", nil); app.Code == http.StatusFound || app.Header().Get("Location") != "" {
			t.Errorf("%s on the app domain resolved a short link: %d", method, app.Code)
		}
	}
	if rr := do(s, "POST", "app.example.com", "/short-api/links", `{"url":"http://169.254.169.254/sub"}`, hdr); rr.Code != 400 {
		t.Fatalf("bad url accepted: %d", rr.Code)
	}
	if rr := do(s, "POST", "app.example.com", "/short-api/links", `{"url":"`+target+`"}`, map[string]string{"Content-Type": "application/json"}); rr.Code != 403 {
		t.Fatalf("missing origin accepted: %d", rr.Code)
	}
}

func TestManagedFlow(t *testing.T) {
	s := newTestServer(t)
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
	rr := do(s, "POST", "app.example.com", "/managed-api/links", `{"query":"target=clash&url=https%3A%2F%2Fa.example.com%2Fs"}`, hdr)
	if rr.Code != 201 {
		t.Fatalf("create %d %s", rr.Code, rr.Body)
	}
	tok := strings.Split(strings.Split(rr.Body.String(), "/managed/")[1], `"`)[0]
	if rr := do(s, "GET", "api.example.com", "/managed/"+tok, "", nil); rr.Code != 200 {
		t.Fatalf("fetch %d", rr.Code)
	}
	if rrHead := do(s, "HEAD", "api.example.com", "/managed/"+tok, "", nil); rrHead.Code != 200 || rrHead.Body.Len() != 0 {
		t.Fatalf("HEAD managed fetch %d len=%d", rrHead.Code, rrHead.Body.Len())
	}
	hdr["Authorization"] = "Bearer wrong"
	if rr := do(s, "POST", "app.example.com", "/managed-api/links", `{"query":"x"}`, hdr); rr.Code != 401 {
		t.Fatalf("unauth %d", rr.Code)
	}
}

func TestManagedCreateRejectsInvalidSourceAndProviderStructure(t *testing.T) {
	s := newTestServer(t)
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
	for _, query := range []url.Values{
		{"target": {"clash"}, "url": {strings.Repeat("https://source.example/sub|", 11)}},
		{"target": {"singbox"}, "url": {"https://source.example/sub"}, "mode": {"provider"}},
		{"target": {"clash"}, "url": {"https://source.example/sub"}, "mode": {"provider"}, "list": {"true"}},
		{"target": {"clash"}, "url": {"trojan://fixture@proxy.example:443"}, "mode": {"provider"}},
	} {
		body, err := json.Marshal(map[string]string{"query": query.Encode()})
		if err != nil {
			t.Fatal(err)
		}
		rr := do(s, "POST", "app.example.com", "/managed-api/links", string(body), headers)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("invalid managed query returned %d", rr.Code)
		}
	}
}

func TestManagedCreateAndRotateSupportConfiguredQueryLimit(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ConversionMaxRequestBytes = 32 << 10
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
	query := "target=clash&url=https%3A%2F%2Fa.example.com%2Fs&unused=" + strings.Repeat("x", 17<<10)
	body, err := json.Marshal(map[string]string{"query": query})
	if err != nil {
		t.Fatal(err)
	}
	create := do(s, "POST", "app.example.com", "/managed-api/links", string(body), headers)
	if create.Code != http.StatusCreated {
		t.Fatalf("create long managed query: %d %s", create.Code, create.Body)
	}
	var created struct {
		OwnerToken string `json:"ownerToken"`
		URL        string `json:"url"`
	}
	if err := json.Unmarshal(create.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	createdURL, err := url.Parse(created.URL)
	if err != nil {
		t.Fatal(err)
	}
	if rr := do(s, "GET", "api.example.com", createdURL.Path, "", nil); rr.Code != http.StatusOK {
		t.Fatalf("fetch long managed query: %d", rr.Code)
	}
	rotateBody, err := json.Marshal(map[string]string{"query": query + "a", "ownerToken": created.OwnerToken})
	if err != nil {
		t.Fatal(err)
	}
	rotate := do(s, "POST", "app.example.com", "/managed-api/links/rotate", string(rotateBody), headers)
	if rotate.Code != http.StatusOK {
		t.Fatalf("rotate long managed query: %d %s", rotate.Code, rotate.Body)
	}
	var rotated struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(rotate.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	rotatedURL, err := url.Parse(rotated.URL)
	if err != nil {
		t.Fatal(err)
	}
	if rr := do(s, "GET", "api.example.com", rotatedURL.Path, "", nil); rr.Code != http.StatusOK {
		t.Fatalf("fetch rotated long managed query: %d", rr.Code)
	}
	oversized, err := json.Marshal(map[string]string{"query": query + strings.Repeat("x", 32<<10)})
	if err != nil {
		t.Fatal(err)
	}
	if rr := do(s, "POST", "app.example.com", "/managed-api/links", string(oversized), headers); rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized query returned %d", rr.Code)
	}
}

func TestManagedCreationAndRotationRejectMalformedRegex(t *testing.T) {
	s := newTestServer(t)
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
	badQuery := `target=clash&url=https%3A%2F%2Fa.example.com%2Fs&include=%28`
	rr := do(s, "POST", "app.example.com", "/managed-api/links", `{"query":"`+badQuery+`"}`, hdr)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), `"invalid_regex"`) {
		t.Fatalf("malformed regex created a managed link: %d %s", rr.Code, rr.Body)
	}
	owner, rec, err := s.db.CreateManaged("target=clash&url=https%3A%2F%2Fa.example.com%2Fs", false)
	if err != nil {
		t.Fatal(err)
	}
	rr = do(s, "POST", "app.example.com", "/managed-api/links/rotate", `{"ownerToken":"`+owner+`","query":"`+badQuery+`"}`, hdr)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), `"invalid_regex"`) {
		t.Fatalf("malformed regex rotated a managed link: %d %s", rr.Code, rr.Body)
	}
	if _, err := s.db.GetManagedByAccess(rec.AccessToken); err != nil {
		t.Fatalf("failed rotation invalidated the existing link: %v", err)
	}
}

func TestManagedRotateReturnsCurrentRefreshStatus(t *testing.T) {
	s := newTestServer(t)
	owner, rec, err := s.db.CreateManaged("target=clash&url=https%3A%2F%2Fa.example.com%2Fs", true)
	if err != nil {
		t.Fatal(err)
	}
	if rr := do(s, "GET", "api.example.com", "/managed/"+rec.AccessToken, "", nil); rr.Code != http.StatusOK {
		t.Fatalf("refresh returned %d", rr.Code)
	}
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	rr := do(s, "POST", "app.example.com", "/managed-api/links/rotate", `{"ownerToken":"`+owner+`"}`, hdr)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"lastResult":"live"`) || strings.Contains(rr.Body.String(), rec.AccessToken) {
		t.Fatalf("rotation must return the new link and its existing refresh status, got %d", rr.Code)
	}
}

func TestManagedSnapshotPreservesSubscriptionResponseHeaders(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ManagedSnapshotsEnabled = true
	f := &snapshotFetch{}
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	_, record, err := s.db.CreateManaged("target=clash&url=https%3A%2F%2Fa.example.com%2Fs", true)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "/managed/" + record.AccessToken
	live := do(s, "GET", "api.example.com", endpoint, "", nil)
	if live.Code != http.StatusOK {
		t.Fatalf("live request failed: %d %s", live.Code, live.Body)
	}
	f.fail.Store(true)
	for _, method := range []string{"GET", "HEAD"} {
		stale := do(s, method, "api.example.com", endpoint, "", nil)
		if stale.Code != http.StatusOK || stale.Header().Get("X-Subweb-Snapshot") != "stale" {
			t.Fatalf("%s: expected snapshot, got %d %s", method, stale.Code, stale.Body)
		}
		for _, header := range []string{"Content-Type", "Content-Length", "Cache-Control", "Subscription-Userinfo", "Profile-Update-Interval", "Content-Disposition"} {
			want := live.Header().Get(header)
			if want == "" || stale.Header().Get(header) != want {
				t.Errorf("%s: %s live=%q stale=%q", method, header, want, stale.Header().Get(header))
			}
		}
		if method == "GET" && stale.Body.String() != live.Body.String() {
			t.Fatal("snapshot body differs from live response")
		}
		if method == "HEAD" && stale.Body.Len() != 0 {
			t.Fatal("snapshot HEAD returned a body")
		}
	}
}

func TestManagedOversizeSnapshotStatusAndFallback(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ManagedSnapshotsEnabled = true
	f := &snapshotFetch{}
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	owner, rec, err := s.db.CreateManaged("target=clash&url=https://source.example/sub", true)
	if err != nil {
		t.Fatal(err)
	}
	status := func(available, tooLarge bool) {
		t.Helper()
		headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
		rr := do(s, "POST", "app.example.com", "/managed-api/links/status", fmt.Sprintf(`{"ownerToken":%q}`, owner), headers)
		var result struct{ SnapshotAvailable, SnapshotTooLarge *bool }
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &result) != nil ||
			result.SnapshotAvailable == nil || *result.SnapshotAvailable != available ||
			result.SnapshotTooLarge == nil || *result.SnapshotTooLarge != tooLarge {
			t.Errorf("status %d: want available=%t tooLarge=%t", rr.Code, available, tooLarge)
		}
	}
	get := func() *httptest.ResponseRecorder {
		return do(s, "GET", "api.example.com", "/managed/"+rec.AccessToken, "", nil)
	}
	oversized := func() {
		s.managedFirst.put(rec.AccessToken, engine.Output{Body: make([]byte, 524289), ContentType: "text/plain"})
		if rr := get(); rr.Code != 200 || rr.Body.Len() != 524289 {
			t.Fatal("oversized live result was not served")
		}
	}
	oversized()
	status(false, true)
	live := get()
	status(true, false)
	oversized()
	status(true, true)
	f.fail.Store(true)
	if stale := get(); stale.Code != 200 || stale.Header().Get("X-Subweb-Snapshot") != "stale" || stale.Body.String() != live.Body.String() {
		t.Error("previous snapshot unavailable")
	}
	status(true, true)
	s.cfg.ManagedSnapshotsEnabled = false
	status(false, false)
	if rr := get(); rr.Code == 200 || rr.Header().Get("X-Subweb-Snapshot") != "" {
		t.Error("snapshot used while disabled")
	}
	s.cfg.ManagedSnapshotsEnabled = true
	if _, err := s.db.RotateManaged(owner, "target=loon&url=https://other.example/sub", true); err != nil {
		t.Fatal(err)
	}
	status(false, false)
}

func TestManagedSnapshotWithoutHeadersRemainsReadable(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ManagedSnapshotsEnabled = true
	f := &snapshotFetch{}
	f.fail.Store(true)
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	_, record, err := s.db.CreateManaged("target=clash&url=https%3A%2F%2Fa.example.com%2Fs", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.RecordManagedFetch(record.AccessToken, "live", "text/plain", []byte("saved"), nil, true); err != nil {
		t.Fatal(err)
	}
	stale := do(s, "GET", "api.example.com", "/managed/"+record.AccessToken, "", nil)
	if stale.Code != http.StatusOK || stale.Body.String() != "saved" || stale.Header().Get("Content-Type") != "text/plain" {
		t.Fatalf("legacy snapshot unavailable: %d %s", stale.Code, stale.Body)
	}
}

func TestStaticAndConfig(t *testing.T) {
	s := newTestServer(t)
	rr := do(s, "GET", "app.example.com", "/some/route", "", nil)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "spa") || rr.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("spa fallback failed %d", rr.Code)
	}
	if rr := do(s, "GET", "app.example.com", "/robots.txt", "", nil); !strings.Contains(rr.Body.String(), "https://app.example.com/sitemap.xml") {
		t.Fatalf("origin not substituted: %s", rr.Body)
	}
	if rr := do(s, "GET", "app.example.com", "/conf/config.js", "", nil); !strings.Contains(rr.Body.String(), `"apiUrl":"https://api.example.com"`) ||
		!strings.Contains(rr.Body.String(), `"conversionMaxRequestBytes":16384`) {
		t.Fatalf("config.js: %s", rr.Body)
	}
	if rr := do(s, "GET", "app.example.com", "/missing.js", "", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("missing asset %d", rr.Code)
	}
}

func TestStaticDoesNotExposeHiddenOrUnrecognizedFiles(t *testing.T) {
	s := newTestServer(t)
	s.static = fstest.MapFS{
		"notes.txt":          {Data: []byte("private")},
		"config.json":        {Data: []byte("private")},
		"assets/config.json": {Data: []byte("private")},
		"debug":              {Data: []byte("private")},
		"index.html":         {Data: []byte("spa")},
		".gitkeep":           {Data: []byte("private")},
		"assets/_secret.js":  {Data: []byte("private")},
		"assets/main.js.map": {Data: []byte("private")},
		"assets/main.js":     {Data: []byte("valid script")},
	}
	for _, path := range []string{"/.gitkeep", "/assets/_secret.js", "/assets/main.js.map", "/_private", "/notes.txt", "/config.json", "/assets/config.json", "/debug"} {
		if rr := do(s, "GET", "app.example.com", path, "", nil); rr.Code != http.StatusNotFound {
			t.Errorf("%s returned %d", path, rr.Code)
		}
	}
	for _, path := range []string{"/assets/main.js", "/some/route"} {
		if rr := do(s, "GET", "app.example.com", path, "", nil); rr.Code != http.StatusOK {
			t.Errorf("%s returned %d", path, rr.Code)
		}
	}
}

func TestRuntimeConfigTrailingSlashDoesNotServeBundledConfig(t *testing.T) {
	s := newTestServer(t)
	s.static = fstest.MapFS{"conf/config.js": {Data: []byte("old config")}, "index.html": {Data: []byte("spa")}}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rr := do(s, method, "app.example.com", "/conf/config.js/", "", nil)
		if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "application/javascript; charset=utf-8" ||
			(method == http.MethodGet && !strings.Contains(rr.Body.String(), `"apiUrl":"https://api.example.com"`)) {
			t.Fatalf("%s runtime config: %d %s", method, rr.Code, rr.Body.String())
		}
	}
}

func TestRuntimeConfigOnlyEnablesActiveTurnstile(t *testing.T) {
	s := newTestServer(t)
	s.cfg.TurnstileSiteKey = "retained-site-key"
	rr := do(s, "GET", "app.example.com", "/conf/config.js", "", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"turnstileSiteKey":""`) {
		t.Fatalf("disabled Turnstile config: %d %s", rr.Code, rr.Body.String())
	}
	s.cfg.TurnstileEnabled = true
	rr = do(s, "GET", "app.example.com", "/conf/config.js", "", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"turnstileSiteKey":"retained-site-key"`) {
		t.Fatalf("enabled Turnstile config: %d %s", rr.Code, rr.Body.String())
	}
}

func TestOriginAndShortTargetHardening(t *testing.T) {
	s := newTestServer(t)
	if rr := do(s, "GET", "api.example.com", "/sub?target=clash&url=https%3A%2F%2Fa.example.com%2Fs", "", map[string]string{
		"Origin": "http://localhost.evil.com",
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("spoofed localhost origin accepted: %d", rr.Code)
	}
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	if rr := do(s, "POST", "app.example.com", "/short-api/links", `{"url":"https://169.254.169.254/sub"}`, hdr); rr.Code != http.StatusBadRequest {
		t.Fatalf("IP literal short-link target accepted: %d", rr.Code)
	}
	if rr := do(s, "POST", "app.example.com", "/managed-api/links/rotate", `{"ownerToken":"abc","query":"target=bad"}`, hdr); rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid rotate query accepted: %d", rr.Code)
	}
}

func TestShortLinkTargetSupportsCustomBackendPathAndDefaultPorts(t *testing.T) {
	s := newTestServer(t)
	validTarget := func(raw string) bool {
		u, ok := canonicalShortURL(raw, false)
		return ok && s.validTargetURL(u)
	}
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	for _, target := range []string{
		"https://custom.example.com/prefix/sub?target=clash",
		"https://custom.example.com:8443/prefix/sub?target=clash",
	} {
		rr := do(s, "POST", "app.example.com", "/short-api/links", `{"url":"`+target+`"}`, hdr)
		if rr.Code != http.StatusCreated {
			t.Errorf("custom backend %q: got %d %s", target, rr.Code, rr.Body)
		}
	}
	for _, target := range []string{
		"https://custom.example.com:65536/prefix/sub?target=clash",
		"https://custom.example.com/prefix/../sub?target=clash",
	} {
		if validTarget(target) {
			t.Errorf("invalid custom target accepted: %q", target)
		}
	}
	s.cfg.CustomBackendEnabled = false
	s.cfg.APIURL = "https://api.example.com:443"
	if !validTarget("https://api.example.com/sub?target=clash") {
		t.Error("default HTTPS port was not matched")
	}
	if validTarget("https://api.example.com:8443/sub?target=clash") {
		t.Error("different API port was accepted")
	}
	s.cfg.APIURL = "https://api.example.com:0443"
	rr := do(s, "POST", "app.example.com", "/short-api/links", `{"url":"https://api.example.com/sub?target=clash"}`, hdr)
	if rr.Code != http.StatusCreated {
		t.Errorf("default port with leading zeroes failed to match: %d", rr.Code)
	}
	s.cfg.APIURL = "https://api.example.com:08443"
	if !validTarget("https://api.example.com:8443/sub?target=clash") {
		t.Error("same non-default port with leading zeroes did not match")
	}
}

func TestShortCreateRejectsBuiltInQueryThatCannotReachConversion(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ConversionMaxRequestBytes = 1024
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	for _, target := range []string{
		"https://api.example.com/sub?target=clash&url=" + strings.Repeat("a", 1024),
		"https://api.example.com/sub?target=clash&url=%",
		"https://api.example.com:/sub?target=clash",
	} {
		rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", fmt.Sprintf(`{"url":%q}`, target), hdr)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), `"invalid_url"`) {
			t.Errorf("unusable built-in link was accepted: %d %s", rr.Code, rr.Body)
		}
	}
	if count, err := s.db.ShortLinkCount(); err != nil || count != 0 {
		t.Fatalf("invalid targets created %d links: %v", count, err)
	}
}

func TestShortCreateChecksSerializedConversionQuery(t *testing.T) {
	const base = "target=surge&ver=6&url=https%3A%2F%2Fsource.example%2Fsub&filename="
	for _, tc := range []struct{ raw, serialized string }{
		{"O'Neil", "O%27Neil"},
		{"O%27Neil%25!*()~", "O%27Neil%25!*()~"},
		{"中文", "%E4%B8%AD%E6%96%87"},
		{"a <b>\"", "a%20%3Cb%3E%22"},
	} {
		for _, size := range []int{1023, 1024, 1025} {
			t.Run(fmt.Sprintf("%s/%d", tc.raw, size), func(t *testing.T) {
				s := newTestServer(t)
				s.cfg.ConversionMaxRequestBytes = 1024
				padding := strings.Repeat("a", size-len(base)-len(tc.serialized))
				target := "https://api.example.com/sub?" + base + tc.raw + padding
				headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
				body, _ := json.Marshal(map[string]string{"url": target})
				rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", string(body), headers)
				direct := do(s, http.MethodGet, "api.example.com", "/sub?"+base+tc.serialized+padding, "", nil)
				if size > 1024 {
					if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "invalid_url") || direct.Code != http.StatusRequestURITooLong {
						t.Errorf("over limit: short=%d conversion=%d", rr.Code, direct.Code)
					}
					return
				}
				var link struct{ Code string }
				if rr.Code != http.StatusCreated || json.Unmarshal(rr.Body.Bytes(), &link) != nil || direct.Code != http.StatusOK {
					t.Fatalf("within limit: short=%d conversion=%d", rr.Code, direct.Code)
				}
				redirect := do(s, http.MethodGet, "s.example.com", "/"+link.Code, "", nil)
				if redirect.Code != http.StatusFound || redirect.Header().Get("Location") != "https://api.example.com/sub?"+base+tc.serialized+padding {
					t.Errorf("redirect: status=%d", redirect.Code)
				}
			})
		}
	}
}

func TestShortAndManagedWritesHonorCancellationBeforeMutation(t *testing.T) {
	s := newTestServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct{ path, body string }{
		{"/short-api/links", `{"url":"https://api.example.com/sub?target=clash&url=fixture"}`},
		{"/managed-api/links", `{"query":"target=clash&url=fixture"}`},
	} {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Host = "app.example.com"
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+s.cfg.ManagedLinksAdminToken)
		rr := httptest.NewRecorder()
		s.ServeHTTP(rr, req)
		if rr.Code != 499 || !strings.Contains(rr.Body.String(), `"client_closed"`) {
			t.Errorf("canceled POST %s returned %d %s", tc.path, rr.Code, rr.Body)
		}
	}
	if count, err := s.db.ShortLinkCount(); err != nil || count != 0 {
		t.Fatalf("canceled request created %d short links: %v", count, err)
	}
}

func TestStoreFailuresAreNotReportedAsMissingLinks(t *testing.T) {
	s := newTestServer(t)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + s.cfg.ManagedLinksAdminToken}
	for _, tc := range []struct {
		method, host, path, body string
	}{
		{"GET", "s.example.com", "/testcode", ""},
		{"POST", "app.example.com", "/short-api/links", `{"url":"https://api.example.com/sub?target=clash&url=fixture"}`},
		{"POST", "app.example.com", "/managed-api/links", `{"query":"target=clash&url=https%3A%2F%2Fa.example.com%2Fs"}`},
		{"POST", "app.example.com", "/managed-api/links/status", `{"ownerToken":"token"}`},
		{"POST", "app.example.com", "/managed-api/links/rotate", `{"ownerToken":"token"}`},
		{"DELETE", "app.example.com", "/managed-api/links", `{"ownerToken":"token"}`},
	} {
		rr := do(s, tc.method, tc.host, tc.path, tc.body, hdr)
		if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), `"code":"store_unavailable"`) {
			t.Errorf("%s %s: got %d %s, want 503 store_unavailable", tc.method, tc.path, rr.Code, rr.Body)
		}
	}
}

func TestJSONRequestsRequireOneCompleteValue(t *testing.T) {
	s := newTestServer(t)
	target := "https://api.example.com/sub?target=clash&url=https%3A%2F%2Fa.example.com%2Fs"
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json; charset=utf-8"}
	valid := `{"url":"` + target + `"}`
	for _, body := range []string{
		valid + ` {}`, valid + ` trailing`,
		`{"url":"` + target + `\ud800"}`,
		`{"url":"` + target + "\xff\"}",
		`{"url":"` + target + `","URL":"` + target + `"}`,
	} {
		if rr := do(s, "POST", "app.example.com", "/short-api/links", body, hdr); rr.Code != http.StatusBadRequest {
			t.Fatalf("invalid JSON body accepted: %d", rr.Code)
		}
	}
	hdr["Content-Type"] = "application/json-extra"
	if rr := do(s, "POST", "app.example.com", "/short-api/links", valid, hdr); rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("invalid content type accepted: %d", rr.Code)
	}
	hdr["Content-Type"] = "application/json; charset=utf-8"
	if rr := do(s, "POST", "app.example.com", "/short-api/links", valid+"  \n", hdr); rr.Code != http.StatusCreated {
		t.Fatalf("valid JSON rejected: %d %s", rr.Code, rr.Body)
	}
}

func TestJSONSizeLimitReturnsRequestEntityTooLarge(t *testing.T) {
	s := newTestServer(t)
	for _, body := range []string{
		`{"url":"` + strings.Repeat("x", 16<<10) + `"}`,
		`{"url":"https://api.example.com/sub"}` + strings.Repeat(" ", 16<<10),
	} {
		rr := do(s, "POST", "app.example.com", "/short-api/links", body, map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"})
		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("oversized JSON body got status %d", rr.Code)
		}
	}
}

func TestManagedCreationChecksBearerBeforeParsingBody(t *testing.T) {
	s := newTestServer(t)
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	for _, auth := range []string{"", strings.Repeat("cd", 32)} {
		headers["Authorization"] = auth
		if got := do(s, "POST", "app.example.com", "/managed-api/links", `malformed body`, headers).Code; got != http.StatusUnauthorized {
			t.Errorf("invalid authorization status %d", got)
		}
	}
	headers["Authorization"] = "bearer " + strings.Repeat("cd", 32)
	if got := do(s, "POST", "app.example.com", "/managed-api/links", `{"query":"target=clash&url=https%3A%2F%2Fsource.example%2Fsub"}`, headers).Code; got != http.StatusCreated {
		t.Fatalf("case-insensitive Bearer scheme returned %d", got)
	}
}

func TestManagedQueryRequiresCompleteValidEncoding(t *testing.T) {
	s := newTestServer(t)
	hdr := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
	query := "target=clash&url=" + url.QueryEscape("https://a.example.com/s") + "&config=%zz"
	body := `{"query":"` + query + `"}`
	if rr := do(s, "POST", "app.example.com", "/managed-api/links", body, hdr); rr.Code != http.StatusBadRequest {
		t.Fatalf("malformed managed query accepted: %d %s", rr.Code, rr.Body)
	}
	if rr := do(s, "GET", "api.example.com", "/sub?"+query, "", nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("malformed conversion query accepted: %d %s", rr.Code, rr.Body)
	}
}

func TestManagedQueryRejectsStrictDNSOnCreateAndRotate(t *testing.T) {
	s := newTestServer(t)
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
	const query = "target=surge&ver=6&url=https%3A%2F%2Fsource.example%2Fsub"
	owner, record, err := s.db.CreateManaged(query, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, body string }{
		{"/managed-api/links", fmt.Sprintf(`{"query":%q}`, query+"&strict=1")},
		{"/managed-api/links/rotate", fmt.Sprintf(`{"query":%q,"ownerToken":%q}`, query+"&strict=true", owner)},
	} {
		rr := do(s, http.MethodPost, "app.example.com", tc.path, tc.body, headers)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "strict_not_supported_for_managed") || rr.Header().Get("X-Subweb-Strict-Downgraded") != "" {
			t.Errorf("%s: status %d, body %s", tc.path, rr.Code, rr.Body)
		}
	}
	current, err := s.db.GetManagedByOwner(owner)
	if err != nil || current.AccessToken != record.AccessToken || current.Query != query {
		t.Fatalf("invalid update changed the existing link: %v", err)
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *deadlineRecorder) SetReadDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func TestStatusWriterPreservesReadDeadlineControl(t *testing.T) {
	w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	wrapped := &statusWriter{ResponseWriter: w}
	want := time.Now().Add(time.Second)
	if err := http.NewResponseController(wrapped).SetReadDeadline(want); err != nil {
		t.Fatal(err)
	}
	if !w.deadline.Equal(want) {
		t.Fatalf("deadline = %v, want %v", w.deadline, want)
	}
}

func TestClientIPUsesForwardedChainBeforeRealIP(t *testing.T) {
	s := newTestServer(t, map[string]string{"TRUSTED_PROXY_CIDR": "10.0.0.1/32"})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.10, 10.0.0.1")
	req.Header.Set("X-Real-IP", "198.51.100.20")
	if got := s.clientIP(req); got != "198.51.100.10" {
		t.Fatalf("client IP = %s", got)
	}
	req.Header.Set("X-Forwarded-For", "invalid")
	if got := s.clientIP(req); got != "10.0.0.1" {
		t.Fatalf("malformed chain fallback = %s", got)
	}
	req.Header.Set("X-Forwarded-For", "198.51.100.10")
	req.Header.Add("X-Forwarded-For", "198.51.100.30, 10.0.0.1")
	if got := s.clientIP(req); got != "198.51.100.30" {
		t.Fatalf("multiple forwarding fields client IP = %s", got)
	}
	req.Header.Del("X-Forwarded-For")
	if got := s.clientIP(req); got != "198.51.100.20" {
		t.Fatalf("X-Real-IP fallback = %s", got)
	}
}

type blockingFetch struct {
	started chan struct{}
	release chan struct{}
	succeed bool
}

func (f *blockingFetch) Fetch(ctx context.Context, rawURL, userAgent string) (netguard.FetchResult, error) {
	close(f.started)
	select {
	case <-f.release:
		if f.succeed {
			return fakeFetch{}.Fetch(ctx, rawURL, userAgent)
		}
		return netguard.FetchResult{}, errors.New("upstream unavailable")
	case <-ctx.Done():
		return netguard.FetchResult{}, ctx.Err()
	}
}

func TestManagedFallbackUsesLatestSnapshot(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ManagedSnapshotsEnabled = true
	fetch := &blockingFetch{started: make(chan struct{}), release: make(chan struct{})}
	s.eng = engine.New(fetch, ruleset.New(fetch, 8, 1<<20, time.Minute))
	_, record, err := s.db.CreateManaged("target=clash&url=https%3A%2F%2Fa.example.com%2Fs", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.RecordManagedFetch(record.AccessToken, "live", "text/plain", []byte("old"), nil, true); err != nil {
		t.Fatal(err)
	}
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response <- do(s, "GET", "api.example.com", "/managed/"+record.AccessToken, "", nil)
	}()
	<-fetch.started
	if err := s.db.RecordManagedFetch(record.AccessToken, "live", "text/plain", []byte("new"), nil, true); err != nil {
		t.Fatal(err)
	}
	close(fetch.release)
	rr := <-response
	if rr.Code != http.StatusOK || rr.Body.String() != "new" || rr.Header().Get("X-Subweb-Snapshot") != "stale" {
		t.Fatalf("fallback used stale record: status=%d body=%q", rr.Code, rr.Body.String())
	}
}

func TestManagedCancellationDoesNotChangeRefreshStatus(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ManagedSnapshotsEnabled = true
	fetch := &blockingFetch{started: make(chan struct{}), release: make(chan struct{})}
	s.eng = engine.New(fetch, ruleset.New(fetch, 8, 1<<20, time.Minute))
	owner, record, err := s.db.CreateManaged("target=clash&url=https%3A%2F%2Fa.example.com%2Fs", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.RecordManagedFetch(record.AccessToken, "live", "text/plain", []byte("saved"), nil, true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest("GET", "/managed/"+record.AccessToken, nil).WithContext(ctx)
	req.Host = "api.example.com"
	req.RemoteAddr = "203.0.113.9:1234"
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		s.ServeHTTP(rr, req)
		close(done)
	}()
	<-fetch.started
	cancel()
	<-done
	current, err := s.db.GetManagedByOwner(owner)
	if err != nil {
		t.Fatal(err)
	}
	if current.LastResult != "live" || string(current.SnapshotPayload) != "saved" {
		t.Fatalf("cancelled request changed last successful refresh: result=%q snapshot=%q", current.LastResult, current.SnapshotPayload)
	}
	if rr.Code != 499 || rr.Header().Get("X-Subweb-Snapshot") != "" {
		t.Fatalf("cancelled request returned fallback: status=%d body=%q", rr.Code, rr.Body.String())
	}
}

func TestManagedRefreshConfirmsTokenBeforeReturningLiveOutput(t *testing.T) {
	s := newTestServer(t)
	fetch := &blockingFetch{started: make(chan struct{}), release: make(chan struct{}), succeed: true}
	s.eng = engine.New(fetch, ruleset.New(fetch, 8, 1<<20, time.Minute))
	owner, record, err := s.db.CreateManaged("target=clash&url=https%3A%2F%2Fa.example.com%2Fs", true)
	if err != nil {
		t.Fatal(err)
	}
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() { response <- do(s, "GET", "api.example.com", "/managed/"+record.AccessToken, "", nil) }()
	<-fetch.started
	rotated, err := s.db.RotateManaged(owner, "", false)
	close(fetch.release)
	rr := <-response
	if err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusNotFound {
		t.Fatalf("response status with rotated token = %d, want %d", rr.Code, http.StatusNotFound)
	}
	current, err := s.db.GetManagedByAccess(rotated.AccessToken)
	if err != nil || current.LastResult != "never" {
		t.Fatalf("old refresh affected the replacement token: status=%q err=%v", current.LastResult, err)
	}
}

func TestConversionLeavesCapacityForNewClient(t *testing.T) {
	s := newTestServer(t)
	const path = "/sub?target=clash&url=https%3A%2F%2Fsource.example.com%2Fs"
	for _, key := range []string{"A", "B", "C"} {
		s.convGate.RecordSuccess(key)
		for range 3 {
			release, _ := s.convGate.TryAcquire(key)
			if release != nil {
				t.Cleanup(release)
			}
		}
	}
	if rr := do(s, http.MethodGet, "api.example.com", path, "", nil); rr.Code != http.StatusOK {
		t.Fatalf("new client got %d: %s", rr.Code, rr.Body)
	}
}

func TestManagedFetchIncludesRetryAfterWhenConcurrencyIsLimited(t *testing.T) {
	for _, global := range []bool{false, true} {
		t.Run(fmt.Sprintf("global=%v", global), func(t *testing.T) {
			s := newTestServer(t)
			_, rec, err := s.db.CreateManaged("target=clash&url=https%3A%2F%2Fa.example.com%2Fs", false)
			if err != nil {
				t.Fatal(err)
			}
			var releases []func()
			if global {
				for i := 0; i < s.cfg.ConversionMaxConcurrency; i++ {
					release, _ := s.convGate.TryAcquire(fmt.Sprintf("other%d", i))
					if release != nil {
						releases = append(releases, release)
					}
				}
			} else {
				key := s.hasher.Hash("203.0.113.9")
				for i := 0; i < s.cfg.ConversionMaxPerIP; i++ {
					release, _ := s.convGate.TryAcquire(key)
					if release == nil {
						t.Fatal("could not reserve a client slot")
					}
					releases = append(releases, release)
				}
			}
			t.Cleanup(func() {
				for _, release := range releases {
					release()
				}
			})
			rr := do(s, "GET", "api.example.com", "/managed/"+rec.AccessToken, "", nil)
			wantStatus, wantRetry := http.StatusTooManyRequests, "1"
			if global {
				wantStatus, wantRetry = http.StatusServiceUnavailable, "2"
			}
			if rr.Code != wantStatus || rr.Header().Get("Retry-After") != wantRetry {
				t.Fatalf("got status %d, Retry-After %q; want %d, %q", rr.Code, rr.Header().Get("Retry-After"), wantStatus, wantRetry)
			}
		})
	}
}

func TestSubscriptionFilenameUsesValidExtendedParameter(t *testing.T) {
	for _, name := range []string{"a=b@c.yaml", "Café+ config.yaml"} {
		headers := subscriptionHeaders(engine.Output{}, name)
		mediaType, params, err := mime.ParseMediaType(headers.ContentDisposition)
		if err != nil || mediaType != "attachment" || params["filename"] != name {
			t.Errorf("filename %q produced invalid Content-Disposition %q: media=%q params=%v err=%v", name, headers.ContentDisposition, mediaType, params, err)
		}
	}
}

func TestShortLinkValidationAndVerificationDoNotSpendCreationQuota(t *testing.T) {
	s := newTestServer(t, map[string]string{"SHORT_LINK_DAILY_LIMIT": "1"})
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
	const valid = `{"url":"https://api.example.com/sub?target=clash&url=fixture","turnstileToken":"fixture"}`
	for range 12 {
		if rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", `{"url":"incorrect"}`, headers); rr.Code != http.StatusBadRequest {
			t.Fatalf("invalid target got %d, want 400", rr.Code)
		}
	}
	s.cfg.TurnstileEnabled = true
	s.verifier = verifierError{context.DeadlineExceeded}
	if rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", valid, headers); rr.Code != http.StatusGatewayTimeout {
		t.Fatalf("verification failure got %d, want 504", rr.Code)
	}
	s.verifier = okVerifier{}
	if rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", valid, headers); rr.Code != http.StatusCreated {
		t.Fatalf("confirmed request got %d, want 201", rr.Code)
	}
	if rr := do(s, http.MethodPost, "app.example.com", "/short-api/links", valid, headers); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("exhausted daily quota got %d, want 429", rr.Code)
	}
}

func TestRestrictedBackendCSPAllowsEnabledTurnstile(t *testing.T) {
	s := newTestServer(t, map[string]string{"CUSTOM_BACKEND_ENABLED": "false"})
	for _, enabled := range []bool{true, false} {
		s.cfg.TurnstileEnabled = enabled
		resp := do(s, http.MethodGet, "app.example.com", "/", "", nil)
		const prefix = "connect-src "
		policy := resp.Header().Get("Content-Security-Policy")
		_, connect, found := strings.Cut(policy, prefix)
		connect, _, _ = strings.Cut(connect, ";")
		if !found || strings.Contains(connect, "https://challenges.cloudflare.com") != enabled ||
			!strings.Contains(connect, s.cfg.APIURL) {
			t.Errorf("Turnstile enabled=%v: policy=%s", enabled, policy)
		}
	}
}

func TestSubConvertsRealDNSResolverPoolsToSingBox(t *testing.T) {
	const mihomo = `proxies:
  - {name: fixture, type: trojan, server: node.example, port: 443, password: fixture}
dns:
  enable: true
  nameserver: [https://doh.pub/dns-query, https://dns.alidns.com/dns-query]
`
	const surge = `[General]
dns-server = 223.5.5.5, 119.29.29.29
[Proxy]
fixture = trojan, node.example, 443, password=fixture
`
	for _, tc := range []struct{ name, input, first, second string }{
		{"mihomo", mihomo, "doh.pub", "dns.alidns.com"},
		{"surge", surge, "223.5.5.5", "119.29.29.29"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tc.input)
			}))
			t.Cleanup(upstream.Close)
			s := newTestServer(t)
			f := netguard.NewFetcher(netguard.Options{AllowLoopbackHTTP: true})
			s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
			query := url.Values{"target": {"singbox"}, "url": {upstream.URL}}
			handler := httptest.NewServer(s)
			t.Cleanup(handler.Close)
			get := func() []byte {
				t.Helper()
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, handler.URL+"/sub?"+query.Encode(), nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Host = "api.example.com"
				response, err := handler.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				body, err := io.ReadAll(response.Body)
				if err != nil || response.StatusCode != http.StatusOK {
					t.Fatalf("conversion returned %d: %s (%v)", response.StatusCode, body, err)
				}
				return body
			}
			var out struct {
				DNS struct {
					Final   string
					Servers []struct{ Tag, Server string }
				}
				Outbounds []struct{ Tag string }
			}
			if err := json.Unmarshal(get(), &out); err != nil {
				t.Fatal(err)
			}
			byTag := make(map[string]string)
			for _, srv := range out.DNS.Servers {
				byTag[srv.Tag] = srv.Server
			}
			if out.DNS.Final != "dns-direct-2" || byTag["dns-direct-1"] != tc.first ||
				byTag["dns-direct-2"] != tc.second || len(out.Outbounds) < 2 {
				t.Fatalf("unexpected sing-box output: %+v", out)
			}
			query.Set("inspect", "1")
			var report inspect.Report
			if err := json.Unmarshal(get(), &report); err != nil {
				t.Fatal(err)
			}
			if report.OutputNodes != 1 || report.DNSStatus != "dns_pool_approximated" || len(report.Warnings) == 0 {
				t.Fatalf("unexpected DNS diagnostic: %+v", report)
			}
		})
	}
}

func TestSubDNSPolicyConversionForTextTargets(t *testing.T) {
	const input = `proxies:
  - {name: fixture, udp: true, type: trojan, server: node.example, port: 443, password: fixture}
dns:
  enable: true
  nameserver: [https://resolver.example/dns-query]
  nameserver-policy:
    "+.corp.example": [10.0.0.53]
`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, input)
	}))
	t.Cleanup(upstream.Close)
	s := newTestServer(t, map[string]string{"CONVERSION_RATE_LIMIT": "100"})
	f := netguard.NewFetcher(netguard.Options{AllowLoopbackHTTP: true})
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	gateway := httptest.NewServer(s)
	t.Cleanup(gateway.Close)

	for _, target := range []string{"surge", "loon", "quanx", "surfboard"} {
		t.Run(target, func(t *testing.T) {
			query := url.Values{"target": {target}, "ver": {"6"}, "url": {upstream.URL}}
			get := func(wantStatus int) []byte {
				t.Helper()
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, gateway.URL+"/sub?"+query.Encode(), nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Host = "api.example.com"
				response, err := gateway.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				body, err := io.ReadAll(response.Body)
				if err != nil || response.StatusCode != wantStatus {
					t.Fatalf("conversion returned %d, want %d: %s (%v)", response.StatusCode, wantStatus, body, err)
				}
				return body
			}
			body := string(get(http.StatusOK))
			if !strings.Contains(body, "node.example") || strings.Contains(body, "corp.example") || strings.Contains(body, "10.0.0.53") {
				t.Fatalf("unexpected subscription: %s", body)
			}
			query.Set("inspect", "1")
			var report inspect.Report
			if err := json.Unmarshal(get(http.StatusOK), &report); err != nil {
				t.Fatal(err)
			}
			if report.DNSStatus != "dns_policy_dropped" || len(report.Warnings) == 0 {
				t.Fatalf("unexpected DNS diagnostic: %+v", report)
			}
			query.Set("strict", "1")
			for _, inspection := range []string{"0", "1"} {
				query.Set("inspect", inspection)
				if body := get(http.StatusUnprocessableEntity); !bytes.Contains(body, []byte(`"dns_incompatible"`)) {
					t.Errorf("unexpected strict response: %s", body)
				}
			}
			query.Set("preserve", "0")
			report = inspect.Report{}
			if err := json.Unmarshal(get(http.StatusOK), &report); err != nil || report.DNSStatus != "default" {
				t.Fatalf("strict with preserve disabled: %+v, %v", report, err)
			}
			query.Set("preserve", "1")
			query.Set("list", "1")
			report = inspect.Report{}
			if err := json.Unmarshal(get(http.StatusOK), &report); err != nil || report.DNSStatus != "not_applicable" {
				t.Fatalf("strict node-only diagnostic: %+v, %v", report, err)
			}
		})
	}
}

type dnsFixture string

func (f dnsFixture) Fetch(context.Context, string, string) (netguard.FetchResult, error) {
	return netguard.FetchResult{Body: []byte(f)}, nil
}

func TestMihomoDNSNullKeys(t *testing.T) {
	const primary = "  nameserver: [https://resolver.example/dns-query]\n"
	for _, tc := range []struct{ name, dns string }{
		{"fallback", primary + "  fallback:\n"},
		{"bootstrap", primary + "  default-nameserver: ~\n"},
		{"proxy", primary + "  proxy-server-nameserver: null\n"},
		{"direct", primary + "  direct-nameserver:\n"},
		{"policy entry", primary + "  nameserver-policy:\n    '+.empty.example':\n"},
		{"proxy policy entry", primary + "  proxy-server-nameserver-policy: {'+.empty.example': null}\n"},
		{"null primary", "  nameserver:\n  fallback: [https://resolver.example/dns-query]\n"},
		{"empty fallback list", primary + "  fallback: []\n"},
		{"null policy", primary + "  nameserver-policy:\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			f := dnsFixture(`proxies:
  - {name: n, type: trojan, server: n.example, port: 443, password: test}
dns:
  enable: true
` + tc.dns)
			s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
			for _, target := range []string{"clash", "stash", "singbox", "clashr"} {
				for _, strict := range []string{"0", "1"} {
					path := "/sub?url=https%3A%2F%2Fsource.example%2Fs&preserve=1&target=" + target + "&strict=" + strict
					rr := do(s, "GET", "api.example.com", path, "", nil)
					if tc.name == "null primary" && target == "singbox" {
						diag := do(s, "GET", "api.example.com", path+"&inspect=1", "", nil)
						if strict == "1" {
							if rr.Code != http.StatusUnprocessableEntity || diag.Code != http.StatusUnprocessableEntity ||
								!strings.Contains(rr.Body.String(), "dns_incompatible") || !strings.Contains(diag.Body.String(), "dns_incompatible") {
								t.Errorf("implicit fallback strict conversion=%d inspect=%d", rr.Code, diag.Code)
							}
						} else {
							var report inspect.Report
							if rr.Code != http.StatusOK || !strings.Contains(rr.Header().Get("Warning"), "dns_pool_approximated") ||
								!strings.Contains(rr.Body.String(), "resolver.example") || diag.Code != http.StatusOK ||
								json.Unmarshal(diag.Body.Bytes(), &report) != nil || report.DNSStatus != "dns_pool_approximated" ||
								!strings.Contains(strings.Join(report.Warnings, " "), "fallback-filter") {
								t.Errorf("implicit fallback status=%d warning=%q inspect=%d status=%s diagnostics=%v",
									rr.Code, rr.Header().Get("Warning"), diag.Code, report.DNSStatus, report.Warnings)
							}
						}
						continue
					}
					if rr.Code != http.StatusOK || rr.Header().Get("Warning") != "" || !strings.Contains(rr.Body.String(), "resolver.example") || strings.Contains(rr.Body.String(), "empty.example") {
						t.Errorf("%s strict=%s: status=%d warning=%q or incorrect resolver output", target, strict, rr.Code, rr.Header().Get("Warning"))
					}
					diag := do(s, "GET", "api.example.com", path+"&inspect=1", "", nil)
					var report inspect.Report
					if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil || len(report.Warnings) != 0 ||
						(report.DNSStatus != "preserved" && report.DNSStatus != "translated") {
						t.Errorf("%s strict=%s: inspect=%d status=%s warnings=%v", target, strict, diag.Code, report.DNSStatus, report.Warnings)
					}
				}
			}
		})
	}
}

func TestSingBoxMihomoResolverOptionsHTTP(t *testing.T) {
	for _, tc := range []struct {
		options string
		lossy   bool
	}{
		{"ecs=192.0.2.0/24", false},
		{"ecs=private-value", true},
		{"h3=true", false},
		{"skip-cert-verify=true", true},
	} {
		t.Run(tc.options, func(t *testing.T) {
			s := newTestServer(t)
			f := dnsFixture(`proxies:
  - {name: n, type: trojan, server: n.example, port: 443, password: test}
dns:
  nameserver: ["https://resolver.example/dns-query#` + tc.options + `"]
`)
			s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
			const path = "/sub?target=singbox&url=https%3A%2F%2Fsource.example%2Fs&preserve=1"
			rr := do(s, "GET", "api.example.com", path, "", nil)
			strict := do(s, "GET", "api.example.com", path+"&strict=1", "", nil)
			wantWarning := ""
			wantStrict := http.StatusOK
			if tc.lossy {
				wantWarning = `299 subweb "dns_group_approximated"`
				wantStrict = http.StatusUnprocessableEntity
			}
			if rr.Code != http.StatusOK || rr.Header().Get("Warning") != wantWarning || strict.Code != wantStrict || strings.Contains(strict.Body.String(), "private-value") {
				t.Errorf("conversion=%d warning=%q strict=%d", rr.Code, rr.Header().Get("Warning"), strict.Code)
			}
		})
	}
}

type unexpectedProviderFetch struct{ t *testing.T }

func (f unexpectedProviderFetch) Fetch(context.Context, string, string) (netguard.FetchResult, error) {
	f.t.Error("provider mode fetched a subscription")
	return netguard.FetchResult{}, errors.New("unexpected fetch")
}

func TestManagedProviderValidatesBeforeSaving(t *testing.T) {
	s := newTestServer(t)
	rules := dnsFixture("ruleset=Proxy,[]MATCH\n")
	s.eng = engine.New(unexpectedProviderFetch{t}, ruleset.New(rules, 8, 1<<20, time.Minute))
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
	const query = "target=clash&mode=provider&url=https://sub.example.test/test"
	const bad = query + "&config=https://rules.example.test/test.ini"
	post := func(path, body string) *httptest.ResponseRecorder {
		return do(s, "POST", "app.example.com", "/managed-api/links"+path, body, headers)
	}
	if rr := post("", fmt.Sprintf(`{"query":%q}`, bad)); rr.Code != 400 || !strings.Contains(rr.Body.String(), "config_invalid") {
		t.Errorf("invalid create: %d", rr.Code)
	}
	// Provider clients apply their own filters.
	create := post("", fmt.Sprintf(`{"query":%q}`, query+"&include=%5B"))
	var link struct{ OwnerToken, URL string }
	if create.Code != 201 || json.Unmarshal(create.Body.Bytes(), &link) != nil {
		t.Fatalf("valid create: %d", create.Code)
	}
	check := func(raw string, status int) {
		t.Helper()
		if rr := do(s, "GET", "api.example.com", raw, "", nil); rr.Code != status {
			t.Errorf("fetch: got %d want %d", rr.Code, status)
		}
	}
	check(link.URL, 200)
	rotate := post("/rotate", fmt.Sprintf(`{"ownerToken":%q,"query":%q}`, link.OwnerToken, bad))
	if rotate.Code != 400 || !strings.Contains(rotate.Body.String(), "config_invalid") {
		t.Errorf("invalid rotation: %d", rotate.Code)
	}
	check(link.URL, 200)
	for _, next := range []string{query, ""} {
		rr := post("/rotate", fmt.Sprintf(`{"ownerToken":%q,"query":%q}`, link.OwnerToken, next))
		var rotated struct{ URL string }
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &rotated) != nil {
			t.Fatalf("valid rotation: %d", rr.Code)
		}
		check(link.URL, 404)
		check(rotated.URL, 200)
		link.URL = rotated.URL
	}
}

func TestManagedChecksRenderedDNSBeforeSaving(t *testing.T) {
	s := newTestServer(t)
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
	const query = "target=singbox&preserve=1&url=https%3A%2F%2Fsource.example%2Fsub"
	owner, rec, err := s.db.CreateManaged(query, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dns    string
		status int
	}{
		{`nameserver: ["https://dns.example/dns-query?profile=one"]`, 201},
		{`nameserver: [223.5.5.5]
  proxy-server-nameserver: ["https://dns.example/dns-query#RULES"]`, 400},
		{`nameserver-policy: {"geosite:cn": [192.0.2.1]}`, 201},
		{`nameserver-policy: {"rule-set:unknown": [192.0.2.2]}`, 201},
	} {
		f := dnsFixture("proxies:\n  - {name: fixture, type: trojan, server: node.example, port: 443, password: fixture}\ndns:\n  enable: true\n  " + tc.dns + "\n")
		s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
		response := do(s, "POST", "app.example.com", "/managed-api/links", fmt.Sprintf(`{"query":%q}`, query), headers)
		if response.Code != tc.status {
			t.Errorf("create: got %d want %d", response.Code, tc.status)
		}
		if tc.status == 400 {
			rr := do(s, "POST", "app.example.com", "/managed-api/links/rotate", fmt.Sprintf(`{"query":%q,"ownerToken":%q}`, query, owner), headers)
			if rr.Code != 400 || !strings.Contains(rr.Body.String(), "dns_incompatible") {
				t.Errorf("rotate: %d", rr.Code)
			}
			if _, err := s.db.GetManagedByAccess(rec.AccessToken); err != nil {
				t.Error(err)
			}
		} else if rr := do(s, "GET", "api.example.com", "/managed/"+rec.AccessToken, "", nil); rr.Code != 200 {
			t.Errorf("refresh: %d", rr.Code)
		}
	}
}

func TestLegacyStrictManagedRefresh(t *testing.T) {
	s := newTestServer(t)
	f := dnsFixture(`proxies:
  - {name: fixture, type: trojan, server: node.example, port: 443, password: fixture}
dns:
  enable: true
  nameserver: [192.0.2.53]
  nameserver-policy: {"+.example.org": [192.0.2.54]}
`)
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	const query = "target=surge&ver=6&strict=1&preserve=1&url=https%3A%2F%2Fsource.example%2Fsub"
	_, rec, err := s.db.CreateManaged(query, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "HEAD", "GET"} {
		rr := do(s, method, "api.example.com", "/managed/"+rec.AccessToken, "", nil)
		if rr.Code != 200 || rr.Header().Get("X-Subweb-Strict-Downgraded") != "1" || rr.Header().Get("X-Subweb-Snapshot") != "" {
			t.Fatalf("%s refresh %d", method, rr.Code)
		}
	}
	if rr := do(s, "GET", "api.example.com", "/sub?"+query, "", nil); rr.Code != 422 || rr.Header().Get("X-Subweb-Strict-Downgraded") != "" {
		t.Errorf("direct strict status %d", rr.Code)
	}
	current, err := s.db.GetManagedByAccess(rec.AccessToken)
	if err != nil || current.Query != query {
		t.Fatal("stored options changed")
	}
	_, ordinary, err := s.db.CreateManaged(strings.Replace(query, "strict=1", "strict=0", 1), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "HEAD"} {
		rr := do(s, method, "api.example.com", "/managed/"+ordinary.AccessToken, "", nil)
		if rr.Code != 200 || rr.Header().Get("X-Subweb-Strict-Downgraded") != "" {
			t.Fatalf("ordinary %s refresh %d with unexpected downgrade header", method, rr.Code)
		}
	}
}

func TestLegacyStrictManagedRefreshFailureAndFallback(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ManagedSnapshotsEnabled = true
	f := &snapshotFetch{}
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	_, rec, err := s.db.CreateManaged("target=clash&strict=true&url=https%3A%2F%2Fa.example.com%2Fs", true)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "/managed/" + rec.AccessToken
	for _, tc := range []struct {
		name       string
		fail       bool
		status     int
		downgraded string
		snapshot   string
	}{
		{"failure without snapshot", true, http.StatusInternalServerError, "", ""},
		{"live", false, http.StatusOK, "1", ""},
		{"snapshot fallback", true, http.StatusOK, "1", "stale"},
	} {
		f.fail.Store(tc.fail)
		for _, method := range []string{"GET", "HEAD"} {
			rr := do(s, method, "api.example.com", endpoint, "", nil)
			headers := rr.Result().Header
			downgraded := headers.Get("X-Subweb-Strict-Downgraded")
			snapshot := headers.Get("X-Subweb-Snapshot")
			if rr.Code != tc.status || downgraded != tc.downgraded || snapshot != tc.snapshot {
				t.Errorf("%s %s: status=%d downgraded=%q snapshot=%q", tc.name, method, rr.Code, downgraded, snapshot)
			}
		}
	}
}

// A dependency on the proxy may leave the selector itself intact but prevent
// safe use of the source resolver for direct connections and rule downloads.
func checkDependentDNS40(t *testing.T, s *Server, path string) {
	t.Helper()
	rr := do(s, "GET", "api.example.com", path, "", nil)
	var config struct {
		Route struct {
			Resolver struct{ Server string } `json:"default_domain_resolver"`
		}
	}
	if rr.Code != 200 || rr.Header().Get("Warning") != `299 subweb "dns_pool_approximated"` ||
		json.Unmarshal(rr.Body.Bytes(), &config) != nil || config.Route.Resolver.Server != "dns-bootstrap" {
		t.Errorf("dependent DNS status=%d warning=%q resolver=%q", rr.Code, rr.Header().Get("Warning"), config.Route.Resolver.Server)
	}
	diag := do(s, "GET", "api.example.com", path+"&inspect=1", "", nil)
	var report inspect.Report
	if diag.Code != 200 || json.Unmarshal(diag.Body.Bytes(), &report) != nil || report.DNSStatus != "dns_pool_approximated" || !strings.Contains(strings.Join(report.Warnings, " "), "引导解析器") {
		t.Errorf("inspect status=%d warnings=%v", diag.Code, report.Warnings)
	}
	for _, suffix := range []string{"&strict=1", "&inspect=1&strict=1"} {
		strict := do(s, "GET", "api.example.com", path+suffix, "", nil)
		if strict.Code != 422 || !strings.Contains(strict.Body.String(), "dns_incompatible") {
			t.Errorf("dependent DNS strict status=%d", strict.Code)
		}
	}
}

func TestSingBoxDNSSelectorWarning(t *testing.T) {
	for _, tc := range []struct {
		kind, tag, extra, query string
		lossy                   bool
	}{
		{"selector", "proxy", "", "", false},
		{"urltest", "proxy", "", "", false},
		{"selector", "proxy", "", "&exclude=n2", true},
		{"selector", "🚀 节点选择", "", "", true},
		{"selector", "proxy", `,"default":"n2"`, "", false},
	} {
		s := newTestServer(t)
		f := dnsFixture(fmt.Sprintf(`{"outbounds":[
			{"type":%q,"tag":%q,"outbounds":["n1","n2","n3"]%s},
			{"type":"trojan","tag":"n1","server":"one.example","server_port":443,"password":"x"},
			{"type":"trojan","tag":"n2","server":"two.example","server_port":443,"password":"x"},
			{"type":"trojan","tag":"n3","server":"three.example","server_port":443,"password":"x"}
		],"dns":{"servers":[{"type":"https","tag":"remote","server":"dns.example","detour":%q}],"final":"remote"}}`, tc.kind, tc.tag, tc.extra, tc.tag))
		s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
		for _, target := range []string{"clash", "stash", "singbox"} {
			path := "/sub?url=https%3A%2F%2Fsource.example%2Fs&preserve=1&target=" + target + tc.query
			if target == "singbox" && !tc.lossy {
				checkDependentDNS40(t, s, path)
				continue
			}
			rr := do(s, "GET", "api.example.com", path, "", nil)
			if rr.Code != 200 || (rr.Header().Get("Warning") != "") != tc.lossy {
				t.Errorf("%+v %s: status=%d warning=%q", tc, target, rr.Code, rr.Header().Get("Warning"))
			}
			if !tc.lossy {
				var cfg struct {
					Groups []struct {
						Name, Type, URL     string
						Proxies             []string
						Default             string `yaml:"default-selected"`
						Interval, Tolerance int
					} `yaml:"proxy-groups"`
				}
				if err := yaml.Unmarshal(rr.Body.Bytes(), &cfg); err != nil {
					t.Fatal(err)
				}
				found := false
				for _, g := range cfg.Groups {
					if g.Name != tc.tag {
						continue
					}
					found = slices.Equal(g.Proxies, []string{"n1", "n2", "n3"})
					if tc.kind == "urltest" {
						found = found && g.Type == "url-test" && g.URL == "https://www.gstatic.com/generate_204" && g.Interval == 180 && g.Tolerance == 50
					} else {
						found = found && g.Type == "select" && (tc.extra == "" && g.Default == "" || tc.extra != "" && g.Default == "n2")
					}
				}
				if !found {
					t.Errorf("%+v %s: missing members, type or selector options", tc, target)
				}
			}
			strict := do(s, "GET", "api.example.com", path+"&strict=1", "", nil)
			want := http.StatusOK
			if tc.lossy {
				want = http.StatusUnprocessableEntity
			}
			if strict.Code != want {
				t.Errorf("%+v %s: strict=%d want %d", tc, target, strict.Code, want)
			}
		}
	}
}

// The independent primary keeps the fragment test focused on group fidelity.
func withDirectMain40(s *Server, f dnsFixture) {
	src := dnsFixture(strings.Replace(string(f), "\n  nameserver: [", "\n  nameserver: [192.0.2.53, ", 1))
	s.eng = engine.New(src, ruleset.New(src, 8, 1<<20, time.Minute))
}

func TestLiteralMihomoDNSFragmentWarning(t *testing.T) {
	for _, tc := range []struct{ name, fragment string }{
		{"HK & TW", "HK & TW"},
		{"line=one", "line=one"},
		{"HK & TW", "HK & TW&h3=true"},
		{"line=one", "h3=true&line=one"},
	} {
		s := newTestServer(t)
		f := dnsFixture(fmt.Sprintf(`proxies:
  - {name: %q, type: trojan, server: n.example, port: 443, password: test}
dns:
  nameserver: ["https://resolver.example/dns-query#%s"]
`, tc.name, tc.fragment))
		s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
		for _, target := range []string{"clash", "stash", "clashr", "singbox"} {
			targetFixture := f
			if target == "singbox" {
				targetFixture = dnsFixture(strings.Replace(string(f), "\ndns:\n", "\ndns:\n  proxy-server-nameserver: [223.5.5.5]\n", 1))
			}
			s.eng = engine.New(targetFixture, ruleset.New(targetFixture, 8, 1<<20, time.Minute))
			path := "/sub?url=https%3A%2F%2Fsource.example%2Fs&preserve=1&target=" + target
			lossy := target != "singbox"
			if !lossy {
				checkDependentDNS40(t, s, path)
				withDirectMain40(s, targetFixture)
			}
			rr := do(s, "GET", "api.example.com", path, "", nil)
			if rr.Code != 200 || (rr.Header().Get("Warning") == `299 subweb "dns_group_approximated"`) != lossy {
				t.Errorf("%q %s: status=%d warning=%q", tc.fragment, target, rr.Code, rr.Header().Get("Warning"))
			}
			strict := do(s, "GET", "api.example.com", path+"&strict=1", "", nil)
			if lossy && (strict.Code != 422 || !strings.Contains(strict.Body.String(), "dns_incompatible")) || !lossy && strict.Code != 200 {
				t.Errorf("%q %s: strict status=%d", tc.fragment, target, strict.Code)
			}
		}
	}
}

func TestClashRDNSFragmentWarning(t *testing.T) {
	for _, tag := range []string{"DIRECT", "direct", "Direct", "RULES", "n", "h3=true", "DIRECT&ecs=192.0.2.0/24"} {
		t.Run(tag, func(t *testing.T) {
			s := newTestServer(t)
			f := dnsFixture(`proxies:
  - {name: n, type: trojan, server: n.example, port: 443, password: test}
dns:
  nameserver: ["https://resolver.example/dns-query#` + tag + `"]
`)
			s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
			const path = "/sub?url=https%3A%2F%2Fsource.example%2Fs&preserve=1&target=clashr"
			rr := do(s, "GET", "api.example.com", path, "", nil)
			strict := do(s, "GET", "api.example.com", path+"&strict=true", "", nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("conversion status=%d", rr.Code)
			}
			if strings.EqualFold(tag, "DIRECT") {
				if rr.Header().Get("Warning") != "" || strict.Code != http.StatusOK || strict.Header().Get("Warning") != "" {
					t.Errorf("direct warning=%q strict=%d", rr.Header().Get("Warning"), strict.Code)
				}
			} else if rr.Header().Get("Warning") != `299 subweb "dns_group_approximated"` || strict.Code != http.StatusUnprocessableEntity || !strings.Contains(strict.Body.String(), "dns_incompatible") {
				t.Errorf("missing downgrade, warning=%q strict=%d", rr.Header().Get("Warning"), strict.Code)
			}
		})
	}
}

func TestMihomoDNSFragmentCompatibility(t *testing.T) {
	for _, tag := range []string{"PROXY", "DIRECT", "RULES", "Proxy", "proxy", "MYGRP", "nonexistent"} {
		t.Run(tag, func(t *testing.T) {
			s := newTestServer(t)
			f := dnsFixture(`proxies:
  - {name: n, udp: true, type: trojan, server: n.example, port: 443, password: test}
dns:
  nameserver: ["https://resolver.example/dns-query#` + tag + `"]
`)
			s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
			for _, target := range []string{"clash", "singbox", "mixed"} {
				targetFixture := f
				if target == "singbox" {
					targetFixture = dnsFixture(strings.Replace(string(f), "\ndns:\n", "\ndns:\n  proxy-server-nameserver: [223.5.5.5]\n", 1))
				}
				s.eng = engine.New(targetFixture, ruleset.New(targetFixture, 8, 1<<20, time.Minute))
				path := "/sub?url=https%3A%2F%2Fsource.example%2Fs&preserve=1&target=" + target
				dependent := target == "singbox" && (tag == "RULES" || tag == "PROXY")
				if dependent {
					checkDependentDNS40(t, s, path)
					withDirectMain40(s, targetFixture)
				}
				rr := do(s, "GET", "api.example.com", path, "", nil)
				if rr.Code != 200 || dependent && rr.Header().Get("Warning") != "" {
					t.Errorf("%s: status=%d warning=%q", target, rr.Code, rr.Header().Get("Warning"))
				}
				fallback := target == "singbox" && tag != "DIRECT" && tag != "RULES" && tag != "PROXY"
				if fallback && !strings.Contains(rr.Header().Get("Warning"), "dns_group_approximated") {
					t.Errorf("missing warning for %s", target)
				}
				strict := do(s, "GET", "api.example.com", path+"&strict=1", "", nil)
				if fallback {
					if strict.Code != 422 || !strings.Contains(strict.Body.String(), "#"+tag) {
						t.Errorf("strict %s: %d, missing fragment", target, strict.Code)
					}
					diag := do(s, "GET", "api.example.com", path+"&inspect=1", "", nil)
					if !strings.Contains(diag.Body.String(), "dns_group_approximated") {
						t.Errorf("missing diagnostic: %s", diag.Body.String())
					}
				} else if strict.Code != 200 {
					t.Errorf("strict %s: %d", target, strict.Code)
				}
			}
		})
	}
}

func TestNormalizedAPIURLAndLoopbackOrigins(t *testing.T) {
	for raw, want := range map[string]string{"HTTP://127.0.0.1:8080/": "http://127.0.0.1:8080", "Http://LOCALHOST:8080": "http://localhost:8080", "HTTPS://API.Example.com:8443": "https://api.example.com:8443"} {
		env := map[string]string{"APP_DOMAIN": "app.example.com", "API_DOMAIN": "api.example.com", "SHORT_LINKS_ENABLED": "false", "API_URL": raw}
		cfg, err := config.Load(func(k string) string { return env[k] })
		if err != nil || cfg.APIURL != want {
			t.Fatalf("%s: %q %v", raw, cfg.APIURL, err)
		}
		s := &Server{cfg: cfg}
		if s.isAllowedOrigin("http://localhost:5173") != strings.HasPrefix(want, "http://") || s.isAllowedOrigin("http://example.com") {
			t.Errorf("origin checks: %q", raw)
		}
	}
}

func TestClientIPUsesLastRealIPFromTrustedProxy(t *testing.T) {
	s := newTestServer(t, map[string]string{"TRUSTED_PROXY_CIDR": "10.0.0.1/32"})
	for last, want := range map[string]string{" 192.0.2.20 ": "192.0.2.20", "10.1.1.1": "10.1.1.1", "10.0.0.1": "10.0.0.1", "::ffff:10.0.0.1": "10.0.0.1", "invalid": "10.0.0.1", "": "10.0.0.1"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "10.0.0.1:4567"
		r.Header.Add("X-Real-IP", "192.0.2.10")
		r.Header.Add("X-Real-IP", last)
		if got := s.clientIP(r); got != want {
			t.Errorf("last=%q got %q want %q", last, got, want)
		}
		r.RemoteAddr = "192.0.2.30:4567"
		if got := s.clientIP(r); got != "192.0.2.30" {
			t.Errorf("untrusted peer: %s", got)
		}
	}
}

func TestIPv4MappedRateLimitSharesBudget(t *testing.T) {
	s := newTestServer(t)
	s.convLimit = ratelimit.NewLimiter(1, time.Minute, 4)
	for _, tc := range []struct {
		ip   string
		code int
	}{
		{"192.0.2.45", http.StatusBadRequest},
		{"::ffff:192.0.2.45", http.StatusTooManyRequests},
		{"::ffff:c000:22d", http.StatusTooManyRequests},
		{"192.0.2.46", http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodGet, "https://api.example.com/sub?target=nope", nil)
		req.RemoteAddr = net.JoinHostPort(tc.ip, "1234")
		resp := httptest.NewRecorder()
		s.ServeHTTP(resp, req)
		if resp.Code != tc.code {
			t.Errorf("%s: got %d want %d", tc.ip, resp.Code, tc.code)
		}
	}
}

func TestReadinessChecksImmediateProxyWithoutDisclosingAddresses(t *testing.T) {
	s := newTestServer(t, map[string]string{"TRUSTED_PROXY_CIDR": "192.0.2.1/32"})
	for _, tc := range []struct {
		peer, xff, want string
		check           bool
	}{
		{"192.0.2.1:43123", "198.51.100.7", "1", true},
		{"[::ffff:192.0.2.1]:43123", "198.51.100.7", "1", true},
		{"192.0.2.2:43123", "192.0.2.1", "0", true},
		{"192.0.2.1:43123", "", "", false},
	} {
		r := httptest.NewRequest(http.MethodGet, "https://app.example.com/readyz", nil)
		r.RemoteAddr = tc.peer
		if tc.check {
			r.Header.Set("X-Subweb-Proxy-Check", "1")
		}
		if tc.xff != "" {
			r.Header.Set("X-Forwarded-For", tc.xff)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != "ready\n" || w.Header().Get("X-Subweb-Proxy-Trusted") != tc.want {
			t.Errorf("proxy check got %q want %q", w.Header().Get("X-Subweb-Proxy-Trusted"), tc.want)
		}
		if strings.Contains(fmt.Sprint(w.Header()), "192.0.2.") || strings.Contains(fmt.Sprint(w.Header()), "198.51.100.") {
			t.Error("probe exposed an address")
		}
	}
}

func TestBlankNodeFiltersAreUnset(t *testing.T) {
	s := newTestServer(t)
	q := url.Values{"target": {"clash"}, "url": {"trojan://fixture@ok.example:443#node"}}
	request := func() *httptest.ResponseRecorder {
		return do(s, http.MethodGet, "api.example.com", "/sub?"+q.Encode(), "", nil)
	}
	unfiltered := request()
	if unfiltered.Code != 200 {
		t.Fatalf("baseline %d", unfiltered.Code)
	}
	for _, sp := range []string{" ", " \t \n", "\u3000\u00a0", "\ufeff"} {
		q.Set("include", sp)
		q.Set("exclude", sp)
		opts, err := ParseOptions(q)
		if err != nil || opts.Include != "" || opts.Exclude != "" {
			t.Errorf("retained blank filters %q: %v", sp, err)
		}
		rr := request()
		if rr.Code != unfiltered.Code || rr.Body.String() != unfiltered.Body.String() {
			t.Errorf("blank %q changed response: %d", sp, rr.Code)
		}
	}
	q.Set("include", " HK ")
	q.Set("exclude", " JP")
	opts, err := ParseOptions(q)
	if err != nil || opts.Include != " HK " || opts.Exclude != " JP" {
		t.Errorf("lost significant spaces: %v", err)
	}
}
