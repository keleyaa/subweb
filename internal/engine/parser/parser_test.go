package parser

import (
	"encoding/base64"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestSubscriptionNodeLimitWarning(t *testing.T) {
	for _, tc := range []struct{ format, header, node, sep, tail string }{
		{"mihomo", "proxies:\n", "  - {name: NODE, type: trojan, server: example.com, port: 443, password: p}", "\n", "\n  - null"},
		{"surge", "[Proxy]\n", "NODE = trojan, example.com, 443, password=p", "\n", "\nlocal = direct"},
		{"uri", "", "trojan://p@example.com:443#NODE", "\n", "\n# trailing comment"},
		{"singbox", `{"outbounds":[`, `{"type":"trojan","tag":"NODE","server":"example.com","server_port":443,"password":"p"}`, ",", `,{"type":"direct"}]}`},
	} {
		nodes := make([]string, 5001)
		for i := range nodes {
			nodes[i] = strings.Replace(tc.node, "NODE", "n"+strconv.Itoa(i+1), 1)
		}
		for _, count := range []int{4999, 5000, 5001} {
			t.Run(tc.format+"/"+strconv.Itoa(count), func(t *testing.T) {
				body := tc.header + strings.Join(nodes[:count], tc.sep) + tc.tail
				profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
				want := min(count, 5000)
				if err != nil || profile.Meta.Format != tc.format || len(profile.Nodes) != want {
					t.Fatalf("format=%q nodes=%d err=%v", profile.Meta.Format, len(profile.Nodes), err)
				}
				if last := profile.Nodes[want-1].Name; last != "n"+strconv.Itoa(want) {
					t.Errorf("last node = %q", last)
				}
				got := profile.Meta.Warnings
				if count <= 5000 && len(got) != 0 || count > 5000 && (len(got) != 1 || got[0] != "node limit reached") {
					t.Errorf("warnings=%q for %d input nodes", got, count)
				}
			})
		}
	}
}

func TestParseMihomoSnellMieruWireGuardPeersAndBase64Title(t *testing.T) {
	yamlBody := `
proxies:
  - name: Snell-1
    type: snell
    server: sn.example.com
    port: 9443
    psk: my-snell-psk
    version: 4
    obfs-opts:
      mode: tls
      host: sn.example.com
  - name: Mieru-1
    type: mieru
    server: mr.example.com
    port-range: "2012-2022"
    transport: TCP
    username: u1
    password: p1
  - name: WG-Peers
    type: wireguard
    ip: 172.16.0.2
    private-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
    peers:
      - server: wg.example.com
        port: 51820
        public-key: BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=
        reserved: [1, 2, 3]
`
	titleB64 := "base64:" + base64.StdEncoding.EncodeToString([]byte("测试机场"))
	prof, err := ParseSubscription([]byte(yamlBody), ir.SourceMeta{ProfileTitle: titleB64})
	if err != nil {
		t.Fatal(err)
	}
	if prof.Meta.ProfileTitle != "测试机场" {
		t.Fatalf("expected decoded base64 HTTP Profile-Title, got %q", prof.Meta.ProfileTitle)
	}
	if len(prof.Nodes) != 3 {
		t.Fatalf("expected 3 nodes, got %d (warnings: %v)", len(prof.Nodes), prof.Meta.Warnings)
	}
	if prof.Nodes[0].Password != "my-snell-psk" {
		t.Fatalf("snell psk lost: %+v", prof.Nodes[0])
	}
	if prof.Nodes[1].Ports != "2012-2022" {
		t.Fatalf("mieru port-range lost: %+v", prof.Nodes[1])
	}
	if prof.Nodes[2].Server != "wg.example.com" || prof.Nodes[2].Port != 51820 || len(prof.Nodes[2].Reserved) != 3 {
		t.Fatalf("wireguard peers not extracted: %+v", prof.Nodes[2])
	}
}

func TestSingBoxWireGuardPeersAndWebSocketHeaders(t *testing.T) {
	body := `{
  "endpoints": [{"type":"wireguard", "tag":"wg", "private_key":"private", "mtu":1420,
    "address":["10.0.0.2/32"], "peers":[
      {"address":"one.example", "port":51820, "public_key":"one", "allowed_ips":["10.1.0.0/16"], "reserved":[1,2,3]},
      {"address":"two.example", "port":51821, "public_key":"two", "pre_shared_key":"shared", "allowed_ips":["10.2.0.0/16"]}
    ]}],
  "outbounds": [{"type":"vless", "tag":"ws", "server":"proxy.example", "server_port":443,
    "uuid":"example", "transport":{"type":"ws", "headers":{"host":"front.example", "Authorization":"token"}}}]
}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if len(profile.Nodes) != 2 {
		t.Fatalf("expected two nodes, got %d", len(profile.Nodes))
	}
	ws, wg := profile.Nodes[0], profile.Nodes[1]
	if ws.Transport.Host != "front.example" || ws.Transport.Headers["Authorization"] != "token" {
		t.Fatalf("websocket headers lost: %+v", ws.Transport)
	}
	if wg.MTU != 1420 || wg.Server != "one.example" || !reflect.DeepEqual(wg.Reserved, []uint8{1, 2, 3}) || len(wg.Peers) != 2 {
		t.Fatalf("wireguard endpoint lost fields: %+v", wg)
	}
	if !reflect.DeepEqual(wg.Peers[0].AllowedIPs, []string{"10.1.0.0/16"}) || wg.Peers[1].PreSharedKey != "shared" {
		t.Fatalf("wireguard peer fields lost: %+v", wg.Peers)
	}
}

func TestSingBoxDNSRulePreservesSimpleDomainPolicies(t *testing.T) {
	body := `{"outbounds":[{"type":"vless","tag":"node","server":"proxy.example","server_port":443}],
"dns":{"servers":[{"type":"https","tag":"private","server":"dns.example","detour":"direct"}],
"rules":[{"domain_suffix":["corp.example"],"server":"private"},
{"domain_suffix":["conditional.example"],"network":"wifi","server":"private"}]}}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if len(profile.DNS.DirectServers) != 1 || profile.DNS.DirectServers[0].Detour != "direct" || len(profile.DNS.Policies) != 1 {
		t.Fatalf("DNS semantics lost: %+v", profile.DNS)
	}
	policy := profile.DNS.Policies[0]
	if policy.MatchType != "domain_suffix" || policy.Pattern != "corp.example" || policy.Servers[0].Host != "dns.example" {
		t.Fatalf("unexpected DNS policy: %+v", policy)
	}
}

func TestSingBoxDNSWarnsAboutUnpreservedSemantics(t *testing.T) {
	body := `{"outbounds":[{"type":"vless","tag":"node","server":"proxy.example","server_port":443}],
	"dns":{"servers":[{"type":"https","tag":"dns","server":"dns.example","domain_resolver":"bootstrap"}],
	"rules":[{"domain_suffix":"corp.example","network":"wifi","server":"dns"}],"final":"missing"}}`
	profile, err := ParseSubscription([]byte(body), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if len(profile.Meta.Warnings) != 3 || len(profile.DNS.Policies) != 0 || profile.DNS.FinalServer != nil {
		t.Fatalf("unsupported semantics not reported: %+v, %+v", profile.Meta.Warnings, profile.DNS)
	}
}

func TestShareURIDecodedText(t *testing.T) {
	b64 := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, tc := range []struct{ link, name, password string }{
		{"ss://" + b64("aes-256-gcm:p\xff") + "@example.com:443#a%FFb", "a�b", "p�"},
		{"ssr://" + b64("example.com:443:origin:aes-256-gcm:plain:"+b64("p\xff")+"/?remarks="+b64("caf\xe9")), "caf�", "p�"},
		{"socks5://" + b64("user:p\xff") + "@example.com:1080#%E4%BD%A0", "你", "p�"},
		{"trojan://user:p%FF@example.com:443#caf%E9", "caf�", "user:p�"},
	} {
		node, err := ParseShareURI(tc.link)
		if err != nil || node.Name != tc.name || node.Password != tc.password {
			t.Errorf("unexpected decoded fields for %s: name=%q err=%v", strings.SplitN(tc.link, ":", 2)[0], node.Name, err)
		}
	}
}

func TestShareURIFragmentIsDecodedOnce(t *testing.T) {
	node, err := ParseShareURI("vless://id@proxy.example:443#%252Fnode")
	if err != nil {
		t.Fatal(err)
	}
	if node.Name != "%2Fnode" {
		t.Fatalf("fragment decoded more than once: %q", node.Name)
	}
}

func TestRejectInvalidURIAndSurgePorts(t *testing.T) {
	vmess := base64.StdEncoding.EncodeToString([]byte(`{"add":"proxy.example","port":"70000","id":"id"}`))
	ssr := base64.RawURLEncoding.EncodeToString([]byte("proxy.example:0:origin:aes-128-gcm:plain:cGFzcw"))
	for _, input := range []string{"vmess://" + vmess, "ssr://" + ssr, "[Proxy]\nnode = http, proxy.example, -1"} {
		p, err := ParseSubscription([]byte(input), ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 0 || p.RejectedCount != 1 || len(p.Rejected) != 1 || p.Rejected[0].Name == "" || !strings.Contains(p.Rejected[0].Reason, "端口") {
			t.Errorf("invalid port must reject exactly one named node: %+v %v", p.Rejected, err)
		}
	}
}

func TestBase64SubscriptionBOM(t *testing.T) {
	const bom = "\uFEFF"
	for _, tc := range []struct {
		name, text string
		count      int
	}{
		{"ini", "[Proxy]\nfirst = trojan, a.example, 443, password=test", 1},
		{"ini multiple", "[Proxy]\nfirst = trojan, a.example, 443, password=test\nsecond = trojan, b.example, 443, password=test", 2},
		{"uri", "trojan://test@a.example:443#first", 1},
		{"uri multiple", "trojan://test@a.example:443#first\ntrojan://test@b.example:443#second", 2},
		{"singbox", `{"outbounds":[{"type":"trojan","server":"a.example","server_port":443,"password":"test","tag":"first"}]}`, 1},
		{"yaml", "proxies:\n  - {name: first, type: trojan, server: a.example, port: 443, password: test}", 1},
		{"metadata", "# profile-title: demo\ntrojan://test@a.example:443#first", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, err := ParseSubscription([]byte(tc.text), ir.SourceMeta{})
			if err != nil || len(want.Nodes) != tc.count || want.Nodes[0].Name != "first" {
				t.Fatalf("plain source count=%d err=%v", len(want.Nodes), err)
			}
			encode := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
			cases := map[string]string{
				"base64": encode(tc.text), "outer BOM": bom + encode(tc.text),
				"outer whitespace and BOM": " \t" + bom + bom + encode(tc.text),
			}
			for label, prefix := range map[string]string{
				"single": bom, "double": bom + bom, "space": " " + bom,
				"tab": "\t" + bom, "mixed": "\t" + bom + " " + bom + "\r\n" + bom,
			} {
				cases[label] = prefix + tc.text
				cases["encoded "+label] = encode(prefix + tc.text)
			}
			lines := strings.ReplaceAll(tc.text, "\n", "\r\n"+bom+bom)
			cases["line BOM"] = lines
			cases["encoded line BOM"] = encode(lines)
			for label, value := range cases {
				got, err := ParseSubscription([]byte(value), ir.SourceMeta{})
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("%s differs from plain source, count=%d err=%v", label, len(got.Nodes), err)
				}
			}
		})
	}
}

func TestBase64SubscriptionInlineMetadata(t *testing.T) {
	body := "# profile-title: Example\n# subscription-userinfo: upload=2; download=3; total=10\nvless://id@proxy.example:443#Node\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	profile, err := ParseSubscription([]byte(encoded), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if profile.Meta.ProfileTitle != "Example" || profile.Meta.UsedBytes != 5 || profile.Meta.TotalBytes != 10 {
		t.Fatalf("inline metadata lost: %+v", profile.Meta)
	}
}

