package xraywrap

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xtls/xray-core/infra/conf"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
)

// DirectSpeedTester measures the user's unproxied direct internet speed asynchronously.
type DirectSpeedTester struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	status model.DirectSpeedStatus
}

func NewDirectSpeedTester() *DirectSpeedTester {
	return &DirectSpeedTester{}
}

func (d *DirectSpeedTester) IsRunning() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status.Running
}

func (d *DirectSpeedTester) Status() model.DirectSpeedStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status
}

func (d *DirectSpeedTester) Stop() {
	d.mu.Lock()
	cancel := d.cancel
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (d *DirectSpeedTester) Start(
	parentCtx context.Context,
	req model.DirectSpeedRequest,
	hints FetchHints,
	onUpdate func(model.DirectSpeedStatus),
) error {
	d.mu.Lock()
	if d.status.Running {
		d.mu.Unlock()
		return fmt.Errorf("internet speed test already running")
	}
	ctx, cancel := context.WithCancel(parentCtx)
	d.cancel = cancel
	d.status = model.DirectSpeedStatus{
		Running:          true,
		SpeedBytesPerSec: 0,
		TestedAt:         d.status.TestedAt,
		Error:            "",
	}
	snap := d.status
	d.mu.Unlock()

	if onUpdate != nil {
		onUpdate(snap)
	}

	go func() {
		speedTimeout := time.Duration(clampInt(req.SpeedTimeoutMs, 1500, 30000, 10000)) * time.Millisecond
		bps, err := MeasureDirectSpeed(ctx, hints, req.SpeedTestURL, speedTimeout)

		d.mu.Lock()
		d.cancel = nil
		d.status.Running = false
		if ctx.Err() != nil {
			d.status.Error = "stopped"
		} else if err == nil && bps > 0 {
			d.status.SpeedBytesPerSec = bps
			d.status.TestedAt = time.Now().UnixMilli()
			d.status.Error = ""
		} else {
			d.status.SpeedBytesPerSec = -1
			d.status.TestedAt = time.Now().UnixMilli()
			if err != nil {
				d.status.Error = err.Error()
			} else {
				d.status.Error = "unavailable"
			}
		}
		finalSnap := d.status
		d.mu.Unlock()

		if onUpdate != nil {
			onUpdate(finalSnap)
		}
	}()
	return nil
}

// SavedRetesterCallbacks receives progress and per-item results when re-testing saved items.
type SavedRetesterCallbacks struct {
	OnProgress func(model.ScanProgress)
	OnItem     func(model.SavedRetestResult)
}

// SavedRetester re-tests a mixed set of saved CDN, Fragment, and Bridge items.
type SavedRetester struct {
	mu       sync.Mutex
	running  bool
	cancel   context.CancelFunc
	progress model.ScanProgress
}

func NewSavedRetester() *SavedRetester {
	return &SavedRetester{
		progress: model.ScanProgress{Phase: "idle"},
	}
}

func (r *SavedRetester) IsRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

func (r *SavedRetester) Progress() model.ScanProgress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.progress
}

func (r *SavedRetester) Stop() {
	r.mu.Lock()
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (r *SavedRetester) emitProgress(cb SavedRetesterCallbacks, startTime time.Time, fn func(*model.ScanProgress)) {
	r.mu.Lock()
	fn(&r.progress)
	r.progress.ElapsedMs = time.Since(startTime).Milliseconds()
	snap := r.progress
	r.mu.Unlock()
	if cb.OnProgress != nil {
		cb.OnProgress(snap)
	}
}

func (r *SavedRetester) Start(parentCtx context.Context, req model.SavedRetestRequest, cb SavedRetesterCallbacks) error {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return fmt.Errorf("saved retest already running")
	}
	ctx, cancel := context.WithCancel(parentCtx)
	r.cancel = cancel
	r.running = true
	r.progress = model.ScanProgress{
		Phase:       "real_ping",
		Running:     true,
		TotalRaw:    len(req.Items),
		TotalParsed: len(req.Items),
		TotalUnique: len(req.Items),
		Message:     fmt.Sprintf("Re-testing %d saved items...", len(req.Items)),
	}
	r.mu.Unlock()

	go r.run(ctx, req, cb)
	return nil
}

