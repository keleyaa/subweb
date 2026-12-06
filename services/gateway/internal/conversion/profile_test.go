package conversion

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/services/gateway/internal/policy"
)

func TestProfileReportUsesSourceEvidence(t *testing.T) {
	source, err := os.ReadFile("../../../../tests/fixtures/subscription-preservation.yaml")
	if err != nil {
		t.Fatal(err)
	}
	in := parseProfile(source)
	out := parseProfile([]byte(`proxies:
  - name: fixture-ech
    type: vless
    server: 192.0.2.20
    port: 443
    ech-opts:
      enable: true
      query-server-name: ech-fixture.example.test
`))
	if in.kind != "mihomo" || out.kind != "nodes" {
		t.Fatalf("kinds: %q, %q", in.kind, out.kind)
	}
	if r := compareProfiles(in, out); r.DNS != "dropped" || r.ECH != "kept" || r.Rules != "dropped" || r.MissingNodes == nil || *r.MissingNodes != 1 {
		t.Fatalf("unexpected comparison: %+v", r)
	}
	provider := parseProfile([]byte("proxy-providers: {remote: {type: http}}\nrules: ['MATCH,DIRECT']\n"))
	if r := compareProfiles(in, provider); provider.kind != "provider" || r.ECH != "unknown" || r.MissingNodes != nil {
		t.Fatalf("provider result was interpreted as expanded: %+v", r)
	}
	if r := compareProfiles(profile{}, out); r.ECH != "unknown" || r.DNS != "unknown" {
		t.Fatalf("unknown source: %+v", r)
	}
}

func TestProfileRejectsAmbiguousDocuments(t *testing.T) {
	for _, body := range []string{
		"dns: &a {enable: true}\nproxies: *a\n",
		"proxies: []\nproxies: []\n",
		"proxies: []\n---\nproxies: []\n",
		"<html>upstream login required</html>",
	} {
		if p := parseProfile([]byte(body)); p.kind != "" {
			t.Fatalf("accepted ambiguous profile of kind %s", p.kind)
		}
	}
}

func TestMihomoOverlayKeepsDNSAndOnlyRemovesIdenticalNodes(t *testing.T) {
	in := parseProfile([]byte(`dns: {enable: true}
proxies:
  - {name: same, type: ss, server: a.example.test, port: 443, password: a}
  - {password: a, port: 443, server: a.example.test, type: ss, name: same}
  - {name: same, type: ss, server: a.example.test, port: 443, password: b}
rules: ['MATCH,DIRECT']
`))
	out, change, err := applyMihomoOverlay(in, "site.example.test", true)
	if err != nil {
		t.Fatal(err)
	}
	if change.Duplicates != 1 || change.RulesAdded != 1 || len(out.nodes) != 2 || compareProfiles(in, out).DNS != "kept" {
		t.Fatalf("unexpected changes: %+v", change)
	}
	if _, _, err := applyMihomoOverlay(in, "site.example.test,REJECT", true); err == nil {
		t.Fatal("accepted an injected rule")
	}
}

func TestSubscriptionExpiryIsSingleSourceAndBounded(t *testing.T) {
	for _, value := range [][]string{{}, {"expire=0"}, {"expire=1800000000000"}, {"expire=1800000000; expire=1800000001"}, {"expire=1800000000", "expire=1800000000"}} {
		if s := parseSubscriptionMetadata(value).expiry; s != 0 {
			t.Fatalf("unexpected expiry %d", s)
		}
	}
	if s := parseSubscriptionMetadata([]string{"upload=1; total=2; expire=1800000000"}).expiry; s != 1800000000 {
		t.Fatalf("expiry %d", s)
	}
}

func TestSubscriptionTrafficRequiresCompleteVisibleCounters(t *testing.T) {
	if meta := parseSubscriptionMetadata([]string{"upload=3; download=5; total=10"}); meta.traffic == nil || meta.traffic.Used != 8 || meta.traffic.Total != 10 {
		t.Fatal("complete traffic counters not reported")
	}
	for _, raw := range []string{"total=0; upload=0; download=0", "total=10; upload=3", "total=10; upload=-1; download=2"} {
		if meta := parseSubscriptionMetadata([]string{raw}); meta.traffic != nil {
			t.Fatal("reported unknown traffic counters")
		}
	}
}

func TestInspectionReturnsSourceStatusesWithoutSendingABlockedSourceUpstream(t *testing.T) {
	service := newTestService(t, "http://subconverter.invalid", urlPolicyFunc(func(_ context.Context, value string) (policy.DialTarget, error) {
		return policy.ValidateRemoteURL(context.Background(), value, nil, policy.Options{})
	}))
	service.Transport = roundTripperFunc(func(_ *http.Request) (*http.Response, error) {
		t.Fatal("blocked source reached converter")
		return nil, nil
	})
	params := url.Values{"target": {"clash"}, "inspect": {"1"}, "url": {"ss://synthetic@192.0.2.10:8388#test|https://127.0.0.1/private-fixture-token"}}
	request := httptest.NewRequest(http.MethodGet, "/sub?"+params.Encode(), nil)
	w := httptest.NewRecorder()
	service.ServeHTTP(w, request)
	var report inspectionReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil || len(report.Sources) != 2 {
		t.Fatalf("invalid inspection reply: HTTP %d", w.Code)
	}
	if report.Sources[0].Status != "parsed" || report.Sources[1].Status != "blocked" || report.OutputStatus != "unavailable" || strings.Contains(w.Body.String(), "private-fixture-token") {
		t.Fatalf("unexpected source statuses or private fixture leaked")
	}
}

func TestClashRuleAliasesAndEmptyProviders(t *testing.T) {
	modern := "proxies: [{type: ss, server: node.example.test, port: 443}]\nrules: ['MATCH,DIRECT']\n"
	legacy := strings.NewReplacer("proxies:", "Proxy:", "rules:", "Rule:").Replace(modern)
	reference := parseProfile([]byte(modern))
	for _, text := range []string{legacy, modern + "proxy-providers: {}\n", strings.Replace(modern, "rules:", "Rule:", 1)} {
		p := parseProfile([]byte(text))
		r := compareProfiles(reference, p)
		if p.deferred || p.nodeCount == nil || *p.nodeCount != 1 || r.Rules != "kept" || r.MissingNodes == nil || *r.MissingNodes != 0 {
			t.Fatalf("unambiguous rule or node evidence lost: %+v", r)
		}
		if _, _, err := applyMihomoOverlay(p, "safe.example.test", true); err == nil {
			t.Fatal("inspection compatibility must not broaden the overlay contract")
		}
	}
	for _, text := range []string{modern + legacy, modern + "Rule: ['MATCH,REJECT']", modern + "Proxy Group: []\nproxy-groups: []", modern + "proxy-providers: []"} {
		if p := parseProfile([]byte(text)); p.kind != "" || compareProfiles(reference, p).Rules != "unknown" {
			t.Fatal("ambiguous or malformed profile must not be classified as preserved")
		}
	}
	if IsRecognizedProfile([]byte("proxy-providers: {}")) {
		t.Fatal("empty provider map has no deferred or inline node evidence")
	}
}
