package xraywrap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
	"github.com/xtls/xray-core/core"
)

func TestBuildProxyChainAndRuntimeConfig(t *testing.T) {
	mainNode, _, ok := parser.ParseURI(model.TestCloudflareURI)
	if !ok {
		t.Fatal("failed to parse MainConfigURI")
	}
	hopNode, _, ok := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&sni=cdn.example.net&type=ws&path=/ws#Hop1")
	if !ok {
		t.Fatal("failed to parse hop URI")
	}

	cfgBytes, err := BuildRuntimeConfigJSON(model.ConnectRequest{
		ChainID:   "chain-1",
		Hop:       hopNode,
		Mode:      model.ModeSystemProxy,
		SocksPort: 10808,
		DNSServer: "1.1.1.1",
	}, mainNode, "198.51.100.10", 0, "")
	if err != nil {
		t.Fatalf("BuildRuntimeConfigJSON failed: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(cfgBytes, &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}

	// Verify Xray core actually loads and validates the generated proxy-chain + DNS config
	coreCfg, err := core.LoadConfig("json", strings.NewReader(string(cfgBytes)))
	if err != nil {
		t.Fatalf("xray core.LoadConfig failed: %v", err)
	}
	if len(coreCfg.Outbound) < 4 {
		t.Fatalf("expected >=4 outbounds (proxy, hop, direct, block, dns-out), got %d", len(coreCfg.Outbound))
	}

	// Verify Prober builds and initializes cleanly
	prober, err := NewProber("")
	if err != nil {
		t.Fatalf("NewProber failed: %v", err)
	}
	defer prober.Close()

	hopOb, err := BuildOutboundDetour(hopNode, "hop", "", "198.51.100.10", 0, "")
	if err != nil {
		t.Fatalf("BuildOutboundDetour hop failed: %v", err)
	}
	if _, err := hopOb.Build(); err != nil {
		t.Fatalf("hopOb.Build failed: %v", err)
	}
	mainOb, err := BuildOutboundDetour(mainNode, "proxy", "hop", "", 0, "")
	if err != nil {
		t.Fatalf("BuildOutboundDetour main failed: %v", err)
	}
	if _, err := mainOb.Build(); err != nil {
		t.Fatalf("mainOb.Build failed: %v", err)
	}

	// Verify Clear System Proxy (local_proxy) mode builds valid mixed inbound on port 2020 with 0.0.0.0 by default
	localBytes, err := BuildRuntimeConfigJSON(model.ConnectRequest{
		ChainID:  "chain-1",
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: 2020,
	}, mainNode, "198.51.100.10", 0, "")
	if err != nil {
		t.Fatalf("BuildRuntimeConfigJSON local_proxy failed: %v", err)
	}
	var localCfg map[string]interface{}
	if err := json.Unmarshal(localBytes, &localCfg); err != nil {
		t.Fatalf("invalid local_proxy JSON: %v", err)
	}
	inbounds := localCfg["inbounds"].([]interface{})
	if len(inbounds) != 1 {
		t.Fatalf("expected 1 inbound in local_proxy mode, got %d", len(inbounds))
	}
	ib0 := inbounds[0].(map[string]interface{})
	if ib0["protocol"] != "mixed" || int(ib0["port"].(float64)) != 2020 || ib0["listen"] != "0.0.0.0" {
		t.Fatalf("expected mixed inbound on 0.0.0.0:2020, got proto=%v listen=%v port=%v", ib0["protocol"], ib0["listen"], ib0["port"])
	}
	if _, err := core.LoadConfig("json", strings.NewReader(string(localBytes))); err != nil {
		t.Fatalf("xray core.LoadConfig failed for local_proxy: %v", err)
	}

	// Verify AllowLan=false binds strictly to 127.0.0.1
	allowLanFalse := false
	loopbackBytes, err := BuildRuntimeConfigJSON(model.ConnectRequest{
		ChainID:  "chain-1",
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: 2021,
		AllowLan: &allowLanFalse,
	}, mainNode, "198.51.100.10", 0, "")
	if err != nil {
		t.Fatalf("BuildRuntimeConfigJSON allowLan=false failed: %v", err)
	}
	var lbCfg map[string]interface{}
	if err := json.Unmarshal(loopbackBytes, &lbCfg); err != nil {
		t.Fatalf("invalid loopback JSON: %v", err)
	}
	lbIb := lbCfg["inbounds"].([]interface{})[0].(map[string]interface{})
	if lbIb["listen"] != "127.0.0.1" || int(lbIb["port"].(float64)) != 2021 {
		t.Fatalf("expected 127.0.0.1:2021, got %v:%v", lbIb["listen"], lbIb["port"])
	}

	routing := lbCfg["routing"].(map[string]interface{})
	if routing["domainStrategy"] != "AsIs" {
		t.Fatalf("expected domainStrategy AsIs, got %v", routing["domainStrategy"])
	}
	rules := routing["rules"].([]interface{})
	foundBlockMulticast := false
	for _, r := range rules {
		rm := r.(map[string]interface{})
		if rm["outboundTag"] == "block" {
			foundBlockMulticast = true
			break
		}
	}
	if !foundBlockMulticast {
		t.Fatal("expected routing rules to block multicast/broadcast traffic")
	}
	policy := lbCfg["policy"].(map[string]interface{})
	levels := policy["levels"].(map[string]interface{})
	level0 := levels["0"].(map[string]interface{})
	if int(level0["connIdle"].(float64)) != 90 {
		t.Fatalf("expected connIdle=90, got %v", level0["connIdle"])
	}

	// Verify DNS sanitization rejects localhost/loopback/private DNS servers
	if got := SanitizeTunnelDNSServer("localhost"); got != "1.1.1.1" {
		t.Fatalf("expected localhost DNS sanitized to 1.1.1.1, got %q", got)
	}
	if got := SanitizeTunnelDNSServer("127.0.0.1"); got != "1.1.1.1" {
		t.Fatalf("expected loopback DNS sanitized to 1.1.1.1, got %q", got)
	}
	if got := SanitizeTunnelDNSServer("192.168.1.1"); got != "1.1.1.1" {
		t.Fatalf("expected private DNS sanitized to 1.1.1.1, got %q", got)
	}
	if got := SanitizeTunnelDNSServer("9.9.9.9"); got != "9.9.9.9" {
		t.Fatalf("expected public DNS preserved, got %q", got)
	}

	// Verify fail-closed blackhole Kill Switch config has zero freedom/direct outbound
	ksBytes, err := BuildKillSwitchConfigJSON(2020, false)
	if err != nil {
		t.Fatalf("BuildKillSwitchConfigJSON failed: %v", err)
	}
	var ksCfg map[string]interface{}
	if err := json.Unmarshal(ksBytes, &ksCfg); err != nil {
		t.Fatalf("invalid kill switch JSON: %v", err)
	}
	ksOutbounds := ksCfg["outbounds"].([]interface{})
	if len(ksOutbounds) != 1 || ksOutbounds[0].(map[string]interface{})["protocol"] != "blackhole" {
		t.Fatalf("expected only blackhole outbound in kill switch config, got %+v", ksOutbounds)
	}
	if _, err := core.LoadConfig("json", strings.NewReader(string(ksBytes))); err != nil {
		t.Fatalf("xray core.LoadConfig failed for kill switch config: %v", err)
	}
}

func TestHopOmitsTargetStrategyAndRuntimeConfigSetsLogLevel(t *testing.T) {
	mainNode, reason, ok := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@tonami.example.invalid:2087?encryption=none&security=tls&sni=tonami.example.invalid&type=ws#Main")
	if !ok {
		t.Fatalf("parse main node failed: %s", reason)
	}
	hopNode, reason, ok := parser.ParseURI("socks://127.0.0.1:1080#Hop")
	if !ok {
		t.Fatalf("parse hop node failed: %s", reason)
	}

	hopMap, err := BuildOutboundMap(hopNode, "hop", "", "127.0.0.1", 0, "")
	if err != nil {
		t.Fatalf("BuildOutboundMap hop failed: %v", err)
	}
	if _, hasTargetStrategy := hopMap["targetStrategy"]; hasTargetStrategy {
		t.Fatalf("hop outbound must omit targetStrategy to prevent singleflight DNS deadlock, got %+v", hopMap)
	}

	proxyMap, err := BuildOutboundMap(mainNode, "proxy", "hop", "", 0, "")
	if err != nil {
		t.Fatalf("BuildOutboundMap proxy failed: %v", err)
	}
	if proxyMap["targetStrategy"] != "UseIPv4" {
		t.Fatalf("proxy outbound should keep targetStrategy UseIPv4, got %v", proxyMap["targetStrategy"])
	}

	cfgBytes, err := BuildRuntimeConfigJSON(model.ConnectRequest{
		ChainID:  "chain-dns-check",
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: 2020,
	}, mainNode, "", 0, "")
	if err != nil {
		t.Fatalf("BuildRuntimeConfigJSON failed: %v", err)
	}
	var cfg map[string]interface{}
	if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
		t.Fatalf("unmarshal config failed: %v", err)
	}
	logCfg := cfg["log"].(map[string]interface{})
	if logCfg["loglevel"] != "warning" {
		t.Fatalf("expected runtime loglevel warning, got %v", logCfg["loglevel"])
	}
	dnsCfg := cfg["dns"].(map[string]interface{})
	hosts := dnsCfg["hosts"].(map[string]interface{})
	if hosts["localhost"] != "127.0.0.1" {
		t.Fatalf("expected dns.hosts.localhost=127.0.0.1, got %v", hosts["localhost"])
	}
}
