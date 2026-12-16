package xraywrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/infra/conf"
)

const (
	// DefaultRealPingURL matches v2rayN's default Real Delay endpoint.
	DefaultRealPingURL = "http://www.gstatic.com/generate_204"
	// FallbackRealPingURL is used when DefaultRealPingURL fails or times out
	// (e.g., an exit server routes or drops Google domains while Cloudflare works).
	FallbackRealPingURL = "http://cp.cloudflare.com/generate_204"
	// DefaultSpeedTestURL uses Cloudflare's 10 MB speedtest endpoint.
	DefaultSpeedTestURL = "https://speed.cloudflare.com/__down?bytes=10000000"
)

var defaultRealPingMirrors = []string{
	DefaultRealPingURL,
	FallbackRealPingURL,
}

var defaultSpeedTestMirrors = []string{
	DefaultSpeedTestURL,
	"https://cachefly.cachefly.net/10mb.test",
	"https://proof.ovh.net/files/10Mb.dat",
	"https://fra-de-ping.vultr.com/vultr.com.100MB.bin",
	"https://speed.cloudflare.com/__down?bytes=5000000",
	"https://lax-ca-us-ping.vultr.com/vultr.com.100MB.bin",
	"https://nbg1-speed.hetzner.com/100MB.bin",
	"https://fsn1-speed.hetzner.com/100MB.bin",
}

type probeHTTPStatusError struct {
	StatusCode int
}

func (e *probeHTTPStatusError) Error() string {
	return fmt.Sprintf("unexpected probe status %d", e.StatusCode)
}

type speedHTTPStatusError struct {
	StatusCode int
}

func (e *speedHTTPStatusError) Error() string {
	return fmt.Sprintf("unexpected speedtest status %d", e.StatusCode)
}

var globalProbeSeq atomic.Uint64

type probeDialTarget struct {
	inst *core.Instance
	tag  string
}

type probeDialTargetKey struct{}

// Prober manages an in-memory Xray core instance with zero local port bindings
// to run v2rayN-style Real Delay HTTP probes and dialerProxy chain tests at high throughput.
type Prober struct {
	mu              sync.RWMutex
	inst            *core.Instance
	ohm             outbound.Manager
	registryID      uint64
	completed         atomic.Uint64
	recycling         atomic.Bool
	testURLs          []string
	testURLIdx        atomic.Uint32
	fallbackOnTimeout atomic.Bool
	speedTestURLs     []string
	speedURLIdx     atomic.Uint32
	recycleN        uint64
	sharedTransport *http.Transport
	probeClient     *http.Client
	speedClient     *http.Client
}

// NewProber starts a lightweight in-memory Xray instance with only dispatcher + outbound manager.
func NewProber(testURL string) (*Prober, error) {
	return NewProberWithURLs(testURL, "")
}

