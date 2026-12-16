package xraywrap

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/infra/conf"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
)

// FragmentSpec defines one TCP-layer or TLS-layer fragmentation strategy.
type FragmentSpec struct {
	ID       string
	Label    string
	Remark   string
	Fragment model.FragmentConfig
}

// DefaultTCPFragmentSpecs covers a range of TCP-layer freedom fragment parameters
// varying packets (tlshello, 1-1, 1-2, 1-3), length, and interval.
var DefaultTCPFragmentSpecs = []FragmentSpec{
	{
		ID:     "frag-tcp-tlshello-5-15-1-3",
		Label:  "TCP tlshello · 5-15B · 1-3ms",
		Remark: "TCP · tlshello · 5-15B · 1-3ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "tlshello",
			Length:   "5-15",
			Interval: "1-3",
		},
	},
	{
		ID:     "frag-tcp-tlshello-10-20-1-3",
		Label:  "TCP tlshello · 10-20B · 1-3ms",
		Remark: "TCP · tlshello · 10-20B · 1-3ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "tlshello",
			Length:   "10-20",
			Interval: "1-3",
		},
	},
	{
		ID:     "frag-tcp-tlshello-10-20-5-10",
		Label:  "TCP tlshello · 10-20B · 5-10ms",
		Remark: "TCP · tlshello · 10-20B · 5-10ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "tlshello",
			Length:   "10-20",
			Interval: "5-10",
		},
	},
	{
		ID:     "frag-tcp-tlshello-10-20-10-20",
		Label:  "TCP tlshello · 10-20B · 10-20ms",
		Remark: "TCP · tlshello · 10-20B · 10-20ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "tlshello",
			Length:   "10-20",
			Interval: "10-20",
		},
	},
	{
		ID:     "frag-tcp-tlshello-20-40-1-3",
		Label:  "TCP tlshello · 20-40B · 1-3ms",
		Remark: "TCP · tlshello · 20-40B · 1-3ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "tlshello",
			Length:   "20-40",
			Interval: "1-3",
		},
	},
	{
		ID:     "frag-tcp-tlshello-20-50-5-10",
		Label:  "TCP tlshello · 20-50B · 5-10ms",
		Remark: "TCP · tlshello · 20-50B · 5-10ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "tlshello",
			Length:   "20-50",
			Interval: "5-10",
		},
	},
	{
		ID:     "frag-tcp-tlshello-50-100-5-15",
		Label:  "TCP tlshello · 50-100B · 5-15ms",
		Remark: "TCP · tlshello · 50-100B · 5-15ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "tlshello",
			Length:   "50-100",
			Interval: "5-15",
		},
	},
	{
		ID:     "frag-tcp-tlshello-100-200-10-20",
		Label:  "TCP tlshello · 100-200B · 10-20ms",
		Remark: "TCP · tlshello · 100-200B · 10-20ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "tlshello",
			Length:   "100-200",
			Interval: "10-20",
		},
	},
	{
		ID:     "frag-tcp-1-1-10-20-1-3",
		Label:  "TCP 1-1 · 10-20B · 1-3ms",
		Remark: "TCP · 1-1 · 10-20B · 1-3ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "1-1",
			Length:   "10-20",
			Interval: "1-3",
		},
	},
	{
		ID:     "frag-tcp-1-2-10-20-1-3",
		Label:  "TCP 1-2 · 10-20B · 1-3ms",
		Remark: "TCP · 1-2 · 10-20B · 1-3ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "1-2",
			Length:   "10-20",
			Interval: "1-3",
		},
	},
	{
		ID:     "frag-tcp-1-3-10-20-2-5",
		Label:  "TCP 1-3 · 10-20B · 2-5ms",
		Remark: "TCP · 1-3 · 10-20B · 2-5ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "1-3",
			Length:   "10-20",
			Interval: "2-5",
		},
	},
	{
		ID:     "frag-tcp-1-3-20-40-5-10",
		Label:  "TCP 1-3 · 20-40B · 5-10ms",
		Remark: "TCP · 1-3 · 20-40B · 5-10ms",
		Fragment: model.FragmentConfig{
			Layer:    "tcp",
			Packets:  "1-3",
			Length:   "20-40",
			Interval: "5-10",
		},
	},
}

