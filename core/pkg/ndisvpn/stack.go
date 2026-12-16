//go:build windows

package ndisvpn

import (
	"context"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/xtls/xray-core/common/buf"
	c "github.com/xtls/xray-core/common/ctx"
	"github.com/xtls/xray-core/common/errors"
	"github.com/xtls/xray-core/common/log"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/session"
	xraycore "github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/policy"
	"github.com/xtls/xray-core/features/routing"
	routing_session "github.com/xtls/xray-core/features/routing/session"
	"github.com/xtls/xray-core/transport"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const (
	defaultNIC   tcpip.NICID = 1
	ndisStackMTU uint32      = 1496
	tcpRXBufMax  int         = 8 << 20
	tcpTXBufMax  int         = 6 << 20
)

// gvisorBridge adapts raw L3 IP packets from NDISAPI into gVisor's TCP/IP stack
// and dispatches every TCP and UDP (including DNS) stream through Xray's router.
type gvisorBridge struct {
	coreMu     sync.RWMutex
	ctx        context.Context
	cancel     context.CancelFunc
	dispatcher routing.Dispatcher
	policyMgr  policy.Manager
	onWriteL3  func(l3 []byte)

	ep          *ndisLinkEndpoint
	stack       *stack.Stack
	udpHandler  *udpConnHandler
	mu          sync.Mutex
	closed      bool
	activeConns map[net.Conn]tcpip.Endpoint
}

func newGVisorBridge(
	parentCtx context.Context,
	inst *xraycore.Instance,
	dispatcher routing.Dispatcher,
	policyMgr policy.Manager,
	onWriteL3 func(l3 []byte),
) (*gvisorBridge, error) {
	if inst != nil && xraycore.FromContext(parentCtx) != inst {
		parentCtx = context.WithValue(parentCtx, xraycore.XrayKey(1), inst)
	}
	ctx, cancel := context.WithCancel(parentCtx)
	b := &gvisorBridge{
		ctx:         ctx,
		cancel:      cancel,
		dispatcher:  dispatcher,
		policyMgr:   policyMgr,
		onWriteL3:   onWriteL3,
		activeConns: make(map[net.Conn]tcpip.Endpoint),
	}
	b.ep = &ndisLinkEndpoint{
		mtu:       ndisStackMTU,
		onWriteL3: onWriteL3,
	}

	opts := stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		HandleLocal:        false,
	}
	ipStack := stack.New(opts)
	if err := ipStack.CreateNIC(defaultNIC, b.ep); err != nil {
		cancel()
		return nil, errors.New(err.String())
	}
	ipStack.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: defaultNIC},
		{Destination: header.IPv6EmptySubnet, NIC: defaultNIC},
	})
	if err := ipStack.SetSpoofing(defaultNIC, true); err != nil {
		ipStack.Close()
		cancel()
		return nil, errors.New(err.String())
	}
	if err := ipStack.SetPromiscuousMode(defaultNIC, true); err != nil {
		ipStack.Close()
		cancel()
		return nil, errors.New(err.String())
	}

	cOpt := tcpip.CongestionControlOption("cubic")
	ipStack.SetTransportProtocolOption(tcp.ProtocolNumber, &cOpt)
	sOpt := tcpip.TCPSACKEnabled(true)
	ipStack.SetTransportProtocolOption(tcp.ProtocolNumber, &sOpt)
	mOpt := tcpip.TCPModerateReceiveBufferOption(true)
	ipStack.SetTransportProtocolOption(tcp.ProtocolNumber, &mOpt)
	rOpt := tcpip.TCPRecovery(0)
	ipStack.SetTransportProtocolOption(tcp.ProtocolNumber, &rOpt)
	ipStack.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPReceiveBufferSizeRangeOption{
		Min:     tcp.MinBufferSize,
		Default: tcp.DefaultSendBufferSize,
		Max:     tcpRXBufMax,
	})
	ipStack.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPSendBufferSizeRangeOption{
		Min:     tcp.MinBufferSize,
		Default: tcp.DefaultReceiveBufferSize,
		Max:     tcpTXBufMax,
	})

	tcpFwd := tcp.NewForwarder(ipStack, 0, 65535, func(r *tcp.ForwarderRequest) {
		go func(r *tcp.ForwarderRequest) {
			var wq waiter.Queue
			id := r.ID()
			ep, err := r.CreateEndpoint(&wq)
			if err != nil {
				r.Complete(true)
				return
			}
			r.Complete(false)
			ep.SocketOptions().SetKeepAlive(false)
			ep.SocketOptions().SetReuseAddress(true)
			ep.SocketOptions().SetReusePort(true)

			conn := gonet.NewTCPConn(&wq, ep)
			b.handleConnection(
				conn,
				ep,
				xnet.TCPDestination(xnet.IPAddress(id.LocalAddress.AsSlice()), xnet.Port(id.LocalPort)),
			)
			ep.Close()
		}(r)
	})
	ipStack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpFwd.HandlePacket)

	b.udpHandler = newUDPConnHandler(
		func(conn net.Conn, dst xnet.Destination) {
			b.handleConnection(conn, nil, dst)
		},
		func(payload []byte, src, dst xnet.Destination) error {
			return writeRawUDPPacket(ipStack, payload, src, dst)
		},
		func(src, dst xnet.Destination, origPayload []byte) {
			_ = writeRawICMPPortUnreachable(ipStack, src, dst, origPayload)
		},
	)
	ipStack.SetTransportProtocolHandler(udp.ProtocolNumber, func(id stack.TransportEndpointID, pkt *stack.PacketBuffer) bool {
		data := pkt.Data().AsRange().ToSlice()
		if len(data) == 0 {
			return false
		}
		src := xnet.UDPDestination(xnet.IPAddress(id.RemoteAddress.AsSlice()), xnet.Port(id.RemotePort))
		dst := xnet.UDPDestination(xnet.IPAddress(id.LocalAddress.AsSlice()), xnet.Port(id.LocalPort))
		return b.udpHandler.HandlePacket(src, dst, data)
	})

	b.stack = ipStack
	return b, nil
}

