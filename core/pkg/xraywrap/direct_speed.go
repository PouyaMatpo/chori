package xraywrap

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	directSpeedWorkers        = 4
	directSpeedMaxBytes int64 = 10 * 1024 * 1024
	directSpeedTick           = 100 * time.Millisecond
	directSpeedWarmup         = 1500 * time.Millisecond
	directSpeedReadIdle       = 4500 * time.Millisecond
)

// directSpeedMirrors starts with Cloudflare's 10 MB payload followed by
// EU/US CacheFly, OVH, Vultr, and Hetzner mirrors.
var directSpeedMirrors = []string{
	"https://speed.cloudflare.com/__down?bytes=10000000",
	"https://cachefly.cachefly.net/10mb.test",
	"https://proof.ovh.net/files/10Mb.dat",
	"https://fra-de-ping.vultr.com/vultr.com.100MB.bin",
	"https://ams-nl-ping.vultr.com/vultr.com.100MB.bin",
	"https://lon-gb-ping.vultr.com/vultr.com.100MB.bin",
	"https://nbg1-speed.hetzner.com/100MB.bin",
	"https://fsn1-speed.hetzner.com/100MB.bin",
	"https://speed.cloudflare.com/__down?bytes=5000000",
}

// MeasureDirectSpeed measures the user's unproxied direct internet download speed
// (bypassing OS/app proxies and TUN) using sustained multi-stream steady-state sampling.
func MeasureDirectSpeed(ctx context.Context, hints FetchHints, customURL string, timeout time.Duration) (int64, error) {
	if trimmed := strings.TrimSpace(customURL); trimmed != "" {
		return measureDirectSingleURL(ctx, hints, trimmed, timeout)
	}
	return measureDirectMultiStream(ctx, hints, directSpeedMirrors, timeout)
}

func measureDirectSingleURL(ctx context.Context, hints FetchHints, targetURL string, timeout time.Duration) (int64, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	overallCtx, cancelAll := context.WithTimeout(ctx, timeout+4*time.Second)
	defer cancelAll()

	dialTimeout := 2500 * time.Millisecond
	if timeout < dialTimeout {
		dialTimeout = timeout
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   3500 * time.Millisecond,
		ResponseHeaderTimeout: 3500 * time.Millisecond,
		DialContext: func(dCtx context.Context, network, addr string) (net.Conn, error) {
			return dialDirectSystemSocket(dCtx, network, addr, hints.DirectBindIfIndex, hints.DirectSockMark, dialTimeout)
		},
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{Transport: transport}
	return measureHTTPSpeedWithWindow(ctx, overallCtx, client, targetURL, timeout)
}

type dnsCacheEntry struct {
	once sync.Once
	ips  []net.IP
}

type directDNSCache struct {
	parentCtx context.Context
	hints     FetchHints
	mu        sync.Mutex
	entries   map[string]*dnsCacheEntry
}

func newDirectDNSCache(parentCtx context.Context, hints FetchHints) *directDNSCache {
	return &directDNSCache{
		parentCtx: parentCtx,
		hints:     hints,
		entries:   make(map[string]*dnsCacheEntry),
	}
}

func (c *directDNSCache) resolve(host string) []net.IP {
	c.mu.Lock()
	entry, ok := c.entries[host]
	if !ok {
		entry = &dnsCacheEntry{}
		c.entries[host] = entry
	}
	c.mu.Unlock()

	entry.once.Do(func() {
		rCtx, cancel := context.WithTimeout(c.parentCtx, 3500*time.Millisecond)
		defer cancel()
		ips, err := resolveIPsResilient(rCtx, host, c.hints.DirectBindIfIndex, c.hints.DirectSockMark)
		if err == nil && len(ips) > 0 {
			entry.ips = orderIPsPreferV4(ips)
		}
	})
	return entry.ips
}

type idleReadTimeoutConn struct {
	net.Conn
	idleTimeout time.Duration
}

func (c *idleReadTimeoutConn) Read(b []byte) (int, error) {
	if c.idleTimeout > 0 {
		_ = c.Conn.SetReadDeadline(time.Now().Add(c.idleTimeout))
	}
	return c.Conn.Read(b)
}

func dialDirectCached(ctx context.Context, network, addr string, hints FetchHints, cache *directDNSCache, dialTimeout time.Duration) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err == nil && net.ParseIP(host) == nil && cache != nil {
		if ordered := cache.resolve(host); len(ordered) > 0 {
			dialer := &net.Dialer{
				Timeout:   dialTimeout,
				KeepAlive: 15 * time.Second,
				Control:   makeDirectSocketControl(hints.DirectBindIfIndex, hints.DirectSockMark),
			}
			conn, dErr := dialDirectWithIPs(ctx, dialer, network, port, ordered, dialTimeout)
			if dErr == nil {
				return &idleReadTimeoutConn{Conn: conn, idleTimeout: directSpeedReadIdle}, nil
			}
			return nil, dErr
		}
	}

	conn, err := dialDirectSystemSocket(ctx, network, addr, hints.DirectBindIfIndex, hints.DirectSockMark, dialTimeout)
	if err != nil {
		return nil, err
	}
	return &idleReadTimeoutConn{Conn: conn, idleTimeout: directSpeedReadIdle}, nil
}

