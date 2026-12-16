package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/choriconnect/chori-core/pkg/geodata"
	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
	"github.com/choriconnect/chori-core/pkg/portproc"
	"github.com/choriconnect/chori-core/pkg/sysproxy"
	"github.com/choriconnect/chori-core/pkg/tun"
	"github.com/choriconnect/chori-core/pkg/xraywrap"
	"github.com/xtls/xray-core/common"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/dns"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/features/stats"
	"github.com/xtls/xray-core/infra/conf"
	"github.com/xtls/xray-core/proxy"
	"github.com/xtls/xray-core/transport"
)

// Engine coordinates config scanning, active Xray tunnel instances, system proxy, NDIS/TUN, and live stats.
type Engine struct {
	connectMu       sync.Mutex
	lastReqMu       sync.Mutex
	lastReq         *model.ConnectRequest
	mu              sync.Mutex
	scanner         *xraywrap.Scanner
	cdnScanner      *xraywrap.CdnScanner
	fragmentScanner *xraywrap.FragmentScanner
	directSpeed     *xraywrap.DirectSpeedTester
	savedRetester   *xraywrap.SavedRetester
	sysProxy        sysproxy.Manager
	tunMgr          tun.Manager
	geoMgr          *geodata.Manager
	geoCtx          context.Context
	geoCancel       context.CancelFunc
	geoWG           sync.WaitGroup

	xrayInst          *core.Instance
	status            model.EngineStatus
	lastProxyPort     int
	stopStat          chan struct{}
	activeSockMark    int32
	activeBindIface   string
	activeDNS         string
	activeTunName     string
	activeRoutingHash string

	subMu sync.Mutex
	subs  map[int]chan model.EventEnvelope
	subID int
}

func New() *Engine {
	tm := tun.New()
	geoCtx, geoCancel := context.WithCancel(context.Background())
	eng := &Engine{
		scanner:         xraywrap.NewScanner(),
		cdnScanner:      xraywrap.NewCdnScanner(),
		fragmentScanner: xraywrap.NewFragmentScanner(),
		directSpeed:     xraywrap.NewDirectSpeedTester(),
		savedRetester:   xraywrap.NewSavedRetester(),
		sysProxy:        sysproxy.New(),
		tunMgr:          tm,
		geoCtx:          geoCtx,
		geoCancel:       geoCancel,
		subs:            make(map[int]chan model.EventEnvelope),
		status: model.EngineStatus{
			Platform:   runtime.GOOS,
			IsElevated: tm.IsElevated(),
		},
	}
	eng.geoMgr = geodata.NewManager("", func(st model.GeoDataStatus) {
		eng.broadcast(model.EventEnvelope{Type: "geodata_status", Payload: st})
	})
	eng.geoMgr.StartAutoUpdater(eng.geodataDownloadHints)
	return eng
}

func (e *Engine) geodataDownloadHints() geodata.DownloadHints {
	e.mu.Lock()
	var selfProxyURL string
	if e.status.Connected && e.status.HttpPort > 0 {
		selfProxyURL = fmt.Sprintf("http://127.0.0.1:%d", e.status.HttpPort)
	}
	e.mu.Unlock()
	return geodata.DownloadHints{
		SelfProxyURL:      selfProxyURL,
		SystemProxyForURL: e.sysProxy.SystemProxyForURL,
	}
}

func (e *Engine) GeoDataStatus() model.GeoDataStatus {
	return e.geoMgr.Status()
}

func (e *Engine) SetGeoDataConfig(cfg model.GeoDataConfig) model.GeoDataStatus {
	return e.geoMgr.SetConfig(cfg)
}

func (e *Engine) UpdateGeoData(ctx context.Context) (model.GeoDataStatus, error) {
	return e.geoMgr.UpdateNow(ctx, e.geodataDownloadHints())
}

func (e *Engine) ListRunningProcesses() ([]model.RunningProcess, error) {
	return portproc.ListRunningProcesses()
}

func (e *Engine) ValidateRouting(routingCfg *model.RoutingConfig, mode model.TunnelMode) error {
	if routingCfg == nil {
		d := xraywrap.DefaultIranDirectRoutingConfig()
		routingCfg = &d
	}
	if mode == "" {
		mode = model.ModeLocalProxy
	}
	mainNode, _, _ := parser.ParseURI(model.PlaceholderConfigURI)
	hopNode := model.ConfigNode{
		ID:       "validate-hop",
		Protocol: "socks",
		Address:  "127.0.0.1",
		Port:     1080,
	}
	e.geoMgr.ConfigureXrayAssetEnv()
	cfgBytes, err := xraywrap.BuildRuntimeConfigJSONWithGeo(model.ConnectRequest{
		ChainID: "validate",
		Hop:     hopNode,
		Mode:    mode,
		Direct:  true,
		Routing: routingCfg,
	}, mainNode, "127.0.0.1", 0, "", e.geoMgr)
	if err != nil {
		return err
	}
	if _, err := core.LoadConfig("json", strings.NewReader(string(cfgBytes))); err != nil {
		return fmt.Errorf("invalid routing rule: %w", err)
	}
	return nil
}

func (e *Engine) Subscribe() (int, <-chan model.EventEnvelope) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	e.subID++
	id := e.subID
	ch := make(chan model.EventEnvelope, 64)
	e.subs[id] = ch
	return id, ch
}

func (e *Engine) Unsubscribe(id int) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	if ch, ok := e.subs[id]; ok {
		delete(e.subs, id)
		close(ch)
	}
}

func (e *Engine) broadcast(ev model.EventEnvelope) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	for _, ch := range e.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (e *Engine) StartScan(ctx context.Context, req model.ScanRequest) error {
	e.mu.Lock()
	var selfProxyURL string
	if e.status.Connected && e.status.HttpPort > 0 {
		selfProxyURL = fmt.Sprintf("http://127.0.0.1:%d", e.status.HttpPort)
	}
	e.mu.Unlock()

	hints := xraywrap.FetchHints{
		SelfProxyURL:      selfProxyURL,
		SystemProxyForURL: e.sysProxy.SystemProxyForURL,
		DirectBindIfIndex: e.tunMgr.PhysicalInterfaceIndex(),
		DirectSockMark:    e.tunMgr.DirectSocketMark(),
	}

	return e.scanner.StartWithHints(ctx, req, hints, xraywrap.ScanCallbacks{
		OnProgress: func(p model.ScanProgress) {
			e.broadcast(model.EventEnvelope{Type: "progress", Payload: p})
		},
		OnChain: func(item model.ProxyChainItem) {
			e.broadcast(model.EventEnvelope{Type: "chain_found", Payload: item})
		},
		OnChains: func(items []model.ProxyChainItem) {
			e.broadcast(model.EventEnvelope{Type: "chains_snapshot", Payload: items})
		},
	})
}