// NewProberWithURLs starts an in-memory Prober configured with custom ping and speedtest URLs.
func NewProberWithURLs(testURL, speedTestURL string) (*Prober, error) {
	var testURLs []string
	if trimmed := strings.TrimSpace(testURL); trimmed != "" {
		testURLs = []string{trimmed}
	} else {
		testURLs = append([]string(nil), defaultRealPingMirrors...)
	}
	var speedURLs []string
	if trimmed := strings.TrimSpace(speedTestURL); trimmed != "" {
		speedURLs = []string{trimmed}
	} else {
		speedURLs = append([]string(nil), defaultSpeedTestMirrors...)
	}
	transport := newSharedTaggedTransport()
	p := &Prober{
		testURLs:        testURLs,
		speedTestURLs:   speedURLs,
		recycleN:        250,
		sharedTransport: transport,
		probeClient: &http.Client{
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		speedClient: &http.Client{
			Transport: transport,
		},
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.initInstanceLocked(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Prober) initInstanceLocked() error {
	cfgJSON := `{
		"log": {"loglevel": "none"},
		"outbounds": [
			{"tag": "direct", "protocol": "freedom"}
		]
	}`
	coreCfg, err := core.LoadConfig("json", strings.NewReader(cfgJSON))
	if err != nil {
		return err
	}
	inst, err := NewCoreWithSharedDialer(coreCfg)
	if err != nil {
		return err
	}
	if err := inst.Start(); err != nil {
		_ = inst.Close()
		return err
	}
	ohm := inst.GetFeature(outbound.ManagerType()).(outbound.Manager)
	p.inst = inst
	p.ohm = ohm
	p.registryID = registerProberOutboundManager(ohm)
	return nil
}

// Close shuts down the underlying Xray instance.
func (p *Prober) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sharedTransport != nil {
		p.sharedTransport.CloseIdleConnections()
	}
	if p.registryID != 0 {
		unregisterProberOutboundManager(p.registryID)
		p.registryID = 0
	}
	if p.inst != nil {
		err := p.inst.Close()
		p.inst = nil
		p.ohm = nil
		return err
	}
	return nil
}

// Recycle waits for active probes to finish and resets the in-memory Xray instance
// to keep memory usage bounded across 11,000+ config scans.
func (p *Prober) Recycle() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sharedTransport != nil {
		p.sharedTransport.CloseIdleConnections()
	}
	if p.registryID != 0 {
		unregisterProberOutboundManager(p.registryID)
		p.registryID = 0
	}
	if p.inst != nil {
		_ = p.inst.Close()
		p.inst = nil
		p.ohm = nil
	}
	return p.initInstanceLocked()
}

// NewProberPool creates `workers` isolated in-memory Prober instances.
// On failure, any already-created instances are closed before returning the error.
func NewProberPool(workers int, testURL string) ([]*Prober, error) {
	return NewProberPoolWithSpeedURL(workers, testURL, "")
}

// NewProberPoolWithSpeedURL creates `workers` isolated in-memory Prober instances
// with explicit Real Delay and Speedtest URLs.
func NewProberPoolWithSpeedURL(workers int, testURL, speedTestURL string) ([]*Prober, error) {
	if workers < 1 {
		workers = 1
	}
	pool := make([]*Prober, 0, workers)
	for i := 0; i < workers; i++ {
		p, err := NewProberWithURLs(testURL, speedTestURL)
		if err != nil {
			CloseProbers(pool)
			return nil, err
		}
		pool = append(pool, p)
	}
	return pool, nil
}

// CloseProbers closes every Prober in the slice.
func CloseProbers(probers []*Prober) {
	for _, p := range probers {
		if p != nil {
			_ = p.Close()
		}
	}
}

func removeAndCloseHandler(ohm outbound.Manager, tag string) {
	h := ohm.GetHandler(tag)
	_ = ohm.RemoveHandler(context.Background(), tag)
	if h != nil {
		_ = h.Close()
	}
}

// MaybeRecycle triggers Recycle once every recycleN completed probes under write lock.
func (p *Prober) MaybeRecycle() {
	if p.recycleN == 0 {
		return
	}
	c := p.completed.Add(1)
	if c%p.recycleN == 0 && p.recycling.CompareAndSwap(false, true) {
		defer p.recycling.Store(false)
		_ = p.Recycle()
	}
}

func safeBuildOutbound(ob *conf.OutboundDetourConfig) (built *core.OutboundHandlerConfig, err error) {
	defer func() {
		if r := recover(); r != nil {
			built = nil
			err = fmt.Errorf("invalid outbound config: %v", r)
		}
	}()
	return ob.Build()
}

func addProbeOutboundHandler(inst *core.Instance, ohm outbound.Manager, built *core.OutboundHandlerConfig) error {
	return addProbeOutboundHandlerWrapped(inst, ohm, built, nil)
}

func addProbeOutboundHandlerWrapped(inst *core.Instance, ohm outbound.Manager, built *core.OutboundHandlerConfig, wrap func(outbound.Handler) outbound.Handler) error {
	raw, err := core.CreateObject(inst, built)
	if err != nil {
		return err
	}
	h, ok := raw.(outbound.Handler)
	if !ok {
		return fmt.Errorf("created object is not an outbound.Handler")
	}
	if wrap != nil {
		h = wrap(h)
	}
	wrapped := newProbeOutboundHandler(h, ohm, built)
	if err := ohm.AddHandler(context.Background(), wrapped); err != nil {
		_ = wrapped.Close()
		return err
	}
	return nil
}

// MeasureRealDelay measures true HTTP round-trip latency (v2rayN GetRealPingTime method)
// directly through the given outbound detour config in memory. Returns -1 on failure.
func (p *Prober) MeasureRealDelay(ctx context.Context, ob *conf.OutboundDetourConfig, timeout time.Duration) (delay int, err error) {
	defer func() {
		if r := recover(); r != nil {
			delay = -1
			err = fmt.Errorf("probe panic recovered: %v", r)
		}
	}()

	p.mu.RLock()
	defer p.mu.RUnlock()

	if p.inst == nil || p.ohm == nil {
		return -1, fmt.Errorf("prober is closed")
	}
	inst := p.inst
	ohm := p.ohm

	id := globalProbeSeq.Add(1)
	tag := fmt.Sprintf("probe-%d", id)
	obCopy := *ob
	obCopy.Tag = tag

	built, err := safeBuildOutbound(&obCopy)
	if err != nil {
		return -1, err
	}
	if err := addProbeOutboundHandler(inst, ohm, built); err != nil {
		return -1, err
	}
	defer removeAndCloseHandler(ohm, tag)

	return p.httpProbeViaTag(ctx, inst, tag, timeout, p.fallbackOnTimeout.Load())
}

// SetFallbackOnTimeout controls whether single-hop MeasureRealDelay retries the
// fallback probe URL (e.g. Cloudflare) on request timeouts in addition to HTTP
// status errors. Chain probes always allow fallback on timeout.
func (p *Prober) SetFallbackOnTimeout(enabled bool) {
	p.fallbackOnTimeout.Store(enabled)
}

func (p *Prober) withChainTag(hopOb, mainOb *conf.OutboundDetourConfig, fn func(inst *core.Instance, chainTag string) error) error {
	return p.withChainTagWrapped(hopOb, mainOb, nil, fn)
}

func (p *Prober) withChainTagWrapped(hopOb, mainOb *conf.OutboundDetourConfig, wrapHop func(outbound.Handler) outbound.Handler, fn func(inst *core.Instance, chainTag string) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("chain probe panic recovered: %v", r)
		}
	}()

	p.mu.RLock()
	defer p.mu.RUnlock()

	if p.inst == nil || p.ohm == nil {
		return fmt.Errorf("prober is closed")
	}
	inst := p.inst
	ohm := p.ohm

	id := globalProbeSeq.Add(1)
	hopTag := fmt.Sprintf("hop-%d", id)
	chainTag := fmt.Sprintf("chain-%d", id)

	hopCopy := *hopOb
	hopCopy.Tag = hopTag
	hopBuilt, err := safeBuildOutbound(&hopCopy)
	if err != nil {
		return err
	}
	if err := addProbeOutboundHandlerWrapped(inst, ohm, hopBuilt, wrapHop); err != nil {
		return err
	}
	defer removeAndCloseHandler(ohm, hopTag)

	mainCopy := cloneOutboundWithDialerProxy(mainOb, chainTag, hopTag)
	mainBuilt, err := safeBuildOutbound(mainCopy)
	if err != nil {
		return err
	}
	if err := addProbeOutboundHandler(inst, ohm, mainBuilt); err != nil {
		return err
	}
	defer removeAndCloseHandler(ohm, chainTag)

	return fn(inst, chainTag)
}