func (b *gvisorBridge) DeliverL3(l3 []byte) {
	if len(l3) == 0 {
		return
	}
	b.ep.DeliverL3(l3)
}

type tcpResetTarget struct {
	conn net.Conn
	ep   tcpip.Endpoint
}

func (b *gvisorBridge) handleConnection(conn net.Conn, ep tcpip.Endpoint, destination xnet.Destination) {
	origConn := conn
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = origConn.Close()
		return
	}
	b.activeConns[origConn] = ep
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.activeConns, origConn)
		b.mu.Unlock()
		_ = origConn.Close()
	}()

	b.coreMu.RLock()
	baseCtx := b.ctx
	disp := b.dispatcher
	pm := b.policyMgr
	b.coreMu.RUnlock()

	if baseCtx == nil || disp == nil {
		return
	}

	ctx, cancel := context.WithCancel(baseCtx)
	defer cancel()
	ctx = c.ContextWithID(ctx, session.NewID())

	source := xnet.DestinationFromAddr(origConn.RemoteAddr())
	inbound := session.Inbound{
		Name:          "tun",
		Tag:           "tun-in",
		CanSpliceCopy: 3,
		Source:        source,
		User: &protocol.MemoryUser{
			Level: 0,
		},
	}
	ctx = session.ContextWithInbound(ctx, &inbound)
	sessionContent := &session.Content{
		SniffingRequest: session.SniffingRequest{
			Enabled:                        true,
			OverrideDestinationForProtocol: []string{"http", "tls", "quic"},
			RouteOnly:                      false,
		},
	}
	ctx = session.ContextWithContent(ctx, sessionContent)
	ctx = session.SubContextFromMuxInbound(ctx)

	dispatchConn := origConn
	if destination.Network == xnet.Network_UDP {
		domain, buffered, preErr := preSniffQUICFlow(ctx, origConn)
		if len(buffered) > 0 {
			dispatchConn = &replayPreReadConn{
				Conn:     origConn,
				buffered: buffered,
			}
		} else if preErr != nil {
			return
		}
		if domain != "" {
			sessionContent.Protocol = "quic"
			sessionContent.SniffingRequest.Enabled = false
			domainDst := xnet.UDPDestination(xnet.ParseAddress(domain), destination.Port)
			routeTag := ""
			if inst := xraycore.FromContext(baseCtx); inst != nil {
				if r, ok := inst.GetFeature(routing.RouterType()).(routing.Router); ok && r != nil {
					rc := &routing_session.Context{
						Inbound: &inbound,
						Outbound: &session.Outbound{
							OriginalTarget: destination,
							Target:         destination,
							RouteTarget:    domainDst,
						},
						Content: sessionContent,
					}
					if route, err := r.PickRoute(rc); err == nil && route != nil {
						routeTag = route.GetOutboundTag()
					}
				}
			}
			if routeTag != "" {
				ctx = session.SetForcedOutboundTagToContext(ctx, routeTag)
			}
			if routeTag == "" || (routeTag != "direct" && routeTag != "block") {
				destination = domainDst
				if uConn, ok := origConn.(*ndisUDPConn); ok {
					uConn.pinSrcAddr = true
				}
			}
			log.Record(&log.GeneralMessage{
				Severity: log.Severity_Info,
				Content:  "ndisvpn: pre-sniffed QUIC domain " + domain + " -> detour [" + routeTag + "]",
			})
		}
	}

	ctx = log.ContextWithAccessMessage(ctx, &log.AccessMessage{
		From:   inbound.Source,
		To:     destination,
		Status: log.AccessAccepted,
		Reason: "",
	})

	var reader buf.Reader = buf.NewReader(dispatchConn)
	if pm != nil {
		reader = &buf.TimeoutWrapperReader{Reader: reader}
	}
	link := &transport.Link{
		Reader: reader,
		Writer: buf.NewWriter(origConn),
	}
	_ = disp.DispatchLink(ctx, destination, link)
}

