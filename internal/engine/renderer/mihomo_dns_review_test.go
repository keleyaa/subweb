package renderer

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/ir"
	"github.com/keleyaa/subweb/internal/engine/parser"
	"go.yaml.in/yaml/v3"
)

func TestSynthesizedFakeIPCaseR34(t *testing.T) {
	d := ir.SemanticDNS{HasSourceDNS: true, EnhancedMode: " Fake-IP ", FakeIPRange: "198.19.0.1/16", FakeIPFilter: []string{"*.home"}}
	node, err := buildMihomoDNSNode(ir.CompiledPlan{DNS: d}, ir.TargetClashR, ir.ConversionOptions{Preserve: true})
	var got map[string]any
	if err != nil || node.Decode(&got) != nil || got["enhanced-mode"] != "Fake-IP" || got["fake-ip-range"] != d.FakeIPRange || !reflect.DeepEqual(got["fake-ip-filter"], []any{"*.home"}) {
		t.Fatalf("lost synthesized fake-ip settings: %v, %v", got, err)
	}
}

func TestMihomoPreservesSourceFinalAndPolicy(t *testing.T) {
	input := `{"outbounds":[{"type":"trojan","tag":"node","server":"proxy.example","server_port":443,"password":"pw"}],
		"dns":{"servers":[
			{"type":"udp","tag":"final","server":"192.0.2.1"},
			{"type":"https","tag":"remote","server":"dns.example","detour":"node"}],
			"final":"final",
			"rules":[{"domain_suffix":["cn"],"server":"remote"}]}}`
	profile, err := parser.ParseSubscription([]byte(input), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	plan := ir.CompiledPlan{Target: ir.TargetClash, Nodes: profile.Nodes, DNS: profile.DNS}
	body, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetClash, Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		DNS struct {
			Nameserver []string            `yaml:"nameserver"`
			Policy     map[string][]string `yaml:"nameserver-policy"`
		} `yaml:"dns"`
	}
	if err := yaml.Unmarshal(body, &config); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(config.DNS.Nameserver, []string{"192.0.2.1#DIRECT"}) {
		t.Fatalf("source final server was not retained: %s", body)
	}
	if !reflect.DeepEqual(config.DNS.Policy["+.cn"], []string{"https://dns.example/dns-query#node"}) {
		t.Fatalf("source domain policy was overridden: %s", body)
	}
	if _, ok := config.DNS.Policy["+.local"]; ok {
		t.Fatalf("generated policy overrides the source final server: %s", body)
	}
	if path := os.Getenv("SUBWEB_MIHOMO_DNS_DUMP"); path != "" {
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMihomoPolicyPrefersSourceWhenSplitDefaultsAreUsed(t *testing.T) {
	direct := ir.DNSServer{Type: "udp", Host: "192.0.2.1"}
	remote := ir.DNSServer{Type: "udp", Host: "192.0.2.2"}
	dns := ir.SemanticDNS{
		DirectServers: []ir.DNSServer{direct},
		RemoteServers: []ir.DNSServer{remote},
		Policies: []ir.DNSPolicyRule{{
			MatchType: "domain_suffix", Pattern: "cn", Servers: []ir.DNSServer{remote},
		}},
	}
	policies, err := buildMihomoPolicyPairs(ir.CompiledPlan{DNS: dns}, ir.TargetClash, []string{"192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(policies) != 2 || policies[0].Key != "+.cn" ||
		!reflect.DeepEqual(policies[0].Val, []string{"192.0.2.2"}) ||
		policies[1].Key != "+.local" {
		t.Fatalf("source policy did not take precedence: %#v", policies)
	}
}

func TestMihomoUsesSystemMarkerForSingBoxLocalDNS(t *testing.T) {
	profile, err := parser.ParseSubscription([]byte(`{"outbounds":[{"type":"trojan","tag":"node","server":"proxy.example","server_port":443,"password":"pw"}],"dns":{"servers":[{"type":"local","tag":"local"}]}}`), ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	plan := ir.CompiledPlan{Target: ir.TargetClash, Nodes: profile.Nodes, DNS: profile.DNS}
	body, _, err := Render(plan, ir.ConversionOptions{Target: ir.TargetClash, Preserve: true})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		DNS struct {
			Nameserver []string `yaml:"nameserver"`
		} `yaml:"dns"`
	}
	if err := yaml.Unmarshal(body, &config); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(config.DNS.Nameserver, []string{"system"}) || strings.Contains(string(body), "system://#") {
		t.Fatalf("local DNS was not converted to Mihomo system DNS: %s", body)
	}
}