// DefaultTLSFragmentSpecs covers TLS record-layer ClientHello splitting strategies.
var DefaultTLSFragmentSpecs = []FragmentSpec{
	{
		ID:     "frag-tls-sni-split",
		Label:  "TLS · SNI Split",
		Remark: "TLS · SNI Split",
		Fragment: model.FragmentConfig{
			Layer:   "tls",
			TLSMode: "sni_split",
		},
	},
	{
		ID:     "frag-tls-sni-before",
		Label:  "TLS · Before SNI",
		Remark: "TLS · Before SNI",
		Fragment: model.FragmentConfig{
			Layer:   "tls",
			TLSMode: "sni_before",
		},
	},
	{
		ID:     "frag-tls-record-16",
		Label:  "TLS · 16B Records",
		Remark: "TLS · 16B Records",
		Fragment: model.FragmentConfig{
			Layer:   "tls",
			TLSMode: "record_16",
		},
	},
	{
		ID:     "frag-tls-record-24",
		Label:  "TLS · 24B Records",
		Remark: "TLS · 24B Records",
		Fragment: model.FragmentConfig{
			Layer:   "tls",
			TLSMode: "record_24",
		},
	},
	{
		ID:     "frag-tls-record-48",
		Label:  "TLS · 48B Records",
		Remark: "TLS · 48B Records",
		Fragment: model.FragmentConfig{
			Layer:   "tls",
			TLSMode: "record_48",
		},
	},
	{
		ID:     "frag-tls-record-128",
		Label:  "TLS · 128B Records",
		Remark: "TLS · 128B Records",
		Fragment: model.FragmentConfig{
			Layer:   "tls",
			TLSMode: "record_128",
		},
	},
}

type fragmentCandidate struct {
	spec       FragmentSpec
	node       model.ConfigNode
	resolvedIP string
	delayMs    int
	origIndex  int
	origLabel  string
}

// FragmentScanner tests TCP-layer and TLS-layer fragmentation strategies over the
// configured Cloudflare VLESS node, measuring Real Delay and sustained throughput.
type FragmentScanner struct {
	mu       sync.Mutex
	running  bool
	cancel   context.CancelFunc
	progress model.ScanProgress
	items    []model.ProxyChainItem
}

// NewFragmentScanner creates an idle FragmentScanner.
func NewFragmentScanner() *FragmentScanner {
	return &FragmentScanner{
		progress: model.ScanProgress{Phase: "idle"},
	}
}

func (s *FragmentScanner) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *FragmentScanner) Progress() model.ScanProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

func (s *FragmentScanner) Items() []model.ProxyChainItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.ProxyChainItem, len(s.items))
	copy(out, s.items)
	return out
}

func (s *FragmentScanner) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Start launches TCP-layer and TLS-layer fragment probing asynchronously.
func (s *FragmentScanner) Start(parentCtx context.Context, req model.FragmentScanRequest, cb ScanCallbacks) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return fmt.Errorf("fragment scan already running")
	}
	ctx, cancel := context.WithCancel(parentCtx)
	s.cancel = cancel
	s.running = true
	s.items = nil
	s.progress = model.ScanProgress{
		Phase:   "real_ping",
		Running: true,
		Message: "Preparing TCP & TLS fragment methods...",
	}
	s.mu.Unlock()

	go s.run(ctx, req, cb)
	return nil
}

func (s *FragmentScanner) emitProgress(cb ScanCallbacks, startTime time.Time, fn func(*model.ScanProgress)) {
	s.mu.Lock()
	fn(&s.progress)
	s.progress.ElapsedMs = time.Since(startTime).Milliseconds()
	snap := s.progress
	s.mu.Unlock()
	if cb.OnProgress != nil {
		cb.OnProgress(snap)
	}
}

func buildFragmentSpecs(layerFilter string) []FragmentSpec {
	layer := strings.ToLower(strings.TrimSpace(layerFilter))
	var specs []FragmentSpec
	if layer == "" || layer == "tcp" {
		specs = append(specs, DefaultTCPFragmentSpecs...)
	}
	if layer == "" || layer == "tls" {
		specs = append(specs, DefaultTLSFragmentSpecs...)
	}
	return specs
}

