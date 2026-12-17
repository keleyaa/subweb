package ruleset

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/pipeline"
	"github.com/keleyaa/subweb/internal/netguard"
)

type mapFetcher map[string]string

func (m mapFetcher) Fetch(_ context.Context, rawURL, _ string) (netguard.FetchResult, error) {
	body, ok := m[rawURL]
	if !ok {
		return netguard.FetchResult{}, netguard.Error{Code: "upstream_http_error", Status: 404}
	}
	return netguard.FetchResult{Body: []byte(body)}, nil
}

func TestCompileINIRejectsOversizedCombinedRulesets(t *testing.T) {
	const configURL = "https://example.com/config"
	var config strings.Builder
	config.WriteString("[custom]\ncustom_proxy_group=Main`select`[]DIRECT\n")
	body := strings.Repeat("#", MaxRuleListBytes)
	f := mapFetcher{}
	for i := range maxRuleBodyBytes/MaxRuleListBytes + 1 {
		u := fmt.Sprintf("https://example.com/list%d", i)
		fmt.Fprintf(&config, "ruleset=Main,%s\n", u)
		f[u] = body
	}
	f[configURL] = config.String()
	_, err := New(f, 1, 1, time.Minute).Compile(t.Context(), ir.ConversionOptions{ConfigURL: configURL}, nil)
	var compileErr Error
	if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" || !strings.Contains(compileErr.Detail, "combined") {
		t.Fatalf("expected combined ruleset size limit, got %v", err)
	}
}

func TestCompileINIRejectsRuleOverflow(t *testing.T) {
	var list strings.Builder
	for i := 0; i <= maxRules; i++ {
		fmt.Fprintf(&list, "DOMAIN,node%d.example\n", i)
	}
	f := mapFetcher{
		"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy,https://example.com/list\n",
		"https://example.com/list":   list.String(),
	}
	c := New(f, 4, 4<<20, time.Minute)
	_, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
	var compileErr Error
	if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
		t.Fatalf("expected rule limit error, got %v", err)
	}
}

func TestCompileINILimitsExpandedProxyGroups(t *testing.T) {
	const configURL = "https://example.com/config"
	makeConfig := func(count int) string {
		var config strings.Builder
		config.WriteString("[custom]\n")
		for i := range count {
			fmt.Fprintf(&config, "custom_proxy_group=Group%d`select`.*\n", i)
		}
		return config.String()
	}
	for _, tc := range []struct {
		name, config string
		nodes        []ir.ProxyNode
		want         string
	}{
		{
			name: "too many groups", config: makeConfig(maxGroups + 1), want: "proxy group limit",
		},
		{
			name: "too many expanded members", config: makeConfig(11), want: "membership limit",
			nodes: func() []ir.ProxyNode {
				nodes := make([]ir.ProxyNode, 50000)
				for i := range nodes {
					nodes[i].Name = fmt.Sprintf("node-%05d", i)
				}
				return nodes
			}(),
		},
		{
			name: "expanded names exceed byte budget", config: makeConfig(900), want: "membership limit",
			nodes: func() []ir.ProxyNode {
				nodes := make([]ir.ProxyNode, 10)
				for i := range nodes {
					nodes[i].Name = fmt.Sprintf("%02d", i) + strings.Repeat("x", 4094)
				}
				return nodes
			}(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mapFetcher{configURL: tc.config}
			_, err := New(f, 4, 4<<20, time.Minute).Compile(t.Context(), ir.ConversionOptions{ConfigURL: configURL}, tc.nodes)
			var compileErr Error
			if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" || !strings.Contains(compileErr.Detail, tc.want) {
				t.Fatalf("expected %s error, got %v", tc.want, err)
			}
		})
	}
}

func TestBuiltinRegionSensitiveServicesPreferNonHK(t *testing.T) {
	result := compileBuiltin(ir.ConversionOptions{}, []string{"HK 1", "JP 1"})
	for _, group := range result.Groups {
		if group.Name == "🤖 AI 服务" || group.Name == "🎵 TikTok" {
			if len(group.Proxies) == 0 || group.Proxies[0] != "JP 1" {
				t.Fatalf("%s does not prefer the non-HK node: %v", group.Name, group.Proxies)
			}
		}
	}
}