// SwapCore atomically switches the active Xray instance/dispatcher and resets
// existing TCP/UDP connections so updated routing rules take effect immediately.
func (b *gvisorBridge) SwapCore(inst *xraycore.Instance, dispatcher routing.Dispatcher, policyMgr policy.Manager) {
	parentCtx := context.Background()
	if inst != nil {
		parentCtx = context.WithValue(parentCtx, xraycore.XrayKey(1), inst)
	}
	nextCtx, nextCancel := context.WithCancel(parentCtx)

	b.coreMu.Lock()
	oldCancel := b.cancel
	b.ctx = nextCtx
	b.cancel = nextCancel
	b.dispatcher = dispatcher
	b.policyMgr = policyMgr
	b.coreMu.Unlock()

	b.ResetActiveConnections()
	if oldCancel != nil {
		oldCancel()
	}
}

// ResetActiveConnections aborts live TCP endpoints (emitting TCP RSTs) and resets
// active UDP sockets (emitting ICMP Port Unreachable) while NDIS is still attached.
func (b *gvisorBridge) ResetActiveConnections() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	conns := make([]tcpResetTarget, 0, len(b.activeConns))
	for conn, ep := range b.activeConns {
		conns = append(conns, tcpResetTarget{conn: conn, ep: ep})
	}
	b.mu.Unlock()

	// Reset active UDP flows FIRST (sending ICMP Port Unreachable) before
	// closing activeConns, because closing an *ndisUDPConn removes it from udpHandler.
	if b.udpHandler != nil {
		b.udpHandler.CloseAllAndReset(func(src, dst xnet.Destination) {
			if b.stack != nil {
				_ = writeRawICMPPortUnreachable(b.stack, src, dst, nil)
			}
		})
	}
	for _, item := range conns {
		if item.ep != nil {
			item.ep.Abort()
		}
		_ = item.conn.Close()
	}
}

func (b *gvisorBridge) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	conns := make([]tcpResetTarget, 0, len(b.activeConns))
	for conn, ep := range b.activeConns {
		conns = append(conns, tcpResetTarget{conn: conn, ep: ep})
	}
	b.mu.Unlock()

	b.coreMu.Lock()
	cancel := b.cancel
	b.cancel = nil
	b.dispatcher = nil
	b.policyMgr = nil
	b.coreMu.Unlock()
	if cancel != nil {
		cancel()
	}

	for _, item := range conns {
		if item.ep != nil {
			item.ep.Abort()
		}
		_ = item.conn.Close()
	}
	if b.udpHandler != nil {
		b.udpHandler.CloseAll()
	}
	if b.stack != nil {
		b.ep.Attach(nil)
		b.stack.Close()
		for _, ep := range b.stack.CleanupEndpoints() {
			ep.Abort()
		}
	}
}

