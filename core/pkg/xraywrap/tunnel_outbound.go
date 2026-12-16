package xraywrap

import (
	"context"
	goerrors "errors"
	"io"
	"sync"

	"github.com/xtls/xray-core/app/proxyman"
	"github.com/xtls/xray-core/common"
	"github.com/xtls/xray-core/common/buf"
	"github.com/xtls/xray-core/common/dice"
	"github.com/xtls/xray-core/common/errors"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/features/stats"
	"github.com/xtls/xray-core/proxy"
	"github.com/xtls/xray-core/transport"
	"github.com/xtls/xray-core/transport/internet"
	"github.com/xtls/xray-core/transport/internet/stat"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
)

// isolatedTunnelOutbound wraps live grpc and splithttp outbound.Handlers so
// their HTTP/2, HTTP/3, and gRPC client transports are scoped to this handler
// instance and closed deterministically on swap, disconnect, or shutdown rather
// than leaking into xray-core's package-global dialer maps.
type isolatedTunnelOutbound struct {
	inner           outbound.Handler
	proxyOut        proxy.Outbound
	senderConfig    *proxyman.SenderConfig
	streamSettings  *internet.MemoryStreamConfig
	uplinkCounter   stats.Counter
	downlinkCounter stats.Counter

	handlerCtx    context.Context
	handlerCancel context.CancelFunc

	mu          sync.Mutex
	closed      bool
	grpcClients map[string]*grpc.ClientConn
	httpClients map[string]*isolatedHTTPClient
}

// WrapIsolatedTunnelOutbound returns an outbound.Handler whose grpc or
// splithttp client state is owned per handler instance instead of xray-core's
// package-global maps. Non-grpc/non-splithttp outbounds are returned unchanged.
func WrapIsolatedTunnelOutbound(inst *core.Instance, inner outbound.Handler) outbound.Handler {
	if inner == nil {
		return nil
	}
	goh, ok := inner.(proxy.GetOutbound)
	if !ok {
		return inner
	}
	proxyOut := goh.GetOutbound()
	if proxyOut == nil {
		return inner
	}
	senderMsg := inner.SenderSettings()
	if senderMsg == nil {
		return inner
	}
	rawSender, err := senderMsg.GetInstance()
	if err != nil {
		return inner
	}
	sc, ok := rawSender.(*proxyman.SenderConfig)
	if !ok || sc == nil {
		return inner
	}
	if sc.MultiplexSettings != nil && sc.MultiplexSettings.Enabled {
		return inner
	}
	if sc.ProxySettings != nil && sc.ProxySettings.HasTag() {
		return inner
	}
	mss, err := internet.ToMemoryStreamConfig(sc.StreamSettings)
	if err != nil || mss == nil {
		return inner
	}
	if mss.ProtocolName != "grpc" && mss.ProtocolName != "splithttp" {
		return inner
	}

	var uplinkCounter, downlinkCounter stats.Counter
	if inst != nil {
		if sm, ok := inst.GetFeature(stats.ManagerType()).(stats.Manager); ok && sm != nil {
			tag := inner.Tag()
			uplinkCounter, _ = stats.GetOrRegisterCounter(sm, "outbound>>>"+tag+">>>traffic>>>uplink")
			downlinkCounter, _ = stats.GetOrRegisterCounter(sm, "outbound>>>"+tag+">>>traffic>>>downlink")
		}
	}

	handlerCtx, handlerCancel := context.WithCancel(context.Background())
	return &isolatedTunnelOutbound{
		inner:           inner,
		proxyOut:        proxyOut,
		senderConfig:    sc,
		streamSettings:  mss,
		uplinkCounter:   uplinkCounter,
		downlinkCounter: downlinkCounter,
		handlerCtx:      handlerCtx,
		handlerCancel:   handlerCancel,
		grpcClients:     make(map[string]*grpc.ClientConn),
		httpClients:     make(map[string]*isolatedHTTPClient),
	}
}

func (h *isolatedTunnelOutbound) Start() error {
	return h.inner.Start()
}

