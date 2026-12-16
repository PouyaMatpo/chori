//go:build windows

package ndisvpn

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"math/big"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/apernet/quic-go"
	"github.com/wiresock/ndisapi-go"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/policy"
	"github.com/xtls/xray-core/features/routing"
	_ "github.com/xtls/xray-core/main/distro/all"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

func TestMultiRequestSizeNeverExceedsStructSize(t *testing.T) {
	maxStruct := uint32(unsafe.Sizeof(ndisapi.EtherMultiRequest{}))
	if got := multiRequestSize(1); got != 24 {
		t.Fatalf("multiRequestSize(1) = %d, want 24", got)
	}
	if got := multiRequestSize(ndisapi.MaximumPacketBlock); got != maxStruct {
		t.Fatalf("multiRequestSize(%d) = %d, want %d (sizeof EtherMultiRequest)", ndisapi.MaximumPacketBlock, got, maxStruct)
	}
	if got := multiRequestSize(ndisapi.MaximumPacketBlock + 100); got != maxStruct {
		t.Fatalf("multiRequestSize clamped = %d, want %d", got, maxStruct)
	}
}

func TestGVisorBridgeHandlesAllProtocolsWithoutPanic(t *testing.T) {
	cfgJSON := `{
		"log": {"loglevel": "none"},
		"inbounds": [{"tag": "tun-in", "listen": "127.0.0.1", "port": 0, "protocol": "socks", "settings": {"udp": true}}],
		"outbounds": [{"tag": "direct", "protocol": "blackhole"}]
	}`
	coreCfg, err := core.LoadConfig("json", strings.NewReader(cfgJSON))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	inst, err := core.New(coreCfg)
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := inst.Start(); err != nil {
		t.Fatalf("inst.Start: %v", err)
	}
	defer inst.Close()

	disp := inst.GetFeature(routing.DispatcherType()).(routing.Dispatcher)
	pm, _ := inst.GetFeature(policy.ManagerType()).(policy.Manager)
	var egressCount atomic.Int32
	bridge, err := newGVisorBridge(context.Background(), inst, disp, pm, func(l3 []byte) {
		if len(l3) > 0 {
			egressCount.Add(1)
		}
	})
	if err != nil {
		t.Fatalf("newGVisorBridge: %v", err)
	}
	defer bridge.Close()

	// Deliver TCP SYN, UDP DNS, ICMPv4, and GRE (proto 47) L3 packets
	tcpFrame := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{1, 1, 1, 1}, ProtoTCP, 40000, 443, 12)
	tcpFrame[14+20+12] = 0x50 // Data offset = 5 (20 bytes)
	tcpFrame[14+20+13] = 0x02 // SYN
	binary.BigEndian.PutUint16(tcpFrame[14+20+14:14+20+16], 65535)
	bridge.DeliverL3(tcpFrame[14:])

	udpFrame := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{192, 168, 1, 1}, ProtoUDP, 40001, 53, 16)
	binary.BigEndian.PutUint16(udpFrame[14+20+4:14+20+6], uint16(8+16))
	bridge.DeliverL3(udpFrame[14:])

	icmpFrame := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{8, 8, 8, 8}, ProtoICMPv4, 0, 0, 8)
	icmpFrame[14+20] = 8 // Echo request
	bridge.DeliverL3(icmpFrame[14:])

	greFrame := make([]byte, 24)
	greFrame[0] = 0x45
	binary.BigEndian.PutUint16(greFrame[2:4], 24)
	greFrame[8] = 64
	greFrame[9] = 47
	copy(greFrame[12:16], []byte{192, 168, 1, 50})
	copy(greFrame[16:20], []byte{1, 1, 1, 1})
	bridge.DeliverL3(greFrame)

	deadline := time.Now().Add(500 * time.Millisecond)
	for egressCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if egressCount.Load() == 0 {
		t.Fatal("expected gVisor SYN-ACK/RST response from TCP SYN packet")
	}
}