func writeRawUDPPacket(ipStack *stack.Stack, payload []byte, src xnet.Destination, dst xnet.Destination) error {
	udpLen := header.UDPMinimumSize + len(payload)
	srcIP := tcpip.AddrFromSlice(src.Address.IP())
	dstIP := tcpip.AddrFromSlice(dst.Address.IP())

	isIPv4 := dst.Address.Family().IsIPv4()
	ipHdrSize := header.IPv6MinimumSize
	ipProto := header.IPv6ProtocolNumber
	if isIPv4 {
		ipHdrSize = header.IPv4MinimumSize
		ipProto = header.IPv4ProtocolNumber
	}

	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
		ReserveHeaderBytes: ipHdrSize + header.UDPMinimumSize,
		Payload:            buffer.MakeWithData(payload),
	})
	defer pkt.DecRef()

	udpHdr := header.UDP(pkt.TransportHeader().Push(header.UDPMinimumSize))
	udpHdr.Encode(&header.UDPFields{
		SrcPort: uint16(src.Port),
		DstPort: uint16(dst.Port),
		Length:  uint16(udpLen),
	})
	xsum := header.PseudoHeaderChecksum(header.UDPProtocolNumber, srcIP, dstIP, uint16(udpLen))
	udpHdr.SetChecksum(^udpHdr.CalculateChecksum(checksum.Checksum(payload, xsum)))

	if isIPv4 {
		ipHdr := header.IPv4(pkt.NetworkHeader().Push(header.IPv4MinimumSize))
		ipHdr.Encode(&header.IPv4Fields{
			TotalLength: uint16(header.IPv4MinimumSize + udpLen),
			TTL:         64,
			Protocol:    uint8(header.UDPProtocolNumber),
			SrcAddr:     srcIP,
			DstAddr:     dstIP,
		})
		ipHdr.SetChecksum(^ipHdr.CalculateChecksum())
	} else {
		ipHdr := header.IPv6(pkt.NetworkHeader().Push(header.IPv6MinimumSize))
		ipHdr.Encode(&header.IPv6Fields{
			PayloadLength:     uint16(udpLen),
			TransportProtocol: header.UDPProtocolNumber,
			HopLimit:          64,
			SrcAddr:           srcIP,
			DstAddr:           dstIP,
		})
	}

	if err := ipStack.WriteRawPacket(defaultNIC, ipProto, buffer.MakeWithView(pkt.ToView())); err != nil {
		return errors.New("write raw udp packet: ", err.String())
	}
	return nil
}

