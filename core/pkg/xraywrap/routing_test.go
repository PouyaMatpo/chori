package xraywrap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/choriconnect/chori-core/pkg/geodata"
	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
	"github.com/xtls/xray-core/core"
)

func TestDefaultIranDirectLoadsInXrayWithSeededGeodata(t *testing.T) {
	geoMgr := geodata.NewManager(t.TempDir(), nil)
	geoMgr.ConfigureXrayAssetEnv()

	mainNode, _, ok := parser.ParseURI(model.TestCloudflareURI)
	if !ok {
		t.Fatal("failed to parse MainConfigURI")
	}
	hopNode, _, ok := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	if !ok {
		t.Fatal("failed to parse hop URI")
	}

	iranCfg := DefaultIranDirectRoutingConfig()
	cfgBytes, err := BuildRuntimeConfigJSONWithGeo(model.ConnectRequest{
		ChainID:   "chain-iran",
		Hop:       hopNode,
		Mode:      model.ModeLocalProxy,
		HttpPort:  2020,
		DNSServer: "1.1.1.1",
		Routing:   &iranCfg,
	}, mainNode, "198.51.100.10", 0, "", geoMgr)
	if err != nil {
		t.Fatalf("BuildRuntimeConfigJSONWithGeo failed: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(cfgBytes, &parsed); err != nil {
		t.Fatalf("unmarshal config failed: %v", err)
	}
	routing := parsed["routing"].(map[string]interface{})
	if routing["domainStrategy"] != "IPIfNonMatch" {
		t.Fatalf("expected IPIfNonMatch, got %v", routing["domainStrategy"])
	}

	rawStr := string(cfgBytes)
	if !strings.Contains(rawStr, "geosite:ir") {
		t.Fatalf("expected geosite:ir in compiled routing")
	}
	if !strings.Contains(rawStr, "geoip:ir") {
		t.Fatalf("expected geoip:ir in compiled routing")
	}
	if strings.Contains(rawStr, "geosite:ads") || strings.Contains(rawStr, "category-ads-all") {
		t.Fatalf("did not expect block-ads rule in default Iran routing")
	}
	if len(iranCfg.Rules) != 1 || iranCfg.Rules[0].Name != "iran" {
		t.Fatalf("expected single default rule named 'iran', got %+v", iranCfg.Rules)
	}

	if _, err := core.LoadConfig("json", strings.NewReader(rawStr)); err != nil {
		t.Fatalf("xray core.LoadConfig failed for Iran Direct preset: %v", err)
	}
}

func TestProcessRulesOnlyApplyInVPNModeAndNormalizeCasing(t *testing.T) {
	geoMgr := geodata.NewManager(t.TempDir(), nil)
	geoMgr.ConfigureXrayAssetEnv()

	mainNode, _, _ := parser.ParseURI(model.TestCloudflareURI)
	hopNode, _, _ := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")

	rc := &model.RoutingConfig{
		PresetID:       "custom",
		DomainStrategy: "IPIfNonMatch",
		FinalAction:    model.RouteProxy,
		Rules: []model.RoutingRule{
			{
				ID:        "proc-1",
				Name:      "Bypass Discord",
				Enabled:   true,
				Action:    model.RouteDirect,
				Processes: []string{"discord.exe"},
			},
			{
				ID:      "combo-1",
				Name:    "Corp OR Rule",
				Enabled: true,
				Action:  model.RouteDirect,
				Domains: []string{"https://portal.corp.example/login", "*.internal.net"},
				IPs:     []string{"203.0.113.0/24"},
			},
		},
	}

	// Non-VPN mode must omit process rules
	proxyBytes, err := BuildRuntimeConfigJSONWithGeo(model.ConnectRequest{
		ChainID: "c1",
		Hop:     hopNode,
		Mode:    model.ModeSystemProxy,
		Routing: rc,
	}, mainNode, "198.51.100.10", 0, "", geoMgr)
	if err != nil {
		t.Fatalf("proxy mode build failed: %v", err)
	}
	if strings.Contains(string(proxyBytes), "discord.exe") {
		t.Fatal("process rules must NOT be active in System Proxy mode")
	}
	if !strings.Contains(string(proxyBytes), "domain:portal.corp.example") || !strings.Contains(string(proxyBytes), "domain:internal.net") {
		t.Fatalf("expected normalized domain rules in proxy mode: %s", string(proxyBytes))
	}

	// VPN (TUN) mode must include normalized process rules with case variants
	vpnBytes, err := BuildRuntimeConfigJSONWithGeo(model.ConnectRequest{
		ChainID: "c1",
		Hop:     hopNode,
		Mode:    model.ModeTun,
		Routing: rc,
	}, mainNode, "198.51.100.10", 0, "", geoMgr)
	if err != nil {
		t.Fatalf("tun mode build failed: %v", err)
	}
	vpnStr := string(vpnBytes)
	if !strings.Contains(vpnStr, `"discord.exe"`) || !strings.Contains(vpnStr, `"Discord.exe"`) {
		t.Fatalf("expected normalized process variants in TUN mode, got %s", vpnStr)
	}
	if _, err := core.LoadConfig("json", strings.NewReader(vpnStr)); err != nil {
		t.Fatalf("xray core.LoadConfig failed for TUN process rules: %v", err)
	}
}
