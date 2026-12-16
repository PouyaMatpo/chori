package xraywrap

import (
	"bytes"
	"context"
	gotls "crypto/tls"
	goerrors "errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apernet/quic-go"
	"github.com/apernet/quic-go/http3"
	"github.com/gorilla/websocket"
	"github.com/xtls/xray-core/app/proxyman"
	"github.com/xtls/xray-core/common"
	"github.com/xtls/xray-core/common/buf"
	xctx "github.com/xtls/xray-core/common/ctx"
	"github.com/xtls/xray-core/common/errors"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/common/uuid"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/proxy"
	"github.com/xtls/xray-core/transport"
	"github.com/xtls/xray-core/transport/internet"
	xgrpc "github.com/xtls/xray-core/transport/internet/grpc"
	"github.com/xtls/xray-core/transport/internet/grpc/encoding"
	"github.com/xtls/xray-core/transport/internet/hysteria/congestion"
	"github.com/xtls/xray-core/transport/internet/reality"
	"github.com/xtls/xray-core/transport/internet/splithttp"
	"github.com/xtls/xray-core/transport/internet/stat"
	xtls "github.com/xtls/xray-core/transport/internet/tls"
	"github.com/xtls/xray-core/transport/pipe"
	"golang.org/x/net/http2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
)

type trackedProbeDispatch struct {
	cancel context.CancelFunc
	link   *transport.Link
}

// probeOutboundHandler wraps an Xray outbound.Handler for transient scanning probes:
//  1. Close() immediately cancels and interrupts all active streams (including dialerProxy hops).
//  2. Routes outbound dialing through probeConnDialer so grpc/splithttp never leak into
//     xray-core's package-global dialer maps or spawn eternal background reconnect loops.
//  3. Prevents vless/vmess/trojan ExponentialBackoff from retrying a failed probe 5 times.
type probeOutboundHandler struct {
	inner          outbound.Handler
	proxyOut       proxy.Outbound
	ohm            outbound.Manager
	streamSettings *internet.MemoryStreamConfig

	mu     sync.Mutex
	closed bool
	seq    uint64
	active map[uint64]trackedProbeDispatch
}

func newProbeOutboundHandler(inner outbound.Handler, ohm outbound.Manager, cfg *core.OutboundHandlerConfig) *probeOutboundHandler {
	var proxyOut proxy.Outbound
	if goh, ok := inner.(proxy.GetOutbound); ok {
		proxyOut = goh.GetOutbound()
	}
	var mss *internet.MemoryStreamConfig
	if cfg != nil && cfg.SenderSettings != nil {
		if raw, err := cfg.SenderSettings.GetInstance(); err == nil {
			if sc, ok := raw.(*proxyman.SenderConfig); ok && sc != nil {
				mss, _ = internet.ToMemoryStreamConfig(sc.StreamSettings)
			}
		}
	}
	return &probeOutboundHandler{
		inner:          inner,
		proxyOut:       proxyOut,
		ohm:            ohm,
		streamSettings: mss,
		active:         make(map[uint64]trackedProbeDispatch, 2),
	}
}

func (h *probeOutboundHandler) Start() error {
	return h.inner.Start()
}

