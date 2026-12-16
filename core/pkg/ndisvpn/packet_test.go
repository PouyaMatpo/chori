package ndisvpn

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

func buildTestIPv4Frame(srcIP, dstIP [4]byte, proto uint8, srcPort, dstPort uint16, payloadLen int) []byte {
	total := 14 + 20 + 8 + payloadLen
	buf := make([]byte, total)
	copy(buf[0:6], []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff})  // peer MAC
	copy(buf[6:12], []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66}) // local MAC
	binary.BigEndian.PutUint16(buf[12:14], EtherTypeIPv4)

	ip := buf[14:]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(20+8+payloadLen))
	ip[8] = 64
	ip[9] = proto
	copy(ip[12:16], srcIP[:])
	copy(ip[16:20], dstIP[:])

	l4 := ip[20:]
	binary.BigEndian.PutUint16(l4[0:2], srcPort)
	binary.BigEndian.PutUint16(l4[2:4], dstPort)
	return buf
}

func buildTestIPv6Frame(srcIP, dstIP [16]byte, proto uint8, srcPort, dstPort uint16) []byte {
	buf := make([]byte, 14+40+8)
	copy(buf[0:6], []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff})
	copy(buf[6:12], []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66})
	binary.BigEndian.PutUint16(buf[12:14], EtherTypeIPv6)

	ip := buf[14:]
	ip[0] = 0x60
	binary.BigEndian.PutUint16(ip[4:6], 8)
	ip[6] = proto
	ip[7] = 64
	copy(ip[8:24], srcIP[:])
	copy(ip[24:40], dstIP[:])

	l4 := ip[40:]
	binary.BigEndian.PutUint16(l4[0:2], srcPort)
	binary.BigEndian.PutUint16(l4[2:4], dstPort)
	return buf
}

func TestClassifyOutboundCapturesPublicTCPUDPAndAllDNS(t *testing.T) {
	now := time.Now()
	frags := NewFragmentTracker()
	noSelf := func(uint8, netip.Addr, uint16, netip.Addr, uint16) bool { return false }

	// 1. Router DNS (192.168.1.1:53) MUST be captured (no DNS leaks!)
	routerDNS := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{192, 168, 1, 1}, ProtoUDP, 55000, 53, 24)
	p, ok := ParseEthernetFrame(routerDNS)
	if !ok {
		t.Fatal("ParseEthernetFrame failed for router DNS")
	}
	if act := ClassifyOutbound(p, noSelf, frags, now); act != ActionCapture {
		t.Fatalf("expected ActionCapture for LAN DNS 192.168.1.1:53, got %v", act)
	}

	// 2. TCP DNS to link-local IPv6 router ([fe80::1]:53) MUST be captured
	var src6, dst6 [16]byte
	src6[0], src6[1], src6[15] = 0xfe, 0x80, 0x50
	dst6[0], dst6[1], dst6[15] = 0xfe, 0x80, 0x01
	v6DNS := buildTestIPv6Frame(src6, dst6, ProtoTCP, 55001, 53)
	p6, ok := ParseEthernetFrame(v6DNS)
	if !ok {
		t.Fatal("ParseEthernetFrame failed for v6 DNS")
	}
	if act := ClassifyOutbound(p6, noSelf, frags, now); act != ActionCapture {
		t.Fatalf("expected ActionCapture for link-local IPv6 DNS, got %v", act)
	}

	// 3. Non-DNS LAN traffic (192.168.1.1:80) MUST pass directly
	lanHTTP := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{192, 168, 1, 1}, ProtoTCP, 55002, 80, 0)
	pLan, _ := ParseEthernetFrame(lanHTTP)
	if act := ClassifyOutbound(pLan, noSelf, frags, now); act != ActionPass {
		t.Fatalf("expected ActionPass for non-DNS LAN HTTP, got %v", act)
	}

	// 4. Public QUIC (UDP 443) and TCP 443 MUST be captured
	pubUDP := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{1, 1, 1, 1}, ProtoUDP, 55003, 443, 64)
	pUDP, _ := ParseEthernetFrame(pubUDP)
	if act := ClassifyOutbound(pUDP, noSelf, frags, now); act != ActionCapture {
		t.Fatalf("expected ActionCapture for public UDP/443, got %v", act)
	}

	// 5. Public ICMPv4 MUST be captured (not leaked directly to physical NIC)
	pubICMP := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{8, 8, 8, 8}, ProtoICMPv4, 0, 0, 16)
	pICMP, _ := ParseEthernetFrame(pubICMP)
	if act := ClassifyOutbound(pICMP, noSelf, frags, now); act != ActionCapture {
		t.Fatalf("expected ActionCapture for public ICMPv4, got %v", act)
	}

	// 6. Self-owned socket MUST bypass even for public IP or port 53
	onlySelf := func(proto uint8, _ netip.Addr, srcPort uint16, _ netip.Addr, _ uint16) bool {
		return proto == ProtoTCP && srcPort == 61000
	}
	selfFrame := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{1, 1, 1, 1}, ProtoTCP, 61000, 443, 0)
	pSelf, _ := ParseEthernetFrame(selfFrame)
	if act := ClassifyOutbound(pSelf, onlySelf, frags, now); act != ActionPass {
		t.Fatalf("expected ActionPass for self socket, got %v", act)
	}

	// 7. Loopback traffic (even port 53) MUST pass directly
	loopDNS := buildTestIPv4Frame([4]byte{127, 0, 0, 1}, [4]byte{127, 0, 0, 1}, ProtoUDP, 55004, 53, 24)
	pLoopDNS, ok := ParseEthernetFrame(loopDNS)
	if !ok || ClassifyOutbound(pLoopDNS, noSelf, frags, now) != ActionPass {
		t.Fatal("expected ActionPass for 127.0.0.1:53 loopback DNS")
	}

	// 8. ARP frame MUST pass
	arp := make([]byte, 42)
	binary.BigEndian.PutUint16(arp[12:14], EtherTypeARP)
	pARP, ok := ParseEthernetFrame(arp)
	if !ok || ClassifyOutbound(pARP, noSelf, frags, now) != ActionPass {
		t.Fatal("expected ActionPass for ARP")
	}
}