func TestCompileFilteredSourcePositionsR34(t *testing.T) {
	const config = "https://example.com/groups"
	var all []ir.ProxyNode
	for i, name := range []string{"A", "B", "C", "D", "E"} {
		all = append(all, ir.ProxyNode{Name: name, SourceIndex: 1, SourcePosition: i + 1})
	}
	nodes := []ir.ProxyNode{all[1], all[3], all[4]}
	for _, name := range []string{"B", "D", "E", "C"} {
		c := New(mapFetcher{config: "[custom]\ncustom_proxy_group=G`select`[]" + name + "\n"}, 1, 1024, time.Minute)
		for _, strict := range []bool{false, true} {
			opts := ir.ConversionOptions{Target: ir.TargetClash, ConfigURL: config, StrictDNS: strict}
			result, err := c.Compile(t.Context(), opts, nodes)
			var ce Error
			if name == "C" {
				if !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "config_invalid" || !strings.Contains(ce.Detail, "references unknown member") {
					t.Errorf("unknown C: %v", err)
				}
			} else if err != nil || len(result.Groups) != 1 || !slices.Equal(result.Groups[0].Proxies, []string{name}) {
				t.Errorf("filtered []%s strict=%t: %+v %v", name, strict, result.Groups, err)
			}
			result, err = c.CompileWithSources(t.Context(), opts, nodes, all)
			if name == "C" && strict {
				if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != "config_invalid" {
					t.Errorf("known empty group: %v", err)
				}
				continue
			}
			want := name
			if name == "C" {
				want = "REJECT"
			}
			if err != nil || len(result.Groups) != 1 || !slices.Equal(result.Groups[0].Proxies, []string{want}) {
				t.Errorf("full source []%s strict=%t: %+v %v", name, strict, result.Groups, err)
			}
		}
	}
}

func TestBuiltinRegionsWithAndWithoutEmoji(t *testing.T) {
	hk := []string{"HK01", "HKG", "HK_02", "深港01", "沪港", "广港", "京港", "HK-01", "香港", "Hong Kong", "hongkong", "🇭🇰 01"}
	other := []string{"JP01", "HKProxy", "SHKG01", "US", "hKg", "hk01"}
	const config = "https://example.com/groups"
	c := New(mapFetcher{config: "[custom]\ncustom_proxy_group=Custom`select`HK01$\n"}, 1, 1024, time.Minute)
	for _, names := range [][]string{hk, slices.Concat(hk, other)} {
		input := make([]ir.ProxyNode, len(names))
		for i, name := range names {
			input[i] = ir.ProxyNode{Name: name, Protocol: ir.ProtoSS, Cipher: "none"}
		}
		for _, emoji := range []bool{false, true} {
			opts := ir.ConversionOptions{Target: ir.TargetClash, Emoji: emoji}
			nodes, _, err := pipeline.ProcessNodes(t.Context(), input, opts)
			if err != nil || len(nodes) != len(input) {
				t.Fatalf("process: %v, %d nodes", err, len(nodes))
			}
			result, err := c.Compile(t.Context(), opts, nodes)
			if err != nil {
				t.Fatal(err)
			}
			expected := nodes
			if len(names) > len(hk) {
				expected = nodes[len(hk):]
			}
			var want []string
			for _, n := range expected {
				want = append(want, n.Name)
			}
			want = append(want, "🚀 节点选择")
			for _, name := range []string{"🤖 AI 服务", "🎵 TikTok"} {
				i := slices.IndexFunc(result.Groups, func(g ir.ProxyGroup) bool { return g.Name == name })
				if i < 0 || !slices.Equal(result.Groups[i].Proxies, want) {
					t.Fatalf("emoji=%v %s: expected %v, groups=%+v", emoji, name, want, result.Groups)
				}
			}
			opts.ConfigURL = config
			custom, err := c.Compile(t.Context(), opts, nodes)
			if err != nil || len(custom.Groups) != 1 || !slices.Equal(custom.Groups[0].Proxies, []string{nodes[0].Name}) {
				t.Fatalf("custom regex must match HK01 with emoji=%v: %+v, %v", emoji, custom.Groups, err)
			}
		}
	}
}