func (h *isolatedTunnelOutbound) Close() error {
	h.mu.Lock()
	var grpcConns []*grpc.ClientConn
	var httpClients []*isolatedHTTPClient
	if !h.closed {
		h.closed = true
		for _, cc := range h.grpcClients {
			if cc != nil {
				grpcConns = append(grpcConns, cc)
			}
		}
		clear(h.grpcClients)
		for _, hc := range h.httpClients {
			if hc != nil {
				httpClients = append(httpClients, hc)
			}
		}
		clear(h.httpClients)
	}
	h.mu.Unlock()

	h.handlerCancel()
	for _, cc := range grpcConns {
		_ = cc.Close()
	}
	for _, hc := range httpClients {
		hc.Close()
	}
	return h.inner.Close()
}

func (h *isolatedTunnelOutbound) Tag() string {
	return h.inner.Tag()
}

func (h *isolatedTunnelOutbound) SenderSettings() *serial.TypedMessage {
	return h.inner.SenderSettings()
}

func (h *isolatedTunnelOutbound) ProxySettings() *serial.TypedMessage {
	return h.inner.ProxySettings()
}

func (h *isolatedTunnelOutbound) GetOutbound() proxy.Outbound {
	return h.proxyOut
}

func (h *isolatedTunnelOutbound) DestIpAddress() xnet.IP {
	return internet.DestIpAddress()
}

func (h *isolatedTunnelOutbound) SetOutboundGateway(ctx context.Context, ob *session.Outbound) {
	if d, ok := h.inner.(internet.Dialer); ok {
		d.SetOutboundGateway(ctx, ob)
	}
}

func (h *isolatedTunnelOutbound) Dispatch(ctx context.Context, link *transport.Link) {
	h.mu.Lock()
	closed := h.closed
	h.mu.Unlock()
	if closed {
		if link != nil {
			common.Interrupt(link.Reader)
			common.Interrupt(link.Writer)
		}
		return
	}

	outbounds := session.OutboundsFromContext(ctx)
	ob := outbounds[len(outbounds)-1]
	content := session.ContentFromContext(ctx)
	if h.senderConfig != nil && h.senderConfig.TargetStrategy.HasStrategy() && ob.Target.Address.Family().IsDomain() && (content == nil || !content.SkipDNSResolve) {
		strategy := h.senderConfig.TargetStrategy
		if ob.Target.Network == xnet.Network_UDP && ob.OriginalTarget.Address != nil {
			strategy = strategy.GetDynamicStrategy(ob.OriginalTarget.Address.Family())
		}
		ips, err := internet.LookupForIP(ob.Target.Address.Domain(), strategy, nil)
		if err != nil {
			errors.LogInfoInner(ctx, err, "failed to resolve ip for target ", ob.Target.Address.Domain())
			if h.senderConfig.TargetStrategy.ForceIP() {
				err := errors.New("failed to resolve ip for target ", ob.Target.Address.Domain()).Base(err)
				session.SubmitOutboundErrorToOriginator(ctx, err)
				common.Interrupt(link.Writer)
				common.Interrupt(link.Reader)
				return
			}
		} else {
			unchangedDomain := ob.Target.Address.Domain()
			ob.Target.Address = xnet.IPAddress(ips[dice.Roll(len(ips))])
			errors.LogInfo(ctx, "target: ", unchangedDomain, " resolved to: ", ob.Target.Address.String())
		}
	}
	if ob.Target.Network == xnet.Network_UDP && ob.OriginalTarget.Address != nil && ob.OriginalTarget.Address != ob.Target.Address {
		link.Reader = &buf.EndpointOverrideReader{Reader: link.Reader, Dest: ob.Target.Address, OriginalDest: ob.OriginalTarget.Address}
		link.Writer = &buf.EndpointOverrideWriter{Writer: link.Writer, Dest: ob.Target.Address, OriginalDest: ob.OriginalTarget.Address}
	}

	err := h.proxyOut.Process(ctx, link, h)
	var errC error
	if err != nil {
		errC = errors.Cause(err)
		if goerrors.Is(errC, io.EOF) || goerrors.Is(errC, io.ErrClosedPipe) || goerrors.Is(errC, context.Canceled) {
			err = nil
		}
	}
	if err != nil {
		wrapped := errors.New("failed to process outbound traffic").Base(err)
		session.SubmitOutboundErrorToOriginator(ctx, wrapped)
		errors.LogInfo(ctx, wrapped.Error())
		common.Interrupt(link.Writer)
	} else {
		if errC != nil && goerrors.Is(errC, io.ErrClosedPipe) {
			common.Interrupt(link.Writer)
		} else {
			common.Close(link.Writer)
		}
	}
	common.Interrupt(link.Reader)
}

