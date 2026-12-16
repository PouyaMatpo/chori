package engine

import (
	"fmt"
	"net"
	"testing"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
)

func TestEngineConnectDefaultsToIranDirectAndRebuildsOnRoutingChange(t *testing.T) {
	t.Setenv("CHORI_DATA_DIR", t.TempDir())

	port := allocFreePort(t)

	hopNode, _, ok := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	if !ok {
		t.Fatal("failed to parse hop URI")
	}

	eng := New()
	defer eng.Close()

	geoSt := eng.GeoDataStatus()
	if !geoSt.HasGeoIP || !geoSt.HasGeoSite {
		t.Fatalf("expected seeded geodata on Engine init, got %+v", geoSt)
	}

	// 1. Connect with Routing == nil -> defaults to Iran Direct
	st, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hopNode.ID,
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("initial Connect failed: %v", err)
	}
	if !st.Connected {
		t.Fatalf("expected Connected=true, got %+v", st)
	}
	instBefore := eng.xrayInst

	// 2. Connect again with modified routing rules -> must rebuild Xray router instance
	customRouting := model.RoutingConfig{
		PresetID:       "global_proxy",
		DomainStrategy: "AsIs",
		FinalAction:    model.RouteProxy,
		Rules: []model.RoutingRule{
			{
				ID:      "r1",
				Name:    "Direct Example",
				Enabled: true,
				Action:  model.RouteDirect,
				Domains: []string{"example.org"},
			},
		},
	}
	st2, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hopNode.ID,
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
		Routing:  &customRouting,
	})
	if err != nil {
		t.Fatalf("reconnect with custom routing failed: %v", err)
	}
	if !st2.Connected || eng.xrayInst == instBefore {
		t.Fatalf("expected Xray instance rebuild when routing rules changed")
	}

	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("expected proxy port %d listening after routing rebuild: %v", port, err)
	}
	_ = conn.Close()

	// 3. ValidateRouting catches invalid IP/CIDR
	badRouting := &model.RoutingConfig{
		PresetID:    "custom",
		FinalAction: model.RouteProxy,
		Rules: []model.RoutingRule{
			{
				ID:      "bad",
				Name:    "Bad IP",
				Enabled: true,
				Action:  model.RouteDirect,
				IPs:     []string{"999.999.999.999/99"},
			},
		},
	}
	if err := eng.ValidateRouting(badRouting, model.ModeLocalProxy); err == nil {
		t.Fatal("expected ValidateRouting to reject malformed IP/CIDR")
	}
}

func TestEngineListRunningProcesses(t *testing.T) {
	t.Setenv("CHORI_DATA_DIR", t.TempDir())
	eng := New()
	defer eng.Close()

	procs, err := eng.ListRunningProcesses()
	if err != nil {
		t.Fatalf("ListRunningProcesses failed: %v", err)
	}
	if len(procs) == 0 {
		t.Fatal("expected at least one running process on desktop OS")
	}
}