func TestCompileINIRejectsConflictingGroups(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ini   string
		nodes []ir.ProxyNode
	}{
		{"duplicate", "custom_proxy_group=Proxy`select`[]DIRECT\ncustom_proxy_group=Proxy`select`[]DIRECT", nil},
		{"node name", "custom_proxy_group=Proxy`select`.*", []ir.ProxyNode{{Name: "Proxy"}}},
		{"self reference", "custom_proxy_group=Proxy`select`[]Proxy", nil},
		{"cycle", "custom_proxy_group=Proxy`select`[]Other\ncustom_proxy_group=Other`select`[]Proxy", nil},
		{"reserved name", "custom_proxy_group=DIRECT`select`.*", nil},
		{"unknown member", "custom_proxy_group=Proxy`select`[]Missing", nil},
		{"unsupported group type", "custom_proxy_group=Proxy`smart`[]DIRECT", nil},
		{"malformed group", "custom_proxy_group=Proxy`select", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mapFetcher{"https://example.com/config": "[custom]\n" + tc.ini}
			c := New(f, 4, 1024, time.Minute)
			_, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, tc.nodes)
			var compileErr Error
			if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
				t.Fatalf("expected config_invalid, got %v", err)
			}
		})
	}
}

func TestCompileINILiteralMemberReference(t *testing.T) {
	f := mapFetcher{"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]LocalDirect`[]direct`[]node\ncustom_proxy_group=LocalDirect`select`[]DIRECT\n"}
	c := New(f, 4, 1024, time.Minute)
	res, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, []ir.ProxyNode{{Name: "node"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"LocalDirect", "DIRECT", "node"}
	if len(res.Groups[0].Proxies) != len(want) {
		t.Fatalf("members=%v, want %v", res.Groups[0].Proxies, want)
	}
	for i := range want {
		if res.Groups[0].Proxies[i] != want[i] {
			t.Fatalf("members=%v, want %v", res.Groups[0].Proxies, want)
		}
	}
}

func TestCompileINIPreservesExplicitNoResolve(t *testing.T) {
	f := mapFetcher{
		"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy,[]GEOIP,CN\nruleset=Proxy,[]GEOIP,CN,no-resolve\n",
	}
	c := New(f, 4, 1<<20, time.Minute)
	res, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rules) != 3 || res.Rules[0].NoResolve || !res.Rules[1].NoResolve {
		t.Fatalf("no-resolve options not preserved: %+v", res.Rules)
	}
}

func TestCompileINIDoesNotMergeDistinctRulesContainingDelimiter(t *testing.T) {
	f := mapFetcher{"https://example.com/config": "[custom]\ncustom_proxy_group=A`select`[]DIRECT\ncustom_proxy_group=two|A`select`[]DIRECT\nruleset=A,[]PROCESS-NAME,one|two\nruleset=two|A,[]PROCESS-NAME,one\n"}
	c := New(f, 4, 1<<20, time.Minute)
	res, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rules) != 3 || res.Rules[0].Payload != "one|two" || res.Rules[1].Payload != "one" {
		t.Fatalf("distinct rules were merged: %+v", res.Rules)
	}
}

func TestFetchChecksLimitOnCacheHit(t *testing.T) {
	f := mapFetcher{"https://example.com/list": strings.Repeat("x", 32)}
	c := New(f, 4, 1024, time.Minute)
	if _, err := c.fetch(context.Background(), "https://example.com/list", 64); err != nil {
		t.Fatal(err)
	}
	_, err := c.fetch(context.Background(), "https://example.com/list", 16)
	var fetchErr netguard.Error
	if !errors.As(err, &fetchErr) || fetchErr.Code != "response_too_large" {
		t.Fatalf("expected size error, got %v", err)
	}
}

type blockingFetcher struct {
	started chan struct{}
	release chan struct{}
	stopped chan struct{}
}

