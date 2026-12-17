// Package ruleset compiles routing policy: a built-in anti-leak default profile
// (inline or binary .mrs/.srs rule-sets) and community .ini remote configs.
package ruleset

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dlclark/regexp2"
	"go.yaml.in/yaml/v3"
	"golang.org/x/sync/errgroup"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/regexbudget"
	"github.com/keleyaa/subweb/internal/netguard"
)

const (
	maxRules              = 60000
	maxRulesets           = 96
	maxRemoteDeclarations = 1024
	maxIniBytes           = 1 << 20
	maxGroups             = 1024
	// Bound expanded group contents independently of the input INI size.
	maxGroupMembers     = 500000
	maxGroupMemberBytes = 32 << 20
	// Limit work even if no selector matches. Provider mode still compiles
	// expressions for validation, but does not evaluate them against nodes.
	maxGroupPatterns    = 16384
	maxGroupRegexChecks = 4_000_000
	// MaxRuleListBytes bounds the download size of one remote ruleset.
	MaxRuleListBytes = 4 << 20
	maxRuleBodyBytes = 32 << 20
	healthCheckURL   = "https://www.gstatic.com/generate_204"
)

// Error is a deterministic, client-safe compile error.
type Error struct {
	Status int
	Code   string
	Detail string
}

func (e Error) Error() string { return e.Code + ": " + e.Detail }

// Fetcher abstracts the SSRF-guarded remote fetcher.
type Fetcher interface {
	Fetch(ctx context.Context, rawURL, userAgent string) (netguard.FetchResult, error)
}

// Result is the compiled routing policy.
type Result struct {
	Groups           []ir.ProxyGroup
	Rules            []ir.Rule
	RuleSets         []ir.RemoteRuleSet
	Primary          string
	Warnings         []string
	EmptyGroupDetail string // Bounded summary for requests with no usable nodes.
}

// Compiler compiles policy with a bounded LRU cache of remote lists.
type Compiler struct {
	fetcher      Fetcher
	fetchTimeout time.Duration
	cache        *lruCache
	flightsMu    sync.Mutex
	flights      map[string]*ruleFetch
}

type ruleFetch struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	body    []byte
	err     error
}

func New(f Fetcher, maxEntries int, maxBytes int64, ttl time.Duration) *Compiler {
	return NewWithFetchTimeout(f, maxEntries, maxBytes, ttl, 15*time.Second)
}

// NewWithFetchTimeout bounds background fetches shared by concurrent callers.
func NewWithFetchTimeout(f Fetcher, maxEntries int, maxBytes int64, ttl, fetchTimeout time.Duration) *Compiler {
	return &Compiler{fetcher: f, fetchTimeout: fetchTimeout, cache: newLRU(maxEntries, maxBytes, ttl), flights: make(map[string]*ruleFetch)}
}

// Compile treats nodes as the entire available source list. Pass the unfiltered
// merged list for complete literal aliases. After filtering or renaming, use
// CompileWithSources to distinguish an omitted member from an unknown name.
func (c *Compiler) Compile(ctx context.Context, opts ir.ConversionOptions, nodes []ir.ProxyNode) (Result, error) {
	return c.CompileWithSources(ctx, opts, nodes, nodes)
}

type literalAlias struct {
	count int
	names []string
}

// CompileWithSources distinguishes filtered and renamed subscription nodes
// from literal INI members that never existed.
func (c *Compiler) CompileWithSources(ctx context.Context, opts ir.ConversionOptions, nodes, sources []ir.ProxyNode) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}
	if opts.ConfigURL != "" {
		if c == nil || c.fetcher == nil {
			return Result{}, wrapFetch("config", errors.New("config fetcher unavailable"))
		}
		aliases := make(map[string]literalAlias, len(sources))
		for _, node := range sources {
			name := strings.TrimSpace(node.Name)
			entry := aliases[name]
			entry.count++
			aliases[name] = entry
		}
		for _, node := range nodes {
			// SourceName is intentionally blank for duplicate DNS/dialer
			// references. INI selectors instead address every occurrence.
			original := node.SourceName
			if i := node.SourcePosition - 1; node.SourcePosition > 0 && i < len(sources) &&
				sources[i].SourceIndex == node.SourceIndex && sources[i].SourcePosition == node.SourcePosition {
				original = sources[i].Name
			} else if original == "" {
				original = node.Name
			}
			original = strings.TrimSpace(original)
			if entry, ok := aliases[original]; ok {
				entry.names = append(entry.names, node.Name)
				aliases[original] = entry
			}
		}
		return c.compileINI(ctx, opts, names, aliases)
	}
	return compileBuiltin(opts, names), nil
}

// ---------- built-in profile ----------

