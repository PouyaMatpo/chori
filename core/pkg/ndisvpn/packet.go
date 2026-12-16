package ndisvpn

import (
	"encoding/binary"
	"net/netip"
	"sync"
	"time"
)

const (
	EtherTypeIPv4 uint16 = 0x0800
	EtherTypeARP  uint16 = 0x0806
	EtherTypeVLAN uint16 = 0x8100
	EtherTypeIPv6 uint16 = 0x86DD

	ProtoICMPv4 uint8 = 1
	ProtoIGMP   uint8 = 2
	ProtoTCP    uint8 = 6
	ProtoUDP    uint8 = 17
	ProtoICMPv6 uint8 = 58

	MaxEtherFrame = 1514
)

type OutboundAction uint8

const (
	ActionPass OutboundAction = iota
	ActionCapture
	ActionDrop
)

// ParsedPacket holds normalized L2/L3/L4 header fields parsed from a raw Ethernet frame.
type ParsedPacket struct {
	DstMAC      [6]byte
	SrcMAC      [6]byte
	EtherType   uint16
	HasVLAN     bool
	VLANHeader  [2]byte
	L3Offset    int
	L3Len       int
	IPVersion   uint8
	Proto       uint8
	SrcIP       netip.Addr
	DstIP       netip.Addr
	SrcPort     uint16
	DstPort     uint16
	HasL4Ports  bool
	IsFragment  bool
	IsFirstFrag bool
	FragID      uint32
	ICMPType    uint8
}

type FlowKey struct {
	Proto   uint8
	SrcIP   netip.Addr
	SrcPort uint16
	DstIP   netip.Addr
	DstPort uint16
}

type fragKey struct {
	IPVersion uint8
	Proto     uint8
	SrcIP     netip.Addr
	DstIP     netip.Addr
	FragID    uint32
}

type fragEntry struct {
	action    OutboundAction
	expiresAt time.Time
}

// FragmentTracker remembers the classification of the first fragment of an IP
// datagram so trailing fragments (which lack L4 ports) receive the same action.
type FragmentTracker struct {
	mu      sync.Mutex
	entries map[fragKey]fragEntry
}

func NewFragmentTracker() *FragmentTracker {
	return &FragmentTracker{
		entries: make(map[fragKey]fragEntry),
	}
}

func (f *FragmentTracker) Record(p ParsedPacket, action OutboundAction, now time.Time) {
	if !p.IsFragment || !p.IsFirstFrag {
		return
	}
	k := fragKey{
		IPVersion: p.IPVersion,
		Proto:     p.Proto,
		SrcIP:     p.SrcIP,
		DstIP:     p.DstIP,
		FragID:    p.FragID,
	}
	f.mu.Lock()
	if len(f.entries) > 2048 {
		for fk, ev := range f.entries {
			if now.After(ev.expiresAt) {
				delete(f.entries, fk)
			}
		}
	}
	f.entries[k] = fragEntry{
		action:    action,
		expiresAt: now.Add(30 * time.Second),
	}
	f.mu.Unlock()
}

func (f *FragmentTracker) Lookup(p ParsedPacket, now time.Time) (OutboundAction, bool) {
	if !p.IsFragment || p.IsFirstFrag {
		return ActionPass, false
	}
	k := fragKey{
		IPVersion: p.IPVersion,
		Proto:     p.Proto,
		SrcIP:     p.SrcIP,
		DstIP:     p.DstIP,
		FragID:    p.FragID,
	}
	f.mu.Lock()
	ev, ok := f.entries[k]
	if ok && now.After(ev.expiresAt) {
		delete(f.entries, k)
		ok = false
	}
	f.mu.Unlock()
	if !ok {
		return ActionPass, false
	}
	return ev.action, true
}