func (p *Prober) withSingleTag(ob *conf.OutboundDetourConfig, fn func(inst *core.Instance, tag string) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("outbound probe panic recovered: %v", r)
		}
	}()

	p.mu.RLock()
	defer p.mu.RUnlock()

	if p.inst == nil || p.ohm == nil {
		return fmt.Errorf("prober is closed")
	}
	inst := p.inst
	ohm := p.ohm

	id := globalProbeSeq.Add(1)
	tag := fmt.Sprintf("direct-probe-%d", id)
	obCopy := *ob
	obCopy.Tag = tag

	built, err := safeBuildOutbound(&obCopy)
	if err != nil {
		return err
	}
	if err := addProbeOutboundHandler(inst, ohm, built); err != nil {
		return err
	}
	defer removeAndCloseHandler(ohm, tag)

	return fn(inst, tag)
}

// MeasureChainDelay measures end-to-end Real Delay through a 2-hop proxy chain
// using v2rayN's dialerProxy method (mainExit.streamSettings.sockopt.dialerProxy = hopTag).
func (p *Prober) MeasureChainDelay(ctx context.Context, hopOb *conf.OutboundDetourConfig, mainOb *conf.OutboundDetourConfig, timeout time.Duration) (int, error) {
	var delay int
	err := p.withChainTag(hopOb, mainOb, func(inst *core.Instance, chainTag string) error {
		d, err := p.httpProbeViaTag(ctx, inst, chainTag, timeout, true)
		delay = d
		return err
	})
	if err != nil {
		return -1, err
	}
	return delay, nil
}

