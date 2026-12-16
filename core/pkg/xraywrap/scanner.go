package xraywrap

import (
	"container/heap"
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
)

// ScanCallbacks receives streaming progress and discovered Proxy Chain items.
type ScanCallbacks struct {
	OnProgress func(model.ScanProgress)
	OnChain    func(model.ProxyChainItem)
	OnChains   func([]model.ProxyChainItem)
}

// Scanner executes the 4-stage pipeline:
// 1. Fetch & deduplicate ~11k configs
// 2. Concurrent DNS cache + fast TCP pre-filter + v2rayN Real Delay (generate_204)
// 3. Pipelined dialerProxy chain ping tests against the main exit config
// 4. Separate speedtest worker pool (default 1 at a time) measuring bridges that got ping
type Scanner struct {
	mu       sync.Mutex
	running  bool
	cancel   context.CancelFunc
	progress model.ScanProgress
	chains   []model.ProxyChainItem
}

func NewScanner() *Scanner {
	return &Scanner{
		progress: model.ScanProgress{Phase: "idle"},
	}
}

func (s *Scanner) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *Scanner) Progress() model.ScanProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

func (s *Scanner) Chains() []model.ProxyChainItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.ProxyChainItem, len(s.chains))
	copy(out, s.chains)
	return out
}

func (s *Scanner) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Start launches the scan asynchronously and returns immediately unless already running.
func (s *Scanner) Start(parentCtx context.Context, req model.ScanRequest, cb ScanCallbacks) error {
	return s.StartWithHints(parentCtx, req, FetchHints{}, cb)
}

// StartWithHints launches the scan asynchronously with runtime proxy and physical-socket hints.
func (s *Scanner) StartWithHints(parentCtx context.Context, req model.ScanRequest, hints FetchHints, cb ScanCallbacks) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return fmt.Errorf("scan already running")
	}
	ctx, cancel := context.WithCancel(parentCtx)
	s.cancel = cancel
	s.running = true
	s.chains = nil
	initPhase := "fetching"
	initMsg := "Downloading configs..."
	if len(req.Items) > 0 {
		initPhase = "real_ping"
		initMsg = fmt.Sprintf("Re-testing %d bridges...", len(req.Items))
	}
	s.progress = model.ScanProgress{
		Phase:                  initPhase,
		Running:                true,
		Message:                initMsg,
		DirectSpeedBytesPerSec: req.DirectSpeedBytesPerSec,
	}
	s.mu.Unlock()

	go s.run(ctx, req, hints, cb)
	return nil
}

func (s *Scanner) emitProgress(cb ScanCallbacks, startTime time.Time, fn func(*model.ScanProgress)) {
	s.mu.Lock()
	fn(&s.progress)
	s.progress.ElapsedMs = time.Since(startTime).Milliseconds()
	snap := s.progress
	s.mu.Unlock()
	if cb.OnProgress != nil {
		cb.OnProgress(snap)
	}
}

