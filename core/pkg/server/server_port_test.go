package server

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"testing"

	"github.com/choriconnect/chori-core/pkg/engine"
	"github.com/choriconnect/chori-core/pkg/model"
)

func TestServerPortFreeEndpoint(t *testing.T) {
	eng := engine.New()
	defer eng.Close()

	srv, err := Start(eng, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("server.Start failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	body, _ := json.Marshal(model.PortFreeRequest{
		Port:     port,
		AllowLan: false,
		Kill:     false,
	})
	req, err := http.NewRequest(http.MethodPost, "http://"+srv.Addr+"/api/port/free", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest failed: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+srv.Token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/port/free failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", resp.StatusCode)
	}

	var res model.PortFreeResult
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode /api/port/free response failed: %v", err)
	}
	if res.Port != port || !res.PortFree {
		t.Fatalf("expected free port %d, got %+v", port, res)
	}
}

func TestServerShutdownAndReconcileEndpoints(t *testing.T) {
	eng := engine.New()
	defer eng.Close()

	srv, err := Start(eng, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("server.Start failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	reconcileBody, _ := json.Marshal(map[string]interface{}{
		"expectSystemProxy": false,
		"proxyPort":         2020,
	})
	recReq, err := http.NewRequest(http.MethodPost, "http://"+srv.Addr+"/api/sysproxy/reconcile", bytes.NewReader(reconcileBody))
	if err != nil {
		t.Fatalf("NewRequest reconcile failed: %v", err)
	}
	recReq.Header.Set("Authorization", "Bearer "+srv.Token)
	recReq.Header.Set("Content-Type", "application/json")
	recResp, err := http.DefaultClient.Do(recReq)
	if err != nil {
		t.Fatalf("POST /api/sysproxy/reconcile failed: %v", err)
	}
	_ = recResp.Body.Close()
	if recResp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 on reconcile, got %d", recResp.StatusCode)
	}

	shutBody, _ := json.Marshal(map[string]interface{}{
		"proxyPort": 2020,
	})
	shutReq, err := http.NewRequest(http.MethodPost, "http://"+srv.Addr+"/api/shutdown", bytes.NewReader(shutBody))
	if err != nil {
		t.Fatalf("NewRequest shutdown failed: %v", err)
	}
	shutReq.Header.Set("Authorization", "Bearer "+srv.Token)
	shutReq.Header.Set("Content-Type", "application/json")
	shutResp, err := http.DefaultClient.Do(shutReq)
	if err != nil {
		t.Fatalf("POST /api/shutdown failed: %v", err)
	}
	_ = shutResp.Body.Close()
	if shutResp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 on shutdown, got %d", shutResp.StatusCode)
	}
}