// MeasureOutboundSpeed measures sustained HTTP download throughput (bytes/sec)
// directly through a single outbound (such as a CDN node), rotating fallback mirrors.
func (p *Prober) MeasureOutboundSpeed(ctx context.Context, ob *conf.OutboundDetourConfig, timeout time.Duration) (int64, error) {
	return p.measureSpeedWithDialer(ctx, timeout, func(fn func(inst *core.Instance, tag string) error) error {
		return p.withSingleTag(ob, fn)
	})
}

// MeasureChainDelayWithHopWrapper measures end-to-end Real Delay through a 2-hop chain
// while optionally wrapping the built hop outbound handler (e.g., for TLS record splitting).
func (p *Prober) MeasureChainDelayWithHopWrapper(ctx context.Context, hopOb *conf.OutboundDetourConfig, mainOb *conf.OutboundDetourConfig, wrapHop func(outbound.Handler) outbound.Handler, timeout time.Duration) (int, error) {
	var delay int
	err := p.withChainTagWrapped(hopOb, mainOb, wrapHop, func(inst *core.Instance, chainTag string) error {
		d, err := p.httpProbeViaTag(ctx, inst, chainTag, timeout, true)
		delay = d
		return err
	})
	if err != nil {
		return -1, err
	}
	return delay, nil
}

// MeasureChainSpeedWithHopWrapper measures sustained HTTP download throughput through
// a 2-hop chain while optionally wrapping the built hop outbound handler.
func (p *Prober) MeasureChainSpeedWithHopWrapper(ctx context.Context, hopOb *conf.OutboundDetourConfig, mainOb *conf.OutboundDetourConfig, wrapHop func(outbound.Handler) outbound.Handler, timeout time.Duration) (int64, error) {
	return p.measureSpeedWithDialer(ctx, timeout, func(fn func(inst *core.Instance, tag string) error) error {
		return p.withChainTagWrapped(hopOb, mainOb, wrapHop, fn)
	})
}