func TestDirectOnlyPoolWithHosts(t *testing.T) {
	for _, hosts := range []string{"hosts: {a.example: 192.0.2.1}", "  hosts: {a.example: 192.0.2.1}"} {
		source := "dns:\n  direct-nameserver: [192.0.2.53]\n" + hosts
		p, err := ParseSubscription([]byte(source), ir.SourceMeta{})
		if err != nil || !p.DNS.NativeDirectOnly {
			t.Errorf("hosts changed resolver priority: %v, %v", p.DNS.NativeDirectOnly, err)
		}
		merged := MergeProfiles([]ir.Profile{p})
		if !merged.DNS.NativeDirectOnly || merged.DNS.Hosts["a.example"] != "192.0.2.1" {
			t.Fatalf("missing direct-only pool or hosts after merge: %+v", merged.DNS)
		}
		merged.DNS.Hosts["a.example"] = "192.0.2.2"
		if p.DNS.Hosts["a.example"] != "192.0.2.1" {
			t.Error("merged hosts alias source")
		}
	}
}

func TestMergeProfilesCopiesFlatAllowedIPs(t *testing.T) {
	src := ir.Profile{Nodes: []ir.ProxyNode{
		{Protocol: ir.ProtoWireGuard, FlatAllowedIPs: []string{"10.0.0.0/8"}},
		{Protocol: ir.ProtoWireGuard, FlatAllowedIPs: []string{}},
		{Protocol: ir.ProtoWireGuard},
	}}
	merged := MergeProfiles([]ir.Profile{src})
	merged.Nodes[0].FlatAllowedIPs[0] = "192.0.2.0/24"
	if src.Nodes[0].FlatAllowedIPs[0] != "10.0.0.0/8" || merged.Nodes[1].FlatAllowedIPs == nil || merged.Nodes[2].FlatAllowedIPs != nil {
		t.Fatal("merged flat WireGuard restrictions alias the source or lost presence")
	}
}