// writeRawICMPPortUnreachable emits an ICMPv4 Type 3 Code 3 or ICMPv6 Type 1 Code 4
// error back to Windows MSTCP so connected UDP sockets (such as browser HTTP/3 QUIC)
// reset immediately instead of lingering across routing rule changes or reconnects.
func writeRawICMPPortUnreachable(ipStack *stack.Stack, origSrc, origDst xnet.Destination, origPayload []byte) error {
	if ipStack == nil || origSrc.Address.Family() != origDst.Address.Family() {
		return nil
	}
	isIPv4 := origSrc.Address.Family().IsIPv4()
	if !isIPv4 && !origSrc.Address.Family().IsIPv6() {
		return nil
	}
	origSrcIP := tcpip.AddrFromSlice(origSrc.Address.IP())
	origDstIP := tcpip.AddrFromSlice(origDst.Address.IP())

	payloadSample := origPayload
	if len(payloadSample) > 8 {
		payloadSample = payloadSample[:8]
	}

	var innerPkt []byte
	if isIPv4 {
		udpLen := header.UDPMinimumSize + len(origPayload)
		innerLen := header.IPv4MinimumSize + header.UDPMinimumSize + len(payloadSample)
		innerPkt = make([]byte, innerLen)
		ipHdr := header.IPv4(innerPkt[:header.IPv4MinimumSize])
		ipHdr.Encode(&header.IPv4Fields{
			TotalLength: uint16(header.IPv4MinimumSize + udpLen),
			TTL:         64,
			Protocol:    uint8(header.UDPProtocolNumber),
			SrcAddr:     origSrcIP,
			DstAddr:     origDstIP,
		})
		ipHdr.SetChecksum(^ipHdr.CalculateChecksum())
		udpHdr := header.UDP(innerPkt[header.IPv4MinimumSize : header.IPv4MinimumSize+header.UDPMinimumSize])
		udpHdr.Encode(&header.UDPFields{
			SrcPort: uint16(origSrc.Port),
			DstPort: uint16(origDst.Port),
			Length:  uint16(udpLen),
		})
		copy(innerPkt[header.IPv4MinimumSize+header.UDPMinimumSize:], payloadSample)

		icmpLen := header.ICMPv4MinimumSize + len(innerPkt)
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
			ReserveHeaderBytes: header.IPv4MinimumSize + header.ICMPv4MinimumSize,
			Payload:            buffer.MakeWithData(innerPkt),
		})
		defer pkt.DecRef()

		icmpHdr := header.ICMPv4(pkt.TransportHeader().Push(header.ICMPv4MinimumSize))
		icmpHdr.SetType(header.ICMPv4DstUnreachable)
		icmpHdr.SetCode(header.ICMPv4PortUnreachable)
		icmpHdr.SetChecksum(0)
		xsum := checksum.Checksum(icmpHdr, 0)
		xsum = checksum.Checksum(innerPkt, xsum)
		icmpHdr.SetChecksum(^xsum)

		outerIP := header.IPv4(pkt.NetworkHeader().Push(header.IPv4MinimumSize))
		outerIP.Encode(&header.IPv4Fields{
			TotalLength: uint16(header.IPv4MinimumSize + icmpLen),
			TTL:         64,
			Protocol:    uint8(header.ICMPv4ProtocolNumber),
			SrcAddr:     origDstIP,
			DstAddr:     origSrcIP,
		})
		outerIP.SetChecksum(^outerIP.CalculateChecksum())

		if err := ipStack.WriteRawPacket(defaultNIC, header.IPv4ProtocolNumber, buffer.MakeWithView(pkt.ToView())); err != nil {
			return errors.New("write icmpv4 port unreachable: ", err.String())
		}
		return nil
	}

	udpLen := header.UDPMinimumSize + len(origPayload)
	innerLen := header.IPv6MinimumSize + header.UDPMinimumSize + len(payloadSample)
	innerPkt = make([]byte, innerLen)
	ip6Hdr := header.IPv6(innerPkt[:header.IPv6MinimumSize])
	ip6Hdr.Encode(&header.IPv6Fields{
		PayloadLength:     uint16(udpLen),
		TransportProtocol: header.UDPProtocolNumber,
		HopLimit:          64,
		SrcAddr:           origSrcIP,
		DstAddr:           origDstIP,
	})
	udpHdr := header.UDP(innerPkt[header.IPv6MinimumSize : header.IPv6MinimumSize+header.UDPMinimumSize])
	udpHdr.Encode(&header.UDPFields{
		SrcPort: uint16(origSrc.Port),
		DstPort: uint16(origDst.Port),
		Length:  uint16(udpLen),
	})
	copy(innerPkt[header.IPv6MinimumSize+header.UDPMinimumSize:], payloadSample)

	icmpLen := header.ICMPv6MinimumSize + len(innerPkt)
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
		ReserveHeaderBytes: header.IPv6MinimumSize + header.ICMPv6MinimumSize,
		Payload:            buffer.MakeWithData(innerPkt),
	})
	defer pkt.DecRef()

	icmpHdr := header.ICMPv6(pkt.TransportHeader().Push(header.ICMPv6MinimumSize))
	icmpHdr.SetType(header.ICMPv6DstUnreachable)
	icmpHdr.SetCode(header.ICMPv6PortUnreachable)
	icmpHdr.SetChecksum(0)
	xsum := header.PseudoHeaderChecksum(header.ICMPv6ProtocolNumber, origDstIP, origSrcIP, uint16(icmpLen))
	xsum = checksum.Checksum(icmpHdr, xsum)
	xsum = checksum.Checksum(innerPkt, xsum)
	icmpHdr.SetChecksum(^xsum)

	outerIP6 := header.IPv6(pkt.NetworkHeader().Push(header.IPv6MinimumSize))
	outerIP6.Encode(&header.IPv6Fields{
		PayloadLength:     uint16(icmpLen),
		TransportProtocol: header.ICMPv6ProtocolNumber,
		HopLimit:          64,
		SrcAddr:           origDstIP,
		DstAddr:           origSrcIP,
	})

	if err := ipStack.WriteRawPacket(defaultNIC, header.IPv6ProtocolNumber, buffer.MakeWithView(pkt.ToView())); err != nil {
		return errors.New("write icmpv6 port unreachable: ", err.String())
	}
	return nil
}

type ndisLinkEndpoint struct {
	mtu       uint32
	onWriteL3 func(l3 []byte)

	mu         sync.RWMutex
	dispatcher stack.NetworkDispatcher
}