// MeasureChainSpeed measures sustained HTTP download throughput (bytes/sec) through
// a 2-hop proxy chain within the bounded timeout window, rotating fallback mirrors on
// upstream HTTP rate-limits, resets, TLS failures, or timeouts.
func (p *Prober) MeasureChainSpeed(ctx context.Context, hopOb *conf.OutboundDetourConfig, mainOb *conf.OutboundDetourConfig, timeout time.Duration) (int64, error) {
	return p.measureSpeedWithDialer(ctx, timeout, func(fn func(inst *core.Instance, tag string) error) error {
		return p.withChainTag(hopOb, mainOb, fn)
	})
}

func (p *Prober) measureSpeedWithDialer(ctx context.Context, timeout time.Duration, withTag func(fn func(inst *core.Instance, tag string) error) error) (int64, error) {
	if len(p.speedTestURLs) == 0 {
		return 0, fmt.Errorf("no speedtest URL configured")
	}
	overallBudget := timeout
	if len(p.speedTestURLs) > 1 {
		overallBudget = timeout + 3*time.Second
		if overallBudget > 13*time.Second {
			overallBudget = 13 * time.Second
		}
		if overallBudget < timeout {
			overallBudget = timeout
		}
	}
	overallCtx, cancelOverall := context.WithTimeout(ctx, overallBudget)
	defer cancelOverall()

	startIdx := int(p.speedURLIdx.Load())
	var lastErr error
	for attempt := 0; attempt < len(p.speedTestURLs); attempt++ {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if overallCtx.Err() != nil {
			break
		}
		idx := (startIdx + attempt) % len(p.speedTestURLs)
		targetURL := p.speedTestURLs[idx]

		attemptTimeout := timeout
		if attempt > 0 && attemptTimeout > 10*time.Second {
			attemptTimeout = 10 * time.Second
		}

		var bps int64
		err := withTag(func(inst *core.Instance, tag string) error {
			speed, err := p.httpSpeedViaTag(ctx, overallCtx, inst, tag, targetURL, attemptTimeout)
			bps = speed
			return err
		})
		if err == nil && bps > 0 {
			p.speedURLIdx.Store(uint32(idx))
			return bps, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
	}
	if lastErr == nil {
		lastErr = overallCtx.Err()
	}
	return 0, lastErr
}

func newSharedTaggedTransport() *http.Transport {
	return &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			target, ok := dialCtx.Value(probeDialTargetKey{}).(probeDialTarget)
			if !ok || target.inst == nil || target.tag == "" {
				return nil, fmt.Errorf("missing probe dial target")
			}
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			port, err := xnet.PortFromString(portStr)
			if err != nil {
				return nil, err
			}
			xNetwork := xnet.Network_TCP
			if strings.HasPrefix(network, "udp") {
				xNetwork = xnet.Network_UDP
			}
			dest := xnet.Destination{
				Network: xNetwork,
				Address: xnet.ParseAddress(host),
				Port:    port,
			}
			// Skip local DNS resolution on probes so censored ISP DNS never poisons target domains.
			taggedCtx := session.ContextWithContent(dialCtx, &session.Content{SkipDNSResolve: true})
			taggedCtx = session.SetForcedOutboundTagToContext(taggedCtx, target.tag)
			return core.Dial(taggedCtx, target.inst, dest)
		},
	}
}