func (e *Engine) StopScan() {
	e.scanner.Stop()
}

func (e *Engine) ScanSnapshot() (model.ScanProgress, []model.ProxyChainItem) {
	return e.scanner.Progress(), e.scanner.Chains()
}

func (e *Engine) StartCdnScan(ctx context.Context, req model.CdnScanRequest) error {
	return e.cdnScanner.Start(ctx, req, xraywrap.ScanCallbacks{
		OnProgress: func(p model.ScanProgress) {
			e.broadcast(model.EventEnvelope{Type: "cdn_progress", Payload: p})
		},
		OnChain: func(item model.ProxyChainItem) {
			e.broadcast(model.EventEnvelope{Type: "cdn_found", Payload: item})
		},
		OnChains: func(items []model.ProxyChainItem) {
			e.broadcast(model.EventEnvelope{Type: "cdn_snapshot", Payload: items})
		},
	})
}

func (e *Engine) StopCdnScan() {
	e.cdnScanner.Stop()
}

func (e *Engine) CdnScanSnapshot() (model.ScanProgress, []model.ProxyChainItem) {
	return e.cdnScanner.Progress(), e.cdnScanner.Items()
}

func (e *Engine) StartFragmentScan(ctx context.Context, req model.FragmentScanRequest) error {
	return e.fragmentScanner.Start(ctx, req, xraywrap.ScanCallbacks{
		OnProgress: func(p model.ScanProgress) {
			e.broadcast(model.EventEnvelope{Type: "fragment_progress", Payload: p})
		},
		OnChain: func(item model.ProxyChainItem) {
			e.broadcast(model.EventEnvelope{Type: "fragment_found", Payload: item})
		},
		OnChains: func(items []model.ProxyChainItem) {
			e.broadcast(model.EventEnvelope{Type: "fragment_snapshot", Payload: items})
		},
	})
}

func (e *Engine) StopFragmentScan() {
	e.fragmentScanner.Stop()
}

func (e *Engine) FragmentScanSnapshot() (model.ScanProgress, []model.ProxyChainItem) {
	return e.fragmentScanner.Progress(), e.fragmentScanner.Items()
}

func (e *Engine) StartDirectSpeedTest(ctx context.Context, req model.DirectSpeedRequest) error {
	hints := xraywrap.FetchHints{
		DirectBindIfIndex: e.tunMgr.PhysicalInterfaceIndex(),
		DirectSockMark:    e.tunMgr.DirectSocketMark(),
	}
	return e.directSpeed.Start(ctx, req, hints, func(st model.DirectSpeedStatus) {
		e.broadcast(model.EventEnvelope{Type: "direct_speed", Payload: st})
	})
}

func (e *Engine) StopDirectSpeedTest() {
	e.directSpeed.Stop()
}

func (e *Engine) DirectSpeedSnapshot() model.DirectSpeedStatus {
	return e.directSpeed.Status()
}

func (e *Engine) StartSavedRetest(ctx context.Context, req model.SavedRetestRequest) error {
	return e.savedRetester.Start(ctx, req, xraywrap.SavedRetesterCallbacks{
		OnProgress: func(p model.ScanProgress) {
			e.broadcast(model.EventEnvelope{Type: "saved_progress", Payload: p})
		},
		OnItem: func(res model.SavedRetestResult) {
			e.broadcast(model.EventEnvelope{Type: "saved_item_tested", Payload: res})
		},
	})
}

func (e *Engine) StopSavedRetest() {
	e.savedRetester.Stop()
}

func (e *Engine) SavedRetestSnapshot() model.ScanProgress {
	return e.savedRetester.Progress()
}

func (e *Engine) Status() model.EngineStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.status
	st.IsElevated = e.tunMgr.IsElevated()
	return st
}

// Connect starts or switches the Xray tunnel in Local Proxy, System Proxy, or System VPN (NDIS/TUN) mode.
func (e *Engine) Connect(req model.ConnectRequest) (model.EngineStatus, error) {
	st, err := e.connect(req)
	if err == nil && st.Connected {
		e.lastReqMu.Lock()
		r := req
		e.lastReq = &r
		e.lastReqMu.Unlock()
	}
	return st, err
}

// ReconnectLast tears the tunnel down and brings it back up with the last
// successful connect request, inside the same process.
func (e *Engine) ReconnectLast() (model.EngineStatus, error) {
	e.lastReqMu.Lock()
	var req model.ConnectRequest
	ok := e.lastReq != nil
	if ok {
		req = *e.lastReq
	}
	e.lastReqMu.Unlock()
	if !ok {
		return e.Status(), fmt.Errorf("no previous connect request")
	}
	e.Disconnect()
	return e.Connect(req)
}