func TestLiveNDISSessionSmoke(t *testing.T) {
	if os.Getenv("CHORI_LIVE_NDIS_TEST") != "1" {
		t.Skip("set CHORI_LIVE_NDIS_TEST=1 to run live NDIS driver test")
	}
	cfgJSON := `{
		"log": {"loglevel": "warning"},
		"inbounds": [{"tag": "tun-in", "listen": "127.0.0.1", "port": 0, "protocol": "socks", "settings": {"udp": true}}],
		"outbounds": [{"tag": "direct", "protocol": "freedom"}]
	}`
	coreCfg, err := core.LoadConfig("json", strings.NewReader(cfgJSON))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	inst, err := core.New(coreCfg)
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := inst.Start(); err != nil {
		t.Fatalf("inst.Start: %v", err)
	}
	defer inst.Close()

	sess, err := Start(inst)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		if err := sess.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	t.Logf("attached adapters: %d", len(sess.adapters))
	for _, a := range sess.adapters {
		t.Logf("  adapter: %s (%s) mac=%x mtu=%d", a.friendlyName, a.internalName, a.mac, a.mtu)
	}

	time.Sleep(1500 * time.Millisecond)
	if err := sess.Health(); err != nil {
		t.Fatalf("Health: %v", err)
	}
}

func buildValidTestIPv4UDP(srcIP, dstIP [4]byte, srcPort, dstPort uint16, payload []byte) []byte {
	udpLen := header.UDPMinimumSize + len(payload)
	pkt := make([]byte, header.IPv4MinimumSize+udpLen)
	copy(pkt[header.IPv4MinimumSize+header.UDPMinimumSize:], payload)

	sAddr := tcpip.AddrFrom4Slice(srcIP[:])
	dAddr := tcpip.AddrFrom4Slice(dstIP[:])

	ipHdr := header.IPv4(pkt[:header.IPv4MinimumSize])
	ipHdr.Encode(&header.IPv4Fields{
		TotalLength: uint16(len(pkt)),
		TTL:         64,
		Protocol:    uint8(header.UDPProtocolNumber),
		SrcAddr:     sAddr,
		DstAddr:     dAddr,
	})
	ipHdr.SetChecksum(^ipHdr.CalculateChecksum())

	udpHdr := header.UDP(pkt[header.IPv4MinimumSize : header.IPv4MinimumSize+header.UDPMinimumSize])
	udpHdr.Encode(&header.UDPFields{
		SrcPort: srcPort,
		DstPort: dstPort,
		Length:  uint16(udpLen),
	})
	xsum := header.PseudoHeaderChecksum(header.UDPProtocolNumber, sAddr, dAddr, uint16(udpLen))
	udpHdr.SetChecksum(^udpHdr.CalculateChecksum(checksum.Checksum(payload, xsum)))
	return pkt
}