func (s *Scanner) run(ctx context.Context, req model.ScanRequest, hints FetchHints, cb ScanCallbacks) {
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

	mainURI := strings.TrimSpace(req.MainConfigURI)
	mainNode, reason, ok := parser.ParseURI(mainURI)
	if !ok {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Invalid main config URI (" + reason + ")"
		})
		return
	}
	mainOb, err := BuildOutboundDetour(mainNode, "main-exit", "", "", 0, "")
	if err != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Main config build error: " + err.Error()
		})
		return
	}

	speedTimeout := time.Duration(clampInt(req.SpeedTimeoutMs, 1500, 30000, 10000)) * time.Millisecond
	directBps := req.DirectSpeedBytesPerSec
	isRetest := len(req.Items) > 0

	// Apply defaults tuned for 11k config throughput
	tcpConc, pingWorkers, pingConc, chainConc := resolveScanConcurrency(req)
	speedWorkers := resolveSpeedWorkers(req)
	tcpTimeout := time.Duration(clampInt(req.TcpTimeoutMs, 400, 5000, 1400)) * time.Millisecond
	pingTimeout := time.Duration(clampInt(req.PingTimeoutMs, 1000, 10000, 3200)) * time.Millisecond
	chainTimeout := time.Duration(clampInt(req.ChainTimeoutMs, 1500, 15000, 5000)) * time.Millisecond

	var prefiltered []candidate
	var totalUniqueCount int

	if isRetest {
		retestNodes := make([]model.ConfigNode, 0, len(req.Items))
		for _, it := range req.Items {
			retestNodes = append(retestNodes, it.Hop)
		}
		totalUniqueCount = len(req.Items)
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.MainConfigRemark = mainNode.Remark
			p.TotalRaw = totalUniqueCount
			p.TotalParsed = totalUniqueCount
			p.TotalUnique = totalUniqueCount
			p.TcpChecked = totalUniqueCount
			p.TcpAlive = totalUniqueCount
			p.Phase = "real_ping"
			p.Message = fmt.Sprintf("Re-testing %d bridges...", totalUniqueCount)
		})
		dnsCache := resolveHostnamesBatch(ctx, retestNodes, minInt(len(retestNodes), 32), 1500*time.Millisecond)
		prefiltered = make([]candidate, 0, len(req.Items))
		for _, it := range req.Items {
			prefiltered = append(prefiltered, candidate{
				node:       it.Hop,
				resolvedIP: dnsCache[it.Hop.Address],
				origIndex:  it.Index,
				origLabel:  it.Label,
			})
		}
		dnsCache = nil
		if len(prefiltered) == 0 {
			s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
				p.Phase = "done"
				p.Message = "No bridges to re-test"
			})
			return
		}
	} else {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.MainConfigRemark = mainNode.Remark
			p.Phase = "fetching"
			p.Message = "Downloading configs..."
		})

		raw := strings.TrimSpace(req.RawContent)
		if raw == "" {
			srcURL := strings.TrimSpace(req.SourceURL)
			fetched, err := fetchConfigsText(ctx, srcURL, req.BootstrapProxy, hints)
			if err != nil {
				s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
					p.Phase = "error"
					p.Error = err.Error()
					p.Message = "Failed to fetch configs"
				})
				return
			}
			raw = fetched
		}

		parsed := parser.ParseLines(raw)
		if len(parsed.Nodes) == 0 {
			s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
				p.Phase = "error"
				p.Error = "No supported configs found in source"
			})
			return
		}
		totalUniqueCount = parsed.UniqueCount

		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.TotalRaw = parsed.TotalLines
			p.TotalParsed = parsed.ParsedCount
			p.TotalUnique = parsed.UniqueCount
			p.Phase = "prefilter"
			p.Message = fmt.Sprintf("Resolving & pre-filtering %d unique configs...", parsed.UniqueCount)
		})

		// Pre-resolve unique hostnames concurrently so Xray probes avoid duplicate DNS queries.
		dnsCache := resolveHostnamesBatch(ctx, parsed.Nodes, 128, 1500*time.Millisecond)

		if req.SkipTcpPrefilter {
			prefiltered = make([]candidate, 0, len(parsed.Nodes))
			for _, n := range parsed.Nodes {
				prefiltered = append(prefiltered, candidate{node: n, resolvedIP: dnsCache[n.Address]})
			}
			dnsCache = nil
		} else {
			var tcpChecked atomic.Int64
			var tcpAlive atomic.Int64
			var mu sync.Mutex
			prefiltered = make([]candidate, 0, 1024)

			jobs := make(chan model.ConfigNode, tcpConc*2)
			var wg sync.WaitGroup

			stopProgress := make(chan struct{})
			go func() {
				t := time.NewTicker(180 * time.Millisecond)
				defer t.Stop()
				for {
					select {
					case <-stopProgress:
						return
					case <-ctx.Done():
						return
					case <-t.C:
						s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
							p.TcpChecked = int(tcpChecked.Load())
							p.TcpAlive = int(tcpAlive.Load())
						})
					}
				}
			}()

			for i := 0; i < tcpConc; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for n := range jobs {
						if ctx.Err() != nil {
							return
						}
						ip := dnsCache[n.Address]
						alive := true
						if needsTCPPrefilter(n) {
							targetHost := n.Address
							if ip != "" {
								targetHost = ip
							}
							d := net.Dialer{Timeout: tcpTimeout}
							conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(targetHost, strconv.Itoa(n.Port)))
							if err != nil {
								alive = false
							} else {
								if ip == "" {
									if tcpAddr, ok := conn.RemoteAddr().(*net.TCPAddr); ok && tcpAddr.IP != nil {
										if ip4 := tcpAddr.IP.To4(); ip4 != nil {
											ip = ip4.String()
										} else {
											ip = tcpAddr.IP.String()
										}
									}
								}
								_ = conn.Close()
							}
						}
						tcpChecked.Add(1)
						if alive {
							tcpAlive.Add(1)
							mu.Lock()
							prefiltered = append(prefiltered, candidate{node: n, resolvedIP: ip})
							mu.Unlock()
						}
					}
				}()
			}

			for _, n := range parsed.Nodes {
				select {
				case <-ctx.Done():
					goto tcpEnqueueDone
				case jobs <- n:
				}
			}
		tcpEnqueueDone:
			close(jobs)
			wg.Wait()
			close(stopProgress)
			dnsCache = nil

			s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
				p.TcpChecked = int(tcpChecked.Load())
				p.TcpAlive = int(tcpAlive.Load())
			})
		}
	}

	if ctx.Err() != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "stopped"
			p.Message = "Scan stopped"
		})
		return
	}

	if len(prefiltered) == 0 {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "done"
			p.Message = "No reachable servers responded during TCP pre-filter"
		})
		return
	}

	// Stage 2 + 3: Parallel in-memory Xray Real Delay probers + isolated Chain probers
	pingProbers, err := NewProberPool(pingWorkers, req.TestURL)
	if err != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Failed to initialize Xray prober pool: " + err.Error()
		})
		return
	}
	defer CloseProbers(pingProbers)

	chainWorkers := clampInt(pingWorkers/2, 1, 4, 2)
	chainProbers, err := NewProberPool(chainWorkers, req.TestURL)
	if err != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Failed to initialize Xray chain probers: " + err.Error()
		})
		return
	}
	defer CloseProbers(chainProbers)

	speedProbers, err := NewProberPoolWithSpeedURL(speedWorkers, req.TestURL, req.SpeedTestURL)
	if err != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Failed to initialize Xray speedtest probers: " + err.Error()
		})
		return
	}
	defer CloseProbers(speedProbers)

	s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
		p.Phase = "real_ping"
		p.Message = fmt.Sprintf("Testing Real Delay (%d workers) on %d reachable servers and speedtesting bridges...", len(pingProbers), len(prefiltered))
	})

	scanCtx, scanCancel := context.WithCancel(ctx)
	defer scanCancel()

	var pingChecked atomic.Int64
	var pingHealthy atomic.Int64
	var chainChecked atomic.Int64
	var chainHealthy atomic.Int64
	var speedChecked atomic.Int64
	var speedHealthy atomic.Int64
	var chainIndex atomic.Int64
	var candidateCount atomic.Int64
	var chainDone atomic.Bool

	speedQueue := newPriorityCandidateQueue(scanCtx)
	chainQueue := newCandidateQueue(scanCtx)
	pingJobs := make(chan candidate, pingConc*2)

	stopTicker := make(chan struct{})
	go func() {
		t := time.NewTicker(180 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stopTicker:
				return
			case <-scanCtx.Done():
				return
			case <-t.C:
				s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
					p.PingChecked = int(pingChecked.Load())
					p.PingHealthy = int(pingHealthy.Load())
					p.ChainChecked = int(chainChecked.Load())
					p.ChainHealthy = int(chainHealthy.Load())
					p.SpeedChecked = int(speedChecked.Load())
					p.SpeedHealthy = int(speedHealthy.Load())
				})
			}
		}
	}()

	// Speedtest workers consume bridges that got ping (default 1 at a time to avoid bandwidth contention).
	var speedWG sync.WaitGroup
	for i := 0; i < speedWorkers; i++ {
		workerProber := speedProbers[i%len(speedProbers)]
		speedWG.Add(1)
		go func(prober *Prober) {
			defer speedWG.Done()
			for {
				cand, ok := speedQueue.Pop()
				if !ok || scanCtx.Err() != nil {
					return
				}
				hopOb, err := BuildOutboundDetour(cand.node, "hop", "", cand.resolvedIP, 0, "")
				if err != nil {
					speedChecked.Add(1)
					continue
				}
				speedBps, err := prober.MeasureChainSpeed(scanCtx, hopOb, mainOb, speedTimeout)
				speedChecked.Add(1)
				prober.MaybeRecycle()
				if err == nil && speedBps > 0 {
					speedHealthy.Add(1)

					var addedItem *model.ProxyChainItem
					var updatedSnapshot []model.ProxyChainItem
					evicted := false
					reachedBestQuality := false

					s.mu.Lock()
					capN := req.MaxWorkingChains
					if isRetest {
						capN = 0
					}
					canAdd := capN <= 0 || len(s.chains) < capN
					canEvict := !canAdd && isBetterBridge(speedBps, cand.chainDelayMs, s.chains[len(s.chains)-1])
					if canAdd || canEvict {
						idx := cand.origIndex
						label := cand.origLabel
						if label == "" {
							idx = int(chainIndex.Add(1))
							label = fmt.Sprintf("Bridge %d", idx)
						}
						item := model.ProxyChainItem{
							Index:            idx,
							Label:            label,
							Hop:              cand.node,
							HopDelayMs:       cand.hopDelayMs,
							ChainDelayMs:     cand.chainDelayMs,
							SpeedBytesPerSec: speedBps,
							TestedAt:         time.Now().UnixMilli(),
						}
						s.chains = append(s.chains, item)
						sortChainsBestFirst(s.chains)
						if canEvict {
							s.chains = s.chains[:capN]
							updatedSnapshot = make([]model.ProxyChainItem, len(s.chains))
							copy(updatedSnapshot, s.chains)
							evicted = true
						}
						addedItem = &item
					}
					if capN > 0 && directBps > 0 && len(s.chains) >= capN {
						minBestSpeed := (directBps * 9) / 10
						if minBestSpeed < 1 {
							minBestSpeed = directBps
						}
						if s.chains[capN-1].SpeedBytesPerSec >= minBestSpeed {
							reachedBestQuality = true
						}
					}
					s.mu.Unlock()

					if addedItem != nil {
						if evicted {
							if cb.OnChains != nil {
								cb.OnChains(updatedSnapshot)
							} else if cb.OnChain != nil {
								cb.OnChain(*addedItem)
							}
						} else if cb.OnChain != nil {
							cb.OnChain(*addedItem)
						}
					}
					if reachedBestQuality {
						scanCancel()
						return
					}
				}
				if !isRetest && req.MaxWorkingChains > 0 {
					s.mu.Lock()
					kept := len(s.chains)
					s.mu.Unlock()
					if kept >= req.MaxWorkingChains {
						checked := int(speedChecked.Load())
						healthy := int(speedHealthy.Load())
						minHealthy := max(req.MaxWorkingChains*2, 20)
						minChecked := max(req.MaxWorkingChains*5, 50)
						if healthy >= minHealthy ||
							(chainDone.Load() && checked >= minChecked) ||
							checked >= max(req.MaxWorkingChains*8, 80) {
							scanCancel()
							return
						}
					}
				}
			}
		}(workerProber)
	}

	// Chain workers verify bridge ping on healthy Stage-1B nodes and forward bridges that got ping to speedtest.
	var chainWG sync.WaitGroup
	for i := 0; i < chainConc; i++ {
		workerProber := chainProbers[i%len(chainProbers)]
		chainWG.Add(1)
		go func(prober *Prober) {
			defer chainWG.Done()
			for {
				cand, ok := chainQueue.Pop()
				if !ok || scanCtx.Err() != nil {
					return
				}
				hopOb, err := BuildOutboundDetour(cand.node, "hop", "", cand.resolvedIP, 0, "")
				if err != nil {
					chainChecked.Add(1)
					continue
				}
				delay, err := prober.MeasureChainDelay(scanCtx, hopOb, mainOb, chainTimeout)
				chainChecked.Add(1)
				prober.MaybeRecycle()
				if err == nil && delay > 0 {
					chainHealthy.Add(1)
					cand.chainDelayMs = delay
					if scanCtx.Err() != nil {
						return
					}
					speedQueue.Push(cand)
				}
			}
		}(workerProber)
	}

	// Real-delay ping workers distributed across parallel Xray Prober instances
	var pingWG sync.WaitGroup
	for i := 0; i < pingConc; i++ {
		workerProber := pingProbers[i%len(pingProbers)]
		pingWG.Add(1)
		go func(prober *Prober) {
			defer pingWG.Done()
			for cand := range pingJobs {
				if scanCtx.Err() != nil {
					return
				}
				hopOb, err := BuildOutboundDetour(cand.node, "hop", "", cand.resolvedIP, 0, "")
				if err != nil {
					pingChecked.Add(1)
					continue
				}
				delay, err := prober.MeasureRealDelay(scanCtx, hopOb, pingTimeout)
				pingChecked.Add(1)
				prober.MaybeRecycle()
				if err == nil && delay > 0 {
					pingHealthy.Add(1)
					cand.hopDelayMs = delay
					if req.MaxChainCandidates > 0 && int(candidateCount.Add(1)) > req.MaxChainCandidates {
						continue
					}
					if scanCtx.Err() != nil {
						return
					}
					chainQueue.Push(cand)
				}
			}
		}(workerProber)
	}

	for _, c := range prefiltered {
		if scanCtx.Err() != nil {
			break
		}
		select {
		case <-scanCtx.Done():
			goto pingEnqueueDone
		case pingJobs <- c:
		}
	}