func (e *Engine) connect(req model.ConnectRequest) (model.EngineStatus, error) {
	e.connectMu.Lock()
	defer e.connectMu.Unlock()

	if req.Mode != model.ModeSystemProxy && req.Mode != model.ModeLocalProxy && req.Mode != model.ModeTun {
		req.Mode = model.ModeLocalProxy
	}
	proxyPort := xraywrap.ResolveProxyPort(req)
	allowLan := xraywrap.ResolveAllowLan(req)
	req.HttpPort = proxyPort
	req.SocksPort = proxyPort
	if req.TunName == "" {
		req.TunName = "chori0"
	}
	dnsServer := xraywrap.SanitizeTunnelDNSServer(req.DNSServer)
	req.DNSServer = dnsServer
	if req.Routing == nil {
		d := xraywrap.DefaultIranDirectRoutingConfig()
		req.Routing = &d
	}
	routingKey := xraywrap.RoutingConfigHash(req.Routing) + ":" + fmt.Sprintf("%v", req.Mode == model.ModeTun)

	var mainNode model.ConfigNode
	if !req.Direct {
		mainURI := strings.TrimSpace(req.MainConfigURI)
		if mainURI == "" {
			return e.Status(), fmt.Errorf("no exit config: activate the app first")
		}
		var reason string
		var ok bool
		mainNode, reason, ok = parser.ParseURI(mainURI)
		if !ok {
			return e.Status(), fmt.Errorf("invalid main config URI: %s", reason)
		}
	}

	// Pre-resolve hop address before acquiring e.mu or bringing up VPN / hot-swapping to avoid DNS loops and lock contention.
	hopIP := req.Hop.Address
	if net.ParseIP(req.Hop.Address) == nil && req.Hop.Address != "" {
		rCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		hopIP = xraywrap.ResolveIPv4Resilient(
			rCtx,
			req.Hop.Address,
			e.tunMgr.PhysicalInterfaceIndex(),
			e.tunMgr.DirectSocketMark(),
		)
		cancel()
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastProxyPort = proxyPort

	// Seamless bridge + mode hot-swap when proxy port, LAN binding, and DNS are unchanged
	// and either mode is unchanged, switching between local/system proxy, or using
	// userspace NDIS capture (Windows) where Xray's inbounds remain identical across all 3 modes.
	if e.xrayInst != nil &&
		(e.status.Connected || (e.status.KillSwitchLocked && e.hasSwappableSlotsLocked())) &&
		e.canHotSwitchModeLocked(e.status.Mode, req.Mode) &&
		e.status.HttpPort == proxyPort &&
		e.status.AllowLan == allowLan &&
		e.activeTunName == req.TunName &&
		e.activeDNS == dnsServer &&
		e.activeRoutingHash == routingKey {
		return e.hotSwapModeAndOutboundsLocked(req, mainNode, hopIP, proxyPort, allowLan)
	}

	// If switching to a different port while already connected, verify the target port
	// before tearing down the existing tunnel.
	if e.xrayInst != nil && e.status.HttpPort != proxyPort {
		if err := checkPortAvailable(proxyPort, allowLan); err != nil {
			return e.status, err
		}
	}

	wasActiveSession := e.status.Connected || e.status.KillSwitchLocked
	prevMode := e.status.Mode
	prevPort := e.status.HttpPort
	if prevPort <= 0 {
		prevPort = proxyPort
	}
	prevAllowLan := e.status.AllowLan

	_, isUserspaceCapture := e.tunMgr.(tun.UserspaceCaptureManager)
	preserveNdisCapture := e.xrayInst != nil &&
		prevMode == model.ModeTun &&
		req.Mode == model.ModeTun &&
		isUserspaceCapture

	if e.xrayInst != nil {
		if preserveNdisCapture {
			if e.stopStat != nil {
				close(e.stopStat)
				e.stopStat = nil
			}
			// Reset active TCP/UDP sockets BEFORE closing old Xray so gVisor emits
			// RST / ICMP Port Unreachable before DispatchLink teardown clears flow maps.
			if na, ok := e.tunMgr.(tun.UserspaceCaptureManager); ok {
				na.ResetActiveConnections()
			}
			ohm, _ := e.xrayInst.GetFeature(outbound.ManagerType()).(outbound.Manager)
			_ = e.xrayInst.Close()
			if ohm != nil {
				xraywrap.UnbindTunnelSystemDialer(ohm)
			}
			e.xrayInst = nil
			e.activeSockMark = 0
			e.activeBindIface = ""
			e.activeDNS = ""
			e.activeTunName = ""
			e.activeRoutingHash = ""
		} else {
			// Preserve the OS system proxy across restarts when staying in ModeSystemProxy
			// so Windows/apps never observe a ProxyEnable=0 flash and leak to direct IP.
			clearSysProxy := prevMode == model.ModeSystemProxy && req.Mode != model.ModeSystemProxy
			e.disconnectLocked(clearSysProxy)
		}
		if prevPort == proxyPort {
			_ = waitForPortAvailable(proxyPort, allowLan, 1500*time.Millisecond)
		}
	}

	setFailureStatus := func(err error) (model.EngineStatus, error) {
		if preserveNdisCapture {
			_ = e.tunMgr.Teardown()
		}
		if wasActiveSession {
			e.enterAppKillSwitchLocked(
				prevMode,
				prevPort,
				prevAllowLan,
				fmt.Sprintf("Tunnel reconnect failed (%v) — app proxy traffic blocked to prevent direct leaks", err),
			)
			return e.status, err
		}
		e.status.Connected = false
		e.status.KillSwitchActive = false
		e.status.KillSwitchLocked = false
		e.status.Error = err.Error()
		st := e.status
		e.broadcast(model.EventEnvelope{Type: "status", Payload: st})
		return st, err
	}

	if err := checkPortAvailable(proxyPort, allowLan); err != nil {
		return setFailureStatus(err)
	}

	var sockMark int32
	var bindIface string
	if req.Mode == model.ModeTun && !preserveNdisCapture {
		var err error
		sockMark, bindIface, err = e.tunMgr.PrepareBeforeStart(req.TunName, req.TunFD)
		if err != nil {
			return setFailureStatus(err)
		}
	}

	e.geoMgr.ConfigureXrayAssetEnv()
	cfgBytes, err := xraywrap.BuildRuntimeConfigJSONWithGeo(req, mainNode, hopIP, sockMark, bindIface, e.geoMgr)
	if err != nil {
		return setFailureStatus(err)
	}

	coreCfg, err := core.LoadConfig("json", strings.NewReader(string(cfgBytes)))
	if err != nil {
		return setFailureStatus(fmt.Errorf("load xray config: %w", err))
	}
	inst, err := xraywrap.NewCoreWithSharedDialer(coreCfg)
	if err != nil {
		return setFailureStatus(fmt.Errorf("create xray instance: %w", err))
	}
	if ohm, ok := inst.GetFeature(outbound.ManagerType()).(outbound.Manager); ok && ohm != nil {
		if req.Direct && req.Hop.Fragment != nil && strings.EqualFold(req.Hop.Fragment.Layer, "tls") {
			if hopH := ohm.GetHandler("hop"); hopH != nil {
				sni := req.Hop.SNI
				if sni == "" {
					sni = req.Hop.Address
				}
				_ = ohm.RemoveHandler(context.Background(), "hop")
				_ = ohm.AddHandler(context.Background(), xraywrap.WrapTLSRecordSplitHandler(hopH, req.Hop.Fragment.TLSMode, sni))
			}
		}
		wrapInstalledOutbounds(inst, ohm, "proxy", "hop", "direct")
		dc, _ := inst.GetFeature(dns.ClientType()).(dns.Client)
		xraywrap.BindTunnelSystemDialer(dc, ohm)
	}
	if err := inst.Start(); err != nil {
		_ = inst.Close()
		if ohm, ok := inst.GetFeature(outbound.ManagerType()).(outbound.Manager); ok && ohm != nil {
			xraywrap.UnbindTunnelSystemDialer(ohm)
		}
		friendlyErr := normalizeBindError(err, proxyPort)
		return setFailureStatus(friendlyErr)
	}

	if req.Mode == model.ModeTun {
		_ = e.sysProxy.Clear()
		e.clearSystemProxyForPortLocked(proxyPort)
		if na, ok := e.tunMgr.(tun.UserspaceCaptureManager); ok {
			var attachErr error
			if preserveNdisCapture {
				attachErr = na.SwapCore(inst)
			} else {
				attachErr = na.AttachCore(inst)
			}
			if attachErr != nil {
				_ = e.tunMgr.Teardown()
				_ = inst.Close()
				if ohm, ok := inst.GetFeature(outbound.ManagerType()).(outbound.Manager); ok && ohm != nil {
					xraywrap.UnbindTunnelSystemDialer(ohm)
				}
				return setFailureStatus(fmt.Errorf("start NDIS VPN: %w", attachErr))
			}
		}
		if err := e.tunMgr.ConfigureAfterStart(req.TunName, hopIP, req.DNSServer); err != nil {
			_ = e.tunMgr.Teardown()
			_ = inst.Close()
			if ohm, ok := inst.GetFeature(outbound.ManagerType()).(outbound.Manager); ok && ohm != nil {
				xraywrap.UnbindTunnelSystemDialer(ohm)
			}
			return setFailureStatus(fmt.Errorf("configure VPN routes: %w", err))
		}
	} else if req.Mode == model.ModeSystemProxy {
		if err := e.sysProxy.Set(proxyPort, proxyPort); err != nil {
			_ = inst.Close()
			if ohm, ok := inst.GetFeature(outbound.ManagerType()).(outbound.Manager); ok && ohm != nil {
				xraywrap.UnbindTunnelSystemDialer(ohm)
			}
			_ = e.sysProxy.Clear()
			return setFailureStatus(fmt.Errorf("set system proxy: %w", err))
		}
	} else {
		if prevMode == model.ModeSystemProxy {
			_ = e.sysProxy.Clear()
		}
		e.clearSystemProxyForPortLocked(proxyPort)
	}

	activeLabel := req.Hop.Remark
	if activeLabel == "" {
		activeLabel = req.Hop.Address
	}

	e.xrayInst = inst
	e.activeSockMark = sockMark
	e.activeBindIface = bindIface
	e.activeDNS = dnsServer
	e.activeTunName = req.TunName
	e.activeRoutingHash = routingKey
	e.status = model.EngineStatus{
		Connected:        true,
		Mode:             req.Mode,
		ActiveChainID:    req.ChainID,
		ActiveLabel:      activeLabel,
		ActiveHopAddr:    fmt.Sprintf("%s:%d", req.Hop.Address, req.Hop.Port),
		SocksPort:        proxyPort,
		HttpPort:         proxyPort,
		AllowLan:         allowLan,
		DNSThroughProxy:  true,
		KillSwitchActive: true,
		KillSwitchLocked: false,
		IsElevated:       e.tunMgr.IsElevated(),
		Platform:         runtime.GOOS,
	}

	e.startStatsLoopLocked()
	st := e.status
	e.broadcast(model.EventEnvelope{Type: "status", Payload: st})
	if e.geoMgr.ShouldAutoUpdate(time.Now()) && e.geoCtx.Err() == nil {
		e.geoWG.Add(1)
		go func() {
			defer e.geoWG.Done()
			ctx, cancel := context.WithTimeout(e.geoCtx, 2*time.Minute)
			defer cancel()
			_, _ = e.UpdateGeoData(ctx)
		}()
	}
	return st, nil
}

func (e *Engine) canHotSwitchModeLocked(prevMode, nextMode model.TunnelMode) bool {
	if prevMode == nextMode {
		return true
	}
	if prevMode != model.ModeTun && nextMode != model.ModeTun {
		return true
	}
	_, isUserspace := e.tunMgr.(tun.UserspaceCaptureManager)
	return isUserspace
}

func (e *Engine) hotSwapModeAndOutboundsLocked(req model.ConnectRequest, mainNode model.ConfigNode, hopIP string, proxyPort int, allowLan bool) (model.EngineStatus, error) {
	prevMode := e.status.Mode
	if prevMode != req.Mode && req.Mode == model.ModeTun {
		if _, _, err := e.tunMgr.PrepareBeforeStart(req.TunName, req.TunFD); err != nil {
			return e.status, err
		}
	}

	st, err := e.hotSwapOutboundsLocked(req, mainNode, hopIP)
	if err != nil {
		return st, err
	}

	if prevMode != req.Mode {
		if prevMode == model.ModeTun {
			_ = e.tunMgr.Teardown()
		}
		if prevMode == model.ModeSystemProxy {
			_ = e.sysProxy.Clear()
		}

		switch req.Mode {
		case model.ModeSystemProxy:
			if err := e.sysProxy.Set(proxyPort, proxyPort); err != nil {
				_ = e.sysProxy.Clear()
				e.enterAppKillSwitchLocked(req.Mode, proxyPort, allowLan, fmt.Sprintf("Failed to set system proxy (%v) — app proxy traffic blocked to prevent direct leaks", err))
				return e.status, fmt.Errorf("set system proxy: %w", err)
			}
		case model.ModeTun:
			_ = e.sysProxy.Clear()
			e.clearSystemProxyForPortLocked(proxyPort)
			if na, ok := e.tunMgr.(tun.UserspaceCaptureManager); ok {
				if err := na.AttachCore(e.xrayInst); err != nil {
					_ = e.tunMgr.Teardown()
					e.enterAppKillSwitchLocked(req.Mode, proxyPort, allowLan, fmt.Sprintf("Failed to start NDIS VPN (%v) — app proxy traffic blocked to prevent direct leaks", err))
					return e.status, fmt.Errorf("start NDIS VPN: %w", err)
				}
			}
			if err := e.tunMgr.ConfigureAfterStart(req.TunName, hopIP, req.DNSServer); err != nil {
				_ = e.tunMgr.Teardown()
				e.enterAppKillSwitchLocked(req.Mode, proxyPort, allowLan, fmt.Sprintf("Failed to configure NDIS VPN (%v) — app proxy traffic blocked to prevent direct leaks", err))
				return e.status, fmt.Errorf("configure VPN routes: %w", err)
			}
		default:
			e.clearSystemProxyForPortLocked(proxyPort)
		}

		e.status.Mode = req.Mode
		st = e.status
		e.broadcast(model.EventEnvelope{Type: "status", Payload: st})
	} else if req.Mode != model.ModeSystemProxy {
		e.clearSystemProxyForPortLocked(proxyPort)
	}
	return st, nil
}

func (e *Engine) hasSwappableSlotsLocked() bool {
	if e.xrayInst == nil {
		return false
	}
	ohm, ok := e.xrayInst.GetFeature(outbound.ManagerType()).(outbound.Manager)
	if !ok || ohm == nil {
		return false
	}
	_, hasProxy := ohm.GetHandler("proxy").(*swappableOutboundHandler)
	_, hasHop := ohm.GetHandler("hop").(*swappableOutboundHandler)
	return hasProxy && hasHop
}

func (e *Engine) hotSwapOutboundsLocked(req model.ConnectRequest, mainNode model.ConfigNode, hopIP string) (model.EngineStatus, error) {
	var hopHandler outbound.Handler
	var proxyDetour *conf.OutboundDetourConfig
	var err error
	if req.Direct && req.Hop.Fragment != nil {
		hopDetour, err := xraywrap.BuildFragmentFreedomOutbound("hop", req.Hop.Fragment, e.activeSockMark, e.activeBindIface)
		if err != nil {
			return e.status, fmt.Errorf("invalid fragment hop: %w", err)
		}
		rawHopHandler, err := buildRawOutbound(e.xrayInst, hopDetour)
		if err != nil {
			return e.status, fmt.Errorf("build fragment hop outbound: %w", err)
		}
		if strings.EqualFold(req.Hop.Fragment.Layer, "tls") {
			sni := req.Hop.SNI
			if sni == "" {
				sni = req.Hop.Address
			}
			rawHopHandler = xraywrap.WrapTLSRecordSplitHandler(rawHopHandler, req.Hop.Fragment.TLSMode, sni)
		}
		hopHandler = newClosingOutboundHandler(rawHopHandler)
		proxyDetour, err = xraywrap.BuildOutboundDetour(req.Hop, "proxy", "hop", hopIP, 0, "")
		if err != nil {
			_ = hopHandler.Close()
			return e.status, fmt.Errorf("invalid fragment proxy node: %w", err)
		}
	} else if req.Direct {
		hopHandler, err = buildBlackholeOutboundWithTag(e.xrayInst, "hop")
		if err != nil {
			return e.status, fmt.Errorf("build placeholder hop outbound: %w", err)
		}
		proxyDetour, err = xraywrap.BuildOutboundDetour(req.Hop, "proxy", "", hopIP, e.activeSockMark, e.activeBindIface)
		if err != nil {
			_ = hopHandler.Close()
			return e.status, fmt.Errorf("invalid CDN node: %w", err)
		}
	} else {
		hopDetour, err := xraywrap.BuildOutboundDetour(req.Hop, "hop", "", hopIP, e.activeSockMark, e.activeBindIface)
		if err != nil {
			return e.status, fmt.Errorf("invalid hop node: %w", err)
		}
		hopHandler, err = buildWrappedOutbound(e.xrayInst, hopDetour)
		if err != nil {
			return e.status, fmt.Errorf("build hop outbound: %w", err)
		}
		proxyDetour, err = xraywrap.BuildOutboundDetour(mainNode, "proxy", "hop", "", 0, "")
		if err != nil {
			_ = hopHandler.Close()
			return e.status, fmt.Errorf("invalid main config: %w", err)
		}
	}
	proxyHandler, err := buildWrappedOutbound(e.xrayInst, proxyDetour)
	if err != nil {
		_ = hopHandler.Close()
		return e.status, fmt.Errorf("build main outbound: %w", err)
	}

	ohmFeat := e.xrayInst.GetFeature(outbound.ManagerType())
	ohm, ok := ohmFeat.(outbound.Manager)
	if !ok || ohm == nil {
		_ = proxyHandler.Close()
		_ = hopHandler.Close()
		return e.status, fmt.Errorf("outbound manager unavailable")
	}

	hopSlot, okHop := ohm.GetHandler("hop").(*swappableOutboundHandler)
	proxySlot, okProxy := ohm.GetHandler("proxy").(*swappableOutboundHandler)
	if !okHop || !okProxy || hopSlot == nil || proxySlot == nil {
		_ = proxyHandler.Close()
		_ = hopHandler.Close()
		return e.status, fmt.Errorf("swappable outbound slots unavailable")
	}

	// Start both replacement handlers before mutating the live slots so any failure
	// leaves the active tunnel completely undisturbed.
	if err := hopHandler.Start(); err != nil {
		_ = proxyHandler.Close()
		_ = hopHandler.Close()
		return e.status, fmt.Errorf("start hop outbound: %w", err)
	}
	if err := proxyHandler.Start(); err != nil {
		_ = proxyHandler.Close()
		_ = hopHandler.Close()
		return e.status, fmt.Errorf("start main outbound: %w", err)
	}

	if req.Mode == model.ModeTun {
		if err := e.tunMgr.UpdateHopRoute(hopIP); err != nil {
			_ = proxyHandler.Close()
			_ = hopHandler.Close()
			return e.status, fmt.Errorf("update TUN hop route: %w", err)
		}
	}

	// Atomically swap "hop" then "proxy" in-place without ever removing either tag from
	// outbound.Manager, eliminating any dispatch/dialerProxy lookup gap.
	oldHop, ok := hopSlot.Swap(hopHandler)
	if !ok {
		_ = proxyHandler.Close()
		_ = hopHandler.Close()
		return e.status, fmt.Errorf("hop outbound slot closed")
	}
	oldProxy, ok := proxySlot.Swap(proxyHandler)
	if !ok {
		hopSlot.Swap(oldHop)
		_ = proxyHandler.Close()
		_ = hopHandler.Close()
		return e.status, fmt.Errorf("proxy outbound slot closed")
	}

	dc, _ := e.xrayInst.GetFeature(dns.ClientType()).(dns.Client)
	xraywrap.BindTunnelSystemDialer(dc, ohm)

	if oldProxy != nil {
		_ = oldProxy.Close()
	}
	if oldHop != nil {
		_ = oldHop.Close()
	}

	activeLabel := req.Hop.Remark
	if activeLabel == "" {
		activeLabel = req.Hop.Address
	}

	e.status.Connected = true
	e.status.ActiveChainID = req.ChainID
	e.status.ActiveLabel = activeLabel
	e.status.ActiveHopAddr = fmt.Sprintf("%s:%d", req.Hop.Address, req.Hop.Port)
	e.status.DNSThroughProxy = true
	e.status.KillSwitchActive = true
	e.status.KillSwitchLocked = false
	e.status.Error = ""
	if e.stopStat == nil {
		e.startStatsLoopLocked()
	}
	st := e.status
	e.broadcast(model.EventEnvelope{Type: "status", Payload: st})
	return st, nil
}

// swappableOutboundHandler keeps a fixed tag registered in Xray's outbound.Manager
// while allowing atomic, zero-gap replacement of the underlying outbound handler.
type swappableOutboundHandler struct {
	tag    string
	mu     sync.RWMutex
	closed bool
	inner  outbound.Handler
}

func newSwappableOutboundHandler(tag string, inner outbound.Handler) *swappableOutboundHandler {
	return &swappableOutboundHandler{
		tag:   tag,
		inner: inner,
	}
}

func (s *swappableOutboundHandler) Start() error {
	s.mu.RLock()
	inner := s.inner
	closed := s.closed
	s.mu.RUnlock()
	if closed || inner == nil {
		return nil
	}
	return inner.Start()
}

func (s *swappableOutboundHandler) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	inner := s.inner
	s.inner = nil
	s.mu.Unlock()
	if inner != nil {
		return inner.Close()
	}
	return nil
}