func TestOrphanQUICShortHeaderDetectionAndReset(t *testing.T) {
	shortHdr := make([]byte, 32)
	shortHdr[0] = 0x43 // QUIC v1 1-RTT Short Header (Header Form=0, Fixed Bit=1)
	if !isOrphanQUICShortHeader(443, shortHdr) {
		t.Fatal("expected QUIC 1-RTT short header on port 443 to be detected")
	}
	if isOrphanQUICShortHeader(53, shortHdr) {
		t.Fatal("did not expect port 53 to be treated as QUIC")
	}

	longHdr := make([]byte, 1200)
	longHdr[0] = 0xC0 // QUIC Long Header Initial
	if isOrphanQUICShortHeader(443, longHdr) {
		t.Fatal("did not expect QUIC Initial long header to be treated as orphan short header")
	}

	wgPkt := make([]byte, 32)
	wgPkt[0] = 0x04 // WireGuard transport data
	if isOrphanQUICShortHeader(443, wgPkt) {
		t.Fatal("did not expect WireGuard packet to be treated as QUIC short header")
	}

	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer pc.Close()
	sinkAddr := pc.LocalAddr().(*net.UDPAddr)

	cfgJSON := fmt.Sprintf(`{
		"log": {"loglevel": "none"},
		"inbounds": [{"tag": "tun-in", "listen": "127.0.0.1", "port": 0, "protocol": "socks", "settings": {"udp": true}}],
		"outbounds": [{"tag": "direct", "protocol": "freedom", "settings": {"redirect": "127.0.0.1:%d"}}]
	}`, sinkAddr.Port)
	coreCfg, err := core.LoadConfig("json", strings.NewReader(cfgJSON))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	inst, err := core.New(coreCfg)
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := inst.Start(); err != nil {
		t.Fatalf("inst.Start: %v", err)
	}
	defer inst.Close()

	disp := inst.GetFeature(routing.DispatcherType()).(routing.Dispatcher)
	pm, _ := inst.GetFeature(policy.ManagerType()).(policy.Manager)

	var mu sync.Mutex
	var icmpReplies [][]byte
	bridge, err := newGVisorBridge(context.Background(), inst, disp, pm, func(l3 []byte) {
		if len(l3) >= header.IPv4MinimumSize+header.ICMPv4MinimumSize && l3[9] == ProtoICMPv4 {
			cp := append([]byte(nil), l3...)
			mu.Lock()
			icmpReplies = append(icmpReplies, cp)
			mu.Unlock()
		}
	})
	if err != nil {
		t.Fatalf("newGVisorBridge: %v", err)
	}
	defer bridge.Close()

	// 1) Orphan 1-RTT QUIC packet must immediately trigger ICMP Port Unreachable
	l3 := buildValidTestIPv4UDP([4]byte{192, 168, 1, 50}, [4]byte{188, 114, 96, 11}, 54321, 443, shortHdr)
	bridge.DeliverL3(l3)

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(icmpReplies)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotOrphan := len(icmpReplies)
	var firstReply []byte
	if gotOrphan > 0 {
		firstReply = icmpReplies[0]
	}
	icmpReplies = nil
	mu.Unlock()
	if gotOrphan == 0 {
		t.Fatal("expected ICMP Port Unreachable reply for orphan 1-RTT QUIC packet")
	}
	if !net.IP(firstReply[12:16]).Equal(net.IPv4(188, 114, 96, 11)) ||
		!net.IP(firstReply[16:20]).Equal(net.IPv4(192, 168, 1, 50)) ||
		firstReply[20] != byte(header.ICMPv4DstUnreachable) ||
		firstReply[21] != byte(header.ICMPv4PortUnreachable) {
		t.Fatalf("unexpected ICMPv4 reply header: %x", firstReply[:24])
	}

	// 2) Active UDP/QUIC flow should stay alive until SwapCore, which resets it with ICMP Port Unreachable
	initL3 := buildValidTestIPv4UDP([4]byte{192, 168, 1, 50}, [4]byte{188, 114, 97, 11}, 54322, 443, longHdr)
	bridge.DeliverL3(initL3)

	// Wait until freedom actually delivers the packet to pc so the flow is active in udpHandler.
	_ = pc.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 2048)
	if _, _, err := pc.ReadFrom(buf); err != nil {
		t.Fatalf("expected active UDP flow to reach local sink: %v", err)
	}
	bridge.SwapCore(inst, disp, pm)

	deadline = time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(icmpReplies)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotSwapReset := len(icmpReplies)
	mu.Unlock()
	if gotSwapReset == 0 {
		t.Fatal("expected SwapCore to reset active UDP/QUIC flow with ICMP Port Unreachable")
	}
}

func makeSelfSignedQUICTLSConfig(serverName string) (*tls.Config, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{serverName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{der},
			PrivateKey:  priv,
		}},
		NextProtos: []string{"h3"},
	}, nil
}

// l3UDPClientConn bridges a quic-go client directly into gvisorBridge L3 frames.
type l3UDPClientConn struct {
	localIP   [4]byte
	localPort uint16
	bridge    *gvisorBridge
	recvCh    chan []byte
	recvFrom  net.Addr
	closed    atomic.Bool
}