// ParseEthernetFrame parses Ethernet (+ optional single 802.1Q VLAN), IPv4/IPv6,
// and TCP/UDP/ICMP header fields from a raw frame.
func ParseEthernetFrame(frame []byte) (ParsedPacket, bool) {
	var p ParsedPacket
	if len(frame) < 14 {
		return p, false
	}
	copy(p.DstMAC[:], frame[0:6])
	copy(p.SrcMAC[:], frame[6:12])
	etherType := binary.BigEndian.Uint16(frame[12:14])
	l3Offset := 14

	if etherType == EtherTypeVLAN {
		if len(frame) < 18 {
			return p, false
		}
		p.HasVLAN = true
		p.VLANHeader = [2]byte{frame[14], frame[15]}
		etherType = binary.BigEndian.Uint16(frame[16:18])
		l3Offset = 18
	}
	p.EtherType = etherType
	p.L3Offset = l3Offset

	l3 := frame[l3Offset:]
	switch etherType {
	case EtherTypeIPv4:
		if len(l3) < 20 {
			return p, true
		}
		ver := l3[0] >> 4
		if ver != 4 {
			return p, false
		}
		ihl := int(l3[0]&0x0f) * 4
		if ihl < 20 || ihl > len(l3) {
			return p, false
		}
		totalLen := int(binary.BigEndian.Uint16(l3[2:4]))
		if totalLen < ihl || totalLen > len(l3) {
			totalLen = len(l3)
		}
		p.L3Len = totalLen
		p.IPVersion = 4
		p.Proto = l3[9]
		p.SrcIP = netip.AddrFrom4([4]byte(l3[12:16]))
		p.DstIP = netip.AddrFrom4([4]byte(l3[16:20]))

		flagsOffset := binary.BigEndian.Uint16(l3[6:8])
		fragOff := flagsOffset & 0x1FFF
		moreFrags := (flagsOffset & 0x2000) != 0
		if fragOff > 0 || moreFrags {
			p.IsFragment = true
			p.IsFirstFrag = fragOff == 0
			p.FragID = uint32(binary.BigEndian.Uint16(l3[4:6]))
		}
		if fragOff == 0 {
			parseL4(l3[ihl:totalLen], &p)
		}
		return p, true

	case EtherTypeIPv6:
		if len(l3) < 40 {
			return p, true
		}
		ver := l3[0] >> 4
		if ver != 6 {
			return p, false
		}
		payloadLen := int(binary.BigEndian.Uint16(l3[4:6]))
		totalLen := 40 + payloadLen
		if totalLen > len(l3) {
			totalLen = len(l3)
		}
		p.L3Len = totalLen
		p.IPVersion = 6
		p.SrcIP = netip.AddrFrom16([16]byte(l3[8:24]))
		p.DstIP = netip.AddrFrom16([16]byte(l3[24:40]))

		nextHdr := l3[6]
		off := 40
		fragOff := uint16(0)
	walkExt:
		for off < totalLen {
			switch nextHdr {
			case 0, 43, 60: // Hop-by-Hop, Routing, Destination Options
				if off+2 > totalLen {
					break walkExt
				}
				nextHdr = l3[off]
				hdrLen := int(l3[off+1]+1) * 8
				if hdrLen <= 0 || off+hdrLen > totalLen {
					break walkExt
				}
				off += hdrLen
			case 51: // Authentication Header
				if off+2 > totalLen {
					break walkExt
				}
				nextHdr = l3[off]
				hdrLen := int(l3[off+1]+2) * 4
				if hdrLen <= 0 || off+hdrLen > totalLen {
					break walkExt
				}
				off += hdrLen
			case 44: // Fragment Header
				if off+8 > totalLen {
					break walkExt
				}
				nextHdr = l3[off]
				fragWord := binary.BigEndian.Uint16(l3[off+2 : off+4])
				fragOff = fragWord >> 3
				moreFrags := (fragWord & 0x0001) != 0
				if fragOff > 0 || moreFrags {
					p.IsFragment = true
					p.IsFirstFrag = fragOff == 0
					p.FragID = binary.BigEndian.Uint32(l3[off+4 : off+8])
				}
				off += 8
			default:
				break walkExt
			}
		}
		p.Proto = nextHdr
		if fragOff == 0 && off <= totalLen {
			parseL4(l3[off:totalLen], &p)
		}
		return p, true

	default:
		return p, true
	}
}