func (p *Prober) httpProbeViaTag(ctx context.Context, inst *core.Instance, tag string, timeout time.Duration, allowTimeoutFallback bool) (int, error) {
	if len(p.testURLs) == 0 {
		return -1, fmt.Errorf("no probe URL configured")
	}
	startIdx := int(p.testURLIdx.Load())
	var lastErr error
	for attempt := 0; attempt < len(p.testURLs); attempt++ {
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		idx := (startIdx + attempt) % len(p.testURLs)
		targetURL := p.testURLs[idx]

		attemptTimeout := timeout
		if attempt > 0 && attemptTimeout > 10*time.Second {
			attemptTimeout = 10 * time.Second
		}
		ms, err := p.httpProbeSingle(ctx, inst, tag, targetURL, attemptTimeout)
		if err == nil {
			p.testURLIdx.Store(uint32(idx))
			return ms, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		var statusErr *probeHTTPStatusError
		if !allowTimeoutFallback && !errors.As(err, &statusErr) {
			break
		}
	}
	return -1, lastErr
}

func (p *Prober) httpProbeSingle(ctx context.Context, inst *core.Instance, tag string, targetURL string, timeout time.Duration) (int, error) {
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	reqCtx := context.WithValue(probeCtx, probeDialTargetKey{}, probeDialTarget{inst: inst, tag: tag})
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return -1, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")

	start := time.Now()
	resp, err := p.probeClient.Do(req)
	if err != nil {
		return -1, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK && (resp.StatusCode < 300 || resp.StatusCode >= 400) {
		return -1, &probeHTTPStatusError{StatusCode: resp.StatusCode}
	}
	ms := int(time.Since(start).Milliseconds())
	if ms < 1 {
		ms = 1
	}
	return ms, nil
}

func (p *Prober) httpSpeedViaTag(parentCtx context.Context, budgetCtx context.Context, inst *core.Instance, tag string, targetURL string, timeout time.Duration) (int64, error) {
	reqCtx := context.WithValue(budgetCtx, probeDialTargetKey{}, probeDialTarget{inst: inst, tag: tag})
	return measureHTTPSpeedWithWindow(parentCtx, reqCtx, p.speedClient, targetURL, timeout)
}

func measureHTTPSpeedWithWindow(parentCtx context.Context, baseCtx context.Context, client *http.Client, targetURL string, timeout time.Duration) (int64, error) {
	attemptCtx, attemptCancel := context.WithCancel(baseCtx)
	defer attemptCancel()

	timer := time.AfterFunc(timeout, attemptCancel)
	defer timer.Stop()

	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")

	reqStart := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, &speedHTTPStatusError{StatusCode: resp.StatusCode}
	}

	// Once headers arrive, allow a bounded body-sampling window so slower multi-hop TLS setups
	// still record real throughput instead of timing out at 0 bytes.
	sampleWindow := timeout
	if sampleWindow > 10*time.Second {
		sampleWindow = 10 * time.Second
	}
	remaining := time.Until(reqStart.Add(timeout))
	minBodyWindow := 1500 * time.Millisecond
	if timeout < minBodyWindow {
		minBodyWindow = timeout
	}
	if remaining < minBodyWindow {
		remaining = minBodyWindow
	}
	if remaining > sampleWindow {
		remaining = sampleWindow
	}
	timer.Reset(remaining)

	dlStart := time.Now()
	buf := make([]byte, 32*1024)
	var totalBytes int64
	var readErr error
	const maxSpeedTestBytes int64 = 10 * 1024 * 1024
	for totalBytes < maxSpeedTestBytes {
		toRead := len(buf)
		if rem := maxSpeedTestBytes - totalBytes; rem < int64(toRead) {
			toRead = int(rem)
		}
		n, err := resp.Body.Read(buf[:toRead])
		if n > 0 {
			totalBytes += int64(n)
		}
		if err != nil {
			readErr = err
			break
		}
	}

	// Never treat a parent-cancelled scan or an early mid-stream socket reset as valid.
	if parentCtx.Err() != nil {
		return 0, parentCtx.Err()
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) && attemptCtx.Err() == nil && time.Since(dlStart) < 500*time.Millisecond {
		return 0, readErr
	}
	if totalBytes == 0 {
		if readErr != nil {
			return 0, readErr
		}
		return 0, fmt.Errorf("empty speedtest payload")
	}

	elapsed := time.Since(dlStart)
	if elapsed < 250*time.Millisecond {
		elapsed = time.Since(reqStart)
	}
	if elapsed < time.Millisecond {
		elapsed = time.Millisecond
	}
	bps := int64(float64(totalBytes) / elapsed.Seconds())
	if bps < 1 {
		bps = 1
	}
	return bps, nil
}