func compileBuiltin(opts ir.ConversionOptions, names []string) Result {
	const (
		gMain   = "🚀 节点选择"
		gAuto   = "♻️ 自动选择"
		gAI     = "🤖 AI 服务"
		gTikTok = "🎵 TikTok"
		gMedia  = "🎬 国外媒体"
		gDirect = "🎯 全球直连"
		gFinal  = "🐟 漏网之鱼"
	)
	var nonHK []string
	for _, n := range names {
		if !ir.IsHKName(n) {
			nonHK = append(nonHK, n)
		}
	}
	preferred := nonHK
	if len(preferred) == 0 {
		preferred = names
	}
	withDirect := func(list []string, first ...string) []string {
		out := append([]string{}, first...)
		return append(out, list...)
	}
	groups := []ir.ProxyGroup{
		{Name: gMain, Type: "select", Proxies: withDirect(names, gAuto, "DIRECT")},
		{Name: gAuto, Type: "url-test", Proxies: append([]string{}, names...), URL: healthCheckURL, Interval: 300, Tolerance: 50, Lazy: true},
		{Name: gAI, Type: "select", Proxies: append(append([]string{}, preferred...), gMain)},
		{Name: gTikTok, Type: "select", Proxies: append(append([]string{}, preferred...), gMain)},
		{Name: gMedia, Type: "select", Proxies: withDirect(names, gMain)},
		{Name: gDirect, Type: "select", Proxies: []string{"DIRECT", gMain}},
		{Name: gFinal, Type: "select", Proxies: withDirect(names, gMain, "DIRECT")},
	}
	if opts.ProviderMode {
		for i := range groups {
			groups[i].UseProvider = groups[i].Name != gDirect
		}
	} else if len(names) == 0 {
		groups[1].Proxies = []string{"DIRECT"}
	}
	res := Result{Groups: groups, Primary: gMain}
	add := func(t, p, target string, noResolve bool) {
		res.Rules = append(res.Rules, ir.Rule{Type: t, Payload: p, Target: target, NoResolve: noResolve})
	}
	for _, cidr := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16"} {
		add("IP-CIDR", cidr, gDirect, true)
	}
	for _, d := range []string{"local", "localhost", "lan"} {
		add("DOMAIN-SUFFIX", d, gDirect, false)
	}
	useSets := opts.RuleSetMode && (opts.Target == ir.TargetClash || opts.Target == ir.TargetStash || opts.Target == ir.TargetSingBox)
	if useSets {
		type set struct{ tag, kind, name, target string }
		for _, s := range []set{
			{"geosite-openai", "geosite", "openai", gAI},
			{"geosite-anthropic", "geosite", "anthropic", gAI},
			{"geosite-tiktok", "geosite", "tiktok", gTikTok},
			{"geosite-netflix", "geosite", "netflix", gMedia},
			{"geosite-youtube", "geosite", "youtube", gMedia},
			{"geosite-telegram", "geosite", "telegram", gMain},
			{"geosite-google", "geosite", "google", gMain},
			{"geosite-cn", "geosite", "cn", gDirect},
			{"geoip-cn", "geoip", "cn", gDirect},
		} {
			rs := ir.RemoteRuleSet{Tag: s.tag, Target: s.target, Behavior: "domain"}
			if s.kind == "geoip" {
				rs.Behavior = "ipcidr"
				rs.MihomoURL = "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/meta/geo/geoip/" + s.name + ".mrs"
				rs.SingBoxURL = "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-" + s.name + ".srs"
			} else {
				rs.MihomoURL = "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/meta/geo/geosite/" + s.name + ".mrs"
				rs.SingBoxURL = "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-" + s.name + ".srs"
			}
			res.RuleSets = append(res.RuleSets, rs)
			add("RULE-SET", s.tag, s.target, s.kind == "geoip")
		}
	} else {
		inline := []struct {
			target string
			doms   []string
		}{
			{gAI, []string{"openai.com", "chatgpt.com", "oaistatic.com", "oaiusercontent.com", "anthropic.com", "claude.ai", "claude.com", "perplexity.ai", "x.ai", "grok.com", "gemini.google.com", "ai.google.dev", "generativelanguage.googleapis.com", "copilot.microsoft.com", "poe.com", "huggingface.co"}},
			{gTikTok, []string{"tiktok.com", "tiktokv.com", "tiktokcdn.com", "byteoversea.com", "ibytedtos.com", "musical.ly"}},
			{gMedia, []string{"netflix.com", "nflxvideo.net", "youtube.com", "ytimg.com", "googlevideo.com", "spotify.com", "disneyplus.com", "hbomax.com", "twitch.tv"}},
			{gMain, []string{"telegram.org", "t.me", "google.com", "gstatic.com", "googleapis.com", "github.com", "githubusercontent.com", "twitter.com", "x.com", "facebook.com", "instagram.com", "wikipedia.org", "whatsapp.com"}},
			{gDirect, []string{"baidu.com", "qq.com", "taobao.com", "tmall.com", "alipay.com", "jd.com", "bilibili.com", "weibo.com", "zhihu.com", "163.com", "douyin.com", "aliyun.com", "alicdn.com", "apple.com", "icloud.com", "microsoft.com", "cn"}},
		}
		for _, g := range inline {
			for _, d := range g.doms {
				add("DOMAIN-SUFFIX", d, g.target, false)
			}
		}
		add("GEOIP", "CN", gDirect, true)
	}
	add("MATCH", "", gFinal, false)
	return res
}

