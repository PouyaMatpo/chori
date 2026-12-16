//go:build windows

package tun

import (
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/choriconnect/chori-core/pkg/ndisvpn"
	"github.com/xtls/xray-core/core"
	"golang.org/x/sys/windows"
)

var (
	iphlpapi              = syscall.NewLazyDLL("iphlpapi.dll")
	procGetBestRoute      = iphlpapi.NewProc("GetBestRoute")
	procGetIpForwardTable = iphlpapi.NewProc("GetIpForwardTable")
)

type mibIPForwardRow struct {
	ForwardDest      uint32
	ForwardMask      uint32
	ForwardPolicy    uint32
	ForwardNextHop   uint32
	ForwardIfIndex   uint32
	ForwardType      uint32
	ForwardProto     uint32
	ForwardAge       uint32
	ForwardNextHopAS uint32
	ForwardMetric1   uint32
	ForwardMetric2   uint32
	ForwardMetric3   uint32
	ForwardMetric4   uint32
	ForwardMetric5   uint32
}

type windowsTunManager struct {
	mu           sync.Mutex
	elevatedOnce sync.Once
	elevated     bool
	origIfIndex  uint32
	origGateway  string
	origIface    string
	ndisSess     *ndisvpn.Session
	active       bool
}

func New() Manager {
	return &windowsTunManager{}
}

func (m *windowsTunManager) IsElevated() bool {
	m.elevatedOnce.Do(func() {
		var token windows.Token
		if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err == nil {
			m.elevated = token.IsElevated()
			_ = token.Close()
		}
	})
	return m.elevated
}

func (m *windowsTunManager) PrepareBeforeStart(tunName string, tunFD int) (int32, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.IsElevated() {
		return 0, "", fmt.Errorf("administrator privileges are required for System VPN (NDIS) mode on Windows")
	}

	if err := ndisvpn.CheckAvailable(); err != nil {
		return 0, "", err
	}

	// Clean up any legacy Wintun half-default routes if an older build left them behind.
	if !m.active {
		_ = runHidden("route", "delete", "0.0.0.0", "mask", "128.0.0.0", "172.19.0.2")
		_ = runHidden("route", "delete", "128.0.0.0", "mask", "128.0.0.0", "172.19.0.2")
	}

	ifIdx, gw, ifaceName, err := findDefaultRouteWindows()
	// Adapters drop briefly right after the driver is installed.
	for i := 0; err != nil && i < 20; i++ {
		time.Sleep(500 * time.Millisecond)
		ifIdx, gw, ifaceName, err = findDefaultRouteWindows()
	}
	if err != nil {
		return 0, "", fmt.Errorf("detect default route: %w", err)
	}
	m.origIfIndex = ifIdx
	m.origGateway = gw
	m.origIface = ifaceName
	return 0, "", nil
}

func (m *windowsTunManager) AttachCore(instAny any) error {
	inst, ok := instAny.(*core.Instance)
	if !ok || inst == nil {
		return fmt.Errorf("invalid xray core instance for NDIS VPN")
	}

	m.mu.Lock()
	if m.ndisSess != nil {
		_ = m.ndisSess.Close()
		m.ndisSess = nil
		m.active = false
	}
	m.mu.Unlock()

	sess, err := ndisvpn.Start(inst)
	if err != nil {
		return err
	}

	m.mu.Lock()
	m.ndisSess = sess
	m.active = true
	m.mu.Unlock()
	return nil
}

// SwapCore atomically switches the live NDIS capture session to a new Xray instance
// without detaching adapters, preventing packet leaks and resetting stale sockets.
func (m *windowsTunManager) SwapCore(instAny any) error {
	inst, ok := instAny.(*core.Instance)
	if !ok || inst == nil {
		return fmt.Errorf("invalid xray core instance for NDIS VPN")
	}

	m.mu.Lock()
	sess := m.ndisSess
	active := m.active
	m.mu.Unlock()

	if !active || sess == nil {
		return m.AttachCore(inst)
	}
	if err := sess.SwapCore(inst); err != nil {
		return m.AttachCore(inst)
	}
	return nil
}