func (f blockingFetcher) Fetch(ctx context.Context, _, _ string) (netguard.FetchResult, error) {
	close(f.started)
	defer close(f.stopped)
	select {
	case <-f.release:
		return netguard.FetchResult{Body: []byte("ok")}, nil
	case <-ctx.Done():
		return netguard.FetchResult{}, ctx.Err()
	}
}

func TestFetchReturnsWhenCallerIsCanceled(t *testing.T) {
	f := blockingFetcher{started: make(chan struct{}), release: make(chan struct{}), stopped: make(chan struct{})}
	c := New(f, 4, 1024, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.fetch(ctx, "https://example.com/list", 64)
		done <- err
	}()
	<-f.started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context cancellation, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("fetch did not return after cancellation")
	}
	select {
	case <-f.stopped:
	case <-time.After(time.Second):
		t.Fatal("shared upstream fetch did not stop after its last caller canceled")
	}
}

func TestFetchSurvivesCancellationWhileAnotherCallerWaits(t *testing.T) {
	const url = "https://example.com/list"
	f := blockingFetcher{started: make(chan struct{}), release: make(chan struct{}), stopped: make(chan struct{})}
	c := New(f, 4, 1024, time.Minute)
	first, cancel := context.WithCancel(t.Context())
	defer cancel()
	firstResult := make(chan error, 1)
	go func() { _, err := c.fetch(first, url, 64); firstResult <- err }()
	<-f.started
	secondResult := make(chan error, 1)
	go func() { _, err := c.fetch(t.Context(), url, 64); secondResult <- err }()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		c.flightsMu.Lock()
		shared := c.flights[url].waiters == 2
		c.flightsMu.Unlock()
		if shared {
			break
		}
		select {
		case <-timer.C:
			t.Fatal("second caller did not join the active fetch")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if err := <-firstResult; !errors.Is(err, context.Canceled) {
		t.Fatalf("first caller: %v", err)
	}
	close(f.release)
	if err := <-secondResult; err != nil {
		t.Fatalf("second caller did not receive the shared result: %v", err)
	}
}

func TestCompileINIClashDomainIPCIDRAndLiterals(t *testing.T) {
	f := mapFetcher{
		"https://cfg.example.com/fduzs.ini": `[custom]
ruleset=AI,clash-domain:https://cfg.example.com/openai.yaml,86400
ruleset=LocalDirect,clash-ipcidr:https://cfg.example.com/cn-ip.yaml,86400
ruleset=REJECT-DROP,https://cfg.example.com/ad.list
ruleset=LocalDirect,[]IP-CIDR,198.18.0.1/16,no-resolve
ruleset=LocalDirect,[]GEOIP,LAN
ruleset=LocalDirect,[]GEOIP,CN
ruleset=Proxy,[]FINAL
custom_proxy_group=Proxy` + "`select`[]AI`[]LocalDirect`.*" + `
custom_proxy_group=AI` + "`select`.*" + `
custom_proxy_group=LocalDirect` + "`select`[]DIRECT" + `
`,
		"https://cfg.example.com/openai.yaml": "payload:\n  - \"+.openai.com\"\n  - \"chatgpt.com\"\n",
		"https://cfg.example.com/cn-ip.yaml":  "payload:\n  - 223.5.5.0/24\n  - 2400:3200::/32\n",
		"https://cfg.example.com/ad.list":     "DOMAIN-SUFFIX,doubleclick.net\nDEST-PORT,443\n",
	}

	c := New(f, 32, 4<<20, time.Minute)
	res, err := c.Compile(context.Background(), ir.ConversionOptions{
		Target:    ir.TargetSingBox,
		ConfigURL: "https://cfg.example.com/fduzs.ini",
	}, []ir.ProxyNode{{Name: "US-1", Protocol: ir.ProtoTrojan}})
	if err != nil {
		t.Fatalf("compileINI failed: %v", err)
	}
	if len(res.Groups) != 3 {
		t.Fatalf("expected 3 groups, got %d", len(res.Groups))
	}

	found := map[string]bool{}
	for _, r := range res.Rules {
		found[r.Type+":"+r.Payload+":"+r.Target] = true
		if (r.Payload == "223.5.5.0/24" || r.Payload == "2400:3200::/32") && r.NoResolve {
			t.Fatalf("clash-ipcidr rule unexpectedly disables DNS resolution: %+v", r)
		}
		if r.Payload == "198.18.0.1/16,no-resolve" {
			t.Fatal("literal no-resolve leaked into Payload")
		}
	}
	for _, want := range []string{
		"DOMAIN-SUFFIX:openai.com:AI",
		"DOMAIN:chatgpt.com:AI",
		"IP-CIDR:223.5.5.0/24:LocalDirect",
		"IP-CIDR6:2400:3200::/32:LocalDirect",
		"DST-PORT:443:REJECT-DROP",
		"IP-CIDR:198.18.0.1/16:LocalDirect",
		"GEOIP:LAN:LocalDirect",
	} {
		if !found[want] {
			t.Fatalf("missing compiled rule %q in %v", want, res.Rules)
		}
	}
}

func TestClashPayloadValidation(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantErr    bool
		wantRules  int
	}{
		{"empty payload", "payload: []\n", false, 1},
		{"valid payload", "payload:\n  - '+.example.com'\n", false, 2},
		{"flow mapping", "{payload: ['+.example.com']}\n", false, 2},
		{"multiple YAML documents", "payload:\n  - '+.example.com'\n---\npayload:\n  - '+.other.example'\n", true, 0},
		{"invalid payload", "payload: [\n", true, 0},
		{"wrong payload type", "payload: example.com\n", true, 0},
		{"mapping without payload", "name: example.com\n", true, 0},
		{"null payload in flow mapping", "{name: test, payload: null}\n", true, 0},
		{"invalid flow mapping", "{name: test, payload: [\n", true, 0},
		{"plain list", "example.com\n", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mapFetcher{
				"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy,clash-domain:https://example.com/list\n",
				"https://example.com/list":   tc.body,
			}
			c := New(f, 4, 1<<20, time.Minute)
			res, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
			if tc.wantErr {
				var compileErr Error
				if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
					t.Fatalf("expected config_invalid, got %v", err)
				}
				return
			}
			if err != nil || len(res.Rules) != tc.wantRules {
				t.Fatalf("rules=%+v, err=%v; want %d rules", res.Rules, err, tc.wantRules)
			}
		})
	}
}