func TestMergeProfilesUsesValidTrafficHeader(t *testing.T) {
	profiles := []ir.Profile{
		{Meta: ir.SourceMeta{SubscriptionUserinfo: "unparseable"}},
		{Meta: ir.SourceMeta{SubscriptionUserinfo: "upload=2; download=3; total=10"}},
	}
	merged := MergeProfiles(profiles)
	if merged.Meta.SubscriptionUserinfo != profiles[1].Meta.SubscriptionUserinfo || merged.Meta.UsedBytes != 5 {
		t.Fatalf("wrong merged traffic information: %+v", merged.Meta)
	}
}

func TestYAMLAliasBombRejected(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("a: &a [1,2]\n")
	for i := 0; i < 2100; i++ {
		sb.WriteString("x")
		sb.WriteString(strings.Repeat("a", 1))
		sb.WriteString(": *a\n")
	}
	sb.WriteString("proxies: []\n")
	if _, err := validateYAMLAST(t.Context(), []byte(sb.String())); err == nil {
		t.Fatal("expected excessive YAML aliases to be rejected")
	}
}

func TestSubscriptionBOMEmpty(t *testing.T) {
	for _, s := range []string{"\uFEFF", "\uFEFF \t\r\n", " \t\uFEFF \uFEFF ", " \r\n\t"} {
		if _, err := ParseSubscription([]byte(s), ir.SourceMeta{}); !errors.Is(err, ErrEmptySubscription) {
			t.Errorf("plain %q: %v", s, err)
		}
		encoded := base64.StdEncoding.EncodeToString([]byte(s))
		if _, err := ParseSubscription([]byte(encoded), ir.SourceMeta{}); !errors.Is(err, ErrUnrecognizedFormat) {
			t.Errorf("encoded %q: %v", s, err)
		}
	}
}