type speedMirrorPool struct {
	urls      []string
	mu        sync.Mutex
	failed    []bool
	succeeded []bool
	failCount []int
	lastErr   error
	rr        atomic.Uint64
}

func newSpeedMirrorPool(urls []string) *speedMirrorPool {
	return &speedMirrorPool{
		urls:      urls,
		failed:    make([]bool, len(urls)),
		succeeded: make([]bool, len(urls)),
		failCount: make([]int, len(urls)),
	}
}

func (p *speedMirrorPool) pick(preferred int) (int, string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	n := len(p.urls)
	if n == 0 {
		return -1, "", false
	}
	if preferred >= 0 && preferred < n && !p.failed[preferred] {
		return preferred, p.urls[preferred], true
	}
	start := int(p.rr.Add(1))
	for off := 0; off < n; off++ {
		idx := (start + off) % n
		if p.succeeded[idx] && !p.failed[idx] {
			return idx, p.urls[idx], true
		}
	}
	for off := 0; off < n; off++ {
		idx := (start + off) % n
		if !p.failed[idx] {
			return idx, p.urls[idx], true
		}
	}
	return -1, "", false
}

func (p *speedMirrorPool) markSucceeded(idx int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if idx >= 0 && idx < len(p.urls) {
		p.succeeded[idx] = true
		p.failCount[idx] = 0
	}
}

func (p *speedMirrorPool) recordError(idx int, hadBytes bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.lastErr = err
	}
	if idx < 0 || idx >= len(p.urls) {
		return
	}
	if !hadBytes {
		p.failed[idx] = true
		return
	}
	p.failCount[idx]++
	if p.failCount[idx] >= 2 {
		p.failed[idx] = true
	}
}

func (p *speedMirrorPool) allFailed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, f := range p.failed {
		if !f {
			return false
		}
	}
	return true
}

func (p *speedMirrorPool) lastError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastErr
}

type probeStreamResult struct {
	idx       int
	resp      *http.Response
	firstRead int64
	eof       bool
	err       error
}

func openProbeStream(ctx context.Context, client *http.Client, idx int, targetURL string) probeStreamResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return probeStreamResult{idx: idx, err: err}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")

	resp, err := client.Do(req)
	if err != nil {
		return probeStreamResult{idx: idx, err: err}
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return probeStreamResult{idx: idx, err: &speedHTTPStatusError{StatusCode: resp.StatusCode}}
	}

	buf := make([]byte, 16*1024)
	n, readErr := resp.Body.Read(buf)
	if n > 0 {
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			_ = resp.Body.Close()
			return probeStreamResult{idx: idx, err: readErr}
		}
		return probeStreamResult{
			idx:       idx,
			resp:      resp,
			firstRead: int64(n),
			eof:       errors.Is(readErr, io.EOF),
		}
	}
	_ = resp.Body.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return probeStreamResult{idx: idx, err: readErr}
	}
	return probeStreamResult{idx: idx, err: fmt.Errorf("empty speedtest payload")}
}

