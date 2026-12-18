package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine"
	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ruleset"
	"github.com/keleyaa/subweb/internal/netguard"
)

type dnsSources map[string]dnsFixture

func (sources dnsSources) Fetch(ctx context.Context, address, ua string) (netguard.FetchResult, error) {
	return sources[address].Fetch(ctx, address, ua)
}

func TestMergedDirectPoolWarningHeaders(t *testing.T) {
	const direct = "https://one.example/sub"
	const full = "https://two.example/sub"
	sources := dnsSources{
		direct: "proxies:\n  - {name: n, udp: true, type: trojan, server: n.example, port: 443, password: test}\ndns:\n  direct-nameserver: [192.0.2.60]\n",
		full:   "dns:\n  nameserver: [https://192.0.2.54/dns-query]\n",
	}
	for _, target := range []string{"clash", "stash", "clashr", "singbox", "surge6", "loon", "quanx", "surge4", "surfboard"} {
		t.Run(target, func(t *testing.T) {
			s := newTestServer(t)
			s.eng = engine.New(sources, nil)
			// Source selection alone is diagnostic. Replacing the selected
			// resolver with a target default is a separate pool loss.
			wantStatus, wantStrict := "translated", http.StatusOK
			var wantHeaders []string
			if target == "surge4" || target == "surfboard" {
				wantStatus, wantStrict = "dns_resolver_replaced", http.StatusUnprocessableEntity
				wantHeaders = []string{poolWarning}
			}
			for _, urls := range []string{direct + "|" + full, full + "|" + direct} {
				path := "/sub?target=" + target + "&url=" + url.QueryEscape(urls)
				for _, method := range []string{http.MethodGet, http.MethodHead} {
					out := do(s, method, "api.example.com", path, "", nil)
					if got := out.Header().Values("Warning"); out.Code != http.StatusOK || !slices.Equal(got, wantHeaders) {
						t.Errorf("%s %s: status=%d warnings=%q want %q", method, urls, out.Code, got, wantHeaders)
					}
				}
				diag := do(s, http.MethodGet, "api.example.com", path+"&inspect=1", "", nil)
				var report inspect.Report
				replacements := 0
				if strings.HasPrefix(urls, direct+"|") {
					replacements = 1
				}
				if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil ||
					report.DNSStatus != wantStatus || strings.Count(strings.Join(report.Warnings, " "), "direct-nameserver") != replacements {
					t.Errorf("%s: inspection=%d status=%q warnings=%v", urls, diag.Code, report.DNSStatus, report.Warnings)
				}
				for _, params := range []string{"&strict=1", "&strict=1&inspect=1"} {
					if out := do(s, http.MethodGet, "api.example.com", path+params, "", nil); out.Code != wantStrict {
						t.Errorf("%s %s: strict status=%d want %d", urls, params, out.Code, wantStrict)
					}
				}
			}
		})
	}
}

