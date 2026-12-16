package xraywrap

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
)

func TestBuildCdnCandidatesAndOutboundPreservesCloudflareSNI(t *testing.T) {
	candidates, err := buildCdnCandidates(model.CdnScanRequest{
		CloudflareURI: model.TestCloudflareURI,
		FastlyURI:     model.TestFastlyURI,
		CloudflareAddresses: []string{
			"192.0.2.38", "cdn1.test", "cdn2.test", "192.0.2.120",
			"192.0.2.70", "192.0.2.67", "192.0.2.154",
		},
		FastlyAddresses: []string{"fastly.com", "www.gnome.org"},
	})
	if err != nil {
		t.Fatalf("buildCdnCandidates failed: %v", err)
	}
	if len(candidates) != 9 {
		t.Fatalf("expected 9 CDN candidates (7 Cloudflare + 2 Fastly), got %d", len(candidates))
	}

	wantCF := []string{
		"192.0.2.38",
		"cdn1.test",
		"cdn2.test",
		"192.0.2.120",
		"192.0.2.70",
		"192.0.2.67",
		"192.0.2.154",
	}
	for i, addr := range wantCF {
		if candidates[i].provider != "Cloudflare" || candidates[i].node.Address != addr {
			t.Fatalf("cf[%d]: got provider=%q addr=%q, want Cloudflare/%q", i, candidates[i].provider, candidates[i].node.Address, addr)
		}
		if candidates[i].node.SNI != "game.exmpl.test" {
			t.Fatalf("cf[%d]: expected SNI game.exmpl.test, got %q", i, candidates[i].node.SNI)
		}
	}

	wantFastly := []string{"fastly.com", "www.gnome.org"}
	for i, addr := range wantFastly {
		c := candidates[len(wantCF)+i]
		if c.provider != "Fastly" || c.node.Address != addr {
			t.Fatalf("fastly[%d]: got provider=%q addr=%q, want Fastly/%q", i, c.provider, c.node.Address, addr)
		}
		if c.node.Host != "front.invalid" {
			t.Fatalf("fastly[%d]: expected Host front.invalid, got %q", i, c.node.Host)
		}
	}

	// Verify resolvedIP on cdn1.test preserves empty wsSettings.host so Xray uses SNI (game.exmpl.test).
	zulaNode := candidates[1].node
	obMap, err := BuildOutboundMap(zulaNode, "proxy", "", "104.16.1.1", 0, "")
	if err != nil {
		t.Fatalf("BuildOutboundMap failed: %v", err)
	}
	settings := obMap["settings"].(map[string]interface{})
	if settings["address"] != "104.16.1.1" {
		t.Fatalf("expected dial address 104.16.1.1, got %v", settings["address"])
	}
	stream := obMap["streamSettings"].(map[string]interface{})
	ws := stream["wsSettings"].(map[string]interface{})
	if _, hasHost := ws["host"]; hasHost {
		t.Fatalf("expected wsSettings.host omitted when SNI is set, got %v", ws["host"])
	}
	tlsCfg := stream["tlsSettings"].(map[string]interface{})
	if tlsCfg["serverName"] != "game.exmpl.test" {
		t.Fatalf("expected tlsSettings.serverName=game.exmpl.test, got %v", tlsCfg["serverName"])
	}
}

func TestCdnScannerSpeedtestsWorkingEndpointsSequentially(t *testing.T) {
	var inflightSpeed atomic.Int64
	var maxInflightSpeed atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/generate_204":
			w.WriteHeader(http.StatusNoContent)
		case "/speed":
			cur := inflightSpeed.Add(1)
			for {
				prev := maxInflightSpeed.Load()
				if cur <= prev || maxInflightSpeed.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inflightSpeed.Add(-1)

			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 32*1024)
			for i := 0; i < 12; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				time.Sleep(20 * time.Millisecond)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfFastAddr, closeCfFast := startTestHTTPConnectProxy(t, "", 0)
	defer closeCfFast()
	cfSlowAddr, closeCfSlow := startTestHTTPConnectProxy(t, "", 60*time.Millisecond)
	defer closeCfSlow()
	fastlyAddr, closeFastly := startTestHTTPConnectProxy(t, "", 20*time.Millisecond)
	defer closeFastly()

	cfHost1, cfPort1, _ := strings.Cut(cfFastAddr, ":")
	cfHost2, _, _ := strings.Cut(cfSlowAddr, ":")
	fastlyHost, fastlyPort, _ := strings.Cut(fastlyAddr, ":")

	// Build two HTTP proxy templates using different ports on loopback (or same host with different addresses).
	// Use distinct loopback aliases 127.0.0.1 and 127.0.0.2 if on same port, or test with single-port proxies.
	// Since startTestHTTPConnectProxy binds random ports on 127.0.0.1, test with the exact proxy port
	// by setting Fastly to its own port and CF fast to its port; cfSlowAddr uses another port so only cfFastAddr
	// and fastlyAddr match their respective template ports (testing dead-address filtering too).
	_ = cfHost2

	scanner := NewCdnScanner()
	done := make(chan model.ScanProgress, 1)
	err := scanner.Start(context.Background(), model.CdnScanRequest{
		CloudflareURI:       fmt.Sprintf("http://placeholder:%s#CF", cfPort1),
		FastlyURI:           fmt.Sprintf("http://placeholder:%s#Fastly", fastlyPort),
		CloudflareAddresses: []string{cfHost1, "127.0.0.1:1"}, // second invalid port fails cleanly
		FastlyAddresses:     []string{fastlyHost},
		TestURL:             srv.URL + "/generate_204",
		SpeedTestURL:        srv.URL + "/speed",
		PingWorkers:         2,
		SpeedWorkers:        1,
		PingTimeoutMs:       1500,
		SpeedTimeoutMs:      2500,
	}, ScanCallbacks{
		OnProgress: func(p model.ScanProgress) {
			if !p.Running && (p.Phase == "done" || p.Phase == "error" || p.Phase == "stopped") {
				select {
				case done <- p:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("CdnScanner.Start failed: %v", err)
	}

	var final model.ScanProgress
	select {
	case final = <-done:
	case <-time.After(15 * time.Second):
		scanner.Stop()
		t.Fatal("timed out waiting for CDN scan")
	}

	if final.Phase != "done" {
		t.Fatalf("expected phase done, got %q (err=%s)", final.Phase, final.Error)
	}
	if maxInflightSpeed.Load() != 1 {
		t.Fatalf("expected sequential CDN speedtests, max inflight=%d", maxInflightSpeed.Load())
	}
	items := scanner.Items()
	if len(items) != 2 {
		t.Fatalf("expected 2 working CDN items, got %d", len(items))
	}
	if items[0].SpeedBytesPerSec < items[1].SpeedBytesPerSec {
		t.Fatalf("expected CDN items sorted fastest first, got %d then %d", items[0].SpeedBytesPerSec, items[1].SpeedBytesPerSec)
	}
}