func TestIndentedBOMPreservesValuesAndInput(t *testing.T) {
	const body = "proxies:\n  \uFEFF- {name: 'a\uFEFFb', type: trojan, server: a.example, port: 443, password: 'p\uFEFFq'}\n"
	for _, s := range []string{body, base64.StdEncoding.EncodeToString([]byte(body))} {
		raw := []byte(s)
		p, err := ParseSubscription(raw, ir.SourceMeta{})
		if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Name != "a\uFEFFb" || p.Nodes[0].Password != "p\uFEFFq" || string(raw) != s {
			t.Errorf("unexpected input or value change: %v", err)
		}
	}
}

func TestYAMLBOMScalarAndStructure(t *testing.T) {
	const bom = "\uFEFF"
	const node = "proxies:\n  - type: trojan\n    server: n.example\n    port: 443\n    password: test\n    name: "
	for _, tc := range []struct{ name, input, want string }{
		{"literal", node + "|-\n      " + bom + "Alpha\n", bom + "Alpha"},
		{"literal newline", node + "|\n      " + bom + "Alpha\n", bom + "Alpha\n"},
		{"literal middle", node + "|-\n      Alpha\n      " + bom + "Beta\n      Gamma\n", "Alpha\n" + bom + "Beta\nGamma"},
		{"folded", node + ">-\n      " + bom + "Alpha\n      Beta\n", bom + "Alpha Beta"},
		{"folded middle", node + ">\n      Alpha\n      " + bom + "Beta\n", "Alpha " + bom + "Beta\n"},
		{"single quoted", node + "'" + bom + "Alpha'\n", bom + "Alpha"},
		{"double quoted", node + "\"" + bom + "Alpha\"\n", bom + "Alpha"},
		{"list", strings.Replace(node, "  -", "  "+bom+"-", 1) + "Alpha\n", "Alpha"},
		{"mapping key", strings.Replace(node, "    name:", "    "+bom+"name:", 1) + "Alpha\n", "Alpha"},
		{"rules", node + "Alpha\nrules:\n  " + bom + "- MATCH,DIRECT\n", "Alpha"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, input := range []string{tc.input, base64.StdEncoding.EncodeToString([]byte(tc.input))} {
				buf := []byte(input)
				p, err := ParseSubscription(buf, ir.SourceMeta{})
				if err != nil || len(p.Nodes) != 1 || string(buf) != input {
					t.Fatalf("parse: %v, count=%d, mutated=%t", err, len(p.Nodes), string(buf) != input)
				}
				if p.Nodes[0].Name != tc.want {
					t.Errorf("name=%q want=%q", p.Nodes[0].Name, tc.want)
				}
			}
		})
	}
	// Source rules are not part of the node IR. Check that the repaired AST
	// has a list even if the unrepaired document parsed as a scalar.
	raw := []byte(node + "Alpha\nrules:\n  " + bom + "- MATCH,DIRECT\n")
	root, err := subscriptionYAML(t.Context(), raw, cleanSubscriptionBody(raw))
	var config struct{ Rules []string }
	if err != nil || root.Decode(&config) != nil || len(config.Rules) != 1 || config.Rules[0] != "MATCH,DIRECT" {
		t.Fatalf("rule list was not restored: %v", err)
	}
}