func (c *l3UDPClientConn) ReadFrom(p []byte) (int, net.Addr, error) {
	if c.closed.Load() {
		return 0, nil, net.ErrClosed
	}
	pkt, ok := <-c.recvCh
	if !ok {
		return 0, nil, net.ErrClosed
	}
	n := copy(p, pkt)
	return n, c.recvFrom, nil
}

func (c *l3UDPClientConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	ua := addr.(*net.UDPAddr)
	var dstIP [4]byte
	copy(dstIP[:], ua.IP.To4())
	l3 := buildValidTestIPv4UDP(c.localIP, dstIP, c.localPort, uint16(ua.Port), p)
	c.bridge.DeliverL3(l3)
	return len(p), nil
}

func (c *l3UDPClientConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		close(c.recvCh)
	}
	return nil
}
func (c *l3UDPClientConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IP(c.localIP[:]), Port: int(c.localPort)}
}
func (c *l3UDPClientConn) SetDeadline(_ time.Time) error      { return nil }
func (c *l3UDPClientConn) SetReadDeadline(_ time.Time) error  { return nil }
func (c *l3UDPClientConn) SetWriteDeadline(_ time.Time) error { return nil }

func TestQUICRoutingWithPostQuantumAndStandardClientHello(t *testing.T) {
	tlsCfg, err := makeSelfSignedQUICTLSConfig("check-host.net")
	if err != nil {
		t.Fatalf("tlsCfg: %v", err)
	}
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer pc.Close()
	tr := quic.Transport{Conn: pc}
	qLn, err := tr.Listen(tlsCfg, nil)
	if err != nil {
		t.Fatalf("quic Listen: %v", err)
	}
	defer qLn.Close()
	go func() {
		for {
			conn, err := qLn.Accept(context.Background())
			if err != nil {
				return
			}
			_ = conn.CloseWithError(0, "ok")
		}
	}()
	qPort := pc.LocalAddr().(*net.UDPAddr).Port

	// Proxy outbound is blackhole; only "direct" (matched by domain:check-host.net) reaches qLn.
	cfgJSON := fmt.Sprintf(`{
		"log": {"loglevel": "none"},
		"inbounds": [{"tag": "tun-in", "listen": "127.0.0.1", "port": 0, "protocol": "socks", "settings": {"udp": true}}],
		"outbounds": [
			{"tag": "proxy", "protocol": "blackhole"},
			{"tag": "direct", "protocol": "freedom", "settings": {"redirect": "127.0.0.1:%d"}}
		],
		"routing": {
			"domainStrategy": "IPIfNonMatch",
			"rules": [
				{"type": "field", "domain": ["domain:check-host.net"], "outboundTag": "direct"},
				{"type": "field", "port": "0-65535", "outboundTag": "proxy"}
			]
		}
	}`, qPort)

	coreCfg, err := core.LoadConfig("json", strings.NewReader(cfgJSON))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	inst, err := core.New(coreCfg)
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := inst.Start(); err != nil {
		t.Fatalf("inst.Start: %v", err)
	}
	defer inst.Close()

	disp := inst.GetFeature(routing.DispatcherType()).(routing.Dispatcher)
	pm, _ := inst.GetFeature(policy.ManagerType()).(policy.Manager)

	fakeRemote := &net.UDPAddr{IP: net.IPv4(188, 114, 96, 11), Port: 443}
	var activeClient atomic.Pointer[l3UDPClientConn]
	bridge, err := newGVisorBridge(context.Background(), inst, disp, pm, func(l3 []byte) {
		if len(l3) < 28 || l3[9] != ProtoUDP {
			return
		}
		ihl := int(l3[0]&0x0f) * 4
		if len(l3) < ihl+8 {
			return
		}
		c := activeClient.Load()
		if c != nil && !c.closed.Load() {
			cp := append([]byte(nil), l3[ihl+8:]...)
			select {
			case c.recvCh <- cp:
			default:
			}
		}
	})
	if err != nil {
		t.Fatalf("newGVisorBridge: %v", err)
	}
	defer bridge.Close()

	for _, tc := range []struct {
		name   string
		curves []tls.CurveID
	}{
		{name: "standard_X25519", curves: []tls.CurveID{tls.X25519}},
		{name: "postquantum_default_MLKEM", curves: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cliConn := &l3UDPClientConn{
				localIP:   [4]byte{192, 168, 1, 50},
				localPort: 55100,
				bridge:    bridge,
				recvCh:    make(chan []byte, 64),
				recvFrom:  fakeRemote,
			}
			if tc.curves == nil {
				cliConn.localPort = 55101
			}
			activeClient.Store(cliConn)
			defer func() {
				activeClient.Store(nil)
				_ = cliConn.Close()
			}()

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			qConn, err := quic.DialEarly(ctx, cliConn, fakeRemote, &tls.Config{
				ServerName:         "check-host.net",
				InsecureSkipVerify: true,
				NextProtos:         []string{"h3"},
				CurvePreferences:   tc.curves,
			}, nil)
			if err != nil {
				t.Fatalf("%s: expected QUIC handshake routed direct via SNI sniff, got error: %v", tc.name, err)
			}
			_ = qConn.CloseWithError(0, "done")
		})
	}
}