func (s *swappableOutboundHandler) Tag() string {
	return s.tag
}

func (s *swappableOutboundHandler) Dispatch(ctx context.Context, link *transport.Link) {
	s.mu.RLock()
	inner := s.inner
	closed := s.closed
	s.mu.RUnlock()
	if closed || inner == nil {
		if link != nil {
			common.Interrupt(link.Reader)
			common.Close(link.Writer)
		}
		return
	}
	inner.Dispatch(ctx, link)
}

func (s *swappableOutboundHandler) SenderSettings() *serial.TypedMessage {
	s.mu.RLock()
	inner := s.inner
	s.mu.RUnlock()
	if inner == nil {
		return nil
	}
	return inner.SenderSettings()
}

func (s *swappableOutboundHandler) ProxySettings() *serial.TypedMessage {
	s.mu.RLock()
	inner := s.inner
	s.mu.RUnlock()
	if inner == nil {
		return nil
	}
	return inner.ProxySettings()
}

func (s *swappableOutboundHandler) GetOutbound() proxy.Outbound {
	s.mu.RLock()
	inner := s.inner
	s.mu.RUnlock()
	if goh, ok := inner.(proxy.GetOutbound); ok {
		return goh.GetOutbound()
	}
	return nil
}

func (s *swappableOutboundHandler) Swap(next outbound.Handler) (outbound.Handler, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false
	}
	old := s.inner
	s.inner = next
	return old, true
}