func TestFragmentTrackerFollowsFirstFragmentDecision(t *testing.T) {
	now := time.Now()
	frags := NewFragmentTracker()
	noSelf := func(uint8, netip.Addr, uint16, netip.Addr, uint16) bool { return false }

	// First fragment to 192.168.1.1:53 (DNS) with MF=1
	f1 := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{192, 168, 1, 1}, ProtoUDP, 55000, 53, 100)
	binary.BigEndian.PutUint16(f1[14+4:14+6], 0x1234) // IP ID
	binary.BigEndian.PutUint16(f1[14+6:14+8], 0x2000) // MF=1, offset=0
	p1, ok := ParseEthernetFrame(f1)
	if !ok {
		t.Fatal("parse f1 failed")
	}
	if act := ClassifyOutbound(p1, noSelf, frags, now); act != ActionCapture {
		t.Fatalf("expected ActionCapture for first DNS fragment, got %v", act)
	}

	// Trailing fragment (offset > 0, no L4 ports) for same IP ID must also be captured!
	f2 := buildTestIPv4Frame([4]byte{192, 168, 1, 50}, [4]byte{192, 168, 1, 1}, ProtoUDP, 0, 0, 50)
	binary.BigEndian.PutUint16(f2[14+4:14+6], 0x1234)
	binary.BigEndian.PutUint16(f2[14+6:14+8], 0x0010) // offset=16
	p2, ok := ParseEthernetFrame(f2)
	if !ok {
		t.Fatal("parse f2 failed")
	}
	if act := ClassifyOutbound(p2, noSelf, frags, now); act != ActionCapture {
		t.Fatalf("expected ActionCapture for trailing DNS fragment, got %v", act)
	}
}

func TestWriteEthernetReplySwapsMACs(t *testing.T) {
	localMAC := [6]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66}
	peerMAC := [6]byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	l3 := []byte{0x45, 0x00, 0x00, 0x14}
	out := make([]byte, MaxEtherFrame)
	n, ok := WriteEthernetReply(out, localMAC, peerMAC, false, [2]byte{}, EtherTypeIPv4, l3)
	if !ok || n != 18 {
		t.Fatalf("WriteEthernetReply failed: ok=%v n=%d", ok, n)
	}
	for i := 0; i < 6; i++ {
		if out[i] != localMAC[i] || out[6+i] != peerMAC[i] {
			t.Fatal("MAC swap mismatch")
		}
	}
}