// ---------- community .ini ----------

type iniRuleset struct {
	group   string
	kind    string // "list", "clash-domain", "clash-ipcidr", "clash-classic", "literal"
	src     string
	literal string
}

type iniGroup struct {
	name, typ string
	members   []string
	url       string
	interval  int
	timeout   int
	tolerance int
}

var iniLiteralRe = regexp.MustCompile(`^\[\](.+)$`)

func parseINIRulesetSpec(group, rawSrc string) (iniRuleset, bool) {
	group = strings.TrimSpace(group)
	rawSrc = strings.TrimSpace(rawSrc)
	if group == "" || rawSrc == "" {
		return iniRuleset{}, false
	}
	if m := iniLiteralRe.FindStringSubmatch(rawSrc); m != nil {
		return iniRuleset{group: group, kind: "literal", literal: m[1]}, true
	}
	// Strip optional trailing ",<interval>" (e.g. ".../iqiyi.yaml,86400")
	if idx := strings.LastIndex(rawSrc, ","); idx > 0 {
		if _, err := strconv.Atoi(strings.TrimSpace(rawSrc[idx+1:])); err == nil {
			rawSrc = strings.TrimSpace(rawSrc[:idx])
		}
	}
	kind := "list"
	for _, prefix := range []struct{ p, k string }{
		{"clash-domain:", "clash-domain"},
		{"clash-ipcidr:", "clash-ipcidr"},
		{"clash-classic:", "clash-classic"},
		{"surge:", "list"},
	} {
		if strings.HasPrefix(strings.ToLower(rawSrc), prefix.p) {
			kind = prefix.k
			rawSrc = strings.TrimSpace(rawSrc[len(prefix.p):])
			break
		}
	}
	if rawSrc == "" {
		return iniRuleset{}, false
	}
	return iniRuleset{group: group, kind: kind, src: rawSrc}, true
}

func isBuiltinRuleTarget(t string) bool {
	switch strings.ToUpper(strings.TrimSpace(t)) {
	case "DIRECT", "REJECT", "REJECT-DROP", "REJECT-TINYGIF":
		return true
	}
	return false
}

func trimRuleLine(line string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "\uFEFF"))
}