func (m *windowsTunManager) ResetActiveConnections() {
	m.mu.Lock()
	sess := m.ndisSess
	active := m.active
	m.mu.Unlock()
	if active && sess != nil {
		sess.ResetActiveConnections()
	}
}

func (m *windowsTunManager) ConfigureAfterStart(tunName string, hopIP string, dnsServer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.active || m.ndisSess == nil {
		return fmt.Errorf("NDIS packet capture session not attached")
	}
	return m.ndisSess.Health()
}

func (m *windowsTunManager) UpdateHopRoute(hopIP string) error {
	return nil
}

func (m *windowsTunManager) Teardown() error {
	m.mu.Lock()
	sess := m.ndisSess
	m.ndisSess = nil
	m.active = false
	m.mu.Unlock()

	if sess != nil {
		return sess.Close()
	}
	return nil
}

func (m *windowsTunManager) VerifyTunnelHealth() error {
	m.mu.Lock()
	active := m.active
	sess := m.ndisSess
	m.mu.Unlock()

	if !active || sess == nil {
		return nil
	}
	return sess.Health()
}

func (m *windowsTunManager) PhysicalInterfaceIndex() uint32 {
	m.mu.Lock()
	origIdx := m.origIfIndex
	m.mu.Unlock()
	if liveIdx := findPhysicalDefaultIfIndexWindows(0); liveIdx > 0 {
		return liveIdx
	}
	return origIdx
}

func (m *windowsTunManager) DirectSocketMark() int32 {
	return 0
}

func findDefaultRouteWindows() (uint32, string, string, error) {
	// Target 1.1.1.1 (0x01010101 in network byte order)
	var row mibIPForwardRow
	destIP := uint32(0x01010101)
	r1, _, _ := procGetBestRoute.Call(uintptr(destIP), 0, uintptr(unsafe.Pointer(&row)))
	if r1 != 0 {
		return 0, "", "", fmt.Errorf("GetBestRoute returned %d", r1)
	}

	b := (*[4]byte)(unsafe.Pointer(&row.ForwardNextHop))
	gw := net.IPv4(b[0], b[1], b[2], b[3]).String()
	ifaceName := ""
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if uint32(iface.Index) == row.ForwardIfIndex {
				ifaceName = iface.Name
				break
			}
		}
	}
	return row.ForwardIfIndex, gw, ifaceName, nil
}

func findPhysicalDefaultIfIndexWindows(excludeIfIdx uint32) uint32 {
	const errInsufficientBuffer = 122
	var size uint32
	r1, _, _ := procGetIpForwardTable.Call(0, uintptr(unsafe.Pointer(&size)), 0)
	if r1 != errInsufficientBuffer || size < 4 {
		return 0
	}
	buf := make([]byte, size)
	r1, _, _ = procGetIpForwardTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0)
	if r1 != 0 {
		return 0
	}
	numEntries := *(*uint32)(unsafe.Pointer(&buf[0]))
	rowSize := uint32(unsafe.Sizeof(mibIPForwardRow{}))
	if uint64(4)+uint64(numEntries)*uint64(rowSize) > uint64(len(buf)) {
		return 0
	}
	var bestIdx uint32
	var bestMetric uint32
	for i := uint32(0); i < numEntries; i++ {
		row := (*mibIPForwardRow)(unsafe.Pointer(&buf[4+i*rowSize]))
		if row.ForwardDest != 0 || row.ForwardMask != 0 {
			continue
		}
		if row.ForwardIfIndex == 0 || row.ForwardIfIndex == excludeIfIdx {
			continue
		}
		iface, err := net.InterfaceByIndex(int(row.ForwardIfIndex))
		if err != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if bestIdx == 0 || row.ForwardMetric1 < bestMetric {
			bestIdx = row.ForwardIfIndex
			bestMetric = row.ForwardMetric1
		}
	}
	return bestIdx
}

func runHidden(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %w (%s)", name, args, err, strings.TrimSpace(string(out)))
	}
	return nil
}