func parseL4(l4 []byte, p *ParsedPacket) {
	switch p.Proto {
	case ProtoTCP, ProtoUDP:
		if len(l4) >= 4 {
			p.SrcPort = binary.BigEndian.Uint16(l4[0:2])
			p.DstPort = binary.BigEndian.Uint16(l4[2:4])
			p.HasL4Ports = true
		}
	case ProtoICMPv4, ProtoICMPv6:
		if len(l4) >= 1 {
			p.ICMPType = l4[0]
		}
	}
}

// ParseL3Packet extracts proto and 5-tuple addresses from a raw IPv4/IPv6 packet
// (used when matching gVisor egress packets back to their captured Ethernet flow).
func ParseL3Packet(ip []byte) (proto uint8, srcIP, dstIP netip.Addr, srcPort, dstPort uint16, ok bool) {
	if len(ip) < 20 {
		return 0, netip.Addr{}, netip.Addr{}, 0, 0, false
	}
	switch ip[0] >> 4 {
	case 4:
		ihl := int(ip[0]&0x0f) * 4
		if ihl < 20 || ihl > len(ip) {
			return 0, netip.Addr{}, netip.Addr{}, 0, 0, false
		}
		proto = ip[9]
		srcIP = netip.AddrFrom4([4]byte(ip[12:16]))
		dstIP = netip.AddrFrom4([4]byte(ip[16:20]))
		if (proto == ProtoTCP || proto == ProtoUDP) && len(ip) >= ihl+4 {
			srcPort = binary.BigEndian.Uint16(ip[ihl : ihl+2])
			dstPort = binary.BigEndian.Uint16(ip[ihl+2 : ihl+4])
		}
		return proto, srcIP, dstIP, srcPort, dstPort, true
	case 6:
		if len(ip) < 40 {
			return 0, netip.Addr{}, netip.Addr{}, 0, 0, false
		}
		proto = ip[6]
		srcIP = netip.AddrFrom16([16]byte(ip[8:24]))
		dstIP = netip.AddrFrom16([16]byte(ip[24:40]))
		off := 40
	walk:
		for off < len(ip) {
			switch proto {
			case 0, 43, 60:
				if off+2 > len(ip) {
					break walk
				}
				proto = ip[off]
				hl := int(ip[off+1]+1) * 8
				if hl <= 0 || off+hl > len(ip) {
					break walk
				}
				off += hl
			case 51:
				if off+2 > len(ip) {
					break walk
				}
				proto = ip[off]
				hl := int(ip[off+1]+2) * 4
				if hl <= 0 || off+hl > len(ip) {
					break walk
				}
				off += hl
			case 44:
				if off+8 > len(ip) {
					break walk
				}
				proto = ip[off]
				off += 8
			default:
				break walk
			}
		}
		if (proto == ProtoTCP || proto == ProtoUDP) && len(ip) >= off+4 {
			srcPort = binary.BigEndian.Uint16(ip[off : off+2])
			dstPort = binary.BigEndian.Uint16(ip[off+2 : off+4])
		}
		return proto, srcIP, dstIP, srcPort, dstPort, true
	default:
		return 0, netip.Addr{}, netip.Addr{}, 0, 0, false
	}
}

var broadcastIPv4 = netip.MustParseAddr("255.255.255.255")

