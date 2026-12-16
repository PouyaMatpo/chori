package xraywrap

import (
	"context"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMeasureDirectMultiStreamExcludesSlowStartAndIsRepeatable(t *testing.T) {
	// Simulate a realistic WAN link where TCP slow-start ramps slowly during the first ~1.2s
	// and then settles into a steady aggregate link capacity of ~2.0 MB/s across streams.
	// Also verify consecutive runs produce consistent steady-state speeds without slow-start bias.
	const targetBytesPerSec = 2 * 1024 * 1024 // 2.0 MB/s aggregate cap

	var bucketMu sync.Mutex
	bucketStart := time.Now()
	var bucketBytes int64

	// Shared token-bucket-like pacer across all concurrent streams so total server output
	// respects the simulated link ceiling (slow during the first 1.0s of a run, then steady 2 MB/s).
	var runStartNano atomic.Int64
	takeAllowance := func(ctx context.Context, want int64) int {
		for {
			if ctx.Err() != nil {
				return 0
			}
			now := time.Now()
			start := time.Unix(0, runStartNano.Load())
			capBps := int64(targetBytesPerSec)
			if now.Sub(start) < 1000*time.Millisecond {
				// Simulate slow-start: ~250 KB/s during the initial 1.0s ramp.
				capBps = 256 * 1024
			}
			windowCap := capBps / 20 // 50ms pacing slices
			if windowCap < 4096 {
				windowCap = 4096
			}

			bucketMu.Lock()
			if now.Sub(bucketStart) >= 50*time.Millisecond {
				bucketStart = now
				bucketBytes = 0
			}
			avail := windowCap - bucketBytes
			if avail > 0 {
				grant := want
				if grant > avail {
					grant = avail
				}
				bucketBytes += grant
				bucketMu.Unlock()
				return int(grant)
			}
			bucketMu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		chunk := make([]byte, 32*1024)
		for {
			n := takeAllowance(r.Context(), int64(len(chunk)))
			if n <= 0 {
				return
			}
			if _, err := w.Write(chunk[:n]); err != nil {
				return
			}
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
	}))
	defer srv.Close()

	mirrors := []string{
		srv.URL + "/m1",
		srv.URL + "/m2",
		srv.URL + "/m3",
	}

	var results []int64
	for run := 0; run < 3; run++ {
		bucketMu.Lock()
		bucketStart = time.Now()
		bucketBytes = 0
		bucketMu.Unlock()
		runStartNano.Store(time.Now().UnixNano())

		bps, err := measureDirectMultiStream(context.Background(), FetchHints{}, mirrors, 3200*time.Millisecond)
		if err != nil {
			t.Fatalf("run %d failed: %v", run, err)
		}
		results = append(results, bps)
	}

	for i, bps := range results {
		// Expected steady-state speed is ~2 MB/s; slow-start (256 KB/s) must not pull it down below 1.3 MB/s.
		if bps < 1300*1024 || bps > 2800*1024 {
			t.Fatalf("run %d speed out of expected steady range (~2 MB/s): got %d B/s (all=%v)", i, bps, results)
		}
	}

	minBps, maxBps := results[0], results[0]
	for _, bps := range results[1:] {
		if bps < minBps {
			minBps = bps
		}
		if bps > maxBps {
			maxBps = bps
		}
	}
	spreadRatio := float64(maxBps) / math.Max(1, float64(minBps))
	if spreadRatio > 1.45 {
		t.Fatalf("expected consistent consecutive runs (ratio <= 1.45), got %v (ratio=%.2f)", results, spreadRatio)
	}
}

func TestMeasureDirectMultiStreamFailsOverFromBrokenMirrors(t *testing.T) {
	var goodHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rate_limited":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/reset":
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusInternalServerError)
		case "/healthy":
			goodHits.Add(1)
			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 16*1024)
			for i := 0; i < 120; i++ {
				if r.Context().Err() != nil {
					return
				}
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

	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := deadLn.Addr().String()
	_ = deadLn.Close()

	mirrors := []string{
		srv.URL + "/rate_limited",
		"http://" + deadAddr + "/dead",
		srv.URL + "/reset",
		srv.URL + "/healthy",
	}

	bps, err := measureDirectMultiStream(context.Background(), FetchHints{}, mirrors, 2500*time.Millisecond)
	if err != nil || bps <= 0 {
		t.Fatalf("expected failover to healthy mirror, got bps=%d err=%v", bps, err)
	}
	if goodHits.Load() < 2 {
		t.Fatalf("expected multiple workers to fail over onto healthy mirror, got hits=%d", goodHits.Load())
	}
}

