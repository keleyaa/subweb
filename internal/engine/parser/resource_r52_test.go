package parser

import (
	"encoding/base64"
	"fmt"
	"github.com/keleyaa/subweb/internal/engine/ir"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestR52MalformedNodeIsolation(t *testing.T) {
	goodY := "proxies:\n"
	for i := range 10 {
		goodY += fmt.Sprintf(" - {name: good%d, type: trojan, server: proxy.example, port: 443, password: p}\n", i)
	}
	goodS := "[Proxy]\n"
	for i := range 10 {
		goodS += fmt.Sprintf("good%d = trojan, proxy.example, 443, password=p\n", i)
	}
	goodJ := ""
	for i := range 10 {
		goodJ += fmt.Sprintf("{\"type\":\"trojan\",\"tag\":\"good%d\",\"server\":\"proxy.example\",\"server_port\":443,\"password\":\"p\"},", i)
	}
	fixtures := map[string]string{
		"yaml-name":   goodY + " - {name: !!binary /+8=, type: trojan, server: proxy.example, port: 443, password: p}\n",
		"yaml-obfs":   goodY + " - {name: bad, type: snell, server: proxy.example, port: 443, psk: p, obfs-opts: {host: '" + strings.Repeat("x", 65537) + "'}}\n",
		"surge-obfs":  goodS + "bad = snell, proxy.example, 443, psk=p, obfs=http, obfs-host=" + strings.Repeat("x", 65537) + "\n",
		"surge-h2":    goodS + "bad = vmess, proxy.example, 443, username=00000000-0000-4000-8000-000000000001, transport=h2, host=\"" + strings.Repeat("a,", 65) + "a\"\n",
		"json-plugin": "{\"outbounds\":[" + goodJ + "{\"type\":\"shadowsocks\",\"tag\":\"bad\",\"server\":\"proxy.example\",\"server_port\":443,\"method\":\"aes-128-gcm\",\"password\":\"p\",\"plugin\":\"v2ray-plugin\",\"plugin_opts\":\"" + strings.Repeat("a=b;", 65) + "\"}]}",
		"json-obfs":   "{\"outbounds\":[" + goodJ + "{\"type\":\"snell\",\"tag\":\"bad\",\"server\":\"proxy.example\",\"server_port\":443,\"psk\":\"p\",\"obfs_mode\":\"http\",\"obfs_host\":\"" + strings.Repeat("x", 65537) + "\"}]}",
	}
	for name, raw := range fixtures {
		t.Run(name, func(t *testing.T) {
			p, e := ParseSubscriptionContext(t.Context(), []byte(raw), ir.SourceMeta{})
			if e != nil || len(p.Nodes) != 10 {
				t.Fatalf("nodes=%d err=%v", len(p.Nodes), e)
			}
		})
	}
}
func TestR52VMessJunk(t *testing.T) {
	s := "vmess://" + base64.StdEncoding.EncodeToString([]byte("{\"v\":\"2\",\"junk\":["+strings.Repeat("{},", 40000)+"{}]}"))
	if _, err := parseVMess(t.Context(), s); err == nil {
		t.Fatal("nested vmess accepted")
	}
}
func TestR52DecodedJSON(t *testing.T) {
	for _, key := range []string{"dns", "outbounds", "endpoints"} {
		t.Run(key, func(t *testing.T) {
			raw := "{\"" + key + "\":[" + strings.Repeat("{},", 40000) + "{}]}"
			start := time.Now()
			_, err := parseSingBox(t.Context(), []byte(raw), ir.SourceMeta{})
			if err == nil {
				t.Fatal("decoded area not bounded")
			}
			t.Logf("elapsed=%s", time.Since(start))
		})
	}
}

func TestR52VMessEncodedPreflight(t *testing.T) {
	raw := "vmess://" + strings.Repeat("A", 1600000)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := parseVMess(t.Context(), raw)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("oversize encoded VMess accepted")
	}
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("allocated=%d", allocated)
	if allocated > 64<<10 {
		t.Fatal("oversize VMess decoded before its size check")
	}
}
func TestR52DNSTopLevelLoss(t *testing.T) {
	raw := []byte("{\"outbounds\":[{\"type\":\"trojan\",\"tag\":\"n\",\"server\":\"p.example\",\"server_port\":443,\"password\":\"p\"}],\"dns\":{\"servers\":[{\"type\":\"udp\",\"tag\":\"dns\",\"server\":\"1.1.1.1\",\"detour\":\"direct\"}],\"client_subnet\":\"192.0.2.0/24\"}}")
	p, err := ParseSubscriptionContext(t.Context(), raw, ir.SourceMeta{})
	if err != nil {
		t.Fatal(err)
	}
	p.Meta.FinalizeWarnings()
	if !slices.Contains(p.Meta.Warnings, "sing-box DNS settings contain options that are not preserved") {
		t.Fatal("lost top-level DNS option diagnostic", p.Meta.Warnings)
	}
}