type trackedDispatch struct {
	cancel context.CancelFunc
	link   *transport.Link
}

// closingOutboundHandler wraps an outbound.Handler so Close() actively interrupts
// all in-flight streams and pooled tunnels routed through the previous bridge.
type closingOutboundHandler struct {
	inner  outbound.Handler
	mu     sync.Mutex
	closed bool
	seq    uint64
	active map[uint64]trackedDispatch
}

func newClosingOutboundHandler(inner outbound.Handler) *closingOutboundHandler {
	return &closingOutboundHandler{
		inner:  inner,
		active: make(map[uint64]trackedDispatch),
	}
}

func (h *closingOutboundHandler) Start() error {
	return h.inner.Start()
}

func (h *closingOutboundHandler) Close() error {
	h.mu.Lock()
	var entries []trackedDispatch
	if !h.closed {
		h.closed = true
		if len(h.active) > 0 {
			entries = make([]trackedDispatch, 0, len(h.active))
			for _, e := range h.active {
				entries = append(entries, e)
			}
			clear(h.active)
		}
	}
	h.mu.Unlock()

	for _, e := range entries {
		e.cancel()
		if e.link != nil {
			common.Interrupt(e.link.Reader)
			common.Interrupt(e.link.Writer)
		}
	}
	return h.inner.Close()
}