func resolveBestFragmentEndpoint(
	ctx context.Context,
	cfNode model.ConfigNode,
	overrideAddrs []string,
	verifyProber *Prober,
	verifyTimeout time.Duration,
) (addr string, resolvedIP string) {
	candidates := overrideAddrs
	if len(candidates) == 0 {
		candidates = []string{strings.TrimSpace(cfNode.Address)}
	}

	probeNodes := make([]model.ConfigNode, 0, len(candidates))
	for _, raw := range candidates {
		a := strings.TrimSpace(raw)
		if a == "" {
			continue
		}
		n := cfNode
		n.Address = a
		probeNodes = append(probeNodes, n)
	}
	if len(probeNodes) == 0 {
		return cfNode.Address, ""
	}
	if len(probeNodes) == 1 {
		dnsCache := resolveHostnamesBatch(ctx, probeNodes, 2, 1500*time.Millisecond)
		ip := dnsCache[probeNodes[0].Address]
		if ip == "" {
			ip = probeNodes[0].Address
		}
		return probeNodes[0].Address, ip
	}

	dnsCache := resolveHostnamesBatch(ctx, probeNodes, 8, 2000*time.Millisecond)
	type dialResult struct {
		addr      string
		ip        string
		isLiteral bool
		rtt       time.Duration
		delayMs   int
	}
	resCh := make(chan dialResult, len(probeNodes))
	var wg sync.WaitGroup
	dialer := &net.Dialer{Timeout: 1800 * time.Millisecond}

	for _, n := range probeNodes {
		ip := dnsCache[n.Address]
		if ip == "" {
			if parsed := net.ParseIP(n.Address); parsed != nil {
				ip = parsed.String()
			}
		}
		if ip == "" {
			continue
		}
		wg.Add(1)
		go func(address, targetIP string, port int) {
			defer wg.Done()
			t0 := time.Now()
			conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(targetIP, strconv.Itoa(port)))
			if err != nil {
				return
			}
			_ = conn.Close()
			resCh <- dialResult{
				addr:      address,
				ip:        targetIP,
				isLiteral: net.ParseIP(address) != nil,
				rtt:       time.Since(t0),
			}
		}(n.Address, ip, n.Port)
	}
	wg.Wait()
	close(resCh)

	var results []dialResult
	for r := range resCh {
		results = append(results, r)
	}
	if len(results) == 0 {
		first := probeNodes[0].Address
		return first, dnsCache[first]
	}
	// Sort IP literals ahead of third-party hostnames when RTTs are comparable so
	// domestic non-Cloudflare CDN domains (e.g. ArvanCloud) don't masquerade as fast Cloudflare edges.
	sort.Slice(results, func(i, j int) bool {
		if results[i].isLiteral != results[j].isLiteral {
			return results[i].isLiteral
		}
		return results[i].rtt < results[j].rtt
	})

	if verifyProber == nil {
		return results[0].addr, results[0].ip
	}

	// Verify candidates sequentially one by one (TLS SNI Split first, then TCP tlshello fallback)
	// so we avoid burst congestion/429s and never lock Fragment specs onto a non-Cloudflare IP.
	if verifyTimeout < 3500*time.Millisecond {
		verifyTimeout = 3500 * time.Millisecond
	}
	probeSpec := func(specs []FragmentSpec) (dialResult, bool) {
		var verified []dialResult
		for _, cr := range results {
			for _, sp := range specs {
				if ctx.Err() != nil {
					break
				}
				n := cfNode
				n.Address = cr.ip
				f := sp.Fragment
				n.Fragment = &f
				fc := fragmentCandidate{spec: sp, node: n, resolvedIP: cr.ip}
				hopOb, mainOb, wrapHop, err := buildFragmentProbeOutbounds(fc)
				if err != nil {
					continue
				}
				d, err := verifyProber.MeasureChainDelayWithHopWrapper(ctx, hopOb, mainOb, wrapHop, verifyTimeout)
				if err == nil && d > 0 {
					cr.delayMs = d
					verified = append(verified, cr)
					break
				}
			}
			if ctx.Err() != nil {
				break
			}
		}
		if len(verified) == 0 {
			return dialResult{}, false
		}
		sort.Slice(verified, func(i, j int) bool {
			return verified[i].delayMs < verified[j].delayMs
		})
		return verified[0], true
	}

	if best, ok := probeSpec([]FragmentSpec{DefaultTLSFragmentSpecs[0], DefaultTCPFragmentSpecs[1]}); ok {
		return best.addr, best.ip
	}
	return results[0].addr, results[0].ip
}

func buildFragmentProbeOutbounds(cand fragmentCandidate) (hopOb *conf.OutboundDetourConfig, mainOb *conf.OutboundDetourConfig, wrapHop func(outbound.Handler) outbound.Handler, err error) {
	frag := cand.node.Fragment
	hopOb, err = BuildFragmentFreedomOutbound("frag-hop", frag, 0, "")
	if err != nil {
		return nil, nil, nil, err
	}
	mainOb, err = BuildOutboundDetour(cand.node, "frag-main", "frag-hop", cand.resolvedIP, 0, "")
	if err != nil {
		return nil, nil, nil, err
	}
	if frag != nil && strings.EqualFold(frag.Layer, "tls") {
		tlsMode := frag.TLSMode
		sni := cand.node.SNI
		if sni == "" {
			sni = cand.node.Address
		}
		wrapHop = func(inner outbound.Handler) outbound.Handler {
			return WrapTLSRecordSplitHandler(inner, tlsMode, sni)
		}
	}
	return hopOb, mainOb, wrapHop, nil
}