// ClassifyOutbound decides whether an outbound NDIS frame must pass directly to
// the physical adapter, be captured into gVisor/Xray, or be dropped.
func ClassifyOutbound(
	p ParsedPacket,
	isSelfSocket func(proto uint8, srcIP netip.Addr, srcPort uint16, dstIP netip.Addr, dstPort uint16) bool,
	frags *FragmentTracker,
	now time.Time,
) OutboundAction {
	if p.EtherType != EtherTypeIPv4 && p.EtherType != EtherTypeIPv6 {
		return ActionPass
	}
	if !p.SrcIP.IsValid() || !p.DstIP.IsValid() {
		return ActionPass
	}

	// Trailing IP fragments follow the first fragment's classification.
	if p.IsFragment && !p.IsFirstFrag && frags != nil {
		if act, found := frags.Lookup(p, now); found {
			return act
		}
	}

	var action OutboundAction
	switch {
	case p.SrcIP.IsLoopback() || p.DstIP.IsLoopback():
		// Never capture OS loopback traffic (e.g. 127.0.0.1 / ::1 local daemon API or stub DNS).
		action = ActionPass

	case p.HasL4Ports && isSelfSocket != nil && isSelfSocket(p.Proto, p.SrcIP, p.SrcPort, p.DstIP, p.DstPort):
		// Never capture chori-core's own upstream proxy/scan sockets (prevents loops).
		action = ActionPass

	case p.Proto == ProtoUDP && p.HasL4Ports &&
		((p.SrcPort == 68 && p.DstPort == 67) || (p.SrcPort == 67 && p.DstPort == 68) ||
			(p.SrcPort == 546 && p.DstPort == 547) || (p.SrcPort == 547 && p.DstPort == 546)):
		// DHCPv4 / DHCPv6 lease renewal.
		action = ActionPass

	case p.DstIP.IsMulticast() || p.DstIP.IsUnspecified() || p.DstIP == broadcastIPv4:
		// Multicast/broadcast (mDNS, SSDP, IGMP, IPv6 NDP multicast) stays on LAN.
		action = ActionPass

	case p.Proto == ProtoICMPv6 && p.ICMPType >= 130 && p.ICMPType <= 137:
		// MLD & ICMPv6 Neighbor/Router Discovery must stay on link.
		action = ActionPass

	case p.HasL4Ports && (p.Proto == ProtoTCP || p.Proto == ProtoUDP) && p.DstPort == 53:
		// Capture ALL non-self DNS queries (port 53 TCP/UDP), even when sent to a
		// router/LAN/link-local resolver such as 192.168.1.1 or fe80::1.
		action = ActionCapture

	case p.DstIP.IsLoopback() || p.DstIP.IsLinkLocalUnicast() || p.DstIP.IsPrivate():
		// Non-DNS LAN/private/link-local/loopback traffic goes direct.
		action = ActionPass

	case p.Proto == ProtoTCP || p.Proto == ProtoUDP:
		// All public TCP & UDP traffic goes through gVisor + Xray proxy chain.
		action = ActionCapture

	default:
		// Public non-TCP/UDP protocols (ICMPv4/v6, GRE, ESP, etc.) are captured into
		// gVisor so they never leak the real IP directly on the physical wire.
		action = ActionCapture
	}

	if p.IsFragment && p.IsFirstFrag && frags != nil {
		frags.Record(p, action, now)
	}
	return action
}

// WriteEthernetReply writes a reply Ethernet frame into dst using the local/peer MACs
// observed on the corresponding outbound packet (swapped for MSTCP receive path).
func WriteEthernetReply(dst []byte, localMAC, peerMAC [6]byte, hasVLAN bool, vlanHeader [2]byte, etherType uint16, l3 []byte) (int, bool) {
	hdrLen := 14
	if hasVLAN {
		hdrLen = 18
	}
	total := hdrLen + len(l3)
	if total > len(dst) {
		return 0, false
	}
	// Inbound to MSTCP: destination is the local NIC MAC, source is the peer/gateway MAC.
	copy(dst[0:6], localMAC[:])
	copy(dst[6:12], peerMAC[:])
	if hasVLAN {
		binary.BigEndian.PutUint16(dst[12:14], EtherTypeVLAN)
		dst[14] = vlanHeader[0]
		dst[15] = vlanHeader[1]
		binary.BigEndian.PutUint16(dst[16:18], etherType)
	} else {
		binary.BigEndian.PutUint16(dst[12:14], etherType)
	}
	copy(dst[hdrLen:], l3)
	return total, true
}