func TestSingBoxPredefinedAddresses(t *testing.T) {
	const src = `{"outbounds":[],"dns":{"servers":[{"type":"udp","tag":"plain","server":"192.0.2.1"},
 {"type":"hosts","tag":"static","predefined":{"a.example":["bad","192.0.2.11","2001:db8::1","fe80::1%en0"],"b.example":false,"c.example":[]}},
 {"type":"hosts","tag":"conflict","predefined":{"a.example":"192.0.2.99"}}]}}`
	p, err := ParseSubscription([]byte(src), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.DNS.DroppedResolvers || p.DNS.LostFinalResolver || len(p.DNS.Hosts) != 1 || p.DNS.Hosts["a.example"] != "192.0.2.11,2001:db8::1" {
		t.Errorf("invalid or conflicting values were not dropped: %+v", p.DNS)
	}
	missing, err := ParseSubscription([]byte(`{"outbounds":[],"dns":{"servers":[{"type":"dhcp","tag":"office"}]}}`), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	for _, sources := range [][]ir.Profile{{missing, p}, {p, missing}} {
		dns := MergeProfiles(sources).DNS
		if !dns.LostFinalResolver || dns.FinalServer == nil || dns.FinalServer.Host != "192.0.2.1" {
			t.Error("missing final masked the usable resolver or lost its diagnostic")
		}
	}
}