func (c *Compiler) compileINI(ctx context.Context, opts ir.ConversionOptions, names []string, aliases map[string]literalAlias) (Result, error) {
	f, err := c.fetch(ctx, opts.ConfigURL, maxIniBytes)
	if err != nil {
		return Result{}, wrapFetch("config", err)
	}
	var rulesets []iniRuleset
	var groups []iniGroup
	distinctRemote := map[string]bool{}
	remoteDeclarations := 0
	section := ""
	for line := range strings.SplitSeq(strings.ReplaceAll(string(f), "\r", ""), "\n") {
		line = trimRuleLine(line)
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(line)
			continue
		}
		if section != "[custom]" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "ruleset":
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			g, src, ok := strings.Cut(v, ",")
			if !ok {
				return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "ruleset requires a target and source"}
			}
			spec, ok := parseINIRulesetSpec(g, src)
			if !ok {
				return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "ruleset requires a nonempty target and source"}
			}
			if spec.kind != "literal" {
				remoteDeclarations++
				if remoteDeclarations > maxRemoteDeclarations {
					return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds maximum remote ruleset declarations"}
				}
				if !distinctRemote[spec.src] {
					if len(distinctRemote) >= maxRulesets {
						return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds maximum remote ruleset limit"}
					}
					distinctRemote[spec.src] = true
				}
			}
			rulesets = append(rulesets, spec)
		case "custom_proxy_group":
			if len(groups) >= maxGroups {
				return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds maximum proxy group limit"}
			}
			g, ok := parseINIGroup(v)
			if !ok {
				return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "unsupported or invalid custom proxy group"}
			}
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config contains no custom_proxy_group"}
	}

	res := Result{}
	groupNames := map[string]bool{}
	nodeNames := make(map[string]bool, len(names))
	for _, g := range groups {
		if ir.ReservedPolicyName(g.name) {
			return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "group conflicts with built-in policy " + strconv.Quote(g.name)}
		}
		if groupNames[g.name] {
			return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config contains duplicate group " + strconv.Quote(g.name)}
		}
		groupNames[g.name] = true
	}
	for _, name := range names {
		nodeNames[name] = true
		if groupNames[name] {
			return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "group conflicts with node " + strconv.Quote(name)}
		}
	}
	// Each selector sees the same ordered node list and push deduplicates
	// members. Keeping its first occurrence reuses all its previous matches,
	// including a miss. Budget the whole INI before compiling any pattern.
	checks, patterns := maxGroupRegexChecks, maxGroupPatterns
	for i, group := range groups {
		seen := make(map[string]bool)
		members := group.members[:0]
		for _, m := range group.members {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			if seen[m] {
				continue
			}
			seen[m] = true
			if !strings.HasPrefix(m, "[]") || len(m) == 2 {
				patterns--
				if !opts.ProviderMode {
					checks -= len(names)
				}
				if patterns < 0 || checks < 0 {
					return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds proxy group regex budget"}
				}
			}
			members = append(members, m)
		}
		groups[i].members = members
	}
	// Cache by pattern for this ordered name list only. A nil match list
	// is a cached miss, or a validated provider selector.
	matches := make(map[string][]int)
	budget := regexbudget.For(ctx)
	var memberCount, memberBytes int
	var hasEmpty bool
	for _, g := range groups {
		pg := ir.ProxyGroup{Name: g.name, Type: g.typ, URL: g.url, Interval: g.interval, Timeout: g.timeout, Tolerance: g.tolerance}
		seen := map[string]bool{}
		push := func(n string) bool {
			if !seen[n] {
				if memberCount >= maxGroupMembers || len(n) > maxGroupMemberBytes-memberBytes {
					return false
				}
				seen[n] = true
				pg.Proxies = append(pg.Proxies, n)
				memberCount++
				memberBytes += len(n)
			}
			return true
		}
		renamed, filtered := false, false
		for _, m := range g.members {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			if lm := iniLiteralRe.FindStringSubmatch(m); lm != nil {
				member := strings.TrimSpace(lm[1])
				// Match original names before generated suffixes. Policy and
				// built-in references retain their existing precedence.
				if alias, known := aliases[member]; known && !groupNames[member] && !ir.ReservedPolicyName(member) && !opts.ProviderMode {
					filtered = filtered || len(alias.names) < alias.count
					for _, mapped := range alias.names {
						if err := ctx.Err(); err != nil {
							return Result{}, err
						}
						if !push(mapped) {
							return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds expanded proxy group membership limit"}
						}
						renamed = renamed || mapped != member
					}
					continue
				}
				if !groupNames[member] && !nodeNames[member] {
					switch strings.ToUpper(member) {
					case "DIRECT", "REJECT", "REJECT-DROP", "REJECT-TINYGIF":
						member = strings.ToUpper(member)
					case "PASS", "COMPATIBLE":
						member = strings.ToUpper(member)
						if opts.Target != ir.TargetClash && opts.Target != ir.TargetStash {
							msg := fmt.Sprintf("策略组 %.96q 的 %s 成员", g.name, member)
							if opts.Target == ir.TargetClashR {
								msg += "已映射为 DIRECT"
							} else {
								msg += "无法保留，已省略"
							}
							if opts.StrictDNS {
								return Result{}, Error{Status: http.StatusUnprocessableEntity, Code: "config_invalid", Detail: msg}
							}
							res.Warnings = append(res.Warnings, msg)
							if opts.Target != ir.TargetClashR {
								continue
							}
							member = "DIRECT"
						}
					default:
						if opts.ProviderMode {
							pg.UseProvider = true
							continue
						}
						return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "group " + strconv.Quote(g.name) + " references unknown member " + strconv.Quote(member)}
					}
				}
				if !push(member) {
					return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds expanded proxy group membership limit"}
				}
				continue
			}
			upper := strings.ToUpper(m)
			if strings.HasPrefix(upper, "!!GROUP") || strings.HasPrefix(upper, "!!INSERT") ||
				strings.HasPrefix(upper, "!!PROVIDER") || strings.HasPrefix(upper, "SCRIPT:") {
				return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "unsupported proxy group member selector"}
			}
			indices, cached := matches[m]
			if !cached {
				re, err := regexp2.Compile(m, regexp2.None)
				if err != nil {
					return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "invalid group regex"}
				}
				re.MatchTimeout = regexbudget.MatchTimeout
				if !opts.ProviderMode {
					for i, n := range names {
						// The unanchored .* matches even the empty string. This
						// common all-nodes selector needs no regexp2 work. Keep
						// the same check counts, cached order and expansion caps.
						if m == ".*" {
							if err := ctx.Err(); err != nil {
								return Result{}, err
							}
							indices = append(indices, i)
							continue
						}
						ok, err := budget.Match(ctx, re, n)
						if err != nil {
							if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
								return Result{}, err
							}
							return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "group regex budget exceeded"}
						}
						if ok {
							indices = append(indices, i)
						}
					}
				}
				matches[m] = indices
			}
			if opts.ProviderMode {
				pg.UseProvider = true
				continue
			}
			for _, i := range indices {
				if err := ctx.Err(); err != nil {
					return Result{}, err
				}
				if !push(names[i]) {
					return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds expanded proxy group membership limit"}
				}
			}
		}
		if renamed || (filtered && len(pg.Proxies) > 0) {
			msg := fmt.Sprintf("策略组 %.96q 的字面成员已按节点重命名或过滤结果调整", g.name)
			if opts.StrictDNS {
				return Result{}, Error{Status: http.StatusUnprocessableEntity, Code: "config_invalid", Detail: msg}
			}
			res.Warnings = append(res.Warnings, msg)
		}
		if len(pg.Proxies) == 0 && !pg.UseProvider {
			hasEmpty = true
		}
		if g.typ == "" {
			pg.Type = "select"
		}
		res.Groups = append(res.Groups, pg)
	}
	if hasGroupCycle(res.Groups) {
		return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config contains cyclic group references"}
	}
	res.Primary = res.Groups[0].Name
	var rejected map[string]ir.Rejection
	if hasEmpty {
		rejected = ir.GroupRejections(res.Groups)
		var emptyNames []string
		for _, g := range res.Groups {
			if rejected[g.Name].Empty && len(emptyNames) < 8 {
				emptyNames = append(emptyNames, fmt.Sprintf("%.96q", g.Name))
			}
		}
		res.EmptyGroupDetail = "没有可用成员的策略组 " + strings.Join(emptyNames, "、")
		if opts.StrictDNS {
			return Result{}, Error{Status: http.StatusUnprocessableEntity, Code: "config_invalid", Detail: res.EmptyGroupDetail}
		}
		if rejected[res.Primary].Empty {
			for _, g := range res.Groups {
				if !rejected[g.Name].Only {
					res.Primary = g.Name
					break
				}
			}
		}
	}

	// Pre-fetch all distinct remote ruleset files concurrently (bounded to 8 workers).
	bodies := make(map[string][]byte, len(distinctRemote))
	var bodiesMu sync.Mutex
	var bodyBytes int
	eg, egCtx := errgroup.WithContext(ctx)
	eg.SetLimit(8)
	for remoteURL := range distinctRemote {
		if egCtx.Err() != nil {
			break
		}
		u := remoteURL
		eg.Go(func() error {
			if err := egCtx.Err(); err != nil {
				return err
			}
			body, fetchErr := c.fetch(egCtx, u, MaxRuleListBytes)
			if fetchErr != nil {
				return wrapFetch("ruleset", fetchErr)
			}
			bodiesMu.Lock()
			defer bodiesMu.Unlock()
			if len(body) > maxRuleBodyBytes-bodyBytes {
				return Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds combined remote ruleset size limit"}
			}
			bodies[u] = body
			bodyBytes += len(body)
			return nil
		})
	}
	if err := eg.Wait(); err != nil {
		return Result{}, err
	}

	dedupe := map[ir.Rule]bool{}
	catchAllSeen := false
	var skippedURLRegex bool
	addRule := func(r ir.Rule) error {
		// Check ordering even for rules that would later be deduplicated.
		if catchAllSeen {
			return Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "MATCH or FINAL must be the last routing rule"}
		}
		catchAllSeen = r.Type == "MATCH"
		if r.Type == "URL-REGEX" {
			skippedURLRegex = true
			return nil
		}
		if dedupe[r] {
			return nil
		}
		if len(res.Rules) >= maxRules {
			return Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds maximum rule limit"}
		}
		dedupe[r] = true
		res.Rules = append(res.Rules, r)
		return nil
	}

	// Cache decoded lists within this compilation only. Targets are applied
	// after decoding, since one URL can feed several policy groups.
	type payloadKey struct{ kind, src string }
	parsed := map[payloadKey][]string{}
	applied := map[iniRuleset]bool{}

	for _, rs := range rulesets {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if rs.kind == "literal" {
			parts := strings.Split(rs.literal, ",")
			t := strings.ToUpper(strings.TrimSpace(parts[0]))
			if t == "FINAL" || t == "MATCH" {
				if err := addRule(ir.Rule{Type: "MATCH", Target: rs.group}); err != nil {
					return Result{}, err
				}
			} else if len(parts) >= 2 {
				payload := strings.TrimSpace(parts[1])
				nr := false
				for _, opt := range parts[2:] {
					if strings.EqualFold(strings.TrimSpace(opt), "no-resolve") {
						nr = true
					}
				}
				normType, ok := normalizeRuleType(t)
				if !ok {
					return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "unsupported or invalid literal ruleset entry"}
				}
				payload, ok = normalizeRulePayload(normType, payload)
				if !ok {
					return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "unsupported or invalid literal ruleset entry"}
				}
				if err := addRule(ir.Rule{Type: normType, Payload: payload, Target: rs.group, NoResolve: nr}); err != nil {
					return Result{}, err
				}
			} else {
				return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "invalid literal ruleset entry"}
			}
			continue
		}

		if applied[rs] && !catchAllSeen {
			continue
		}
		var items iter.Seq[string]
		if rs.kind == "list" {
			// Stream classic lists without allocating a slice per line.
			items = strings.SplitSeq(strings.ReplaceAll(string(bodies[rs.src]), "\r", ""), "\n")
		} else {
			key := payloadKey{rs.kind, rs.src}
			decoded, cached := parsed[key]
			if !cached {
				decoded, err = parseClashPayloadItems(ctx, bodies[rs.src])
				if err != nil {
					return Result{}, err
				}
				parsed[key] = decoded
			}
			items = slices.Values(decoded)
		}
		for item := range items {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			if err := addRemoteRule(item, rs, addRule); err != nil {
				return Result{}, err
			}
		}
		applied[rs] = true
	}
	if skippedURLRegex {
		res.Warnings = append(res.Warnings, "社区规则包含当前转换器无法保留的 URL-REGEX，已跳过这些规则")
	}

	hasMatch := false
	for i, r := range res.Rules {
		if r.Type == "MATCH" {
			if i != len(res.Rules)-1 {
				return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "MATCH or FINAL must be the last routing rule"}
			}
			hasMatch = true
		}
	}
	if !hasMatch {
		if len(res.Rules) >= maxRules {
			return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "config exceeds maximum rule limit"}
		}
		res.Rules = append(res.Rules, ir.Rule{Type: "MATCH", Target: res.Primary})
	}
	for i, r := range res.Rules {
		if groupNames[r.Target] {
			continue
		}
		if !isBuiltinRuleTarget(r.Target) {
			return Result{}, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "rule references unknown group " + strconv.Quote(r.Target)}
		}
		res.Rules[i].Target = strings.ToUpper(r.Target)
	}
	if hasEmpty {
		count := 0
		for _, r := range res.Rules {
			if rejected[r.Target].Empty {
				count++
			}
		}
		res.EmptyGroupDetail += fmt.Sprintf("，影响 %d 条规则", count)
		var warnings []string
		res.Groups, res.Rules, warnings = ir.ApplyGroupRejections(res.Groups, res.Rules, rejected)
		res.Warnings = append(res.Warnings, warnings...)
	}
	return res, nil
}

