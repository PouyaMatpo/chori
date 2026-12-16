package xraywrap

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf"
	_ "github.com/xtls/xray-core/proxy/vless/inbound"
)

func TestResolveScanConcurrencyDefaultsAndScaling(t *testing.T) {
	tcp, workers, ping, chain := resolveScanConcurrency(model.ScanRequest{})
	if tcp != 100 || workers != 8 || ping != 72 || chain != 10 {
		t.Fatalf("unexpected defaults: tcp=%d workers=%d ping=%d chain=%d", tcp, workers, ping, chain)
	}

	// Custom worker count scales default ping concurrency proportionally
	_, workers, ping, _ = resolveScanConcurrency(model.ScanRequest{PingWorkers: 16})
	if workers != 16 || ping != 144 {
		t.Fatalf("expected 16 workers / 144 ping conc, got workers=%d ping=%d", workers, ping)
	}

	// Explicit pingConcurrency overrides auto scaling
	_, workers, ping, _ = resolveScanConcurrency(model.ScanRequest{PingWorkers: 8, PingConcurrency: 32})
	if workers != 8 || ping != 32 {
		t.Fatalf("expected 8 workers / 32 ping conc, got workers=%d ping=%d", workers, ping)
	}

	// Workers clamped to active pingConcurrency when pingConcurrency < pingWorkers
	_, workers, ping, _ = resolveScanConcurrency(model.ScanRequest{PingWorkers: 16, PingConcurrency: 4})
	if workers != 4 || ping != 4 {
		t.Fatalf("expected workers clamped to 4, got workers=%d ping=%d", workers, ping)
	}

	// Upper bound clamping
	_, workers, ping, _ = resolveScanConcurrency(model.ScanRequest{PingWorkers: 999, PingConcurrency: 9999})
	if workers != 64 || ping != 512 {
		t.Fatalf("expected clamped max (64, 512), got workers=%d ping=%d", workers, ping)
	}
}

func TestNewProberPoolAndMaybeRecycle(t *testing.T) {
	pool, err := NewProberPool(8, "")
	if err != nil {
		t.Fatalf("NewProberPool(8) failed: %v", err)
	}
	defer CloseProbers(pool)

	if len(pool) != 8 {
		t.Fatalf("expected 8 prober workers, got %d", len(pool))
	}
	for i := 0; i < len(pool); i++ {
		for j := i + 1; j < len(pool); j++ {
			if pool[i] == pool[j] || pool[i].inst == pool[j].inst {
				t.Fatalf("expected distinct Prober and Xray instances for workers %d and %d", i, j)
			}
		}
	}

	// Verify MaybeRecycle triggers cleanly once per recycleN under concurrency
	p := pool[0]
	p.recycleN = 5
	initialInst := p.inst
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.MaybeRecycle()
		}()
	}
	wg.Wait()
	if p.inst == nil || p.inst == initialInst {
		t.Fatal("expected Prober instance to be recycled after recycleN completions")
	}
}

func TestResolveSpeedWorkersDefaultsAndClamping(t *testing.T) {
	if got := resolveSpeedWorkers(model.ScanRequest{}); got != 1 {
		t.Fatalf("expected default speedWorkers=1, got %d", got)
	}
	if got := resolveSpeedWorkers(model.ScanRequest{SpeedWorkers: -5}); got != 1 {
		t.Fatalf("expected negative speedWorkers clamped to 1, got %d", got)
	}
	if got := resolveSpeedWorkers(model.ScanRequest{SpeedWorkers: 3}); got != 3 {
		t.Fatalf("expected speedWorkers=3, got %d", got)
	}
	if got := resolveSpeedWorkers(model.ScanRequest{SpeedWorkers: 99}); got != 16 {
		t.Fatalf("expected speedWorkers clamped to 16, got %d", got)
	}
}