var _ stack.LinkEndpoint = (*ndisLinkEndpoint)(nil)

func (e *ndisLinkEndpoint) MTU() uint32                             { return e.mtu }
func (e *ndisLinkEndpoint) SetMTU(_ uint32)                         {}
func (e *ndisLinkEndpoint) MaxHeaderLength() uint16                 { return 0 }
func (e *ndisLinkEndpoint) LinkAddress() tcpip.LinkAddress          { return "" }
func (e *ndisLinkEndpoint) SetLinkAddress(_ tcpip.LinkAddress)      {}
func (e *ndisLinkEndpoint) Wait()                                   {}
func (e *ndisLinkEndpoint) ARPHardwareType() header.ARPHardwareType { return header.ARPHardwareNone }
func (e *ndisLinkEndpoint) AddHeader(_ *stack.PacketBuffer)         {}
func (e *ndisLinkEndpoint) ParseHeader(_ *stack.PacketBuffer) bool  { return true }
func (e *ndisLinkEndpoint) SetOnCloseAction(_ func())               {}
func (e *ndisLinkEndpoint) Capabilities() stack.LinkEndpointCapabilities {
	// Windows NIC Tx checksum offload leaves checksums partial on outbound NDIS frames.
	return stack.CapabilityRXChecksumOffload
}

func (e *ndisLinkEndpoint) Attach(dispatcher stack.NetworkDispatcher) {
	e.mu.Lock()
	e.dispatcher = dispatcher
	e.mu.Unlock()
}

func (e *ndisLinkEndpoint) IsAttached() bool {
	e.mu.RLock()
	ok := e.dispatcher != nil
	e.mu.RUnlock()
	return ok
}

func (e *ndisLinkEndpoint) Close() {
	e.Attach(nil)
}

func (e *ndisLinkEndpoint) DeliverL3(l3 []byte) {
	if len(l3) == 0 {
		return
	}
	var netProto tcpip.NetworkProtocolNumber
	switch l3[0] >> 4 {
	case 4:
		netProto = header.IPv4ProtocolNumber
	case 6:
		netProto = header.IPv6ProtocolNumber
	default:
		return
	}

	e.mu.RLock()
	dispatcher := e.dispatcher
	e.mu.RUnlock()
	if dispatcher == nil {
		return
	}

	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload:           buffer.MakeWithData(l3),
		IsForwardedPacket: true,
	})
	dispatcher.DeliverNetworkPacket(netProto, pkt)
	pkt.DecRef()
}

func (e *ndisLinkEndpoint) WritePackets(list stack.PacketBufferList) (int, tcpip.Error) {
	n := 0
	for _, pkt := range list.AsSlice() {
		if e.onWriteL3 != nil {
			v := pkt.ToView()
			e.onWriteL3(v.AsSlice())
			v.Release()
		}
		n++
	}
	return n, nil
}

type udpFlowKey struct {
	src xnet.Destination
	dst xnet.Destination
}

type udpConnHandler struct {
	mu               sync.Mutex
	conns            map[udpFlowKey]*ndisUDPConn
	handleConnection func(conn net.Conn, dest xnet.Destination)
	writePacket      func(data []byte, src, dst xnet.Destination) error
	onOrphanReset    func(src, dst xnet.Destination, origPayload []byte)
}

func newUDPConnHandler(
	handleConnection func(conn net.Conn, dest xnet.Destination),
	writePacket func(data []byte, src, dst xnet.Destination) error,
	onOrphanReset func(src, dst xnet.Destination, origPayload []byte),
) *udpConnHandler {
	return &udpConnHandler{
		conns:            make(map[udpFlowKey]*ndisUDPConn),
		handleConnection: handleConnection,
		writePacket:      writePacket,
		onOrphanReset:    onOrphanReset,
	}
}

func isOrphanQUICShortHeader(dstPort uint16, data []byte) bool {
	// RFC 9000 1-RTT Short Header: Header Form=0 (0x80) and Fixed Bit=1 (0x40),
	// at least 21 bytes (flags + DCID + PN + AEAD tag). New QUIC connections
	// always open with a Long Header Initial ((data[0] & 0x80) != 0).
	return dstPort == 443 && len(data) >= 21 && (data[0]&0xC0) == 0x40
}