func hasGroupCycle(groups []ir.ProxyGroup) bool {
	byName := make(map[string]ir.ProxyGroup, len(groups))
	for _, group := range groups {
		byName[group.Name] = group
	}
	states := make(map[string]uint8, len(groups))
	var visit func(string) bool
	visit = func(name string) bool {
		if states[name] == 1 {
			return true
		}
		if states[name] == 2 {
			return false
		}
		states[name] = 1
		for _, member := range byName[name].Proxies {
			if _, ok := byName[member]; ok && visit(member) {
				return true
			}
		}
		states[name] = 2
		return false
	}
	for _, group := range groups {
		if visit(group.Name) {
			return true
		}
	}
	return false
}

func normalizeRuleType(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "IP-CIDR", "IP-CIDR6", "GEOIP", "DST-PORT", "PROCESS-NAME", "URL-REGEX":
		return strings.ToUpper(strings.TrimSpace(raw)), true
	case "HOST":
		return "DOMAIN", true
	case "HOST-SUFFIX":
		return "DOMAIN-SUFFIX", true
	case "HOST-KEYWORD":
		return "DOMAIN-KEYWORD", true
	case "IP6-CIDR":
		return "IP-CIDR6", true
	case "DEST-PORT":
		return "DST-PORT", true
	default:
		return "", false
	}
}