pingEnqueueDone:
	prefiltered = nil
	close(pingJobs)
	pingWG.Wait()

	if scanCtx.Err() == nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "chain_test"
			p.PingChecked = int(pingChecked.Load())
			p.PingHealthy = int(pingHealthy.Load())
			p.ChainChecked = int(chainChecked.Load())
			p.ChainHealthy = int(chainHealthy.Load())
			p.SpeedChecked = int(speedChecked.Load())
			p.SpeedHealthy = int(speedHealthy.Load())
			p.Message = "Testing bridge ping & speedtest..."
		})
	}

	chainQueue.Close()
	chainWG.Wait()
	chainDone.Store(true)

	if scanCtx.Err() == nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "speed_test"
			p.PingChecked = int(pingChecked.Load())
			p.PingHealthy = int(pingHealthy.Load())
			p.ChainChecked = int(chainChecked.Load())
			p.ChainHealthy = int(chainHealthy.Load())
			p.SpeedChecked = int(speedChecked.Load())
			p.SpeedHealthy = int(speedHealthy.Load())
			p.Message = fmt.Sprintf("Speedtesting bridges (%d worker)...", len(speedProbers))
			if len(speedProbers) > 1 {
				p.Message = fmt.Sprintf("Speedtesting bridges (%d workers)...", len(speedProbers))
			}
		})
	}

	speedQueue.Close()
	speedWG.Wait()
	close(stopTicker)

	s.mu.Lock()
	keptCount := len(s.chains)
	s.mu.Unlock()

	finalPhase := "done"
	finalMsg := fmt.Sprintf("Found %d working bridges (kept top %d) out of %d unique configs", speedHealthy.Load(), keptCount, totalUniqueCount)
	if isRetest {
		finalMsg = fmt.Sprintf("Re-tested %d/%d working bridges", keptCount, totalUniqueCount)
	} else if req.MaxWorkingChains <= 0 || int64(keptCount) == speedHealthy.Load() {
		finalMsg = fmt.Sprintf("Found %d working bridges out of %d unique configs", keptCount, totalUniqueCount)
	}
	if ctx.Err() != nil {
		finalPhase = "stopped"
		finalMsg = fmt.Sprintf("Stopped with %d working bridges", keptCount)
	}

	s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
		p.Phase = finalPhase
		p.PingChecked = int(pingChecked.Load())
		p.PingHealthy = int(pingHealthy.Load())
		p.ChainChecked = int(chainChecked.Load())
		p.ChainHealthy = int(chainHealthy.Load())
		p.SpeedChecked = int(speedChecked.Load())
		p.SpeedHealthy = int(speedHealthy.Load())
		p.Message = finalMsg
	})
}