func startTestHTTPConnectProxy(t *testing.T, rejectTarget string, throttlePerChunk time.Duration) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				if req.Method != http.MethodConnect {
					_, _ = io.WriteString(c, "HTTP/1.1 405 Method Not Allowed\r\n\r\n")
					return
				}
				if rejectTarget != "" && req.Host == rejectTarget {
					_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				up, err := net.DialTimeout("tcp", req.Host, 2*time.Second)
				if err != nil {
					_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer up.Close()
				_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
				var copyWG sync.WaitGroup
				copyWG.Add(2)
				go func() {
					defer copyWG.Done()
					_, _ = io.Copy(up, br)
				}()
				go func() {
					defer copyWG.Done()
					if throttlePerChunk <= 0 {
						_, _ = io.Copy(c, up)
						return
					}
					buf := make([]byte, 16*1024)
					for {
						n, rErr := up.Read(buf)
						if n > 0 {
							time.Sleep(throttlePerChunk)
							if _, wErr := c.Write(buf[:n]); wErr != nil {
								return
							}
						}
						if rErr != nil {
							return
						}
					}
				}()
				copyWG.Wait()
			}(conn)
		}
	}()
	return ln.Addr().String(), func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func TestScannerSpeedtestsOnlyPingedBridgesOneAtATime(t *testing.T) {
	var inflightSpeed atomic.Int64
	var maxInflightSpeed atomic.Int64
	var speedHits atomic.Int64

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
			speedHits.Add(1)

			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 32*1024)
			for i := 0; i < 16; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				time.Sleep(25 * time.Millisecond)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mainAddr, closeMain := startTestHTTPConnectProxy(t, "", 0)
	defer closeMain()
	fastHopAddr, closeFastHop := startTestHTTPConnectProxy(t, "", 0)
	defer closeFastHop()
	slowHopAddr, closeSlowHop := startTestHTTPConnectProxy(t, "", 60*time.Millisecond)
	defer closeSlowHop()
	noChainHopAddr, closeNoChainHop := startTestHTTPConnectProxy(t, mainAddr, 0)
	defer closeNoChainHop()

	raw := strings.Join([]string{
		fmt.Sprintf("http://%s#FastHop", fastHopAddr),
		fmt.Sprintf("http://%s#SlowHop", slowHopAddr),
		fmt.Sprintf("http://%s#NoChainHop", noChainHopAddr),
	}, "\n")

	scanner := NewScanner()
	done := make(chan model.ScanProgress, 1)
	var phaseMu sync.Mutex
	var phases []string
	err := scanner.Start(context.Background(), model.ScanRequest{
		RawContent:       raw,
		MainConfigURI:    fmt.Sprintf("http://%s#TestExit", mainAddr),
		TestURL:          srv.URL + "/generate_204",
		SpeedTestURL:     srv.URL + "/speed",
		PingWorkers:      2,
		PingConcurrency:  3,
		ChainConcurrency: 3,
		SpeedTimeoutMs:   2000,
	}, ScanCallbacks{
		OnProgress: func(p model.ScanProgress) {
			phaseMu.Lock()
			if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
				phases = append(phases, p.Phase)
			}
			phaseMu.Unlock()
			if !p.Running && (p.Phase == "done" || p.Phase == "error" || p.Phase == "stopped") {
				select {
				case done <- p:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("scanner.Start failed: %v", err)
	}

	var final model.ScanProgress
	select {
	case final = <-done:
	case <-time.After(15 * time.Second):
		scanner.Stop()
		t.Fatal("timed out waiting for scan completion")
	}

	if final.Phase != "done" {
		t.Fatalf("expected phase done, got %q (err=%s)", final.Phase, final.Error)
	}
	phaseMu.Lock()
	firstPhase := ""
	if len(phases) > 0 {
		firstPhase = phases[0]
	}
	phaseMu.Unlock()
	if firstPhase != "fetching" {
		t.Fatalf("expected fetching to run first without baseline_speed, got phases=%v", phases)
	}
	if final.PingHealthy != 3 {
		t.Fatalf("expected 3 ping-healthy hops, got %d", final.PingHealthy)
	}
	if final.ChainHealthy != 2 {
		t.Fatalf("expected 2 bridges that got ping, got %d", final.ChainHealthy)
	}
	if final.SpeedChecked != 2 || final.SpeedHealthy != 2 {
		t.Fatalf("expected 2 speedtested bridges, got checked=%d healthy=%d", final.SpeedChecked, final.SpeedHealthy)
	}
	if speedHits.Load() != 2 {
		t.Fatalf("expected speedtest endpoint hit 2 times (2 pinged bridges), got %d", speedHits.Load())
	}
	if maxInflightSpeed.Load() != 1 {
		t.Fatalf("expected speedtest to run 1 at a time, max inflight was %d", maxInflightSpeed.Load())
	}

	chains := scanner.Chains()
	if len(chains) != 2 {
		t.Fatalf("expected 2 chains, got %d", len(chains))
	}
	if chains[0].Hop.Remark != "FastHop" {
		t.Fatalf("expected FastHop sorted first by speedtest, got %q (speeds: %d vs %d)", chains[0].Hop.Remark, chains[0].SpeedBytesPerSec, chains[1].SpeedBytesPerSec)
	}
	if chains[0].SpeedBytesPerSec <= 0 || chains[1].SpeedBytesPerSec <= 0 {
		t.Fatalf("expected positive speedtest bytes/sec, got %d and %d", chains[0].SpeedBytesPerSec, chains[1].SpeedBytesPerSec)
	}
	if chains[0].ChainDelayMs <= 0 || chains[1].ChainDelayMs <= 0 {
		t.Fatalf("expected positive chain ping delays, got %d and %d", chains[0].ChainDelayMs, chains[1].ChainDelayMs)
	}
}

func TestMalformedVLESSEncryptionDoesNotPanic(t *testing.T) {
	badNode := model.ConfigNode{
		ID:         "bad-vless",
		Protocol:   "vless",
		Remark:     "BadVLESS",
		Address:    "198.51.100.5",
		Port:       443,
		UUID:       "11111111-1111-1111-1111-111111111111",
		Encryption: "mlkem768x25519plus.native.1rtt.",
		Network:    "tcp",
	}
	if _, err := BuildOutboundDetour(badNode, "hop", "", "", 0, ""); err == nil {
		t.Fatal("expected BuildOutboundDetour to reject malformed VLESS encryption")
	}

	// Even if a malformed OutboundDetourConfig reaches Prober directly, MeasureRealDelay must recover cleanly instead of panicking.
	rawSettings := json.RawMessage(`{"vnext":[{"address":"198.51.100.5","port":443,"users":[{"id":"11111111-1111-1111-1111-111111111111","encryption":"mlkem768x25519plus.native.1rtt."}]}]}`)
	rawOb := &conf.OutboundDetourConfig{
		Protocol: "vless",
		Settings: &rawSettings,
	}
	p, err := NewProber("")
	if err != nil {
		t.Fatalf("NewProber failed: %v", err)
	}
	defer p.Close()

	delay, err := p.MeasureRealDelay(context.Background(), rawOb, 500*time.Millisecond)
	if err == nil || delay != -1 {
		t.Fatalf("expected error and delay=-1 for malformed VLESS outbound, got delay=%d err=%v", delay, err)
	}
}

func TestProberSpeedtestFallsBackOnMirror429(t *testing.T) {
	var m1Hits, m2Hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mirror1":
			m1Hits.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
		case "/mirror2":
			m2Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 32*1024)
			for i := 0; i < 16; i++ {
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

	mainAddr, closeMain := startTestHTTPConnectProxy(t, "", 0)
	defer closeMain()
	hopAddr, closeHop := startTestHTTPConnectProxy(t, "", 0)
	defer closeHop()

	hopNode, _, ok := parser.ParseURI(fmt.Sprintf("http://%s#Hop", hopAddr))
	if !ok {
		t.Fatal("failed to parse hop URI")
	}
	mainNode, _, ok := parser.ParseURI(fmt.Sprintf("http://%s#Main", mainAddr))
	if !ok {
		t.Fatal("failed to parse main URI")
	}
	hopOb, err := BuildOutboundDetour(hopNode, "hop", "", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	mainOb, err := BuildOutboundDetour(mainNode, "main-exit", "", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}

	p, err := NewProber("")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.speedTestURLs = []string{srv.URL + "/mirror1", srv.URL + "/mirror2"}

	// First call hits 429 on /mirror1 and rotates to /mirror2.
	bps1, err := p.MeasureChainSpeed(context.Background(), hopOb, mainOb, 3*time.Second)
	if err != nil || bps1 <= 0 {
		t.Fatalf("expected fallback mirror2 to succeed, got bps=%d err=%v", bps1, err)
	}
	if m1Hits.Load() != 1 || m2Hits.Load() != 1 {
		t.Fatalf("expected 1 hit each on mirror1 and mirror2, got m1=%d m2=%d", m1Hits.Load(), m2Hits.Load())
	}

	// Second call starts directly on /mirror2 without hitting /mirror1 again.
	bps2, err := p.MeasureChainSpeed(context.Background(), hopOb, mainOb, 3*time.Second)
	if err != nil || bps2 <= 0 {
		t.Fatalf("expected sticky mirror2 to succeed, got bps=%d err=%v", bps2, err)
	}
	if m1Hits.Load() != 1 || m2Hits.Load() != 2 {
		t.Fatalf("expected mirror1 skipped on second call, got m1=%d m2=%d", m1Hits.Load(), m2Hits.Load())
	}
}

func TestDefaultSpeedTestMirrorsUses10MBPayloadAndHasDiverseFallbacks(t *testing.T) {
	if !strings.Contains(DefaultSpeedTestURL, "bytes=10000000") {
		t.Fatalf("DefaultSpeedTestURL should use 10MB payload, got %q", DefaultSpeedTestURL)
	}
	if strings.Contains(DefaultSpeedTestURL, "bytes=25000000") {
		t.Fatalf("DefaultSpeedTestURL should not exceed 10MB payload, got %q", DefaultSpeedTestURL)
	}
	if len(defaultSpeedTestMirrors) < 4 || defaultSpeedTestMirrors[0] != DefaultSpeedTestURL {
		t.Fatalf("unexpected defaultSpeedTestMirrors: %v", defaultSpeedTestMirrors)
	}
	nonCF := 0
	for _, u := range defaultSpeedTestMirrors {
		if !strings.Contains(u, "cloudflare.com") && !strings.Contains(u, "hetzner.com") {
			nonCF++
		}
	}
	if nonCF < 3 {
		t.Fatalf("expected at least 3 non-Cloudflare/non-Hetzner fallback mirrors, got %d in %v", nonCF, defaultSpeedTestMirrors)
	}
}

func TestScannerKeepsScanningPastMaxWorkingChainsAndEvictsPoorest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/generate_204":
			w.WriteHeader(http.StatusNoContent)
		case "/speed":
			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 32*1024)
			for i := 0; i < 12; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				time.Sleep(25 * time.Millisecond)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mainAddr, closeMain := startTestHTTPConnectProxy(t, "", 0)
	defer closeMain()
	slowHopAddr, closeSlowHop := startTestHTTPConnectProxy(t, "", 70*time.Millisecond)
	defer closeSlowHop()
	medHopAddr, closeMedHop := startTestHTTPConnectProxy(t, "", 25*time.Millisecond)
	defer closeMedHop()
	fastHopAddr, closeFastHop := startTestHTTPConnectProxy(t, "", 0)
	defer closeFastHop()

	raw := strings.Join([]string{
		fmt.Sprintf("http://%s#SlowHop", slowHopAddr),
		fmt.Sprintf("http://%s#MedHop", medHopAddr),
		fmt.Sprintf("http://%s#FastHop", fastHopAddr),
	}, "\n")

	var snapshotCalls atomic.Int64
	var lastSnapshot []model.ProxyChainItem
	var snapMu sync.Mutex
	done := make(chan model.ScanProgress, 1)

	scanner := NewScanner()
	err := scanner.Start(context.Background(), model.ScanRequest{
		RawContent:       raw,
		MainConfigURI:    fmt.Sprintf("http://%s#TestExit", mainAddr),
		TestURL:          srv.URL + "/generate_204",
		SpeedTestURL:     srv.URL + "/speed",
		MaxWorkingChains: 2,
		PingWorkers:      1,
		PingConcurrency:  1,
		ChainConcurrency: 1,
		SpeedWorkers:     1,
		SpeedTimeoutMs:   2500,
		SkipTcpPrefilter: true,
	}, ScanCallbacks{
		OnChains: func(items []model.ProxyChainItem) {
			snapshotCalls.Add(1)
			snapMu.Lock()
			lastSnapshot = items
			snapMu.Unlock()
		},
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
		t.Fatalf("scanner.Start failed: %v", err)
	}

	var final model.ScanProgress
	select {
	case final = <-done:
	case <-time.After(20 * time.Second):
		scanner.Stop()
		t.Fatal("timed out waiting for scan completion")
	}

	if final.Phase != "done" {
		t.Fatalf("expected phase done, got %q (err=%s)", final.Phase, final.Error)
	}
	if final.SpeedChecked != 3 || final.SpeedHealthy != 3 {
		t.Fatalf("expected scan to continue past MaxWorkingChains=2 and speedtest all 3, got checked=%d healthy=%d", final.SpeedChecked, final.SpeedHealthy)
	}

	chains := scanner.Chains()
	if len(chains) != 2 {
		t.Fatalf("expected top 2 bridges kept, got %d", len(chains))
	}
	if chains[0].Hop.Remark != "FastHop" || chains[1].Hop.Remark != "MedHop" {
		t.Fatalf("expected FastHop and MedHop kept (SlowHop evicted), got %q and %q", chains[0].Hop.Remark, chains[1].Hop.Remark)
	}
	if chains[0].Label == "Bridge 1" || chains[1].Label == "Bridge 1" {
		t.Fatalf("expected kept bridges to keep their own labels rather than reusing evicted Bridge 1 label, got %q and %q", chains[0].Label, chains[1].Label)
	}
	if snapshotCalls.Load() < 1 {
		t.Fatalf("expected OnChains snapshot callback when better bridge evicted poorest bridge")
	}
	snapMu.Lock()
	if len(lastSnapshot) != 2 || lastSnapshot[0].Hop.Remark != "FastHop" {
		t.Fatalf("expected latest OnChains snapshot to reflect FastHop first, got %+v", lastSnapshot)
	}
	snapMu.Unlock()
}

func TestMeasureDirectSpeedFailureDoesNotAbortScan(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/generate_204":
			w.WriteHeader(http.StatusNoContent)
		case "/speed":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mainAddr, closeMain := startTestHTTPConnectProxy(t, "", 0)
	defer closeMain()
	hopAddr, closeHop := startTestHTTPConnectProxy(t, "", 0)
	defer closeHop()

	done := make(chan model.ScanProgress, 1)
	scanner := NewScanner()
	err := scanner.Start(context.Background(), model.ScanRequest{
		RawContent:       fmt.Sprintf("http://%s#Hop1", hopAddr),
		MainConfigURI:    fmt.Sprintf("http://%s#TestExit", mainAddr),
		TestURL:          srv.URL + "/generate_204",
		SpeedTestURL:     srv.URL + "/speed",
		SkipTcpPrefilter: true,
		PingWorkers:      1,
		PingConcurrency:  1,
		ChainConcurrency: 1,
		SpeedWorkers:     1,
		SpeedTimeoutMs:   1500,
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
		t.Fatalf("scanner.Start failed: %v", err)
	}

	var final model.ScanProgress
	select {
	case final = <-done:
	case <-time.After(15 * time.Second):
		scanner.Stop()
		t.Fatal("timed out waiting for scan completion")
	}

	if final.Phase != "done" {
		t.Fatalf("expected scan to continue and complete with phase done, got %q (err=%s)", final.Phase, final.Error)
	}
	if final.DirectSpeedBytesPerSec != 0 {
		t.Fatalf("expected scanner not to run baseline direct speed, got %d", final.DirectSpeedBytesPerSec)
	}
	if final.PingHealthy != 1 || final.ChainHealthy != 1 {
		t.Fatalf("expected remaining stages to execute cleanly, got ping=%d chain=%d", final.PingHealthy, final.ChainHealthy)
	}

	// Verify DirectSpeedTester reports SpeedBytesPerSec=-1 and TestedAt>0 on endpoint error.
	ds := NewDirectSpeedTester()
	dsDone := make(chan model.DirectSpeedStatus, 1)
	if err := ds.Start(context.Background(), model.DirectSpeedRequest{
		SpeedTestURL:   srv.URL + "/speed",
		SpeedTimeoutMs: 1500,
	}, FetchHints{}, func(st model.DirectSpeedStatus) {
		if !st.Running {
			select {
			case dsDone <- st:
			default:
			}
		}
	}); err != nil {
		t.Fatalf("DirectSpeedTester.Start failed: %v", err)
	}
	select {
	case st := <-dsDone:
		if st.SpeedBytesPerSec != -1 || st.TestedAt <= 0 {
			t.Fatalf("expected failed DirectSpeedTester speed=-1 and testedAt>0, got %+v", st)
		}
	case <-time.After(5 * time.Second):
		ds.Stop()
		t.Fatal("timed out waiting for DirectSpeedTester")
	}
}

func TestScannerStopsEarlyWhenMaxWorkingChainsReachUserSpeed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/generate_204":
			w.WriteHeader(http.StatusNoContent)
		case "/speed":
			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 32*1024)
			for i := 0; i < 12; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				time.Sleep(25 * time.Millisecond)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mainAddr, closeMain := startTestHTTPConnectProxy(t, "", 0)
	defer closeMain()
	hop1Addr, closeHop1 := startTestHTTPConnectProxy(t, "", 0)
	defer closeHop1()
	hop2Addr, closeHop2 := startTestHTTPConnectProxy(t, "", 0)
	defer closeHop2()
	hop3Addr, closeHop3 := startTestHTTPConnectProxy(t, "", 0)
	defer closeHop3()

	raw := strings.Join([]string{
		fmt.Sprintf("http://%s#Fast1", hop1Addr),
		fmt.Sprintf("http://%s#Fast2", hop2Addr),
		fmt.Sprintf("http://%s#Fast3", hop3Addr),
	}, "\n")

	directBps, err := MeasureDirectSpeed(context.Background(), FetchHints{}, srv.URL+"/speed", 2500*time.Millisecond)
	if err != nil || directBps <= 0 {
		t.Fatalf("MeasureDirectSpeed failed: bps=%d err=%v", directBps, err)
	}

	done := make(chan model.ScanProgress, 1)
	scanner := NewScanner()
	err = scanner.Start(context.Background(), model.ScanRequest{
		RawContent:             raw,
		MainConfigURI:          fmt.Sprintf("http://%s#TestExit", mainAddr),
		TestURL:                srv.URL + "/generate_204",
		SpeedTestURL:           srv.URL + "/speed",
		DirectSpeedBytesPerSec: directBps / 2,
		MaxWorkingChains:       2,
		SkipTcpPrefilter:       true,
		PingWorkers:            1,
		PingConcurrency:        1,
		ChainConcurrency:       1,
		SpeedWorkers:           1,
		SpeedTimeoutMs:         2500,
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
		t.Fatalf("scanner.Start failed: %v", err)
	}

	var final model.ScanProgress
	select {
	case final = <-done:
	case <-time.After(15 * time.Second):
		scanner.Stop()
		t.Fatal("timed out waiting for scan completion")
	}

	if final.Phase != "done" {
		t.Fatalf("expected phase done on best-quality early stop, got %q (err=%s)", final.Phase, final.Error)
	}
	if final.SpeedChecked != 2 || final.SpeedHealthy != 2 {
		t.Fatalf("expected scan to stop early after 2 bridges matched user speed, got checked=%d healthy=%d", final.SpeedChecked, final.SpeedHealthy)
	}
	if len(scanner.Chains()) != 2 {
		t.Fatalf("expected 2 kept bridges, got %d", len(scanner.Chains()))
	}
}

func TestProberTransportLeakFree(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				time.Sleep(30 * time.Millisecond)
				_ = conn.Close()
			}(c)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)

	p, err := NewProber("")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	// Warm up any one-time runtime/std goroutines.
	warmOb, err := BuildOutboundDetour(model.ConfigNode{
		Protocol:   "vless",
		Address:    "127.0.0.1",
		Port:       addr.Port,
		UUID:       "11111111-1111-1111-1111-111111111111",
		Encryption: "none",
		Network:    "tcp",
	}, "hop", "", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = p.MeasureRealDelay(context.Background(), warmOb, 150*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	runtime.GC()

	nodes := []struct {
		name string
		node model.ConfigNode
	}{
		{"tcp", model.ConfigNode{Protocol: "vless", Address: "127.0.0.1", Port: addr.Port, UUID: "11111111-1111-1111-1111-111111111111", Encryption: "none", Network: "tcp"}},
		{"ws", model.ConfigNode{Protocol: "vless", Address: "127.0.0.1", Port: addr.Port, UUID: "11111111-1111-1111-1111-111111111111", Encryption: "none", Network: "ws", Path: "/ws"}},
		{"grpc", model.ConfigNode{Protocol: "vless", Address: "127.0.0.1", Port: addr.Port, UUID: "11111111-1111-1111-1111-111111111111", Encryption: "none", Network: "grpc", ServiceName: "svc"}},
		{"xhttp", model.ConfigNode{Protocol: "vless", Address: "127.0.0.1", Port: addr.Port, UUID: "11111111-1111-1111-1111-111111111111", Encryption: "none", Network: "xhttp", Path: "/"}},
	}

	for _, tc := range nodes {
		before := runtime.NumGoroutine()
		for i := 0; i < 20; i++ {
			ob, err := BuildOutboundDetour(tc.node, "hop", "", "", 0, "")
			if err != nil {
				t.Fatalf("%s build: %v", tc.name, err)
			}
			_, _ = p.MeasureRealDelay(context.Background(), ob, 150*time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
		runtime.GC()
		after := runtime.NumGoroutine()
		if delta := after - before; delta > 6 {
			buf := make([]byte, 1<<20)
			n := runtime.Stack(buf, true)
			t.Fatalf("transport %s leaked goroutines: before=%d after=%d delta=%d\n%s", tc.name, before, after, delta, buf[:n])
		}
	}
}

func TestProberSpeedtestFallsBackOnMirrorResetAndContinuesPastTwo(t *testing.T) {
	var m1Hits, m2Hits, m3Hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mirror1":
			hit := m1Hits.Add(1)
			if hit <= 2 {
				w.WriteHeader(http.StatusOK)
				chunk := make([]byte, 32*1024)
				for i := 0; i < 10; i++ {
					_, _ = w.Write(chunk)
					if fl, ok := w.(http.Flusher); ok {
						fl.Flush()
					}
					time.Sleep(15 * time.Millisecond)
				}
				return
			}
			// Simulate upstream mirror dropping TCP connection (EOF, not HTTP 429) after 2 tests.
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusTooManyRequests)
		case "/mirror3":
			m3Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 32*1024)
			for i := 0; i < 10; i++ {
				_, _ = w.Write(chunk)
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				time.Sleep(15 * time.Millisecond)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Closed local port simulates a dead/NXDOMAIN mirror between mirror1 and mirror3.
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := deadLn.Addr().String()
	_ = deadLn.Close()

	mainAddr, closeMain := startTestHTTPConnectProxy(t, "", 0)
	defer closeMain()
	hopAddr, closeHop := startTestHTTPConnectProxy(t, "", 0)
	defer closeHop()

	hopNode, _, ok := parser.ParseURI(fmt.Sprintf("http://%s#Hop", hopAddr))
	if !ok {
		t.Fatal("failed to parse hop URI")
	}
	mainNode, _, ok := parser.ParseURI(fmt.Sprintf("http://%s#Main", mainAddr))
	if !ok {
		t.Fatal("failed to parse main URI")
	}
	hopOb, err := BuildOutboundDetour(hopNode, "hop", "", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	mainOb, err := BuildOutboundDetour(mainNode, "main-exit", "", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}

	p, err := NewProber("")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.speedTestURLs = []string{
		srv.URL + "/mirror1",
		"http://" + deadAddr + "/dead",
		srv.URL + "/mirror3",
	}
	_ = m2Hits

	for i := 1; i <= 5; i++ {
		bps, err := p.MeasureChainSpeed(context.Background(), hopOb, mainOb, 2*time.Second)
		if err != nil || bps <= 0 {
			t.Fatalf("speedtest #%d failed after mirror drop/dead mirror: bps=%d err=%v", i, bps, err)
		}
	}
	if m3Hits.Load() < 3 {
		t.Fatalf("expected mirror3 to serve tests #3-#5, got hits=%d", m3Hits.Load())
	}
}

func TestIsBogusResolvedIPRejectsPoisonedAndPrivateIPs(t *testing.T) {
	bogus := []string{
		"",
		"not-an-ip",
		"127.0.0.1",
		"0.0.0.0",
		"10.10.34.35",
		"192.168.1.1",
		"172.16.0.1",
		"100.64.0.1",
		"169.254.169.254",
		"224.0.0.1",
	}
	for _, ip := range bogus {
		if !isBogusResolvedIP(ip) {
			t.Fatalf("expected %q to be rejected as bogus resolved IP", ip)
		}
	}
	valid := []string{"1.1.1.1", "8.8.8.8", "185.199.108.153"}
	for _, ip := range valid {
		if isBogusResolvedIP(ip) {
			t.Fatalf("expected %q to be accepted as valid public IP", ip)
		}
	}
}

func startTestVLESSWSExit(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	uuidStr := "11111111-1111-4111-8111-111111111111"
	cfgJSON := fmt.Sprintf(`{
		"log": {"loglevel": "none"},
		"inbounds": [{
			"listen": "127.0.0.1",
			"port": %d,
			"protocol": "vless",
			"settings": {
				"clients": [{"id": "%s"}],
				"decryption": "none"
			},
			"streamSettings": {
				"network": "ws",
				"wsSettings": {"path": "/api"}
			}
		}],
		"outbounds": [{"protocol": "freedom"}]
	}`, port, uuidStr)

	coreCfg, err := core.LoadConfig("json", strings.NewReader(cfgJSON))
	if err != nil {
		t.Fatalf("load VLESS+WS test config: %v", err)
	}
	inst, err := NewCoreWithSharedDialer(coreCfg)
	if err != nil {
		t.Fatalf("create VLESS+WS test server: %v", err)
	}
	if err := inst.Start(); err != nil {
		_ = inst.Close()
		t.Fatalf("start VLESS+WS test server: %v", err)
	}
	uri := fmt.Sprintf("vless://%s@127.0.0.1:%d?encryption=none&type=ws&path=%%2Fapi#TestVLESSWS", uuidStr, port)
	return uri, func() { _ = inst.Close() }
}

func TestScannerChainPingAndSpeedtestOverWebSocketMainExit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/generate_204":
			w.WriteHeader(http.StatusNoContent)
		case "/speed":
			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 32*1024)
			for i := 0; i < 8; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				time.Sleep(15 * time.Millisecond)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mainURI, closeMain := startTestVLESSWSExit(t)
	defer closeMain()
	hopAddr, closeHop := startTestHTTPConnectProxy(t, "", 0)
	defer closeHop()

	done := make(chan model.ScanProgress, 1)
	scanner := NewScanner()
	err := scanner.Start(context.Background(), model.ScanRequest{
		RawContent:       fmt.Sprintf("http://%s#WSHop", hopAddr),
		MainConfigURI:    mainURI,
		TestURL:          srv.URL + "/generate_204",
		SpeedTestURL:     srv.URL + "/speed",
		SkipTcpPrefilter: true,
		PingWorkers:      1,
		PingConcurrency:  1,
		ChainConcurrency: 1,
		SpeedWorkers:     1,
		SpeedTimeoutMs:   3000,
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
		t.Fatalf("scanner.Start failed: %v", err)
	}

	var final model.ScanProgress
	select {
	case final = <-done:
	case <-time.After(15 * time.Second):
		scanner.Stop()
		t.Fatal("timed out waiting for scan completion")
	}

	if final.Phase != "done" {
		t.Fatalf("expected phase done, got %q (err=%s)", final.Phase, final.Error)
	}
	if final.PingHealthy != 1 || final.ChainHealthy != 1 || final.SpeedHealthy != 1 {
		t.Fatalf("expected 1/1/1 across real_ping/bridge_ping/speedtest over VLESS+WS exit, got ping=%d chain=%d speed=%d",
			final.PingHealthy, final.ChainHealthy, final.SpeedHealthy)
	}
}

func TestPriorityCandidateQueueOrdersLowestChainDelayFirst(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	q := newPriorityCandidateQueue(ctx)
	q.Push(candidate{node: model.ConfigNode{Remark: "Slow"}, chainDelayMs: 900})
	q.Push(candidate{node: model.ConfigNode{Remark: "Fast"}, chainDelayMs: 120})
	q.Push(candidate{node: model.ConfigNode{Remark: "Mid"}, chainDelayMs: 450})
	q.Close()

	var order []string
	for {
		item, ok := q.Pop()
		if !ok {
			break
		}
		order = append(order, item.node.Remark)
	}
	if len(order) != 3 || order[0] != "Fast" || order[1] != "Mid" || order[2] != "Slow" {
		t.Fatalf("expected lowest chainDelayMs popped first [Fast Mid Slow], got %v", order)
	}
}

func TestDefaultRealPingMirrorsIncludesCloudflareFallback(t *testing.T) {
	if DefaultRealPingURL != "http://www.gstatic.com/generate_204" {
		t.Fatalf("unexpected DefaultRealPingURL: %q", DefaultRealPingURL)
	}
	if FallbackRealPingURL != "http://cp.cloudflare.com/generate_204" {
		t.Fatalf("unexpected FallbackRealPingURL: %q", FallbackRealPingURL)
	}
	if len(defaultRealPingMirrors) < 2 || defaultRealPingMirrors[0] != DefaultRealPingURL || defaultRealPingMirrors[1] != FallbackRealPingURL {
		t.Fatalf("unexpected defaultRealPingMirrors: %v", defaultRealPingMirrors)
	}
}

func TestMeasureChainDelayFallsBackAndSticksToCloudflareMirror(t *testing.T) {
	var primaryHits atomic.Int32
	var fallbackHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary":
			primaryHits.Add(1)
			select {
			case <-r.Context().Done():
			case <-time.After(1500 * time.Millisecond):
			}
		case "/fallback":
			fallbackHits.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mainAddr, closeMain := startTestHTTPConnectProxy(t, "", 0)
	defer closeMain()
	hopAddr, closeHop := startTestHTTPConnectProxy(t, "", 0)
	defer closeHop()

	hopNode, _, _ := parser.ParseURI(fmt.Sprintf("http://%s#Hop", hopAddr))
	mainNode, _, _ := parser.ParseURI(fmt.Sprintf("http://%s#Main", mainAddr))
	hopOb, _ := BuildOutboundDetour(hopNode, "hop", "", "", 0, "")
	mainOb, _ := BuildOutboundDetour(mainNode, "main-exit", "", "", 0, "")

	p, err := NewProber("")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.testURLs = []string{srv.URL + "/primary", srv.URL + "/fallback"}

	delay1, err := p.MeasureChainDelay(context.Background(), hopOb, mainOb, 450*time.Millisecond)
	if err != nil || delay1 <= 0 {
		t.Fatalf("expected fallback mirror to succeed after primary timeout, got delay=%d err=%v", delay1, err)
	}
	if primaryHits.Load() != 1 || fallbackHits.Load() != 1 {
		t.Fatalf("expected 1 hit each on first probe, got primary=%d fallback=%d", primaryHits.Load(), fallbackHits.Load())
	}

	delay2, err := p.MeasureChainDelay(context.Background(), hopOb, mainOb, 450*time.Millisecond)
	if err != nil || delay2 <= 0 {
		t.Fatalf("expected sticky fallback mirror to succeed on second probe, got delay=%d err=%v", delay2, err)
	}
	if primaryHits.Load() != 1 || fallbackHits.Load() != 2 {
		t.Fatalf("expected primary skipped on second probe, got primary=%d fallback=%d", primaryHits.Load(), fallbackHits.Load())
	}
}

func TestMeasureRealDelayFallbackBehavior(t *testing.T) {
	var primaryMode atomic.Int32 // 0 = timeout, 1 = HTTP 403
	var primaryHits atomic.Int32
	var fallbackHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary":
			primaryHits.Add(1)
			if primaryMode.Load() == 1 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			select {
			case <-r.Context().Done():
			case <-time.After(1500 * time.Millisecond):
			}
		case "/fallback":
			fallbackHits.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hopAddr, closeHop := startTestHTTPConnectProxy(t, "", 0)
	defer closeHop()
	hopNode, _, _ := parser.ParseURI(fmt.Sprintf("http://%s#Hop", hopAddr))
	hopOb, _ := BuildOutboundDetour(hopNode, "hop", "", "", 0, "")

	p, err := NewProber("")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.testURLs = []string{srv.URL + "/primary", srv.URL + "/fallback"}

	// By default, single-hop MeasureRealDelay does not double-wait on timeouts.
	if _, err := p.MeasureRealDelay(context.Background(), hopOb, 300*time.Millisecond); err == nil {
		t.Fatal("expected primary timeout without fallback by default")
	}
	if primaryHits.Load() != 1 || fallbackHits.Load() != 0 {
		t.Fatalf("expected fallback skipped on timeout by default, got primary=%d fallback=%d", primaryHits.Load(), fallbackHits.Load())
	}

	// Fast HTTP status rejection (e.g. 403 from primary) triggers immediate fallback.
	primaryMode.Store(1)
	delay, err := p.MeasureRealDelay(context.Background(), hopOb, 600*time.Millisecond)
	if err != nil || delay <= 0 {
		t.Fatalf("expected fallback to succeed on HTTP 403, got delay=%d err=%v", delay, err)
	}
	if primaryHits.Load() != 2 || fallbackHits.Load() != 1 {
		t.Fatalf("expected primary=2 fallback=1 after 403 fallback, got primary=%d fallback=%d", primaryHits.Load(), fallbackHits.Load())
	}

	// Reset sticky index and verify SetFallbackOnTimeout(true) also falls back on timeout.
	p.testURLIdx.Store(0)
	primaryMode.Store(0)
	p.SetFallbackOnTimeout(true)
	delay, err = p.MeasureRealDelay(context.Background(), hopOb, 350*time.Millisecond)
	if err != nil || delay <= 0 {
		t.Fatalf("expected fallback on timeout when SetFallbackOnTimeout(true), got delay=%d err=%v", delay, err)
	}
	if primaryHits.Load() != 3 || fallbackHits.Load() != 2 {
		t.Fatalf("expected primary=3 fallback=2 with timeout fallback enabled, got primary=%d fallback=%d", primaryHits.Load(), fallbackHits.Load())
	}
}