func normalizeRulePayload(ruleType, payload string) (string, bool) {
	if !validRuleText(payload) {
		return "", false
	}
	if ruleType == "GEOIP" {
		return payload, ir.ValidGEOIPIdentifier(payload)
	}
	if ruleType == "DST-PORT" {
		first, last, isRange := strings.Cut(payload, "-")
		start, err := strconv.ParseUint(strings.TrimSpace(first), 10, 16)
		if err != nil || start == 0 {
			return "", false
		}
		if !isRange {
			return strconv.FormatUint(start, 10), true
		}
		end, err := strconv.ParseUint(strings.TrimSpace(last), 10, 16)
		if err != nil || end < start {
			return "", false
		}
		return strconv.FormatUint(start, 10) + "-" + strconv.FormatUint(end, 10), true
	}
	if ruleType != "IP-CIDR" && ruleType != "IP-CIDR6" {
		return payload, true
	}
	prefix, err := netip.ParsePrefix(payload)
	if err != nil {
		return "", false
	}
	if ruleType == "IP-CIDR6" {
		return payload, prefix.Addr().Is6()
	}
	return payload, prefix.Addr().Is4()
}

func validRuleText(payload string) bool {
	return payload != "" && !strings.ContainsRune(payload, ',') && !strings.ContainsFunc(payload, ir.InvalidTextRune)
}