func TestClashIPCIDRRejectsInvalidEntries(t *testing.T) {
	f := mapFetcher{
		"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy,clash-ipcidr:https://example.com/list\n",
		"https://example.com/list":   "payload:\n  - 192.0.2.0/24\n  - invalid-address\n",
	}
	c := New(f, 4, 1<<20, time.Minute)
	_, err := c.Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
	var compileErr Error
	if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
		t.Fatalf("expected config_invalid for an invalid CIDR, got %v", err)
	}
}

func TestClashDomainRulesRejectNonEquivalentWildcards(t *testing.T) {
	for _, item := range []string{".example.com", "*.example.com", "+.*.example.com", "+."} {
		f := mapFetcher{
			"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy,clash-domain:https://example.com/list\n",
			"https://example.com/list":   "payload:\n  - '" + item + "'\n",
		}
		_, err := New(f, 4, 1<<20, time.Minute).Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
		var compileErr Error
		if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
			t.Errorf("wildcard %q was not rejected: %v", item, err)
		}
	}
}

func TestClashDomainRulesRejectUnrepresentableText(t *testing.T) {
	for _, body := range []string{
		"payload:\n  - \"example.com\\nother.example\"\n",
		"payload:\n  - \"example.com,other.example\"\n",
		"payload:\n  - \"example.com\\tother.example\"\n",
	} {
		f := mapFetcher{
			"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy,clash-domain:https://example.com/list\n",
			"https://example.com/list":   body,
		}
		_, err := New(f, 4, 1<<20, time.Minute).Compile(t.Context(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
		var compileErr Error
		if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
			t.Errorf("unrepresentable domain accepted: %q, %v", body, err)
		}
	}
}

func TestClassicRuleListsRejectUnsupportedEntriesAndPreserveFinal(t *testing.T) {
	config := "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\ncustom_proxy_group=Other`select`[]DIRECT\nruleset=Other,https://example.com/list\n"
	for _, tc := range []struct {
		body    string
		wantErr bool
	}{
		{"DOMAIN-SUFFIX,example.com\nFINAL\n", false},
		{"DOMAIN-SUFFIX,example.com\nDOMAIN-WILDCARD,*.example.com\n", true},
		{"DOMAIN-SUFFIX,example.com\nIP-CIDR,\n", true},
	} {
		f := mapFetcher{"https://example.com/config": config, "https://example.com/list": tc.body}
		res, err := New(f, 4, 1<<20, time.Minute).Compile(context.Background(), ir.ConversionOptions{ConfigURL: "https://example.com/config"}, nil)
		if tc.wantErr {
			var compileErr Error
			if !errors.As(err, &compileErr) || compileErr.Code != "config_invalid" {
				t.Errorf("%q accepted: %v", tc.body, err)
			}
		} else if err != nil || len(res.Rules) != 2 || res.Rules[1].Type != "MATCH" || res.Rules[1].Target != "Other" {
			t.Errorf("final rule lost: %+v, %v", res.Rules, err)
		}
	}
}

func TestClassicURLRegexKeepsPresetUsableAndWarns(t *testing.T) {
	f := mapFetcher{
		"https://example.com/config": "[custom]\ncustom_proxy_group=Proxy`select`[]DIRECT\nruleset=Proxy,https://example.com/list\nruleset=Proxy,[]URL-REGEX,^https://example.com/path\nruleset=Proxy,[]FINAL\n",
		"https://example.com/list":   "DOMAIN-SUFFIX,example.com\nURL-REGEX,^https://example.com/other\n",
	}
	for _, target := range []ir.Target{"", ir.TargetClash, ir.TargetSingBox, ir.TargetSurge6, ir.TargetSurge4, ir.TargetLoon, ir.TargetQuanX} {
		res, err := New(f, 4, 1<<20, time.Minute).Compile(t.Context(), ir.ConversionOptions{Target: target, ConfigURL: "https://example.com/config"}, nil)
		if err != nil || len(res.Rules) != 2 || res.Rules[0].Type != "DOMAIN-SUFFIX" || res.Rules[1].Type != "MATCH" ||
			len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "URL-REGEX") {
			t.Fatalf("%s: expected usable rules and one compatibility warning: %+v, %v", target, res, err)
		}
	}
}