func TestMeasureDirectMultiStreamWinnerSurvivesLosingProbeCancel(t *testing.T) {
	// Primary returns 429; one fallback hangs until cancelled; another fallback succeeds.
	// Verify winning probe stream stays open for the entire steady-state window.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary_429":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/slow_hang":
			<-r.Context().Done()
		case "/winner":
			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 32*1024)
			for i := 0; i < 160; i++ {
				if r.Context().Err() != nil {
					return
				}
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

	mirrors := []string{
		srv.URL + "/primary_429",
		srv.URL + "/slow_hang",
		srv.URL + "/winner",
	}

	bps, err := measureDirectMultiStream(context.Background(), FetchHints{}, mirrors, 2800*time.Millisecond)
	if err != nil || bps <= 0 {
		t.Fatalf("expected winner stream to survive losing probe cancellation, got bps=%d err=%v", bps, err)
	}
}

func TestMeasureDirectMultiStreamAllMirrorsFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	bps, err := measureDirectMultiStream(context.Background(), FetchHints{}, []string{
		srv.URL + "/a",
		srv.URL + "/b",
	}, 2000*time.Millisecond)
	if err == nil || bps != 0 {
		t.Fatalf("expected error and bps=0 when all mirrors fail, got bps=%d err=%v", bps, err)
	}
}

func TestMeasureDirectMultiStreamHonorsCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		chunk := make([]byte, 8*1024)
		for {
			if r.Context().Err() != nil {
				return
			}
			if _, err := w.Write(chunk); err != nil {
				return
			}
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			time.Sleep(30 * time.Millisecond)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()

	start := time.Now()
	bps, err := measureDirectMultiStream(ctx, FetchHints{}, []string{srv.URL + "/ok"}, 5000*time.Millisecond)
	if err == nil || bps != 0 {
		t.Fatalf("expected cancellation error and bps=0, got bps=%d err=%v", bps, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("expected prompt cancellation, took %v", time.Since(start))
	}
}

func TestMeasureDirectMultiStreamGivesUpQuicklyWhenBlocked(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	base := "http://" + ln.Addr().String()

	start := time.Now()
	if _, err := measureDirectMultiStream(context.Background(), FetchHints{}, []string{base + "/a", base + "/b"}, 5*time.Second); err == nil {
		t.Fatal("expected an error")
	}
	if took := time.Since(start); took > 8*time.Second {
		t.Fatalf("took %s", took)
	}
}

func TestMeasureDirectMultiStreamStopsAt10MiBCap(t *testing.T) {
	var served atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		chunk := make([]byte, 32*1024)
		for r.Context().Err() == nil {
			n, err := w.Write(chunk)
			served.Add(int64(n))
			if err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	bps, err := measureDirectMultiStream(context.Background(), FetchHints{}, []string{srv.URL + "/huge"}, 10*time.Second)
	if err != nil || bps <= 0 {
		t.Fatalf("expected valid speed, got bps=%d err=%v", bps, err)
	}
	// 4 workers in flight may buffer slightly past 10 MiB before cancellation propagates,
	// so allow a small margin while proving it stopped well short of a full 10s flood.
	if got := served.Load(); got > directSpeedMaxBytes+2*1024*1024 {
		t.Fatalf("expected download to stop near %d bytes, served %d bytes", directSpeedMaxBytes, got)
	}
}