func (u *udpConnHandler) HandlePacket(src, dst xnet.Destination, data []byte) bool {
	key := udpFlowKey{src: src, dst: dst}
	u.mu.Lock()
	conn, found := u.conns[key]
	if !found {
		if isOrphanQUICShortHeader(dst.Port.Value(), data) {
			u.mu.Unlock()
			if u.onOrphanReset != nil {
				u.onOrphanReset(src, dst, data)
			}
			return true
		}
		conn = &ndisUDPConn{
			handler: u,
			egress:  make(chan []byte, 64),
			done:    make(chan struct{}),
			src:     src,
			dst:     dst,
		}
		u.conns[key] = conn
		go u.handleConnection(conn, dst)
	}
	u.mu.Unlock()

	cp := make([]byte, len(data))
	copy(cp, data)
	select {
	case conn.egress <- cp:
	case <-conn.done:
	default:
	}
	return true
}

func (u *udpConnHandler) remove(src, dst xnet.Destination) {
	key := udpFlowKey{src: src, dst: dst}
	u.mu.Lock()
	conn, found := u.conns[key]
	if found {
		delete(u.conns, key)
	}
	u.mu.Unlock()
	if found {
		conn.closeSignal()
	}
}

func (u *udpConnHandler) CloseAll() {
	u.CloseAllAndReset(nil)
}

func (u *udpConnHandler) CloseAllAndReset(resetFn func(src, dst xnet.Destination)) {
	u.mu.Lock()
	all := make([]*ndisUDPConn, 0, len(u.conns))
	for k, c := range u.conns {
		all = append(all, c)
		delete(u.conns, k)
	}
	u.mu.Unlock()
	for _, c := range all {
		c.closeSignal()
		if resetFn != nil {
			resetFn(c.src, c.dst)
		}
	}
}

type ndisUDPConn struct {
	net.Conn
	handler    *udpConnHandler
	egress     chan []byte
	done       chan struct{}
	closeOnce  sync.Once
	src        xnet.Destination
	dst        xnet.Destination
	pinSrcAddr bool
}

func (c *ndisUDPConn) readDatagram(ctx context.Context, hasDeadline bool, deadline time.Time) ([]byte, error) {
	select {
	case data := <-c.egress:
		return data, nil
	default:
	}
	if !hasDeadline {
		select {
		case <-c.done:
			return nil, io.EOF
		case <-ctx.Done():
			return nil, ctx.Err()
		case data := <-c.egress:
			return data, nil
		}
	}
	wait := time.Until(deadline)
	if wait <= 0 {
		return nil, os.ErrDeadlineExceeded
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-c.done:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	case data := <-c.egress:
		return data, nil
	case <-timer.C:
		return nil, os.ErrDeadlineExceeded
	}
}

func (c *ndisUDPConn) closeSignal() {
	c.closeOnce.Do(func() {
		close(c.done)
	})
}

func (c *ndisUDPConn) Read(p []byte) (int, error) {
	select {
	case <-c.done:
		return 0, io.EOF
	case data := <-c.egress:
		n := copy(p, data)
		return n, nil
	}
}

func (c *ndisUDPConn) Write(p []byte) (int, error) {
	if err := c.handler.writePacket(p, c.dst, c.src); err != nil {
		return 0, nil
	}
	return len(p), nil
}

func (c *ndisUDPConn) WriteMultiBuffer(mb buf.MultiBuffer) error {
	for _, b := range mb {
		dst := c.dst
		if !c.pinSrcAddr && b.UDP != nil {
			dst = *b.UDP
		}
		if dst.Address.Family() != c.dst.Address.Family() {
			continue
		}
		_ = c.handler.writePacket(b.Bytes(), dst, c.src)
	}
	return nil
}

func (c *ndisUDPConn) Close() error {
	c.handler.remove(c.src, c.dst)
	return nil
}

func (c *ndisUDPConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: c.dst.Address.IP(), Port: int(c.dst.Port.Value())}
}

func (c *ndisUDPConn) RemoteAddr() net.Addr {
	return &net.UDPAddr{IP: c.src.Address.IP(), Port: int(c.src.Port.Value())}
}

func (c *ndisUDPConn) SetDeadline(_ time.Time) error      { return nil }
func (c *ndisUDPConn) SetReadDeadline(_ time.Time) error  { return nil }
func (c *ndisUDPConn) SetWriteDeadline(_ time.Time) error { return nil }