func needsTCPPrefilter(n model.ConfigNode) bool {
	if n.Protocol == "hysteria" {
		return false
	}
	netType := strings.ToLower(n.Network)
	return netType != "kcp" && netType != "mkcp" && netType != "quic" && netType != "hysteria"
}

func resolveHostnamesBatch(ctx context.Context, nodes []model.ConfigNode, workers int, timeout time.Duration) map[string]string {
	uniqueHosts := make([]string, 0, 512)
	seen := make(map[string]struct{}, 512)
	for _, n := range nodes {
		if n.Address == "" || net.ParseIP(n.Address) != nil {
			continue
		}
		if _, ok := seen[n.Address]; !ok {
			seen[n.Address] = struct{}{}
			uniqueHosts = append(uniqueHosts, n.Address)
		}
	}

	res := make(map[string]string, len(uniqueHosts))
	if len(uniqueHosts) == 0 {
		return res
	}

	var mu sync.Mutex
	jobs := make(chan string, workers*2)
	var wg sync.WaitGroup

	resolver := &net.Resolver{
		PreferGo: true,
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for host := range jobs {
				if ctx.Err() != nil {
					return
				}
				rCtx, cancel := context.WithTimeout(ctx, timeout)
				ips, err := resolver.LookupIP(rCtx, "ip4", host)
				cancel()
				if err == nil && len(ips) > 0 {
					ipStr := ips[0].String()
					if !isBogusResolvedIP(ipStr) {
						mu.Lock()
						res[host] = ipStr
						mu.Unlock()
					}
				}
			}
		}()
	}
	for _, h := range uniqueHosts {
		select {
		case <-ctx.Done():
			break
		case jobs <- h:
		}
	}
	close(jobs)
	wg.Wait()
	return res
}