func TestGVisorBridgeOrphanNonSYNTCP(t *testing.T) {
	cfgJSON := `{
		"log": {"loglevel": "none"},
		"inbounds": [{"tag": "tun-in", "listen": "127.0.0.1", "port": 0, "protocol": "socks", "settings": {"udp": true}}],
		"outbounds": [{"tag": "direct", "protocol": "blackhole"}]
	}`
	coreCfg, err := core.LoadConfig("json", strings.NewReader(cfgJSON))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	inst, err := core.New(coreCfg)
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := inst.Start(); err != nil {
		t.Fatalf("inst.Start: %v", err)
	}
	defer inst.Close()

	disp := inst.GetFeature(routing.DispatcherType()).(routing.Dispatcher)
	pm, _ := inst.GetFeature(policy.ManagerType()).(policy.Manager)

	var rstSeen atomic.Bool
	bridge, err := newGVisorBridge(context.Background(), inst, disp, pm, func(l3 []byte) {
		if len(l3) >= 40 && l3[9] == ProtoTCP {
			ihl := int(l3[0]&0x0f) * 4
			if len(l3) >= ihl+14 && (l3[ihl+13]&0x04) != 0 {
				rstSeen.Store(true)
			}
		}
	})
	if err != nil {
		t.Fatalf("newGVisorBridge: %v", err)
	}
	defer bridge.Close()

	// Build a valid IPv4 TCP PSH+ACK (non-SYN) packet simulating a stale keep-alive HTTP/2 socket.
	pkt := make([]byte, 45)
	sAddr := tcpip.AddrFrom4Slice([]byte{192, 168, 1, 50})
	dAddr := tcpip.AddrFrom4Slice([]byte{188, 114, 96, 11})
	ipHdr := header.IPv4(pkt[:20])
	ipHdr.Encode(&header.IPv4Fields{
		TotalLength: 45,
		TTL:         64,
		Protocol:    uint8(header.TCPProtocolNumber),
		SrcAddr:     sAddr,
		DstAddr:     dAddr,
	})
	ipHdr.SetChecksum(^ipHdr.CalculateChecksum())
	tcpHdr := header.TCP(pkt[20:40])
	tcpHdr.Encode(&header.TCPFields{
		SrcPort:    55200,
		DstPort:    443,
		SeqNum:     1000,
		AckNum:     2000,
		DataOffset: 20,
		Flags:      header.TCPFlagAck | header.TCPFlagPsh,
		WindowSize: 65535,
	})
	copy(pkt[40:], []byte("hello"))
	xsum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, sAddr, dAddr, 25)
	tcpHdr.SetChecksum(^tcpHdr.CalculateChecksum(checksum.Checksum(pkt[40:], xsum)))

	bridge.DeliverL3(pkt)

	deadline := time.Now().Add(400 * time.Millisecond)
	for !rstSeen.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !rstSeen.Load() {
		t.Fatal("expected gVisor to emit TCP RST for orphan non-SYN TCP packet")
	}
}
