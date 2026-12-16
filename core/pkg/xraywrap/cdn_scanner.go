package xraywrap

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
)

type cdnCandidate struct {
	provider   string
	node       model.ConfigNode
	resolvedIP string
	delayMs    int
	origIndex  int
	origLabel  string
}

// CdnScanner tests Cloudflare and Fastly CDN address variations by replacing each
// base config's address, measuring real delay, and running sequential speedtests.
type CdnScanner struct {
	mu       sync.Mutex
	running  bool
	cancel   context.CancelFunc
	progress model.ScanProgress
	items    []model.ProxyChainItem
}

// NewCdnScanner creates a new idle CdnScanner.
func NewCdnScanner() *CdnScanner {
	return &CdnScanner{
		progress: model.ScanProgress{Phase: "idle"},
	}
}

func (s *CdnScanner) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *CdnScanner) Progress() model.ScanProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

func (s *CdnScanner) Items() []model.ProxyChainItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.ProxyChainItem, len(s.items))
	copy(out, s.items)
	return out
}

func (s *CdnScanner) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Start launches the CDN scan asynchronously and returns immediately unless already running.
func (s *CdnScanner) Start(parentCtx context.Context, req model.CdnScanRequest, cb ScanCallbacks) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return fmt.Errorf("CDN scan already running")
	}
	ctx, cancel := context.WithCancel(parentCtx)
	s.cancel = cancel
	s.running = true
	s.items = nil
	s.progress = model.ScanProgress{
		Phase:   "real_ping",
		Running: true,
		Message: "Testing CDN endpoints...",
	}
	s.mu.Unlock()

	go s.run(ctx, req, cb)
	return nil
}

func (s *CdnScanner) emitProgress(cb ScanCallbacks, startTime time.Time, fn func(*model.ScanProgress)) {
	s.mu.Lock()
	fn(&s.progress)
	s.progress.ElapsedMs = time.Since(startTime).Milliseconds()
	snap := s.progress
	s.mu.Unlock()
	if cb.OnProgress != nil {
		cb.OnProgress(snap)
	}
}

func buildCdnCandidates(req model.CdnScanRequest) ([]cdnCandidate, error) {
	if len(req.Items) > 0 {
		out := make([]cdnCandidate, 0, len(req.Items))
		for _, it := range req.Items {
			prov := "Cloudflare"
			lowerLabel := strings.ToLower(it.Label)
			lowerRemark := strings.ToLower(it.Hop.Remark)
			if strings.Contains(lowerLabel, "fastly") || strings.Contains(lowerRemark, "fastly") || strings.HasPrefix(it.Hop.ID, "cdn-fastly-") {
				prov = "Fastly"
			}
			out = append(out, cdnCandidate{
				provider:  prov,
				node:      it.Hop,
				origIndex: it.Index,
				origLabel: it.Label,
			})
		}
		return out, nil
	}
	cfURI := strings.TrimSpace(req.CloudflareURI)
	fastlyURI := strings.TrimSpace(req.FastlyURI)
	if cfURI == "" && fastlyURI == "" {
		return nil, fmt.Errorf("no exit config: activate the app first")
	}

	var cfNode, fastlyNode model.ConfigNode
	var cfAddrs, fastlyAddrs []string
	if cfURI != "" {
		node, reason, ok := parser.ParseURI(cfURI)
		if !ok {
			return nil, fmt.Errorf("invalid Cloudflare CDN config (%s)", reason)
		}
		cfNode = node
		cfAddrs = req.CloudflareAddresses
		if len(cfAddrs) == 0 {
			cfAddrs = []string{node.Address}
		}
	}
	if fastlyURI != "" {
		node, reason, ok := parser.ParseURI(fastlyURI)
		if !ok {
			return nil, fmt.Errorf("invalid Fastly CDN config (%s)", reason)
		}
		fastlyNode = node
		fastlyAddrs = req.FastlyAddresses
		if len(fastlyAddrs) == 0 {
			fastlyAddrs = []string{node.Address}
		}
	}

	out := make([]cdnCandidate, 0, len(cfAddrs)+len(fastlyAddrs))
	for _, rawAddr := range cfAddrs {
		addr := strings.TrimSpace(rawAddr)
		if addr == "" {
			continue
		}
		n := cfNode
		n.Address = addr
		n.Remark = "Cloudflare · " + addr
		n.ID = "cdn-cf-" + addr
		out = append(out, cdnCandidate{provider: "Cloudflare", node: n})
	}
	for _, rawAddr := range fastlyAddrs {
		addr := strings.TrimSpace(rawAddr)
		if addr == "" {
			continue
		}
		n := fastlyNode
		n.Address = addr
		n.Remark = "Fastly · " + addr
		n.ID = "cdn-fastly-" + addr
		out = append(out, cdnCandidate{provider: "Fastly", node: n})
	}
	return out, nil
}