func isBogusResolvedIP(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsPrivate() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return true
	}
	return false
}

func resolveScanConcurrency(req model.ScanRequest) (tcpConc, pingWorkers, pingConc, chainConc int) {
	tcpConc = clampInt(req.TcpConcurrency, 16, 512, 100)
	pingWorkers = clampInt(req.PingWorkers, 1, 64, 8)
	defaultPingConc := clampInt(pingWorkers*9, 4, 512, 72)
	pingConc = clampInt(req.PingConcurrency, 1, 512, defaultPingConc)
	if pingConc < pingWorkers {
		pingWorkers = pingConc
	}
	chainConc = clampInt(req.ChainConcurrency, 1, 96, 10)
	return tcpConc, pingWorkers, pingConc, chainConc
}

func sortChainsBestFirst(chains []model.ProxyChainItem) {
	sort.SliceStable(chains, func(i, j int) bool {
		if chains[i].SpeedBytesPerSec != chains[j].SpeedBytesPerSec {
			return chains[i].SpeedBytesPerSec > chains[j].SpeedBytesPerSec
		}
		return chains[i].ChainDelayMs < chains[j].ChainDelayMs
	})
}

func isBetterBridge(speedBps int64, chainDelayMs int, worst model.ProxyChainItem) bool {
	if speedBps != worst.SpeedBytesPerSec {
		return speedBps > worst.SpeedBytesPerSec
	}
	return chainDelayMs < worst.ChainDelayMs
}

