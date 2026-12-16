//go:build windows

package ndisvpn

import (
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	afInet                = 2
	afInet6               = 23
	tcpTableOwnerPIDAll   = 5
	udpTableOwnerPID      = 1
	errInsufficientBuffer = 122
)

var (
	iphlpapi                = syscall.NewLazyDLL("iphlpapi.dll")
	procGetExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
	procGetExtendedUdpTable = iphlpapi.NewProc("GetExtendedUdpTable")
)

type mibTCPRowOwnerPID struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	OwningPID  uint32
}

type mibTCP6RowOwnerPID struct {
	LocalAddr     [16]byte
	LocalScopeID  uint32
	LocalPort     uint32
	RemoteAddr    [16]byte
	RemoteScopeID uint32
	RemotePort    uint32
	State         uint32
	OwningPID     uint32
}

type mibUDPRowOwnerPID struct {
	LocalAddr uint32
	LocalPort uint32
	OwningPID uint32
}

type mibUDP6RowOwnerPID struct {
	LocalAddr    [16]byte
	LocalScopeID uint32
	LocalPort    uint32
	OwningPID    uint32
}

type pidCacheEntry struct {
	isSelf    bool
	expiresAt time.Time
}

// selfPIDTracker caches whether an outbound 5-tuple belongs to the current
// process (chori-core.exe) so our own upstream/scanner traffic never loops.
type selfPIDTracker struct {
	selfPID uint32
	mu      sync.RWMutex
	cache   map[FlowKey]pidCacheEntry
}

func newSelfPIDTracker() *selfPIDTracker {
	return &selfPIDTracker{
		selfPID: uint32(os.Getpid()),
		cache:   make(map[FlowKey]pidCacheEntry, 1024),
	}
}

func (t *selfPIDTracker) IsSelf(proto uint8, srcIP netip.Addr, srcPort uint16, dstIP netip.Addr, dstPort uint16) bool {
	if srcPort == 0 || (proto != ProtoTCP && proto != ProtoUDP) {
		return false
	}
	key := FlowKey{
		Proto:   proto,
		SrcIP:   srcIP,
		SrcPort: srcPort,
		DstIP:   dstIP,
		DstPort: dstPort,
	}
	now := time.Now()
	t.mu.RLock()
	entry, ok := t.cache[key]
	t.mu.RUnlock()
	if ok && now.Before(entry.expiresAt) {
		return entry.isSelf
	}

	isSelf := t.lookupOwnerIsSelf(proto, srcIP, srcPort)
	ttl := 3 * time.Second
	if isSelf {
		ttl = 30 * time.Second
	}

	t.mu.Lock()
	if len(t.cache) > 8192 {
		for k, v := range t.cache {
			if now.After(v.expiresAt) {
				delete(t.cache, k)
			}
		}
		if len(t.cache) > 8192 {
			clear(t.cache)
		}
	}
	t.cache[key] = pidCacheEntry{
		isSelf:    isSelf,
		expiresAt: now.Add(ttl),
	}
	t.mu.Unlock()
	return isSelf
}

func (t *selfPIDTracker) lookupOwnerIsSelf(proto uint8, srcIP netip.Addr, srcPort uint16) bool {
	isV4 := srcIP.Is4()
	if proto == ProtoTCP {
		if isV4 {
			return t.scanTCP4(srcIP, srcPort)
		}
		return t.scanTCP6(srcIP, srcPort)
	}
	if isV4 {
		return t.scanUDP4(srcIP, srcPort)
	}
	return t.scanUDP6(srcIP, srcPort)
}