func (r *SavedRetester) run(ctx context.Context, req model.SavedRetestRequest, cb SavedRetesterCallbacks) {
	startTime := time.Now()
	defer func() {
		r.mu.Lock()
		r.running = false
		r.cancel = nil
		r.progress.Running = false
		r.progress.ElapsedMs = time.Since(startTime).Milliseconds()
		snap := r.progress
		r.mu.Unlock()
		if cb.OnProgress != nil {
			cb.OnProgress(snap)
		}
	}()

	if len(req.Items) == 0 {
		r.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "done"
			p.Message = "No saved items to re-test"
		})
		return
	}

	mainURI := strings.TrimSpace(req.MainConfigURI)
	mainNode, reason, ok := parser.ParseURI(mainURI)
	if !ok {
		r.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Invalid main config URI (" + reason + ")"
		})
		return
	}
	mainOb, err := BuildOutboundDetour(mainNode, "main-exit", "", "", 0, "")
	if err != nil {
		r.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Main config build error: " + err.Error()
		})
		return
	}

	pingTimeout := time.Duration(clampInt(req.PingTimeoutMs, 1000, 12000, 3500)) * time.Millisecond
	speedTimeout := time.Duration(clampInt(req.SpeedTimeoutMs, 1500, 30000, 10000)) * time.Millisecond

	pingProber, err := NewProberWithURLs(req.TestURL, req.SpeedTestURL)
	if err != nil {
		r.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Failed to initialize retest prober: " + err.Error()
		})
		return
	}
	defer pingProber.Close()
	pingProber.SetFallbackOnTimeout(true)

	speedProber, err := NewProberWithURLs(req.TestURL, req.SpeedTestURL)
	if err != nil {
		r.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "error"
			p.Error = "Failed to initialize retest speed prober: " + err.Error()
		})
		return
	}
	defer speedProber.Close()

	nodes := make([]model.ConfigNode, len(req.Items))
	for i, it := range req.Items {
		nodes[i] = it.Hop
	}
	dnsCache := resolveHostnamesBatch(ctx, nodes, 16, 2000*time.Millisecond)

	var pingChecked, pingHealthy, speedChecked, speedHealthy atomic.Int64

	r.emitProgress(cb, startTime, func(p *model.ScanProgress) {
		p.Phase = "speed_test"
		p.Message = fmt.Sprintf("Re-testing %d saved items...", len(req.Items))
	})

	for _, it := range req.Items {
		if ctx.Err() != nil {
			break
		}
		resolvedIP := dnsCache[it.Hop.Address]
		if resolvedIP == "" && net.ParseIP(it.Hop.Address) != nil {
			resolvedIP = it.Hop.Address
		}

		isCdn := strings.HasPrefix(it.Hop.ID, "cdn-")
		isFrag := strings.HasPrefix(it.Hop.ID, "frag-") || it.Hop.Fragment != nil

		var hopDelay int
		var chainDelay int
		var speedBps int64
		var testErr error

		if isFrag {
			var fragCfg model.FragmentConfig
			if it.Hop.Fragment != nil {
				fragCfg = *it.Hop.Fragment
			}
			fc := fragmentCandidate{
				spec: FragmentSpec{
					ID:       it.Hop.ID,
					Label:    it.Label,
					Remark:   it.Hop.Remark,
					Fragment: fragCfg,
				},
				node:       it.Hop,
				resolvedIP: resolvedIP,
			}
			hopOb, fragMainOb, wrapHop, bErr := buildFragmentProbeOutbounds(fc)
			if bErr != nil {
				testErr = bErr
			} else {
				effPing := pingTimeout
				if fragCfg.Layer == "tcp" && effPing < 6500*time.Millisecond {
					effPing = 6500 * time.Millisecond
				} else if fragCfg.Layer == "tls" && effPing < 4500*time.Millisecond {
					effPing = 4500 * time.Millisecond
				}
				hopDelay, testErr = pingProber.MeasureChainDelayWithHopWrapper(ctx, hopOb, fragMainOb, wrapHop, effPing)
				pChecked := pingChecked.Add(1)
				if testErr == nil && hopDelay > 0 {
					pingHealthy.Add(1)
					chainDelay = hopDelay
					effSpeed := speedTimeout
					if fragCfg.Layer == "tcp" && effSpeed < 7000*time.Millisecond {
						effSpeed = 7000 * time.Millisecond
					}
					speedBps, testErr = speedProber.MeasureChainSpeedWithHopWrapper(ctx, hopOb, fragMainOb, wrapHop, effSpeed)
					speedChecked.Add(1)
				} else {
					speedChecked.Add(1)
				}
				_ = pChecked
			}
		} else if isCdn {
			ob, bErr := BuildOutboundDetour(it.Hop, "cdn-retest", "", resolvedIP, 0, "")
			if bErr != nil {
				testErr = bErr
				pingChecked.Add(1)
				speedChecked.Add(1)
			} else {
				hopDelay, testErr = pingProber.MeasureRealDelay(ctx, ob, pingTimeout)
				pingChecked.Add(1)
				if testErr == nil && hopDelay > 0 {
					pingHealthy.Add(1)
					chainDelay = hopDelay
					speedBps, testErr = speedProber.MeasureOutboundSpeed(ctx, ob, speedTimeout)
					speedChecked.Add(1)
				} else {
					speedChecked.Add(1)
				}
			}
		} else {
			hopOb, bErr := BuildOutboundDetour(it.Hop, "hop", "", resolvedIP, 0, "")
			if bErr != nil {
				testErr = bErr
				pingChecked.Add(1)
				speedChecked.Add(1)
			} else {
				hopDelay, testErr = pingProber.MeasureRealDelay(ctx, hopOb, pingTimeout)
				pingChecked.Add(1)
				if testErr == nil && hopDelay > 0 {
					pingHealthy.Add(1)
					chainDelay, testErr = pingProber.MeasureChainDelay(ctx, hopOb, mainOb, pingTimeout)
					if testErr == nil && chainDelay > 0 {
						speedBps, testErr = speedProber.MeasureChainSpeed(ctx, hopOb, mainOb, speedTimeout)
						speedChecked.Add(1)
					} else {
						speedChecked.Add(1)
					}
				} else {
					speedChecked.Add(1)
				}
			}
		}

		if ctx.Err() != nil {
			break
		}

		alive := testErr == nil && speedBps > 0
		updated := it
		updated.TestedAt = time.Now().UnixMilli()
		if alive {
			speedHealthy.Add(1)
			updated.HopDelayMs = hopDelay
			updated.ChainDelayMs = chainDelay
			updated.SpeedBytesPerSec = speedBps
		} else {
			updated.HopDelayMs = -1
			updated.ChainDelayMs = -1
			updated.SpeedBytesPerSec = 0
		}

		if cb.OnItem != nil {
			cb.OnItem(model.SavedRetestResult{
				Item:  updated,
				Alive: alive,
			})
		}

		r.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.PingChecked = int(pingChecked.Load())
			p.PingHealthy = int(pingHealthy.Load())
			p.SpeedChecked = int(speedChecked.Load())
			p.SpeedHealthy = int(speedHealthy.Load())
		})
	}

	// Silence unused import warning if conf isn't referenced directly.
	var _ *conf.OutboundDetourConfig

	if ctx.Err() != nil {
		r.emitProgress(cb, startTime, func(p *model.ScanProgress) {
			p.Phase = "stopped"
			p.Message = "Saved re-test stopped"
		})
		return
	}

	r.emitProgress(cb, startTime, func(p *model.ScanProgress) {
		p.Phase = "done"
		p.PingChecked = int(pingChecked.Load())
		p.PingHealthy = int(pingHealthy.Load())
		p.SpeedChecked = int(speedChecked.Load())
		p.SpeedHealthy = int(speedHealthy.Load())
		p.Message = fmt.Sprintf("Re-tested %d/%d working saved items", speedHealthy.Load(), len(req.Items))
	})
}