func resolveSpeedWorkers(req model.ScanRequest) int {
	return clampInt(req.SpeedWorkers, 1, 16, 1)
}

func clampInt(val, minV, maxV, def int) int {
	if val <= 0 {
		return def
	}
	if val < minV {
		return minV
	}
	if val > maxV {
		return maxV
	}
	return val
}

type candidate struct {
	node         model.ConfigNode
	resolvedIP   string
	hopDelayMs   int
	chainDelayMs int
	origIndex    int
	origLabel    string
}

// candidateQueue is a non-blocking queue (FIFO or min-heap by chainDelayMs) so
// upstream Real Ping and Chain Ping workers never stall behind speedWorkers.
type candidateQueue struct {
	mu              sync.Mutex
	cond            *sync.Cond
	ctx             context.Context
	prioritizeDelay bool
	items           candidateMinHeap
	head            int
	closed          bool
}

type candidateMinHeap []candidate

func (h candidateMinHeap) Len() int { return len(h) }
func (h candidateMinHeap) Less(i, j int) bool {
	di, dj := h[i].chainDelayMs, h[j].chainDelayMs
	if di <= 0 {
		return false
	}
	if dj <= 0 {
		return true
	}
	return di < dj
}
func (h candidateMinHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *candidateMinHeap) Push(x interface{}) { *h = append(*h, x.(candidate)) }
func (h *candidateMinHeap) Pop() interface{} {
	old := *h
	n := len(old)
	item := old[n-1]
	old[n-1] = candidate{}
	*h = old[:n-1]
	return item
}