func (s *FragmentScanner) run(ctx context.Context, req model.FragmentScanRequest, cb ScanCallbacks) {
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

	isRetest := len(req.Items) > 0
	var cfNode model.ConfigNode
	var specs []FragmentSpec
	if !isRetest {
		cfURI := strings.TrimSpace(req.CloudflareURI)
		var cfReason string
		var ok bool
		cfNode, cfReason, ok = parser.ParseURI(cfURI)
		if !ok {
			s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
				p.Phase = "error"
				p.Error = fmt.Sprintf("invalid Cloudflare config (%s)", cfReason)
				p.Message = "Invalid Fragment base config"
			})
			return
		}

		specs = buildFragmentSpecs(req.Layer)
		if len(specs) == 0 {
			s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
				p.Phase = "done"
				p.Message = "No fragment specs selected"
			})
			return
		}
	}

	// Fragment modes are always tested strictly sequentially (1 by 1) so
	// simultaneous handshakes never queue up on the same Cloudflare edge/exit VPS.
	pingWorkers := 1
	speedWorkers := 1
	pingTimeout := time.Duration(clampInt(req.PingTimeoutMs, 1000, 12000, 4500)) * time.Millisecond
	speedTimeout := time.Duration(clampInt(req.SpeedTimeoutMs, 1500, 30000, 10000)) * time.Millisecond

	pingProbers, err := NewProberPool(pingWorkers, req.TestURL)
	if err != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Failed to initialize fragment ping probers: " + err.Error()
		})
		return
	}
	defer CloseProbers(pingProbers)

	speedProbers, err := NewProberPoolWithSpeedURL(speedWorkers, req.TestURL, req.SpeedTestURL)
	if err != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Failed to initialize fragment speedtest probers: " + err.Error()
		})
		return
	}
	defer CloseProbers(speedProbers)

	var candidates []fragmentCandidate
	specOrder := make(map[string]int, len(specs)+len(req.Items))

	if isRetest {
		retestNodes := make([]model.ConfigNode, 0, len(req.Items))
		for _, it := range req.Items {
			retestNodes = append(retestNodes, it.Hop)
		}
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.TotalRaw = len(req.Items)
			p.TotalParsed = len(req.Items)
			p.TotalUnique = len(req.Items)
			p.Phase = "real_ping"
			p.Message = fmt.Sprintf("Re-testing %d fragment modes...", len(req.Items))
		})
		dnsCache := resolveHostnamesBatch(ctx, retestNodes, 8, 2000*time.Millisecond)
		candidates = make([]fragmentCandidate, 0, len(req.Items))
		for i, it := range req.Items {
			ip := dnsCache[it.Hop.Address]
			if ip == "" && net.ParseIP(it.Hop.Address) != nil {
				ip = it.Hop.Address
			}
			var fragCfg model.FragmentConfig
			if it.Hop.Fragment != nil {
				fragCfg = *it.Hop.Fragment
			}
			sp := FragmentSpec{
				ID:       it.Hop.ID,
				Label:    it.Label,
				Remark:   it.Hop.Remark,
				Fragment: fragCfg,
			}
			specOrder[sp.ID] = i
			candidates = append(candidates, fragmentCandidate{
				spec:       sp,
				node:       it.Hop,
				resolvedIP: ip,
				origIndex:  it.Index,
				origLabel:  it.Label,
			})
		}
	} else {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.TotalRaw = len(specs)
			p.TotalParsed = len(specs)
			p.TotalUnique = len(specs)
			p.Phase = "tcp_probe"
			p.Message = "Selecting fastest verified Cloudflare edge..."
		})

		addr, resolvedIP := resolveBestFragmentEndpoint(ctx, cfNode, req.Addresses, pingProbers[0], pingTimeout)
		if ctx.Err() != nil {
			s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
				p.Phase = "stopped"
				p.Message = "Fragment scan stopped"
			})
			return
		}

		candidates = make([]fragmentCandidate, len(specs))
		for i, spec := range specs {
			n := cfNode
			if resolvedIP != "" {
				n.Address = resolvedIP
			} else if addr != "" {
				n.Address = addr
			}
			fragCopy := spec.Fragment
			n.Fragment = &fragCopy
			n.ID = spec.ID
			n.Remark = spec.Remark
			specOrder[spec.ID] = i
			candidates[i] = fragmentCandidate{
				spec:       spec,
				node:       n,
				resolvedIP: resolvedIP,
			}
		}

		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "real_ping"
			p.Message = fmt.Sprintf("Testing %d TCP & TLS fragment modes via %s...", len(candidates), candidates[0].node.Address)
		})
	}

	var pingChecked atomic.Int64
	var pingHealthy atomic.Int64
	var speedChecked atomic.Int64
	var speedHealthy atomic.Int64

	var healthy []fragmentCandidate

	pingProber := pingProbers[0]
	for _, cand := range candidates {
		if ctx.Err() != nil {
			break
		}
		hopOb, mainOb, wrapHop, err := buildFragmentProbeOutbounds(cand)
		if err != nil {
			checked := pingChecked.Add(1)
			s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
				p.PingChecked = int(checked)
				p.PingHealthy = int(pingHealthy.Load())
			})
			continue
		}
		effTimeout := pingTimeout
		if cand.spec.Fragment.Layer == "tcp" && effTimeout < 6500*time.Millisecond {
			effTimeout = 6500 * time.Millisecond
		} else if cand.spec.Fragment.Layer == "tls" && effTimeout < 4500*time.Millisecond {
			effTimeout = 4500 * time.Millisecond
		}
		var delay int
		for attempt := 0; attempt < 2; attempt++ {
			delay, err = pingProber.MeasureChainDelayWithHopWrapper(ctx, hopOb, mainOb, wrapHop, effTimeout)
			if err == nil && delay > 0 || ctx.Err() != nil {
				break
			}
		}
		checked := pingChecked.Add(1)
		if err == nil && delay > 0 {
			pingHealthy.Add(1)
			cand.delayMs = delay
			healthy = append(healthy, cand)
		}
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.PingChecked = int(checked)
			p.PingHealthy = int(pingHealthy.Load())
		})
	}

	if ctx.Err() != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "stopped"
			p.Message = "Fragment scan stopped"
		})
		return
	}

	if len(healthy) == 0 {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "done"
			p.Message = "No working fragment modes found"
		})
		return
	}

	// Preserve canonical spec order (TCP specs followed by TLS specs) before speedtest.
	sort.Slice(healthy, func(i, j int) bool {
		return specOrder[healthy[i].spec.ID] < specOrder[healthy[j].spec.ID]
	})

	s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
		p.Phase = "speed_test"
		p.PingChecked = int(pingChecked.Load())
		p.PingHealthy = int(pingHealthy.Load())
		p.Message = fmt.Sprintf("Speedtesting %d working fragment modes...", len(healthy))
	})

	speedProber := speedProbers[0]
	for _, cand := range healthy {
		if ctx.Err() != nil {
			break
		}
		hopOb, mainOb, wrapHop, err := buildFragmentProbeOutbounds(cand)
		if err != nil {
			checked := speedChecked.Add(1)
			s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
				p.SpeedChecked = int(checked)
				p.SpeedHealthy = int(speedHealthy.Load())
			})
			continue
		}
		effSpeedTimeout := speedTimeout
		if cand.spec.Fragment.Layer == "tcp" && effSpeedTimeout < 7000*time.Millisecond {
			effSpeedTimeout = 7000 * time.Millisecond
		}
		bps, err := speedProber.MeasureChainSpeedWithHopWrapper(ctx, hopOb, mainOb, wrapHop, effSpeedTimeout)
		checked := speedChecked.Add(1)
		if err == nil && bps > 0 {
			healthyCount := speedHealthy.Add(1)
			num := cand.origIndex
			label := cand.origLabel
			if label == "" {
				num = 99 + int(healthyCount)
				label = fmt.Sprintf("Fragment %d", num)
			}
			if num <= 0 {
				num = 99 + int(healthyCount)
			}
			item := model.ProxyChainItem{
				Index:            num,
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

	if ctx.Err() != nil {
		s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "stopped"
			p.Message = "Fragment scan stopped"
		})
		return
	}

	finalCount := len(s.Items())
	msg := fmt.Sprintf("Found %d working fragment modes", finalCount)
	if finalCount == 0 {
		msg = "No working fragment modes passed speedtest"
	}
	s.emitProgress(cb, startTime, func(p *model.ScanProgress) {
		p.Phase = "done"
		p.Message = msg
	})
}
