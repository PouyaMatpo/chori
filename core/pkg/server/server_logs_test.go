package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/choriconnect/chori-core/pkg/engine"
	"github.com/choriconnect/chori-core/pkg/xraywrap"
	"github.com/xtls/xray-core/common/errors"
	"github.com/xtls/xray-core/core"
)

func TestServerLogsEndpointReturnsCapturedWarnings(t *testing.T) {
	eng := engine.New()
	defer eng.Close()

	srv, err := Start(eng, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("server.Start failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	// Boot a minimal Xray core via NewCoreWithSharedDialer so the diagnostic
	// ring-buffer log handler is registered after core.New initializes app/log.
	cfgBytes, err := xraywrap.BuildKillSwitchConfigJSON(0, false)
	if err != nil {
		t.Fatalf("BuildKillSwitchConfigJSON failed: %v", err)
	}
	cfg, err := core.LoadConfig("json", strings.NewReader(string(cfgBytes)))
	if err != nil {
		t.Fatalf("core.LoadConfig failed: %v", err)
	}
	inst, err := xraywrap.NewCoreWithSharedDialer(cfg)
	if err != nil {
		t.Fatalf("NewCoreWithSharedDialer failed: %v", err)
	}
	defer func() { _ = inst.Close() }()

	errors.LogWarning(context.Background(), "server-api-logs-sentinel")

	req, err := http.NewRequest(http.MethodGet, "http://"+srv.Addr+"/api/logs", nil)
	if err != nil {
		t.Fatalf("NewRequest failed: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+srv.Token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/logs failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", resp.StatusCode)
	}

	var entries []xraywrap.LogEntry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		t.Fatalf("decode /api/logs response failed: %v", err)
	}
	found := false
	for _, entry := range entries {
		if strings.Contains(entry.Message, "server-api-logs-sentinel") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected /api/logs to include emitted warning; got %d entries", len(entries))
	}
}