func (t *selfPIDTracker) scanTCP4(srcIP netip.Addr, srcPort uint16) bool {
	buf, err := queryIPHelperTable(procGetExtendedTcpTable, afInet, tcpTableOwnerPIDAll)
	if err != nil || len(buf) < 4 {
		return false
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(mibTCPRowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return false
	}
	rows := unsafe.Slice((*mibTCPRowOwnerPID)(unsafe.Pointer(&buf[4])), count)
	src4 := srcIP.As4()
	for _, r := range rows {
		if r.OwningPID != t.selfPID {
			continue
		}
		if ntohsU32(r.LocalPort) != srcPort {
			continue
		}
		rowIP := [4]byte{byte(r.LocalAddr), byte(r.LocalAddr >> 8), byte(r.LocalAddr >> 16), byte(r.LocalAddr >> 24)}
		if rowIP == src4 || r.LocalAddr == 0 {
			return true
		}
	}
	return false
}

func (t *selfPIDTracker) scanTCP6(srcIP netip.Addr, srcPort uint16) bool {
	buf, err := queryIPHelperTable(procGetExtendedTcpTable, afInet6, tcpTableOwnerPIDAll)
	if err != nil || len(buf) < 4 {
		return false
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(mibTCP6RowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return false
	}
	rows := unsafe.Slice((*mibTCP6RowOwnerPID)(unsafe.Pointer(&buf[4])), count)
	src16 := srcIP.As16()
	for _, r := range rows {
		if r.OwningPID != t.selfPID {
			continue
		}
		if ntohsU32(r.LocalPort) != srcPort {
			continue
		}
		if r.LocalAddr == src16 || r.LocalAddr == [16]byte{} {
			return true
		}
	}
	return false
}

func (t *selfPIDTracker) scanUDP4(srcIP netip.Addr, srcPort uint16) bool {
	buf, err := queryIPHelperTable(procGetExtendedUdpTable, afInet, udpTableOwnerPID)
	if err != nil || len(buf) < 4 {
		return false
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(mibUDPRowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return false
	}
	rows := unsafe.Slice((*mibUDPRowOwnerPID)(unsafe.Pointer(&buf[4])), count)
	src4 := srcIP.As4()
	for _, r := range rows {
		if r.OwningPID != t.selfPID {
			continue
		}
		if ntohsU32(r.LocalPort) != srcPort {
			continue
		}
		rowIP := [4]byte{byte(r.LocalAddr), byte(r.LocalAddr >> 8), byte(r.LocalAddr >> 16), byte(r.LocalAddr >> 24)}
		if rowIP == src4 || r.LocalAddr == 0 {
			return true
		}
	}
	return false
}

func (t *selfPIDTracker) scanUDP6(srcIP netip.Addr, srcPort uint16) bool {
	buf, err := queryIPHelperTable(procGetExtendedUdpTable, afInet6, udpTableOwnerPID)
	if err != nil || len(buf) < 4 {
		return false
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(mibUDP6RowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return false
	}
	rows := unsafe.Slice((*mibUDP6RowOwnerPID)(unsafe.Pointer(&buf[4])), count)
	src16 := srcIP.As16()
	for _, r := range rows {
		if r.OwningPID != t.selfPID {
			continue
		}
		if ntohsU32(r.LocalPort) != srcPort {
			continue
		}
		if r.LocalAddr == src16 || r.LocalAddr == [16]byte{} {
			return true
		}
	}
	return false
}

func ntohsU32(raw uint32) uint16 {
	return uint16(((raw & 0xff) << 8) | ((raw >> 8) & 0xff))
}

func queryIPHelperTable(proc *syscall.LazyProc, af, tableClass uint32) ([]byte, error) {
	var size uint32
	r1, _, _ := proc.Call(
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(af),
		uintptr(tableClass),
		0,
	)
	if r1 != errInsufficientBuffer && r1 != 0 {
		return nil, syscall.Errno(r1)
	}
	if size < 4 {
		return nil, nil
	}
	buf := make([]byte, size+1024)
	bufSize := uint32(len(buf))
	r1, _, _ = proc.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bufSize)),
		0,
		uintptr(af),
		uintptr(tableClass),
		0,
	)
	if r1 == errInsufficientBuffer {
		buf = make([]byte, bufSize+1024)
		bufSize = uint32(len(buf))
		r1, _, _ = proc.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&bufSize)),
			0,
			uintptr(af),
			uintptr(tableClass),
			0,
		)
	}
	if r1 != 0 {
		return nil, syscall.Errno(r1)
	}
	if int(bufSize) > len(buf) {
		bufSize = uint32(len(buf))
	}
	return buf[:bufSize], nil
}