func (h *closingOutboundHandler) Tag() string {
	return h.inner.Tag()
}

func (h *closingOutboundHandler) Dispatch(ctx context.Context, link *transport.Link) {
	connCtx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		cancel()
		if link != nil {
			common.Interrupt(link.Reader)
			common.Interrupt(link.Writer)
		}
		return
	}
	h.seq++
	id := h.seq
	h.active[id] = trackedDispatch{cancel: cancel, link: link}
	h.mu.Unlock()

	defer func() {
		cancel()
		h.mu.Lock()
		delete(h.active, id)
		h.mu.Unlock()
	}()

	h.inner.Dispatch(connCtx, link)
}

func (h *closingOutboundHandler) SenderSettings() *serial.TypedMessage {
	return h.inner.SenderSettings()
}

func (h *closingOutboundHandler) ProxySettings() *serial.TypedMessage {
	return h.inner.ProxySettings()
}

func (h *closingOutboundHandler) GetOutbound() proxy.Outbound {
	if goh, ok := h.inner.(proxy.GetOutbound); ok {
		return goh.GetOutbound()
	}
	return nil
}

func wrapInstalledOutbounds(inst *core.Instance, ohm outbound.Manager, tags ...string) {
	for _, tag := range tags {
		h := ohm.GetHandler(tag)
		if h == nil {
			continue
		}
		if _, already := h.(*swappableOutboundHandler); already {
			continue
		}
		_ = ohm.RemoveHandler(context.Background(), tag)
		isolated := xraywrap.WrapIsolatedTunnelOutbound(inst, h)
		_ = ohm.AddHandler(context.Background(), newSwappableOutboundHandler(tag, newClosingOutboundHandler(isolated)))
	}
}

func buildRawOutbound(inst *core.Instance, detour *conf.OutboundDetourConfig) (outbound.Handler, error) {
	built, err := detour.Build()
	if err != nil {
		return nil, err
	}
	raw, err := core.CreateObject(inst, built)
	if err != nil {
		return nil, err
	}
	h, ok := raw.(outbound.Handler)
	if !ok {
		return nil, fmt.Errorf("created object is not an outbound.Handler")
	}
	return h, nil
}

func buildWrappedOutbound(inst *core.Instance, detour *conf.OutboundDetourConfig) (outbound.Handler, error) {
	h, err := buildRawOutbound(inst, detour)
	if err != nil {
		return nil, err
	}
	return newClosingOutboundHandler(xraywrap.WrapIsolatedTunnelOutbound(inst, h)), nil
}

func (e *Engine) IsPortAvailable(port int, allowLan bool) bool {
	return checkPortAvailable(port, allowLan) == nil
}

func (e *Engine) FreePort(req model.PortFreeRequest) model.PortFreeResult {
	return portproc.FreePort(req, e.IsPortAvailable)
}

func waitForPortAvailable(port int, allowLan bool, maxWait time.Duration) error {
	deadline := time.Now().Add(maxWait)
	for {
		err := checkPortAvailable(port, allowLan)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func checkPortAvailable(port int, allowLan bool) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("port %d is out of range (1-65535)", port)
	}
	addrs := []string{fmt.Sprintf("127.0.0.1:%d", port)}
	if allowLan {
		addrs = append(addrs, fmt.Sprintf("0.0.0.0:%d", port))
	}
	for _, addr := range addrs {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("port %d can't be used because it is already in use", port)
		}
		_ = ln.Close()
	}
	return nil
}

func normalizeBindError(err error, port int) error {
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "address already in use") ||
		strings.Contains(lower, "only one usage of each socket address") {
		return fmt.Errorf("port %d can't be used because it is already in use", port)
	}
	return fmt.Errorf("start xray instance: %w", err)
}