func TestINIRegexWorkBudget(t *testing.T) {
	const src = "https://config.example/groups.ini"
	opts := ir.ConversionOptions{Target: ir.TargetClash, ConfigURL: src}
	nodes := make([]ir.ProxyNode, 2000)
	for i := range nodes {
		nodes[i].Name = fmt.Sprintf("n%04d", i)
	}
	cfg := func(members string) *Compiler {
		return New(mapFetcher{src: "[custom]\ncustom_proxy_group=Main`select`" + members + "\n"}, 1, 1<<20, 0)
	}
	t.Run("repeated selectors", func(t *testing.T) {
		c := cfg("^n0001$`[]DIRECT" + strings.Repeat("`z", 300000) + "`^n0001$`^n0002$")
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		got, err := c.Compile(ctx, opts, nodes)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Groups[0].Proxies, []string{"n0001", "DIRECT", "n0002"}) {
			t.Error("selector order or matches changed")
		}
	})
	t.Run("combined budget before matching", func(t *testing.T) {
		var ini strings.Builder
		for i := 0; i < 2; i++ {
			if i > 0 {
				ini.WriteString("\ncustom_proxy_group=Other`select`")
			}
			for j := 0; j < 1001; j++ {
				fmt.Fprintf(&ini, "^x%d$`", j)
			}
		}
		_, err := cfg(ini.String()).Compile(t.Context(), opts, nodes)
		var problem Error
		if !errors.As(err, &problem) || problem.Code != "config_invalid" || !strings.Contains(problem.Detail, "regex budget") {
			t.Errorf("expected config_invalid: %v", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := cfg("n").Compile(ctx, opts, nodes); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
}