func (s *CdnScanner) run(ctx context.Context, req model.CdnScanRequest, cb ScanCallbacks) {
	startTime := time.Now()
	defer func() {
		s.mu.Lock()
		s.running = false
		s.cancel = nil
		s.progress.Running = false
		s.progress.ElapsedMs = time.Since(startTime).Milliseconds()
		snap := s.progress
		s.mu.Unlock()
		if cb.OnProgress != nil {
			cb.OnProgress(snap)
		}
	}()

	candidates, err := buildCdnCandidates(req)
	if err != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = err.Error()
			p.Message = "Invalid CDN config"
		})
		return
	}
	if len(candidates) == 0 {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "done"
			p.Message = "No CDN addresses configured"
		})
		return
	}

	nodes := make([]model.ConfigNode, len(candidates))
	for i, c := range candidates {
		nodes[i] = c.node
	}

	s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
		p.TotalRaw = len(candidates)
		p.TotalParsed = len(candidates)
		p.TotalUnique = len(candidates)
		p.Phase = "real_ping"
		p.Message = fmt.Sprintf("Testing %d CDN addresses...", len(candidates))
	})

	dnsCache := resolveHostnamesBatch(ctx, nodes, 16, 2000*time.Millisecond)
	for i := range candidates {
		candidates[i].resolvedIP = dnsCache[candidates[i].node.Address]
	}

	if ctx.Err() != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "stopped"
			p.Message = "CDN scan stopped"
		})
		return
	}

	pingWorkers := clampInt(req.PingWorkers, 1, 16, minInt(len(candidates), 8))
	speedWorkers := clampInt(req.SpeedWorkers, 1, 4, 1)
	pingTimeout := time.Duration(clampInt(req.PingTimeoutMs, 1000, 10000, 3200)) * time.Millisecond
	speedTimeout := time.Duration(clampInt(req.SpeedTimeoutMs, 1500, 30000, 10000)) * time.Millisecond

	pingProbers, err := NewProberPool(pingWorkers, req.TestURL)
	if err != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Failed to initialize CDN ping probers: " + err.Error()
		})
		return
	}
	defer CloseProbers(pingProbers)
	for _, p := range pingProbers {
		p.SetFallbackOnTimeout(true)
	}

	speedProbers, err := NewProberPoolWithSpeedURL(speedWorkers, req.TestURL, req.SpeedTestURL)
	if err != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Failed to initialize CDN speedtest probers: " + err.Error()
		})
		return
	}
	defer CloseProbers(speedProbers)

	var pingChecked atomic.Int64
	var pingHealthy atomic.Int64
	var speedChecked atomic.Int64
	var speedHealthy atomic.Int64
	var cfIndex atomic.Int64
	var fastlyIndex atomic.Int64

	var healthyMu sync.Mutex
	var healthy []cdnCandidate

	jobs := make(chan cdnCandidate, len(candidates))
	for _, c := range candidates {
		jobs <- c
	}
	close(jobs)

	var pingWG sync.WaitGroup
	for i := 0; i < pingWorkers; i++ {
		workerProber := pingProbers[i%len(pingProbers)]
		pingWG.Add(1)
		go func(prober *Prober) {
			defer pingWG.Done()
			for cand := range jobs {
				if ctx.Err() != nil {
					return
				}
				ob, err := BuildOutboundDetour(cand.node, "cdn-ping", "", cand.resolvedIP, 0, "")
				if err != nil {
					pingChecked.Add(1)
					continue
				}
				delay, err := prober.MeasureRealDelay(ctx, ob, pingTimeout)
				checked := pingChecked.Add(1)
				if err == nil && delay > 0 {
					pingHealthy.Add(1)
					cand.delayMs = delay
					healthyMu.Lock()
					healthy = append(healthy, cand)
					healthyMu.Unlock()
				}
				s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
					p.PingChecked = int(checked)
					p.PingHealthy = int(pingHealthy.Load())
				})
			}
		}(workerProber)
	}
	pingWG.Wait()

	if ctx.Err() != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "stopped"
			p.Message = "CDN scan stopped"
		})
		return
	}

	if len(healthy) == 0 {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "done"
			p.Message = "No working CDN endpoints found"
		})
		return
	}

	s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
		p.Phase = "speed_test"
		p.PingChecked = int(pingChecked.Load())
		p.PingHealthy = int(pingHealthy.Load())
		p.Message = fmt.Sprintf("Speedtesting %d reachable CDN endpoints...", len(healthy))
	})

	speedJobs := make(chan cdnCandidate, len(healthy))
	for _, c := range healthy {
		speedJobs <- c
	}
	close(speedJobs)

	var speedWG sync.WaitGroup
	for i := 0; i < speedWorkers; i++ {
		workerProber := speedProbers[i%len(speedProbers)]
		speedWG.Add(1)
		go func(prober *Prober) {
			defer speedWG.Done()
			for cand := range speedJobs {
				if ctx.Err() != nil {
					return
				}
				ob, err := BuildOutboundDetour(cand.node, "cdn-speed", "", cand.resolvedIP, 0, "")
				if err != nil {
					speedChecked.Add(1)
					continue
				}
				bps, err := prober.MeasureOutboundSpeed(ctx, ob, speedTimeout)
				checked := speedChecked.Add(1)
				if err == nil && bps > 0 {
					healthyCount := speedHealthy.Add(1)
					label := cand.origLabel
					idx := cand.origIndex
					if label == "" {
						if cand.provider == "Fastly" {
							idx = int(fastlyIndex.Add(1))
							label = fmt.Sprintf("Fastly %d", idx)
						} else {
							idx = int(cfIndex.Add(1))
							label = fmt.Sprintf("Cloudflare %d", idx)
						}
					}
					if idx <= 0 {
						idx = int(healthyCount)
					}
					item := model.ProxyChainItem{
						Index:            idx,
						Label:            label,
						Hop:              cand.node,
						HopDelayMs:       cand.delayMs,
						ChainDelayMs:     cand.delayMs,
						SpeedBytesPerSec: bps,
						TestedAt:         time.Now().UnixMilli(),
					}
					s.mu.Lock()
					s.items = append(s.items, item)
					sortChainsBestFirst(s.items)
					snapshot := make([]model.ProxyChainItem, len(s.items))
					copy(snapshot, s.items)
					s.mu.Unlock()

					if cb.OnChains != nil {
						cb.OnChains(snapshot)
					} else if cb.OnChain != nil {
						cb.OnChain(item)
					}
				}
				s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
					p.SpeedChecked = int(checked)
					p.SpeedHealthy = int(speedHealthy.Load())
				})
			}
		}(workerProber)
	}
	speedWG.Wait()

	s.mu.Lock()
	keptCount := len(s.items)
	s.mu.Unlock()

	finalPhase := "done"
	finalMsg := fmt.Sprintf("Found %d working CDN endpoints out of %d", keptCount, len(candidates))
	if keptCount == 0 {
		finalMsg = "No working CDN endpoints found"
	}
	if ctx.Err() != nil {
		finalPhase = "stopped"
		finalMsg = fmt.Sprintf("Stopped with %d working CDN endpoints", keptCount)
	}

	s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
		p.Phase = finalPhase
		p.PingChecked = int(pingChecked.Load())
		p.PingHealthy = int(pingHealthy.Load())
		p.SpeedChecked = int(speedChecked.Load())
		p.SpeedHealthy = int(speedHealthy.Load())
		p.Message = finalMsg
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