func (e *Engine) clearSystemProxyForPortLocked(proxyPort int) {
	if r, ok := e.sysProxy.(sysproxy.Reconciler); ok {
		_ = r.ReconcileStartup(false, proxyPort)
	}
}

func (e *Engine) Disconnect() model.EngineStatus {
	e.connectMu.Lock()
	defer e.connectMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	port := e.status.HttpPort
	if port <= 0 {
		port = e.lastProxyPort
	}
	e.disconnectLocked(true)
	e.clearSystemProxyForPortLocked(port)
	st := e.status
	e.broadcast(model.EventEnvelope{Type: "status", Payload: st})
	return st
}

// ReconcileStartupProxy cleans up any orphaned OS system proxy left from an
// unclean exit, or re-applies Chori's system proxy when starting in System Proxy mode.
func (e *Engine) ReconcileStartupProxy(expectSystemProxy bool, proxyPort int) error {
	e.connectMu.Lock()
	defer e.connectMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if proxyPort >= 1 && proxyPort <= 65535 {
		e.lastProxyPort = proxyPort
	}
	if e.status.Connected && (expectSystemProxy || e.status.Mode == model.ModeSystemProxy) {
		return nil
	}
	if r, ok := e.sysProxy.(sysproxy.Reconciler); ok {
		return r.ReconcileStartup(expectSystemProxy, proxyPort)
	}
	return nil
}

func (e *Engine) disconnectLocked(clearSysProxy bool) {
	if e.stopStat != nil {
		close(e.stopStat)
		e.stopStat = nil
	}
	if e.status.Mode == model.ModeTun {
		_ = e.tunMgr.Teardown()
	}
	if clearSysProxy && e.status.Mode == model.ModeSystemProxy {
		_ = e.sysProxy.Clear()
	}
	if e.xrayInst != nil {
		ohm, _ := e.xrayInst.GetFeature(outbound.ManagerType()).(outbound.Manager)
		_ = e.xrayInst.Close()
		if ohm != nil {
			xraywrap.UnbindTunnelSystemDialer(ohm)
		}
		e.xrayInst = nil
	}
	e.activeSockMark = 0
	e.activeBindIface = ""
	e.activeDNS = ""
	e.activeTunName = ""
	e.activeRoutingHash = ""
	e.status = model.EngineStatus{
		Connected:        false,
		KillSwitchActive: false,
		KillSwitchLocked: false,
		IsElevated:       e.tunMgr.IsElevated(),
		Platform:         runtime.GOOS,
	}
}

func buildBlackholeOutbound(inst *core.Instance) (outbound.Handler, error) {
	return buildBlackholeOutboundWithTag(inst, "proxy")
}

func buildBlackholeOutboundWithTag(inst *core.Instance, tag string) (outbound.Handler, error) {
	var detour conf.OutboundDetourConfig
	raw, err := json.Marshal(map[string]string{
		"tag":      tag,
		"protocol": "blackhole",
	})
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &detour); err != nil {
		return nil, err
	}
	return buildWrappedOutbound(inst, &detour)
}

// enterAppKillSwitchLocked keeps only traffic routed through the app (mixed proxy /
// system proxy) fail-closed via a blackhole Xray listener without blocking non-app PC network.
func (e *Engine) enterAppKillSwitchLocked(prevMode model.TunnelMode, proxyPort int, allowLan bool, reason string) {
	if e.stopStat != nil {
		close(e.stopStat)
		e.stopStat = nil
	}
	if proxyPort < 1 || proxyPort > 65535 {
		proxyPort = 2020
	}
	e.lastProxyPort = proxyPort

	// For proxy-only modes on a live swappable instance, swap "proxy" to blackhole
	// in-place so the local listener on proxyPort stays open with zero ECONNREFUSED gap.
	if prevMode != model.ModeTun &&
		e.xrayInst != nil &&
		e.status.HttpPort == proxyPort &&
		e.status.AllowLan == allowLan &&
		e.hasSwappableSlotsLocked() {
		if ohm, ok := e.xrayInst.GetFeature(outbound.ManagerType()).(outbound.Manager); ok && ohm != nil {
			if proxySlot, ok := ohm.GetHandler("proxy").(*swappableOutboundHandler); ok && proxySlot != nil {
				if bhHandler, err := buildBlackholeOutbound(e.xrayInst); err == nil {
					if err := bhHandler.Start(); err == nil {
						if oldProxy, swapped := proxySlot.Swap(bhHandler); swapped {
							if oldProxy != nil {
								_ = oldProxy.Close()
							}
							if hopSlot, ok := ohm.GetHandler("hop").(*swappableOutboundHandler); ok && hopSlot != nil {
								if oldHop, swappedHop := hopSlot.Swap(nil); swappedHop && oldHop != nil {
									_ = oldHop.Close()
								}
							}
							if prevMode == model.ModeSystemProxy {
								_ = e.sysProxy.Set(proxyPort, proxyPort)
							}
							e.status.Connected = false
							e.status.KillSwitchActive = true
							e.status.KillSwitchLocked = true
							e.status.Error = reason
							e.broadcast(model.EventEnvelope{Type: "status", Payload: e.status})
							return
						}
					}
					_ = bhHandler.Close()
				}
			}
		}
	}

	if prevMode == model.ModeTun {
		_ = e.tunMgr.Teardown()
	}
	if e.xrayInst != nil {
		ohm, _ := e.xrayInst.GetFeature(outbound.ManagerType()).(outbound.Manager)
		_ = e.xrayInst.Close()
		if ohm != nil {
			xraywrap.UnbindTunnelSystemDialer(ohm)
		}
		e.xrayInst = nil
	}
	e.activeSockMark = 0
	e.activeBindIface = ""
	e.activeDNS = ""
	e.activeTunName = ""
	e.activeRoutingHash = ""

	var blackholeInst *core.Instance
	if cfgBytes, err := xraywrap.BuildKillSwitchConfigJSON(proxyPort, allowLan); err == nil {
		if coreCfg, err := core.LoadConfig("json", strings.NewReader(string(cfgBytes))); err == nil {
			if inst, err := xraywrap.NewCoreWithSharedDialer(coreCfg); err == nil {
				if err := inst.Start(); err == nil {
					blackholeInst = inst
				} else {
					_ = inst.Close()
				}
			}
		}
	}

	if blackholeInst == nil {
		if prevMode == model.ModeSystemProxy {
			_ = e.sysProxy.Clear()
		}
		e.status = model.EngineStatus{
			Connected:        false,
			KillSwitchActive: false,
			KillSwitchLocked: false,
			IsElevated:       e.tunMgr.IsElevated(),
			Platform:         runtime.GOOS,
			Error:            reason,
		}
		e.broadcast(model.EventEnvelope{Type: "status", Payload: e.status})
		return
	}

	if prevMode == model.ModeSystemProxy {
		_ = e.sysProxy.Set(proxyPort, proxyPort)
	}

	e.xrayInst = blackholeInst
	e.status = model.EngineStatus{
		Connected:        false,
		Mode:             prevMode,
		SocksPort:        proxyPort,
		HttpPort:         proxyPort,
		AllowLan:         allowLan,
		KillSwitchActive: true,
		KillSwitchLocked: true,
		IsElevated:       e.tunMgr.IsElevated(),
		Platform:         runtime.GOOS,
		Error:            reason,
	}
	e.broadcast(model.EventEnvelope{Type: "status", Payload: e.status})
}