func TestNativeDirectDNSPool(t *testing.T) {
	const primary = "  enable: true\n  nameserver: [https://dns.example/dns-query]\n"
	const direct = "  direct-nameserver: [https://private.example/dns-query]\n"
	for _, target := range []string{"clash", "stash", "clashr", "singbox", "surge6", "loon", "quanx"} {
		t.Run(target, func(t *testing.T) {
			native := target == "clash" || target == "stash"
			for _, tc := range []struct{ name, dns, warning string }{
				{"primary", primary + direct, "已省略 1 个直连专用解析器"},
				{"duplicate", primary + "  direct-nameserver: [https://private.example/dns-query, https://private.example/dns-query]\n", "已省略 1 个直连专用解析器"},
				{"multiple", primary + "  direct-nameserver: [https://private.example/dns-query, 192.0.2.53]\n", "已省略 2 个直连专用解析器"},
				{"absent", primary, ""},
				{"empty", primary + "  direct-nameserver: []\n", ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					get := textDNSRequest(t, target, tc.dns)
					out := get("")
					wantPrivate := native && tc.warning != ""
					if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), "dns.example") ||
						strings.Contains(out.Body.String(), "private.example") != wantPrivate {
						t.Errorf("status=%d, want native direct server=%t", out.Code, wantPrivate)
					}
					diag := get("&inspect=1")
					var report inspect.Report
					if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil {
						t.Fatalf("inspection failed: status=%d", diag.Code)
					}
					if native || tc.warning == "" {
						wantStatus := "translated"
						if native {
							wantStatus = "preserved"
						}
						if report.DNSStatus != wantStatus || len(report.Warnings) != 0 || out.Header().Get("Warning") != "" ||
							get("&strict=1").Code != http.StatusOK || get("&strict=1&inspect=1").Code != http.StatusOK {
							t.Errorf("unexpected change, diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
						}
						return
					}
					if got := out.Header().Values("Warning"); !slices.Equal(got, []string{poolWarning}) {
						t.Errorf("Warning=%q, want %q", got, poolWarning)
					}
					if report.DNSStatus != "dns_pool_approximated" || len(report.Warnings) != 1 ||
						!strings.Contains(report.Warnings[0], tc.warning) || strings.Contains(diag.Body.String(), "private.example") {
						t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
					}
					checkStrictDNSLoss(t, get)
				})
			}
			if native {
				return
			}
			t.Run("direct only", func(t *testing.T) {
				get := textDNSRequest(t, target, direct+"  enhanced-mode: redir-host\n")
				out := get("")
				withoutDNS := textDNSRequest(t, target, "")("")
				if out.Code != http.StatusOK || withoutDNS.Code != http.StatusOK || out.Body.String() != withoutDNS.Body.String() {
					t.Errorf("standalone direct resolver changed the default configuration, status=%d", out.Code)
				}
				if got := out.Header().Values("Warning"); !slices.Equal(got, []string{poolWarning}) {
					t.Errorf("Warning=%q, want %q", got, poolWarning)
				}
				diag := get("&inspect=1")
				var report inspect.Report
				if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil ||
					report.DNSStatus != "dns_pool_approximated" || len(report.Warnings) != 1 ||
					!strings.Contains(report.Warnings[0], "已省略 1 个直连专用解析器") {
					t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
				}
				checkStrictDNSLoss(t, get)
			})
		})
	}
}

const (
	groupWarning = `299 subweb "dns_group_approximated"`
	poolWarning  = `299 subweb "dns_pool_approximated"`
)

func TestDirectDNSCountWithLegacyResolverReplacement(t *testing.T) {
	for _, target := range []string{"surge4", "surfboard"} {
		for _, primary := range []string{"", "  nameserver: [https://dns.example/dns-query]\n"} {
			status, count := "dns_pool_approximated", 1
			if primary != "" {
				status, count = "dns_resolver_replaced", 2
			}
			for _, list := range []string{"192.0.2.60", "192.0.2.60, 192.0.2.60"} {
				t.Run(target+"/"+status+"/"+list, func(t *testing.T) {
					get := textDNSRequest(t, target, primary+"  direct-nameserver: ["+list+"]\n")
					out, diag := get(""), get("&inspect=1")
					if out.Code != http.StatusOK || !slices.Equal(out.Header().Values("Warning"), []string{poolWarning}) {
						t.Errorf("conversion status=%d warnings=%q", out.Code, out.Header().Values("Warning"))
					}
					var report inspect.Report
					if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil ||
						report.DNSStatus != status || len(report.Warnings) != count ||
						!strings.Contains(strings.Join(report.Warnings, " "), "已省略 1 个直连专用解析器") {
						t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
					}
					checkStrictDNSLoss(t, get)
				})
			}
		}
	}
}

