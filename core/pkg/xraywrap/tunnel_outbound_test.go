package xraywrap

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
	"github.com/xtls/xray-core/common/errors"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/outbound"
)

func buildTestInstanceWithMain(t *testing.T, mainURI string) *core.Instance {
	t.Helper()
	mainNode, reason, ok := parser.ParseURI(mainURI)
	if !ok {
		t.Fatalf("parse main URI failed: %s", reason)
	}
	hopNode, reason, ok := parser.ParseURI("socks://127.0.0.1:1080#Hop")
	if !ok {
		t.Fatalf("parse hop URI failed: %s", reason)
	}
	cfgBytes, err := BuildRuntimeConfigJSON(model.ConnectRequest{
		ChainID:  "test-isolated",
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: 2029,
	}, mainNode, "127.0.0.1", 0, "")
	if err != nil {
		t.Fatalf("BuildRuntimeConfigJSON failed: %v", err)
	}
	cfg, err := core.LoadConfig("json", strings.NewReader(string(cfgBytes)))
	if err != nil {
		t.Fatalf("core.LoadConfig failed: %v", err)
	}
	inst, err := NewCoreWithSharedDialer(cfg)
	if err != nil {
		t.Fatalf("NewCoreWithSharedDialer failed: %v", err)
	}
	t.Cleanup(func() { _ = inst.Close() })
	return inst
}

func TestWrapIsolatedTunnelOutboundIsolatesSplitHTTPAndGRPC(t *testing.T) {
	splitURI := "vless://11111111-1111-1111-1111-111111111111@127.0.0.1:8443?encryption=none&security=none&type=xhttp&path=/split#Split"
	splitInst := buildTestInstanceWithMain(t, splitURI)
	ohm := splitInst.GetFeature(outbound.ManagerType()).(outbound.Manager)
	wrappedSplit := WrapIsolatedTunnelOutbound(splitInst, ohm.GetHandler("proxy"))
	isoSplit, ok := wrappedSplit.(*isolatedTunnelOutbound)
	if !ok {
		t.Fatalf("expected *isolatedTunnelOutbound for splithttp, got %T", wrappedSplit)
	}

	// Verify pooled HTTP client is created and cleanly closed on Close().
	splitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer splitSrv.Close()
	u, _ := url.Parse(splitSrv.URL)
	port, _ := strconv.Atoi(u.Port())
	dest := xnet.TCPDestination(xnet.ParseAddress(u.Hostname()), xnet.Port(port))

	hc, err := isoSplit.getOrCreateHTTPClient(context.Background(), dest)
	if err != nil {
		t.Fatalf("getOrCreateHTTPClient failed: %v", err)
	}
	if hc == nil || len(isoSplit.httpClients) != 1 {
		t.Fatalf("expected 1 pooled httpClient, got %d", len(isoSplit.httpClients))
	}
	if err := isoSplit.Close(); err != nil {
		t.Fatalf("isoSplit.Close failed: %v", err)
	}
	if !isoSplit.closed || len(isoSplit.httpClients) != 0 || isoSplit.handlerCtx.Err() == nil {
		t.Fatalf("expected splithttp outbound state cleared on Close, closed=%v len=%d ctxErr=%v",
			isoSplit.closed, len(isoSplit.httpClients), isoSplit.handlerCtx.Err())
	}
	if !hc.closed {
		t.Fatal("expected pooled isolatedHTTPClient to be closed")
	}

	// Verify gRPC outbound is isolated and closed cleanly too.
	grpcURI := "vless://11111111-1111-1111-1111-111111111111@127.0.0.1:9443?encryption=none&security=none&type=grpc&serviceName=tun#GRPC"
	grpcInst := buildTestInstanceWithMain(t, grpcURI)
	grpcOhm := grpcInst.GetFeature(outbound.ManagerType()).(outbound.Manager)
	wrappedGRPC := WrapIsolatedTunnelOutbound(grpcInst, grpcOhm.GetHandler("proxy"))
	isoGRPC, ok := wrappedGRPC.(*isolatedTunnelOutbound)
	if !ok {
		t.Fatalf("expected *isolatedTunnelOutbound for grpc, got %T", wrappedGRPC)
	}
	cc, err := isoGRPC.getOrCreateGRPCClient(context.Background(), xnet.TCPDestination(xnet.LocalHostIP, 9443))
	if err != nil {
		t.Fatalf("getOrCreateGRPCClient failed: %v", err)
	}
	if cc == nil || len(isoGRPC.grpcClients) != 1 {
		t.Fatalf("expected 1 pooled grpcClient, got %d", len(isoGRPC.grpcClients))
	}
	if err := isoGRPC.Close(); err != nil {
		t.Fatalf("isoGRPC.Close failed: %v", err)
	}
	if !isoGRPC.closed || len(isoGRPC.grpcClients) != 0 || isoGRPC.handlerCtx.Err() == nil {
		t.Fatalf("expected grpc outbound state cleared on Close")
	}

	// Verify ws outbound is passed through unchanged.
	wsURI := "vless://11111111-1111-1111-1111-111111111111@127.0.0.1:443?encryption=none&security=none&type=ws#WS"
	wsInst := buildTestInstanceWithMain(t, wsURI)
	wsOhm := wsInst.GetFeature(outbound.ManagerType()).(outbound.Manager)
	wsHandler := wsOhm.GetHandler("proxy")
	if got := WrapIsolatedTunnelOutbound(wsInst, wsHandler); got != wsHandler {
		t.Fatalf("expected ws outbound returned unchanged, got %T", got)
	}

	// Verify warning log handler captures warnings in RecentXrayLogs without touching stdout.
	errors.LogWarning(context.Background(), "diagnostic-ring-buffer-test-warning")
	found := false
	for _, entry := range RecentXrayLogs() {
		if strings.Contains(entry.Message, "diagnostic-ring-buffer-test-warning") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected RecentXrayLogs to capture emitted warning")
	}
}