func (e *Engine) startStatsLoopLocked() {
	ch := make(chan struct{})
	e.stopStat = ch
	inst := e.xrayInst

	go func() {
		t := time.NewTicker(1 * time.Second)
		defer t.Stop()
		var prevUp, prevDown int64
		var prevBroadcastUp, prevBroadcastDown, prevBroadcastUpRate, prevBroadcastDownRate int64
		var prevBroadcastChainID string
		var hasBroadcast bool
		var unhealthyStreak int
		prevAt := time.Now()
		maybeBroadcast := func(st model.EngineStatus) {
			if !hasBroadcast ||
				st.UplinkBytes != prevBroadcastUp ||
				st.DownlinkBytes != prevBroadcastDown ||
				st.UplinkBytesPerSec != prevBroadcastUpRate ||
				st.DownlinkBytesPerSec != prevBroadcastDownRate ||
				st.ActiveChainID != prevBroadcastChainID {
				hasBroadcast = true
				prevBroadcastUp = st.UplinkBytes
				prevBroadcastDown = st.DownlinkBytes
				prevBroadcastUpRate = st.UplinkBytesPerSec
				prevBroadcastDownRate = st.DownlinkBytesPerSec
				prevBroadcastChainID = st.ActiveChainID
				e.broadcast(model.EventEnvelope{Type: "status", Payload: st})
			}
		}
		for {
			select {
			case <-ch:
				return
			case now := <-t.C:
				var up, down int64
				if sm := inst.GetFeature(stats.ManagerType()); sm != nil {
					mgr := sm.(stats.Manager)
					if c := mgr.GetCounter("outbound>>>proxy>>>traffic>>>uplink"); c != nil {
						up = c.Value()
					}
					if c := mgr.GetCounter("outbound>>>proxy>>>traffic>>>downlink"); c != nil {
						down = c.Value()
					}
				}
				elapsedSec := now.Sub(prevAt).Seconds()
				var upRate, downRate int64
				if elapsedSec > 0 {
					if deltaUp := up - prevUp; deltaUp > 0 {
						upRate = int64(float64(deltaUp) / elapsedSec)
					}
					if deltaDown := down - prevDown; deltaDown > 0 {
						downRate = int64(float64(deltaDown) / elapsedSec)
					}
				}
				prevUp = up
				prevDown = down
				prevAt = now

				e.mu.Lock()
				if e.xrayInst != inst || !e.status.Connected {
					e.mu.Unlock()
					return
				}
				isTun := e.status.Mode == model.ModeTun
				proxyPort := e.status.HttpPort
				allowLan := e.status.AllowLan
				if !isTun {
					unhealthyStreak = 0
					e.status.UplinkBytes = up
					e.status.DownlinkBytes = down
					e.status.UplinkBytesPerSec = upRate
					e.status.DownlinkBytesPerSec = downRate
					e.status.KillSwitchActive = true
					e.status.KillSwitchLocked = false
					st := e.status
					e.mu.Unlock()
					maybeBroadcast(st)
					continue
				}
				e.mu.Unlock()

				if healthErr := e.tunMgr.VerifyTunnelHealth(); healthErr != nil {
					unhealthyStreak++
					if unhealthyStreak >= 2 {
						e.mu.Lock()
						if e.xrayInst != inst || !e.status.Connected || e.status.Mode != model.ModeTun {
							e.mu.Unlock()
							return
						}
						e.enterAppKillSwitchLocked(
							model.ModeTun,
							proxyPort,
							allowLan,
							fmt.Sprintf("VPN tunnel interrupted (%v) — app proxy traffic blocked to prevent direct leaks", healthErr),
						)
						e.mu.Unlock()
						return
					}
				} else {
					unhealthyStreak = 0
				}

				e.mu.Lock()
				if e.xrayInst != inst || !e.status.Connected {
					e.mu.Unlock()
					return
				}
				e.status.UplinkBytes = up
				e.status.DownlinkBytes = down
				e.status.UplinkBytesPerSec = upRate
				e.status.DownlinkBytesPerSec = downRate
				e.status.KillSwitchActive = true
				e.status.KillSwitchLocked = false
				st := e.status
				e.mu.Unlock()
				maybeBroadcast(st)
			}
		}
	}()
}

// Shutdown cleanly tears down active scanners, tunnels, and any OS system proxy
// owned by Chori or matching proxyPort (or the last configured port if proxyPort is 0).
func (e *Engine) Shutdown(proxyPort int) {
	e.scanner.Stop()
	e.cdnScanner.Stop()
	e.fragmentScanner.Stop()
	e.directSpeed.Stop()
	e.savedRetester.Stop()
	if e.geoCancel != nil {
		e.geoCancel()
	}
	if e.geoMgr != nil {
		e.geoMgr.StopAutoUpdater()
	}
	e.geoWG.Wait()

	e.connectMu.Lock()
	defer e.connectMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()

	if proxyPort < 1 || proxyPort > 65535 {
		if e.status.HttpPort > 0 {
			proxyPort = e.status.HttpPort
		} else {
			proxyPort = e.lastProxyPort
		}
	}
	e.disconnectLocked(true)
	e.clearSystemProxyForPortLocked(proxyPort)
	st := e.status
	e.broadcast(model.EventEnvelope{Type: "status", Payload: st})
}

// Close ensures clean teardown of scanner, system proxy, TUN routes, and Xray core.
func (e *Engine) Close() {
	e.Shutdown(0)
}

// RecentLogs returns recent Xray warning/error diagnostics captured in memory.
func (e *Engine) RecentLogs() []xraywrap.LogEntry {
	return xraywrap.RecentXrayLogs()
}

// ParseMainConfigInfo returns decoded metadata for a main VMess/VLESS/etc. URI.
func ParseMainConfigInfo(uri string) ([]byte, error) {
	if strings.TrimSpace(uri) == "" {
		return nil, fmt.Errorf("no exit config: activate the app first")
	}
	node, reason, ok := parser.ParseURI(uri)
	if !ok {
		return nil, fmt.Errorf("invalid URI: %s", reason)
	}
	return json.Marshal(node)
}