func TestDNSPoolWarningHeaders(t *testing.T) {
	const primary = "  nameserver: [https://dns.example/dns-query]\n"
	const partial = "  nameserver: [https://dns.example/dns-query, 'bad server']\n"
	const direct = "  direct-nameserver: [192.0.2.53]\n"
	const ecs = "  nameserver: ['https://dns.example/dns-query#ecs=192.0.2.0/24']\n"
	for _, tc := range []struct {
		name, target, dns, params, status string
		warnings                          []string
	}{
		{"clash invalid", "clash", partial, "", "dns_pool_approximated", []string{poolWarning}},
		{"surge invalid", "surge6", partial, "", "dns_pool_approximated", []string{poolWarning}},
		{"ordered", "singbox", "  nameserver: [https://a.example, https://b.example]\n", "", "dns_pool_approximated", []string{poolWarning}},
		{"DoH3", "quanx", "  nameserver: [h3://a.example]\n", "", "dns_pool_approximated", []string{poolWarning}},
		{"native direct", "clashr", direct, "", "dns_pool_approximated", []string{poolWarning}},
		{"two pool changes", "loon", partial + direct, "", "dns_pool_approximated", []string{poolWarning}},
		{"group and pool", "surge6", ecs + direct, "", "dns_group_approximated", []string{groupWarning, poolWarning}},
		{"group only", "surge6", ecs, "", "dns_group_approximated", []string{groupWarning}},
		{"no loss", "singbox", "  enable: true\n" + primary, "", "translated", nil},
		{"preserve disabled", "clash", partial, "&preserve=0", "default", nil},
		{"nodes only", "clash", partial, "&list=1", "not_applicable", nil},
		{"share target", "mixed", partial, "", "not_applicable", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			f := dnsFixture("proxies:\n  - {name: n, udp: true, type: trojan, server: n.example, port: 443, password: test}\ndns:\n" + tc.dns)
			s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
			path := "/sub?url=https%3A%2F%2Fsource.example%2Fs&target=" + tc.target + tc.params
			diag := do(s, http.MethodGet, "api.example.com", path+"&inspect=1", "", nil)
			var report inspect.Report
			if diag.Code != http.StatusOK || json.Unmarshal(diag.Body.Bytes(), &report) != nil || report.DNSStatus != tc.status ||
				(len(report.Warnings) == 0) != (len(tc.warnings) == 0) {
				t.Errorf("diagnosis=%q warnings=%v", report.DNSStatus, report.Warnings)
			}
			get := do(s, http.MethodGet, "api.example.com", path, "", nil)
			head := do(s, http.MethodHead, "api.example.com", path, "", nil)
			for method, rr := range map[string]*httptest.ResponseRecorder{"GET": get, "HEAD": head} {
				if got := rr.Header().Values("Warning"); rr.Code != http.StatusOK || !slices.Equal(got, tc.warnings) {
					t.Errorf("%s status=%d warnings=%q want %q", method, rr.Code, got, tc.warnings)
				}
			}
			if head.Body.Len() != 0 || get.Body.Len() == 0 || head.Header().Get("Content-Length") != strconv.Itoa(get.Body.Len()) {
				t.Error("HEAD must return the GET content length and an empty body")
			}
		})
	}
}

func TestDNSPoolWarningManagedSnapshot(t *testing.T) {
	s := newTestServer(t)
	s.cfg.ManagedSnapshotsEnabled = true
	f := dnsFixture("proxies:\n  - {name: n, udp: true, type: trojan, server: n.example, port: 443, password: test}\ndns:\n  nameserver: [https://a.example, https://b.example]\n")
	s.eng = engine.New(f, ruleset.New(f, 8, 1<<20, time.Minute))
	headers := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json", "Authorization": "Bearer " + strings.Repeat("cd", 32)}
	create := do(s, http.MethodPost, "app.example.com", "/managed-api/links", `{"query":"target=singbox&url=https%3A%2F%2Fsource.example%2Fsub","keepSnapshot":true}`, headers)
	var result struct{ URL string }
	if create.Code != http.StatusCreated || json.Unmarshal(create.Body.Bytes(), &result) != nil || result.URL == "" {
		t.Fatalf("managed creation failed: %d", create.Code)
	}
	token := result.URL[strings.LastIndex(result.URL, "/")+1:]
	if _, ok := s.managedFirst.take(t.Context(), token, false); !ok {
		t.Fatal("managed creation did not populate the first-fetch cache")
	}
	path := "/managed/" + token
	for _, method := range []string{http.MethodHead, http.MethodGet, http.MethodGet} {
		rr := do(s, method, "api.example.com", path, "", nil)
		if rr.Code != http.StatusOK || !slices.Equal(rr.Header().Values("Warning"), []string{poolWarning}) {
			t.Errorf("live %s status=%d warnings=%q", method, rr.Code, rr.Header().Values("Warning"))
		}
	}
	failed := &snapshotFetch{}
	failed.fail.Store(true)
	s.eng = engine.New(failed, ruleset.New(failed, 8, 1<<20, time.Minute))
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		rr := do(s, method, "api.example.com", path, "", nil)
		if rr.Code != http.StatusOK || rr.Header().Get("X-Subweb-Snapshot") != "stale" ||
			!slices.Equal(rr.Header().Values("Warning"), []string{`110 subweb "Response is stale"`}) {
			t.Errorf("stale %s status=%d warnings=%q", method, rr.Code, rr.Header().Values("Warning"))
		}
	}
}