// acquireInitialSpeedStream checks the primary mirror first with a single request (to avoid
// hammering rate-limited endpoints), and if that fails, races the remaining mirrors in parallel
// to find the fastest responsive mirror while closing losing probe streams cleanly.
func acquireInitialSpeedStream(ctx context.Context, client *http.Client, pool *speedMirrorPool) (probeStreamResult, error) {
	mirrors := pool.urls
	if len(mirrors) == 0 {
		return probeStreamResult{}, fmt.Errorf("no speedtest URL configured")
	}

	// Probe primary mirror first with a single request (avoids 4x 429 bursts).
	// Use a manual AfterFunc timer so winning streams are not killed after 2.5s.
	pCtx, pCancel := context.WithCancel(ctx)
	pTimer := time.AfterFunc(2500*time.Millisecond, pCancel)
	firstRes := openProbeStream(pCtx, client, 0, mirrors[0])
	pTimer.Stop()
	if firstRes.err == nil {
		pool.markSucceeded(0)
		return firstRes, nil
	}
	pCancel()
	pool.recordError(0, false, firstRes.err)

	if ctx.Err() != nil {
		return probeStreamResult{}, ctx.Err()
	}
	if len(mirrors) == 1 {
		return probeStreamResult{}, firstRes.err
	}

	probeCancels := make([]context.CancelFunc, len(mirrors))
	resCh := make(chan probeStreamResult, len(mirrors)-1)
	for i := 1; i < len(mirrors); i++ {
		mCtx, mCancel := context.WithCancel(ctx)
		probeCancels[i] = mCancel
		go func(idx int, url string, reqCtx context.Context) {
			resCh <- openProbeStream(reqCtx, client, idx, url)
		}(i, mirrors[i], mCtx)
	}

	cancelAllExcept := func(keepIdx int) {
		for i := 1; i < len(mirrors); i++ {
			if i != keepIdx && probeCancels[i] != nil {
				probeCancels[i]()
			}
		}
	}

	raceTimer := time.AfterFunc(4000*time.Millisecond, func() {
		cancelAllExcept(-1)
	})
	defer raceTimer.Stop()

	remaining := len(mirrors) - 1
	for remaining > 0 {
		r := <-resCh
		remaining--
		if r.err == nil {
			raceTimer.Stop()
			pool.markSucceeded(r.idx)
			cancelAllExcept(r.idx)
			go func(rem int) {
				for rem > 0 {
					extra := <-resCh
					rem--
					if extra.resp != nil {
						_ = extra.resp.Body.Close()
					}
				}
			}(remaining)
			return r, nil
		}
		if probeCancels[r.idx] != nil {
			probeCancels[r.idx]()
		}
		pool.recordError(r.idx, false, r.err)
	}

	if ctx.Err() != nil {
		return probeStreamResult{}, ctx.Err()
	}
	if err := pool.lastError(); err != nil {
		return probeStreamResult{}, err
	}
	return probeStreamResult{}, fmt.Errorf("all speedtest mirrors failed")
}

type speedSample struct {
	elapsed time.Duration
	bytes   int64
}

func measureDirectMultiStream(ctx context.Context, hints FetchHints, mirrors []string, timeout time.Duration) (int64, error) {
	if len(mirrors) == 0 {
		return 0, fmt.Errorf("no speedtest URL configured")
	}

	sampleDuration := timeout
	if sampleDuration <= 0 {
		sampleDuration = 10 * time.Second
	}
	if sampleDuration > 20*time.Second {
		sampleDuration = 20 * time.Second
	}

	overallBudget := sampleDuration + 10*time.Second
	if sampleDuration >= 4*time.Second && overallBudget < 14*time.Second {
		overallBudget = 14 * time.Second
	}
	overallCtx, cancelOverall := context.WithTimeout(ctx, overallBudget)
	defer cancelOverall()

	dnsCache := newDirectDNSCache(overallCtx, hints)
	transport := &http.Transport{
		Proxy:                 nil,
		DisableKeepAlives:     false,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       15 * time.Second,
		TLSHandshakeTimeout:   4500 * time.Millisecond,
		ResponseHeaderTimeout: 5000 * time.Millisecond,
		// Disable HTTP/2 so concurrent workers open independent TCP streams.
		TLSNextProto: make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		DialContext: func(dCtx context.Context, network, addr string) (net.Conn, error) {
			return dialDirectCached(dCtx, network, addr, hints, dnsCache, 3500*time.Millisecond)
		},
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{Transport: transport}
	pool := newSpeedMirrorPool(mirrors)

	sampleCtx, cancelSample := context.WithCancel(overallCtx)
	defer cancelSample()

	win, err := acquireInitialSpeedStream(sampleCtx, client, pool)
	if err != nil {
		return 0, err
	}

	var totalBytes atomic.Int64
	addBytes := func(n int) {
		if totalBytes.Add(int64(n)) >= directSpeedMaxBytes {
			cancelSample()
		}
	}
	t0 := time.Now()

	var wg sync.WaitGroup
	// Worker 0 starts immediately with the already-opened winning stream, while
	// Workers 1..N-1 join on that same healthy mirror (failing over if needed).
	for w := 0; w < directSpeedWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			buf := make([]byte, 32*1024)
			preferred := win.idx

			if workerID == 0 && win.resp != nil {
				addBytes(int(win.firstRead))
				if !win.eof && sampleCtx.Err() == nil {
					_, drainErr := drainResponseBody(sampleCtx, win.resp, buf, addBytes)
					if sampleCtx.Err() != nil {
						return
					}
					if drainErr != nil {
						pool.recordError(win.idx, true, drainErr)
						preferred = -1
					}
				} else {
					_ = win.resp.Body.Close()
				}
			}

			for sampleCtx.Err() == nil {
				idx, targetURL, ok := pool.pick(preferred)
				if !ok {
					return
				}
				preferred = idx
				bytesRead, sErr := streamDirectURL(sampleCtx, client, targetURL, buf, addBytes, func() {
					pool.markSucceeded(idx)
				})
				if sampleCtx.Err() != nil {
					return
				}
				if sErr != nil {
					pool.recordError(idx, bytesRead > 0, sErr)
					preferred = -1
				}
			}
		}(w)
	}

	workersDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(workersDone)
	}()

	dlDeadline := t0.Add(sampleDuration)
	samples := make([]speedSample, 0, int(sampleDuration/directSpeedTick)+2)
	samples = append(samples, speedSample{elapsed: 0, bytes: totalBytes.Load()})

	ticker := time.NewTicker(directSpeedTick)
	defer ticker.Stop()

	var endSample *speedSample