func addRemoteRule(item string, rs iniRuleset, addRule func(ir.Rule) error) error {
	switch rs.kind {
	case "clash-domain":
		if !validRuleText(item) {
			return Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "invalid Clash domain ruleset entry"}
		}
		kind := "DOMAIN"
		if strings.HasPrefix(item, "+.") {
			kind, item = "DOMAIN-SUFFIX", strings.TrimPrefix(item, "+.")
		}
		if item == "" || strings.HasPrefix(item, ".") || strings.ContainsAny(item, "*+") {
			return Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "unsupported Clash domain wildcard"}
		}
		return addRule(ir.Rule{Type: kind, Payload: item, Target: rs.group})
	case "clash-ipcidr":
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			return Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "invalid Clash IP CIDR ruleset entry"}
		}
		kind := "IP-CIDR"
		if prefix.Addr().Is6() {
			kind = "IP-CIDR6"
		}
		return addRule(ir.Rule{Type: kind, Payload: item, Target: rs.group})
	default:
		return parseClassicRuleLine(item, rs.group, addRule)
	}
}

func parseClassicRuleLine(line, group string, addRule func(ir.Rule) error) error {
	line = trimRuleLine(line)
	if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "//") {
		return nil
	}
	// A whitespace-delimited marker starts a comment. Characters that are
	// part of a payload, such as the slashes in a URL, stay untouched.
	afterSpace := false
	for i, ch := range line {
		if afterSpace && (ch == '#' || ch == ';' || strings.HasPrefix(line[i:], "//")) {
			line = strings.TrimSpace(line[:i])
			break
		}
		afterSpace = unicode.IsSpace(ch)
	}
	p := strings.Split(line, ",")
	if strings.EqualFold(strings.TrimSpace(p[0]), "MATCH") || strings.EqualFold(strings.TrimSpace(p[0]), "FINAL") {
		return addRule(ir.Rule{Type: "MATCH", Target: group})
	}
	if len(p) < 2 {
		return Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "invalid classic ruleset entry"}
	}
	t, ok := normalizeRuleType(p[0])
	if !ok {
		return Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "unsupported classic ruleset rule type"}
	}
	payload, valid := normalizeRulePayload(t, strings.TrimSpace(p[1]))
	if !valid {
		return Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "invalid classic ruleset entry"}
	}
	nr := false
	for _, x := range p[2:] {
		if strings.EqualFold(strings.TrimSpace(x), "no-resolve") {
			nr = true
		}
	}
	return addRule(ir.Rule{Type: t, Payload: payload, Target: group, NoResolve: nr})
}

var clashPayloadKey = regexp.MustCompile(`(?m)^\s*\{?\s*["']?payload["']?\s*:`)

type rulesetReader struct {
	ctx context.Context
	r   *bytes.Reader
}

func (r rulesetReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func parseClashPayloadItems(ctx context.Context, body []byte) ([]string, error) {
	body = bytes.TrimPrefix(body, []byte("\uFEFF"))
	var doc struct {
		Payload *[]string `yaml:"payload"`
	}
	decoder := yaml.NewDecoder(rulesetReader{ctx, bytes.NewReader(body)})
	err := decoder.Decode(&doc)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil && doc.Payload != nil {
		var extra yaml.Node
		if nextErr := decoder.Decode(&extra); nextErr != io.EOF {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "Clash ruleset must contain a single YAML document"}
		}
		out := make([]string, 0, len(*doc.Payload))
		for _, item := range *doc.Payload {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if t := strings.Trim(strings.TrimSpace(item), `"'`); t != "" {
				out = append(out, t)
			}
		}
		return out, nil
	}
	if err == nil {
		var root yaml.Node
		if yaml.NewDecoder(rulesetReader{ctx, bytes.NewReader(body)}).Decode(&root) == nil && len(root.Content) > 0 && root.Content[0].Kind == yaml.MappingNode {
			return nil, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "invalid Clash ruleset payload"}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if clashPayloadKey.Match(body) {
		return nil, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "invalid Clash ruleset payload"}
	}
	if err != nil && strings.HasPrefix(strings.TrimSpace(string(body)), "{") {
		return nil, Error{Status: http.StatusBadRequest, Code: "config_invalid", Detail: "invalid Clash ruleset payload"}
	}
	var out []string
	for line := range strings.SplitSeq(strings.ReplaceAll(string(body), "\r", ""), "\n") {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line = trimRuleLine(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "payload:") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "-"))
		line = strings.Trim(line, `"'`)
		if line != "" {
			out = append(out, line)
		}
	}
	return out, nil
}