func newCandidateQueue(ctx context.Context) *candidateQueue {
	return newCandidateQueueWithPriority(ctx, false)
}

func newPriorityCandidateQueue(ctx context.Context) *candidateQueue {
	return newCandidateQueueWithPriority(ctx, true)
}

func newCandidateQueueWithPriority(ctx context.Context, prioritizeDelay bool) *candidateQueue {
	q := &candidateQueue{
		ctx:             ctx,
		prioritizeDelay: prioritizeDelay,
		items:           make(candidateMinHeap, 0, 64),
	}
	q.cond = sync.NewCond(&q.mu)
	context.AfterFunc(ctx, func() {
		q.mu.Lock()
		q.cond.Broadcast()
		q.mu.Unlock()
	})
	return q
}

func (q *candidateQueue) Push(c candidate) {
	q.mu.Lock()
	if !q.closed {
		if q.prioritizeDelay {
			heap.Push(&q.items, c)
		} else {
			q.items = append(q.items, c)
		}
		q.cond.Signal()
	}
	q.mu.Unlock()
}

func (q *candidateQueue) Close() {
	q.mu.Lock()
	q.closed = true
	q.cond.Broadcast()
	q.mu.Unlock()
}

func (q *candidateQueue) Pop() (candidate, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for q.head >= len(q.items) {
		if q.closed || q.ctx.Err() != nil {
			return candidate{}, false
		}
		q.cond.Wait()
	}
	if q.ctx.Err() != nil {
		return candidate{}, false
	}
	if q.prioritizeDelay {
		item := heap.Pop(&q.items).(candidate)
		return item, true
	}
	item := q.items[q.head]
	q.items[q.head] = candidate{}
	q.head++
	if q.head > 64 && q.head*2 >= len(q.items) {
		remaining := copy(q.items, q.items[q.head:])
		clear(q.items[remaining:])
		q.items = q.items[:remaining]
		q.head = 0
	}
	return item, true
}