sampleLoop:
	for {
		select {
		case <-workersDone:
			s := speedSample{elapsed: time.Since(t0), bytes: totalBytes.Load()}
			endSample = &s
			break sampleLoop
		case <-overallCtx.Done():
			s := speedSample{elapsed: time.Since(t0), bytes: totalBytes.Load()}
			endSample = &s
			break sampleLoop
		case now := <-ticker.C:
			curBytes := totalBytes.Load()
			curElapsed := now.Sub(t0)
			samples = append(samples, speedSample{elapsed: curElapsed, bytes: curBytes})
			if !now.Before(dlDeadline) || curBytes >= directSpeedMaxBytes {
				s := speedSample{elapsed: curElapsed, bytes: curBytes}
				endSample = &s
				break sampleLoop
			}
		}
	}

	cancelSample()
	<-workersDone

	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if endSample != nil && endSample.elapsed > samples[len(samples)-1].elapsed {
		samples = append(samples, *endSample)
	}

	return computeSteadyStateSpeed(samples, sampleDuration, pool)
}

func drainResponseBody(ctx context.Context, resp *http.Response, buf []byte, onBytes func(int)) (int64, error) {
	defer resp.Body.Close()
	var readTotal int64
	for ctx.Err() == nil {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			readTotal += int64(n)
			onBytes(n)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return readTotal, nil
			}
			return readTotal, readErr
		}
	}
	return readTotal, ctx.Err()
}

func streamDirectURL(
	ctx context.Context,
	client *http.Client,
	targetURL string,
	buf []byte,
	onBytes func(int),
	onHealthy func(),
) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, &speedHTTPStatusError{StatusCode: resp.StatusCode}
	}

	var readTotal int64
	var markedHealthy bool
	for ctx.Err() == nil {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			readTotal += int64(n)
			if !markedHealthy {
				markedHealthy = true
				onHealthy()
			}
			onBytes(n)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				if readTotal == 0 {
					return 0, fmt.Errorf("empty speedtest payload")
				}
				return readTotal, nil
			}
			return readTotal, readErr
		}
	}
	return readTotal, ctx.Err()
}

func computeSteadyStateSpeed(samples []speedSample, sampleDuration time.Duration, pool *speedMirrorPool) (int64, error) {
	if len(samples) == 0 {
		return 0, fmt.Errorf("empty speedtest payload")
	}
	last := samples[len(samples)-1]
	if last.bytes <= 0 {
		if err := pool.lastError(); err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("empty speedtest payload")
	}

	warmup := directSpeedWarmup
	if sampleDuration < 4500*time.Millisecond {
		warmup = (sampleDuration * 3) / 10
	}

	wIdx := -1
	for i, s := range samples {
		if s.elapsed >= warmup {
			wIdx = i
			break
		}
	}

	if wIdx >= 0 && wIdx < len(samples)-1 {
		steadyDur := last.elapsed - samples[wIdx].elapsed
		steadyBytes := last.bytes - samples[wIdx].bytes
		if steadyDur >= 1000*time.Millisecond {
			if steadyBytes <= 0 {
				if err := pool.lastError(); err != nil {
					return 0, err
				}
				return 0, fmt.Errorf("speedtest stalled during steady-state window")
			}
			bps := int64(float64(steadyBytes) / steadyDur.Seconds())
			if bps < 1 {
				bps = 1
			}
			return bps, nil
		}
	}

	if pool.allFailed() && last.elapsed < 1000*time.Millisecond {
		if err := pool.lastError(); err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("speedtest ended prematurely")
	}

	elapsed := last.elapsed
	if elapsed < time.Millisecond {
		elapsed = time.Millisecond
	}
	bps := int64(float64(last.bytes) / elapsed.Seconds())
	if bps < 1 {
		bps = 1
	}
	return bps, nil
}