func parseINIGroup(v string) (iniGroup, bool) {
	parts := strings.Split(strings.TrimSpace(v), "`")
	if len(parts) < 3 {
		return iniGroup{}, false
	}
	g := iniGroup{name: strings.TrimSpace(parts[0]), typ: strings.ToLower(strings.TrimSpace(parts[1]))}
	rest := parts[2:]
	switch g.typ {
	case "url-test", "fallback", "load-balance":
		if len(rest) < 3 {
			return iniGroup{}, false
		}
		g.url = strings.TrimSpace(rest[len(rest)-2])
		opt := strings.Split(rest[len(rest)-1], ",")
		if len(opt) > 3 || g.url == "" {
			return iniGroup{}, false
		}
		var err error
		if g.interval, err = strconv.Atoi(strings.TrimSpace(opt[0])); err != nil || g.interval <= 0 {
			return iniGroup{}, false
		}
		if len(opt) > 1 && strings.TrimSpace(opt[1]) != "" {
			seconds, err := strconv.Atoi(strings.TrimSpace(opt[1]))
			if err != nil || seconds <= 0 || seconds > int(^uint(0)>>1)/1000 {
				return iniGroup{}, false
			}
			g.timeout = seconds * 1000
		}
		if len(opt) > 2 && strings.TrimSpace(opt[2]) != "" {
			if g.tolerance, err = strconv.Atoi(strings.TrimSpace(opt[2])); err != nil || g.tolerance < 0 {
				return iniGroup{}, false
			}
		}
		rest = rest[:len(rest)-2]
	case "select":
	default:
		return iniGroup{}, false
	}
	for _, m := range rest {
		if m = strings.TrimSpace(m); m != "" {
			g.members = append(g.members, m)
		}
	}
	return g, g.name != "" && len(g.members) > 0
}

func wrapFetch(what string, err error) error {
	var ne netguard.Error
	if errors.As(err, &ne) {
		return Error{Status: ne.Status, Code: ne.Code, Detail: what + " fetch failed"}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return Error{Status: http.StatusBadGateway, Code: "upstream_error", Detail: what + " fetch failed"}
}

func (c *Compiler) fetch(ctx context.Context, u string, limit int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.flightsMu.Lock()
	if body, ok := c.cache.get(u); ok {
		c.flightsMu.Unlock()
		return sizedRuleBody(body, limit)
	}
	flight := c.flights[u]
	if flight == nil {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.fetchTimeout)
		flight = &ruleFetch{done: make(chan struct{}), cancel: cancel}
		c.flights[u] = flight
		go c.runFetch(fetchCtx, u, flight)
	}
	flight.waiters++
	c.flightsMu.Unlock()

	select {
	case <-ctx.Done():
		c.flightsMu.Lock()
		if c.flights[u] == flight {
			flight.waiters--
			if flight.waiters == 0 {
				delete(c.flights, u)
				flight.cancel()
			}
		}
		c.flightsMu.Unlock()
		return nil, ctx.Err()
	case <-flight.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if flight.err != nil {
			return nil, flight.err
		}
		return sizedRuleBody(flight.body, limit)
	}
}

func (c *Compiler) runFetch(ctx context.Context, url string, flight *ruleFetch) {
	defer flight.cancel()
	res, err := c.fetcher.Fetch(ctx, url, netguard.UADefault)
	if err == nil {
		err = ctx.Err()
	}
	var body []byte
	if err == nil {
		body, err = sizedRuleBody(res.Body, MaxRuleListBytes)
	}
	c.flightsMu.Lock()
	defer c.flightsMu.Unlock()
	if c.flights[url] == flight {
		if err == nil {
			c.cache.put(url, body)
		}
		delete(c.flights, url)
	}
	flight.body, flight.err = body, err
	close(flight.done)
}

func sizedRuleBody(body []byte, limit int) ([]byte, error) {
	if len(body) > limit {
		return nil, netguard.Error{Code: "response_too_large", Status: http.StatusBadGateway}
	}
	return body, nil
}

// ---------- bounded LRU ----------

type lruEntry struct {
	key     string
	val     []byte
	expires time.Time
}

type lruCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	ttl        time.Duration
	bytes      int64
	ll         *list.List
	items      map[string]*list.Element
}

func newLRU(maxEntries int, maxBytes int64, ttl time.Duration) *lruCache {
	if maxEntries <= 0 {
		maxEntries = 128
	}
	if maxBytes <= 0 {
		maxBytes = 32 << 20
	}
	return &lruCache{maxEntries: maxEntries, maxBytes: maxBytes, ttl: ttl, ll: list.New(), items: map[string]*list.Element{}}
}

func (c *lruCache) get(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[k]
	if !ok {
		return nil, false
	}
	e := el.Value.(*lruEntry)
	if time.Now().After(e.expires) {
		c.remove(el)
		return nil, false
	}
	c.ll.MoveToFront(el)
	return e.val, true
}

func (c *lruCache) put(k string, v []byte) {
	if int64(len(v)) > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		c.remove(el)
	}
	c.items[k] = c.ll.PushFront(&lruEntry{key: k, val: v, expires: time.Now().Add(c.ttl)})
	c.bytes += int64(len(v))
	for (c.ll.Len() > c.maxEntries || c.bytes > c.maxBytes) && c.ll.Len() > 0 {
		c.remove(c.ll.Back())
	}
}

func (c *lruCache) remove(el *list.Element) {
	e := el.Value.(*lruEntry)
	c.ll.Remove(el)
	delete(c.items, e.key)
	c.bytes -= int64(len(e.val))
}