func (h *probeOutboundHandler) Close() error {
	h.mu.Lock()
	var entries []trackedProbeDispatch
	if !h.closed {
		h.closed = true
		if len(h.active) > 0 {
			entries = make([]trackedProbeDispatch, 0, len(h.active))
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

func (h *probeOutboundHandler) Tag() string {
	return h.inner.Tag()
}

func (h *probeOutboundHandler) SenderSettings() *serial.TypedMessage {
	return h.inner.SenderSettings()
}

func (h *probeOutboundHandler) ProxySettings() *serial.TypedMessage {
	return h.inner.ProxySettings()
}

func (h *probeOutboundHandler) GetOutbound() proxy.Outbound {
	return h.proxyOut
}

func (h *probeOutboundHandler) Dispatch(ctx context.Context, link *transport.Link) {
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
	h.active[id] = trackedProbeDispatch{cancel: cancel, link: link}
	h.mu.Unlock()

	defer func() {
		cancel()
		h.mu.Lock()
		delete(h.active, id)
		h.mu.Unlock()
	}()

	if h.proxyOut == nil {
		h.inner.Dispatch(connCtx, link)
		return
	}

	dialer := &probeConnDialer{
		streamSettings: h.streamSettings,
	}
	err := h.proxyOut.Process(connCtx, link, dialer)
	if err != nil {
		cause := errors.Cause(err)
		if goerrors.Is(cause, io.EOF) ||
			goerrors.Is(cause, io.ErrClosedPipe) ||
			goerrors.Is(cause, context.Canceled) ||
			websocket.IsCloseError(cause, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived) {
			err = nil
		}
	}
	h.mu.Lock()
	isClosed := h.closed
	h.mu.Unlock()
	if err != nil {
		session.SubmitOutboundErrorToOriginator(connCtx, err)
	}
	if connCtx.Err() != nil || isClosed {
		common.Interrupt(link.Writer)
	} else {
		// Drain any response payload already buffered in the pipe (e.g. HTTP 204/200
		// written right before remote WebSocket Close 1000 or FIN/EOF).
		common.Close(link.Writer)
	}
	common.Interrupt(link.Reader)
}

type probeConnDialer struct {
	streamSettings *internet.MemoryStreamConfig
	mu             sync.Mutex
	failedOnce     bool
	firstErr       error
}

func (d *probeConnDialer) DestIpAddress() xnet.IP {
	return internet.DestIpAddress()
}

func (d *probeConnDialer) SetOutboundGateway(_ context.Context, _ *session.Outbound) {}

func (d *probeConnDialer) Dial(ctx context.Context, dest xnet.Destination) (stat.Connection, error) {
	d.mu.Lock()
	if d.failedOnce {
		err := d.firstErr
		d.mu.Unlock()
		// Returning a pre-failed conn on retry breaks xray-core's uninterruptible
		// retry.ExponentialBackoff (0+200+400+800+1600ms time.Sleep) immediately.
		return &failedProbeConn{err: err}, nil
	}
	d.mu.Unlock()

	if ctx.Err() != nil {
		d.mu.Lock()
		d.failedOnce = true
		d.firstErr = ctx.Err()
		d.mu.Unlock()
		return nil, ctx.Err()
	}

	conn, err := d.dialOnce(ctx, dest)
	if err != nil {
		d.mu.Lock()
		if !d.failedOnce {
			d.failedOnce = true
			d.firstErr = err
		}
		d.mu.Unlock()
		return nil, err
	}

	if outbounds := session.OutboundsFromContext(ctx); len(outbounds) > 0 {
		outbounds[len(outbounds)-1].Conn = conn
	}
	return conn, nil
}

type failedProbeConn struct {
	err error
}

func (c *failedProbeConn) Read([]byte) (int, error)         { return 0, c.err }
func (c *failedProbeConn) Write([]byte) (int, error)        { return 0, c.err }
func (c *failedProbeConn) Close() error                     { return nil }
func (c *failedProbeConn) LocalAddr() net.Addr              { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (c *failedProbeConn) RemoteAddr() net.Addr             { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (c *failedProbeConn) SetDeadline(time.Time) error      { return nil }
func (c *failedProbeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *failedProbeConn) SetWriteDeadline(time.Time) error { return nil }

func (d *probeConnDialer) dialOnce(ctx context.Context, dest xnet.Destination) (stat.Connection, error) {
	mss := d.streamSettings
	if mss != nil {
		switch mss.ProtocolName {
		case "grpc":
			return dialProbeGRPC(ctx, dest, mss)
		case "splithttp":
			return dialProbeSplitHTTP(ctx, dest, mss)
		}
	}

	// Standard transports (raw, ws, httpupgrade, kcp, hysteria) must run through internet.Dial
	// so main-exit WebSocket/TLS/uTLS settings still apply when sockopt.DialerProxy is set.
	return internet.Dial(ctx, dest, mss)
}

type closeHookConn struct {
	stat.Connection
	once   sync.Once
	onDone func()
}

func (c *closeHookConn) Close() error {
	err := c.Connection.Close()
	c.once.Do(func() {
		if c.onDone != nil {
			c.onDone()
		}
	})
	return err
}

func dialProbeGRPC(ctx context.Context, dest xnet.Destination, mss *internet.MemoryStreamConfig) (stat.Connection, error) {
	cc, err := newIsolatedGRPCClient(ctx, ctx, dest, mss, false)
	if err != nil {
		return nil, err
	}
	conn, err := openGRPCStreamConn(ctx, cc, dest, mss, func() {
		_ = cc.Close()
	})
	if err != nil {
		_ = cc.Close()
		return nil, err
	}
	return conn, nil
}

func cloneOutboundsForDialContext(src context.Context) (xctx.ID, []*session.Outbound) {
	obs := session.OutboundsFromContext(src)
	var cloned []*session.Outbound
	if len(obs) > 0 {
		cloned = make([]*session.Outbound, len(obs), len(obs))
		copy(cloned, obs)
	}
	return xctx.IDFromContext(src), cloned
}

func newIsolatedGRPCClient(handlerCtx context.Context, seedCtx context.Context, dest xnet.Destination, mss *internet.MemoryStreamConfig, persistent bool) (*grpc.ClientConn, error) {
	tlsConfig := xtls.ConfigFromStreamSettings(mss)
	realityConfig := reality.ConfigFromStreamSettings(mss)
	sockopt := mss.SocketSettings
	_, _, authority := extractGRPCSettings(mss, tlsConfig, realityConfig, dest)
	seedID, seedOutbounds := cloneOutboundsForDialContext(seedCtx)

	dialOptions := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithAuthority(authority),
		grpc.WithContextDialer(func(gctx context.Context, s string) (net.Conn, error) {
			if handlerCtx != nil && handlerCtx.Err() != nil {
				return nil, handlerCtx.Err()
			}
			if gctx.Err() != nil {
				return nil, gctx.Err()
			}
			rawHost, rawPort, err := net.SplitHostPort(s)
			if err != nil {
				return nil, err
			}
			if rawPort == "" {
				rawPort = "443"
			}
			port, err := xnet.PortFromString(rawPort)
			if err != nil {
				return nil, err
			}
			address := xnet.ParseAddress(rawHost)
			gctx = xctx.ContextWithID(gctx, seedID)
			if len(seedOutbounds) > 0 {
				cloned := make([]*session.Outbound, len(seedOutbounds), len(seedOutbounds))
				copy(cloned, seedOutbounds)
				gctx = session.ContextWithOutbounds(gctx, cloned)
			}
			gctx = session.ContextWithTimeoutOnly(gctx, true)
			if handlerCtx != nil {
				var stopCancel func() bool
				var cancelDial context.CancelFunc
				gctx, cancelDial = context.WithCancel(gctx)
				stopCancel = context.AfterFunc(handlerCtx, cancelDial)
				defer stopCancel()
				defer cancelDial()
			}

			c, err := internet.DialSystem(gctx, xnet.TCPDestination(address, port), sockopt)
			if err != nil {
				return nil, err
			}
			if mss.TcpmaskManager != nil {
				wrapped, maskErr := mss.TcpmaskManager.WrapConnClient(c)
				if maskErr != nil {
					_ = c.Close()
					return nil, maskErr
				}
				c = wrapped
			}
			if tlsConfig != nil {
				cfg := tlsConfig.GetTLSConfig()
				if cfg.ServerName == "" && address.Family().IsDomain() {
					cfg.ServerName = address.Domain()
				}
				if fp := xtls.GetFingerprint(tlsConfig.Fingerprint); fp != nil {
					return xtls.UClient(c, cfg, fp), nil
				}
				return xtls.Client(c, cfg), nil
			}
			if realityConfig != nil {
				return reality.UClient(c, realityConfig, gctx, dest)
			}
			return c, nil
		}),
	}

	if persistent {
		dialOptions = append(dialOptions, grpc.WithConnectParams(grpc.ConnectParams{
			Backoff: backoff.Config{
				BaseDelay:  500 * time.Millisecond,
				Multiplier: 1.5,
				Jitter:     0.2,
				MaxDelay:   19 * time.Second,
			},
			MinConnectTimeout: 5 * time.Second,
		}))
		if gcfg, ok := mss.ProtocolSettings.(*xgrpc.Config); ok && gcfg != nil {
			if gcfg.IdleTimeout > 0 || gcfg.HealthCheckTimeout > 0 || gcfg.PermitWithoutStream {
				dialOptions = append(dialOptions, grpc.WithKeepaliveParams(keepalive.ClientParameters{
					Time:                time.Second * time.Duration(gcfg.IdleTimeout),
					Timeout:             time.Second * time.Duration(gcfg.HealthCheckTimeout),
					PermitWithoutStream: gcfg.PermitWithoutStream,
				}))
			}
			if gcfg.InitialWindowsSize > 0 {
				dialOptions = append(dialOptions, grpc.WithInitialWindowSize(gcfg.InitialWindowsSize))
			}
		}
	}

	grpcDestHost := dest.Address.String()
	if dest.Address.Family().IsDomain() {
		grpcDestHost = dest.Address.Domain()
	}

	cc, err := grpc.NewClient(
		"passthrough:///"+net.JoinHostPort(grpcDestHost, dest.Port.String()),
		dialOptions...,
	)
	if err != nil {
		return nil, err
	}
	if persistent {
		cc.Connect()
	}
	return cc, nil
}

func openGRPCStreamConn(ctx context.Context, cc *grpc.ClientConn, dest xnet.Destination, mss *internet.MemoryStreamConfig, onClose func()) (stat.Connection, error) {
	tlsConfig := xtls.ConfigFromStreamSettings(mss)
	realityConfig := reality.ConfigFromStreamSettings(mss)
	serviceName, multiMode, _ := extractGRPCSettings(mss, tlsConfig, realityConfig, dest)

	client := encoding.NewGRPCServiceClient(cc)
	var hunkConn net.Conn
	if multiMode {
		stream, err := client.(encoding.GRPCServiceClientX).TunMultiCustomName(ctx, serviceName, "TunMulti")
		if err != nil {
			return nil, err
		}
		hunkConn = encoding.NewMultiHunkConn(stream, nil)
	} else {
		stream, err := client.(encoding.GRPCServiceClientX).TunCustomName(ctx, serviceName, "Tun")
		if err != nil {
			return nil, err
		}
		hunkConn = encoding.NewHunkConn(stream, nil)
	}

	if onClose == nil {
		return stat.Connection(hunkConn), nil
	}
	return &closeHookConn{
		Connection: stat.Connection(hunkConn),
		onDone:     onClose,
	}, nil
}

func extractGRPCSettings(mss *internet.MemoryStreamConfig, tlsConfig *xtls.Config, realityConfig *reality.Config, dest xnet.Destination) (serviceName string, multiMode bool, authority string) {
	type grpcConfigFields interface {
		GetServiceName() string
		GetMultiMode() bool
		GetAuthority() string
	}
	if cfg, ok := mss.ProtocolSettings.(grpcConfigFields); ok {
		serviceName = url.PathEscape(cfg.GetServiceName())
		multiMode = cfg.GetMultiMode()
		authority = cfg.GetAuthority()
	}
	if authority == "" && tlsConfig != nil && tlsConfig.ServerName != "" {
		authority = tlsConfig.ServerName
	} else if authority == "" && realityConfig == nil && dest.Address.Family().IsDomain() {
		authority = dest.Address.Domain()
	}
	return serviceName, multiMode, authority
}

type probeSplitConn struct {
	writer     io.WriteCloser
	reader     io.ReadCloser
	remoteAddr net.Addr
	localAddr  net.Addr
	once       sync.Once
	onClose    func()
}

func (c *probeSplitConn) Write(b []byte) (int, error) { return c.writer.Write(b) }
func (c *probeSplitConn) Read(b []byte) (int, error)  { return c.reader.Read(b) }
func (c *probeSplitConn) Close() error {
	c.once.Do(func() {
		if c.onClose != nil {
			c.onClose()
		}
	})
	err1 := c.writer.Close()
	err2 := c.reader.Close()
	if err1 != nil {
		return err1
	}
	return err2
}
func (c *probeSplitConn) LocalAddr() net.Addr              { return c.localAddr }
func (c *probeSplitConn) RemoteAddr() net.Addr             { return c.remoteAddr }
func (c *probeSplitConn) SetDeadline(time.Time) error      { return nil }
func (c *probeSplitConn) SetReadDeadline(time.Time) error  { return nil }
func (c *probeSplitConn) SetWriteDeadline(time.Time) error { return nil }

type probeSplitUploadWriter struct {
	*pipe.Writer
}

func (w probeSplitUploadWriter) Write(b []byte) (int, error) {
	mb := buf.MultiBufferContainer{}
	common.Must2(mb.Write(b))
	var written int
	for _, buff := range mb.MultiBuffer {
		if err := w.WriteMultiBuffer(buf.MultiBuffer{buff}); err != nil {
			return written, err
		}
		written += int(buff.Len())
	}
	return written, nil
}

func dialProbeSplitHTTP(ctx context.Context, dest xnet.Destination, mss *internet.MemoryStreamConfig) (stat.Connection, error) {
	client, err := newIsolatedHTTPClient(ctx, ctx, dest, mss, false)
	if err != nil {
		return nil, err
	}
	conn, err := client.openConn(ctx, client.Close)
	if err != nil {
		client.Close()
		return nil, err
	}
	return conn, nil
}

type isolatedHTTPClient struct {
	dest        xnet.Destination
	cfg         *splithttp.Config
	tlsConfig   *xtls.Config
	realityCfg  *reality.Config
	httpVersion string
	mode        string
	reqURL      url.URL
	httpClient  *http.Client
	dialConn    func(context.Context) (net.Conn, error)
	handlerCtx  context.Context
	cleanupRT   func()

	mu     sync.Mutex
	closed bool
	conns  map[io.Closer]struct{}
}

type trackedClosableConn struct {
	net.Conn
	once   sync.Once
	onDone func()
}

func (c *trackedClosableConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		if c.onDone != nil {
			c.onDone()
		}
	})
	return err
}

func newIsolatedHTTPClient(handlerCtx context.Context, seedCtx context.Context, dest xnet.Destination, mss *internet.MemoryStreamConfig, persistent bool) (*isolatedHTTPClient, error) {
	cfg, ok := mss.ProtocolSettings.(*splithttp.Config)
	if !ok || cfg == nil {
		return nil, fmt.Errorf("invalid splithttp config")
	}

	tlsConfig := xtls.ConfigFromStreamSettings(mss)
	realityConfig := reality.ConfigFromStreamSettings(mss)

	httpVersion := "2"
	if realityConfig == nil {
		if tlsConfig == nil {
			httpVersion = "1.1"
		} else if len(tlsConfig.NextProtocol) == 1 {
			switch tlsConfig.NextProtocol[0] {
			case "http/1.1":
				httpVersion = "1.1"
			case "h3":
				httpVersion = "3"
			}
		}
	}
	if httpVersion == "3" {
		dest.Network = xnet.Network_UDP
	}

	var goTLSConfig *gotls.Config
	if tlsConfig != nil {
		goTLSConfig = tlsConfig.GetTLSConfig(xtls.WithDestination(dest))
	}

	seedID, seedOutbounds := cloneOutboundsForDialContext(seedCtx)
	client := &isolatedHTTPClient{
		dest:        dest,
		cfg:         cfg,
		tlsConfig:   tlsConfig,
		realityCfg:  realityConfig,
		httpVersion: httpVersion,
		handlerCtx:  handlerCtx,
		conns:       make(map[io.Closer]struct{}, 4),
	}

	trackConn := func(c net.Conn) net.Conn {
		tc := &trackedClosableConn{Conn: c}
		client.mu.Lock()
		if client.closed {
			client.mu.Unlock()
			_ = c.Close()
			return nil
		}
		client.conns[tc] = struct{}{}
		client.mu.Unlock()
		tc.onDone = func() {
			client.mu.Lock()
			delete(client.conns, tc)
			client.mu.Unlock()
		}
		return tc
	}

	dialConn := func(ctxInner context.Context) (net.Conn, error) {
		if handlerCtx != nil && handlerCtx.Err() != nil {
			return nil, handlerCtx.Err()
		}
		if len(session.OutboundsFromContext(ctxInner)) == 0 {
			ctxInner = xctx.ContextWithID(ctxInner, seedID)
			if len(seedOutbounds) > 0 {
				cloned := make([]*session.Outbound, len(seedOutbounds), len(seedOutbounds))
				copy(cloned, seedOutbounds)
				ctxInner = session.ContextWithOutbounds(ctxInner, cloned)
			}
		}
		if handlerCtx != nil {
			var cancelDial context.CancelFunc
			ctxInner, cancelDial = context.WithCancel(ctxInner)
			stopCancel := context.AfterFunc(handlerCtx, cancelDial)
			defer stopCancel()
			defer cancelDial()
		}

		c, err := internet.DialSystem(ctxInner, dest, mss.SocketSettings)
		if err != nil {
			return nil, err
		}
		if mss.TcpmaskManager != nil {
			wrapped, maskErr := mss.TcpmaskManager.WrapConnClient(c)
			if maskErr != nil {
				_ = c.Close()
				return nil, maskErr
			}
			c = wrapped
		}
		if realityConfig != nil {
			rc, err := reality.UClient(c, realityConfig, ctxInner, dest)
			if err != nil {
				_ = c.Close()
				return nil, err
			}
			c = rc
		} else if goTLSConfig != nil {
			if fp := xtls.GetFingerprint(tlsConfig.Fingerprint); fp != nil {
				uc := xtls.UClient(c, goTLSConfig, fp).(*xtls.UConn)
				if err := uc.HandshakeContext(ctxInner); err != nil {
					_ = c.Close()
					return nil, err
				}
				c = uc
			} else {
				c = xtls.Client(c, goTLSConfig)
			}
		}

		tc := trackConn(c)
		if tc == nil {
			return nil, context.Canceled
		}
		return tc, nil
	}
	client.dialConn = dialConn

	var rt http.RoundTripper
	switch httpVersion {
	case "3":
		idleTimeout := 10 * time.Second
		if persistent {
			idleTimeout = 30 * time.Second
		}
		h3rt := &http3.Transport{
			TLSClientConfig: goTLSConfig,
			QUICConfig:      &quic.Config{MaxIdleTimeout: idleTimeout, MaxIncomingStreams: -1},
			Dial: func(dCtx context.Context, _ string, tlsCfg *gotls.Config, qCfg *quic.Config) (*quic.Conn, error) {
				if handlerCtx != nil && handlerCtx.Err() != nil {
					return nil, handlerCtx.Err()
				}
				if len(session.OutboundsFromContext(dCtx)) == 0 {
					dCtx = xctx.ContextWithID(dCtx, seedID)
					if len(seedOutbounds) > 0 {
						cloned := make([]*session.Outbound, len(seedOutbounds), len(seedOutbounds))
						copy(cloned, seedOutbounds)
						dCtx = session.ContextWithOutbounds(dCtx, cloned)
					}
				}
				c, err := internet.DialSystem(dCtx, dest, mss.SocketSettings)
				if err != nil {
					return nil, err
				}
				var pkt net.PacketConn
				var udpAddr *net.UDPAddr
				switch typed := c.(type) {
				case *internet.PacketConnWrapper:
					pkt = typed.PacketConn
					udpAddr, err = net.ResolveUDPAddr("udp", typed.Dest.String())
				case *net.UDPConn:
					pkt = typed
					udpAddr, err = net.ResolveUDPAddr("udp", typed.RemoteAddr().String())
				default:
					pkt = &internet.FakePacketConn{Conn: typed}
					udpAddr, err = net.ResolveUDPAddr("udp", typed.RemoteAddr().String())
				}
				if err != nil {
					_ = c.Close()
					return nil, err
				}
				qc, err := quic.DialEarly(dCtx, pkt, udpAddr, tlsCfg, qCfg)
				if err != nil {
					_ = c.Close()
					return nil, err
				}
				congestion.UseBBR(qc)
				return qc, nil
			},
		}
		rt = h3rt
		client.cleanupRT = func() { _ = h3rt.Close() }
	case "2":
		h2rt := &http2.Transport{
			DialTLSContext: func(dCtx context.Context, _, _ string, _ *gotls.Config) (net.Conn, error) {
				return dialConn(dCtx)
			},
		}
		rt = h2rt
		client.cleanupRT = h2rt.CloseIdleConnections
	default:
		h1rt := &http.Transport{
			DialTLSContext:    func(dCtx context.Context, _, _ string) (net.Conn, error) { return dialConn(dCtx) },
			DialContext:       func(dCtx context.Context, _, _ string) (net.Conn, error) { return dialConn(dCtx) },
			DisableKeepAlives: !persistent,
		}
		rt = h1rt
		client.cleanupRT = h1rt.CloseIdleConnections
	}

	client.httpClient = &http.Client{Transport: rt}

	if tlsConfig != nil || realityConfig != nil {
		client.reqURL.Scheme = "https"
	} else {
		client.reqURL.Scheme = "http"
	}
	client.reqURL.Host = cfg.Host
	if client.reqURL.Host == "" && tlsConfig != nil {
		client.reqURL.Host = tlsConfig.ServerName
	}
	if client.reqURL.Host == "" && realityConfig != nil {
		client.reqURL.Host = realityConfig.ServerName
	}
	if client.reqURL.Host == "" {
		client.reqURL.Host = dest.Address.String()
	}
	client.reqURL.Path = cfg.GetNormalizedPath()
	client.reqURL.RawQuery = cfg.GetNormalizedQuery()

	mode := cfg.Mode
	if mode == "" || mode == "auto" {
		mode = "packet-up"
		if realityConfig != nil {
			mode = "stream-one"
		}
	}
	client.mode = mode

	return client, nil
}

func (c *isolatedHTTPClient) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	var toClose []io.Closer
	if len(c.conns) > 0 {
		toClose = make([]io.Closer, 0, len(c.conns))
		for conn := range c.conns {
			toClose = append(toClose, conn)
		}
		clear(c.conns)
	}
	c.mu.Unlock()

	if c.cleanupRT != nil {
		c.cleanupRT()
	}
	for _, conn := range toClose {
		_ = conn.Close()
	}
}

func (c *isolatedHTTPClient) openConn(ctx context.Context, onClose func()) (stat.Connection, error) {
	sessionID := ""
	if c.mode != "stream-one" {
		u := uuid.New()
		sessionID = u.String()
	}

	var streamCtx context.Context
	var streamCancel context.CancelFunc
	var stopAfter func() bool
	if c.handlerCtx != nil {
		streamCtx, streamCancel = context.WithCancel(c.handlerCtx)
		stopAfter = context.AfterFunc(ctx, streamCancel)
	} else {
		streamCtx, streamCancel = context.WithCancel(ctx)
	}
	reader, writer := io.Pipe()

	openStream := func(body io.Reader, uploadOnly bool) (io.ReadCloser, net.Addr, net.Addr, error) {
		method := "GET"
		if body != nil {
			method = c.cfg.GetNormalizedUplinkHTTPMethod()
		}
		req, err := http.NewRequestWithContext(streamCtx, method, c.reqURL.String(), body)
		if err != nil {
			return nil, nil, nil, err
		}
		c.cfg.FillStreamRequest(req, sessionID, "")
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, nil, nil, err
		}
		if resp.StatusCode != http.StatusOK || uploadOnly {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return nil, nil, nil, fmt.Errorf("splithttp status %d", resp.StatusCode)
			}
			return nil, nil, nil, nil
		}
		localAddr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
		remoteAddr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(c.dest.Port)}
		return resp.Body, remoteAddr, localAddr, nil
	}

	cleanupAll := func() {
		if stopAfter != nil {
			stopAfter()
		}
		streamCancel()
		_ = writer.Close()
		_ = reader.Close()
		if onClose != nil {
			onClose()
		}
	}

	if c.mode == "stream-one" || c.mode == "stream-up" {
		var body io.Reader
		if c.mode == "stream-one" {
			body = reader
		}
		rc, rAddr, lAddr, err := openStream(body, false)
		if err != nil {
			cleanupAll()
			return nil, err
		}
		if c.mode == "stream-up" {
			go func() {
				_, _, _, _ = openStream(reader, true)
			}()
		}
		return &probeSplitConn{
			writer:     writer,
			reader:     rc,
			remoteAddr: rAddr,
			localAddr:  lAddr,
			onClose:    cleanupAll,
		}, nil
	}

	// packet-up mode: open stream-down and upload packets via POST
	rc, rAddr, lAddr, err := openStream(nil, false)
	if err != nil {
		cleanupAll()
		return nil, err
	}

	postRange := c.cfg.GetNormalizedScMaxEachPostBytes()
	maxUploadSize := postRange.To
	if maxUploadSize <= 0 {
		maxUploadSize = postRange.From
	}
	if maxUploadSize <= 0 {
		maxUploadSize = 1000000
	}
	upReader, upWriter := pipe.New(pipe.WithSizeLimit(max(0, maxUploadSize-buf.Size)))
	var seq atomic.Int64
	go func() {
		defer upReader.Interrupt()
		for {
			remainder, rErr := upReader.ReadMultiBuffer()
			if rErr != nil {
				return
			}
			for {
				var chunk buf.MultiBuffer
				remainder, chunk = buf.SplitSize(remainder, maxUploadSize)
				if chunk.IsEmpty() {
					break
				}
				seqStr := fmt.Sprintf("%d", seq.Add(1)-1)
				req, err := http.NewRequestWithContext(streamCtx, c.cfg.GetNormalizedUplinkHTTPMethod(), c.reqURL.String(), nil)
				if err != nil {
					buf.ReleaseMulti(chunk)
					return
				}
				c.cfg.FillPacketRequest(req, sessionID, seqStr, chunk)
				if c.httpVersion == "1.1" {
					reqBuf := new(bytes.Buffer)
					if err := req.Write(reqBuf); err != nil {
						return
					}
					rawConn, err := c.dialConn(streamCtx)
					if err != nil {
						return
					}
					_, wErr := rawConn.Write(reqBuf.Bytes())
					_ = rawConn.Close()
					if wErr != nil {
						return
					}
				} else {
					resp, err := c.httpClient.Do(req)
					if err != nil {
						return
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusOK {
						return
					}
				}
			}
		}
	}()

	return &probeSplitConn{
		writer:     probeSplitUploadWriter{Writer: upWriter},
		reader:     rc,
		remoteAddr: rAddr,
		localAddr:  lAddr,
		onClose: func() {
			upReader.Interrupt()
			_ = upWriter.Close()
			cleanupAll()
		},
	}, nil
}