func (h *isolatedTunnelOutbound) Dial(ctx context.Context, dest xnet.Destination) (stat.Connection, error) {
	if h.senderConfig != nil && h.senderConfig.Via != nil {
		outbounds := session.OutboundsFromContext(ctx)
		if len(outbounds) > 0 {
			h.SetOutboundGateway(ctx, outbounds[len(outbounds)-1])
		}
	}

	var conn stat.Connection
	var err error
	switch h.streamSettings.ProtocolName {
	case "grpc":
		cc, ccErr := h.getOrCreateGRPCClient(ctx, dest)
		if ccErr != nil {
			return nil, ccErr
		}
		conn, err = openGRPCStreamConn(ctx, cc, dest, h.streamSettings, nil)
	case "splithttp":
		hc, hcErr := h.getOrCreateHTTPClient(ctx, dest)
		if hcErr != nil {
			return nil, hcErr
		}
		conn, err = hc.openConn(ctx, nil)
	default:
		conn, err = internet.Dial(ctx, dest, h.streamSettings)
	}
	if err != nil {
		return nil, err
	}

	if h.uplinkCounter != nil || h.downlinkCounter != nil {
		conn = &stat.CounterConnection{
			Connection:   conn,
			ReadCounter:  h.downlinkCounter,
			WriteCounter: h.uplinkCounter,
		}
	}
	if outbounds := session.OutboundsFromContext(ctx); len(outbounds) > 0 {
		outbounds[len(outbounds)-1].Conn = conn
	}
	return conn, nil
}

func (h *isolatedTunnelOutbound) getOrCreateGRPCClient(ctx context.Context, dest xnet.Destination) (*grpc.ClientConn, error) {
	key := dest.NetAddr()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, context.Canceled
	}
	if cc := h.grpcClients[key]; cc != nil && cc.GetState() != connectivity.Shutdown {
		h.mu.Unlock()
		return cc, nil
	}
	h.mu.Unlock()

	newCC, err := newIsolatedGRPCClient(h.handlerCtx, ctx, dest, h.streamSettings, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = newCC.Close()
		return nil, context.Canceled
	}
	if existing := h.grpcClients[key]; existing != nil && existing.GetState() != connectivity.Shutdown {
		h.mu.Unlock()
		_ = newCC.Close()
		return existing, nil
	}
	h.grpcClients[key] = newCC
	h.mu.Unlock()
	return newCC, nil
}

func (h *isolatedTunnelOutbound) getOrCreateHTTPClient(ctx context.Context, dest xnet.Destination) (*isolatedHTTPClient, error) {
	key := dest.NetAddr()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, context.Canceled
	}
	if hc := h.httpClients[key]; hc != nil {
		h.mu.Unlock()
		return hc, nil
	}
	h.mu.Unlock()

	newHC, err := newIsolatedHTTPClient(h.handlerCtx, ctx, dest, h.streamSettings, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		newHC.Close()
		return nil, context.Canceled
	}
	if existing := h.httpClients[key]; existing != nil {
		h.mu.Unlock()
		newHC.Close()
		return existing, nil
	}
	h.httpClients[key] = newHC
	h.mu.Unlock()
	return newHC, nil
}
