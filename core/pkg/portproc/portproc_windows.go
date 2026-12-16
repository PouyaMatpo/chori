//go:build windows

package portproc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"github.com/choriconnect/chori-core/pkg/model"
	"golang.org/x/sys/windows"
)

const (
	afInet                   = 2
	afInet6                  = 23
	tcpTableOwnerPIDListener = 3
	udpTableOwnerPID         = 1
	errorInsufficientBuffer  = 122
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

type socketMatch struct {
	pid       int
	protocol  string
	localAddr string
}

func findProcesses(port int) ([]model.PortProcess, error) {
	var matches []socketMatch

	if tcp4, err := queryTCP4Listeners(port); err == nil {
		matches = append(matches, tcp4...)
	}
	if tcp6, err := queryTCP6Listeners(port); err == nil {
		matches = append(matches, tcp6...)
	}
	if udp4, err := queryUDP4(port); err == nil {
		matches = append(matches, udp4...)
	}
	if udp6, err := queryUDP6(port); err == nil {
		matches = append(matches, udp6...)
	}

	if len(matches) == 0 {
		return nil, nil
	}

	snapNames := snapshotProcessNames()
	byPID := make(map[int]int)
	var out []model.PortProcess

	for _, m := range matches {
		if m.pid <= 0 {
			continue
		}
		if idx, exists := byPID[m.pid]; exists {
			if !strings.Contains(out[idx].Protocol, m.protocol) {
				out[idx].Protocol = out[idx].Protocol + "/" + m.protocol
			}
			continue
		}
		name, exePath := lookupProcessInfo(uint32(m.pid), snapNames)
		byPID[m.pid] = len(out)
		out = append(out, model.PortProcess{
			PID:       m.pid,
			Name:      name,
			ExePath:   exePath,
			Protocol:  m.protocol,
			LocalAddr: m.localAddr,
		})
	}
	return out, nil
}

func killProcess(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid PID %d", pid)
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	if err := windows.TerminateProcess(h, 1); err != nil {
		return err
	}
	_, _ = windows.WaitForSingleObject(h, 2500)
	return nil
}

func isAccessDenied(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

func ntohsPort(raw uint32) int {
	return int(((raw & 0xff) << 8) | ((raw >> 8) & 0xff))
}

func formatIPv4(addr uint32, port int) string {
	ip := net.IPv4(byte(addr), byte(addr>>8), byte(addr>>16), byte(addr>>24))
	return fmt.Sprintf("%s:%d", ip.String(), port)
}

func formatIPv6(addr [16]byte, port int) string {
	ip := net.IP(addr[:])
	return fmt.Sprintf("[%s]:%d", ip.String(), port)
}

func queryExtendedTable(proc *syscall.LazyProc, af, tableClass uint32) ([]byte, error) {
	var size uint32
	r1, _, _ := proc.Call(
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(af),
		uintptr(tableClass),
		0,
	)
	if r1 != errorInsufficientBuffer && r1 != 0 {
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
	if r1 == errorInsufficientBuffer {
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

func queryTCP4Listeners(port int) ([]socketMatch, error) {
	buf, err := queryExtendedTable(procGetExtendedTcpTable, afInet, tcpTableOwnerPIDListener)
	if err != nil || len(buf) < 4 {
		return nil, err
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(mibTCPRowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return nil, nil
	}
	rows := unsafe.Slice((*mibTCPRowOwnerPID)(unsafe.Pointer(&buf[4])), count)
	var out []socketMatch
	for _, r := range rows {
		if ntohsPort(r.LocalPort) == port {
			out = append(out, socketMatch{
				pid:       int(r.OwningPID),
				protocol:  "tcp",
				localAddr: formatIPv4(r.LocalAddr, port),
			})
		}
	}
	return out, nil
}

func queryTCP6Listeners(port int) ([]socketMatch, error) {
	buf, err := queryExtendedTable(procGetExtendedTcpTable, afInet6, tcpTableOwnerPIDListener)
	if err != nil || len(buf) < 4 {
		return nil, err
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(mibTCP6RowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return nil, nil
	}
	rows := unsafe.Slice((*mibTCP6RowOwnerPID)(unsafe.Pointer(&buf[4])), count)
	var out []socketMatch
	for _, r := range rows {
		if ntohsPort(r.LocalPort) == port {
			out = append(out, socketMatch{
				pid:       int(r.OwningPID),
				protocol:  "tcp",
				localAddr: formatIPv6(r.LocalAddr, port),
			})
		}
	}
	return out, nil
}

func queryUDP4(port int) ([]socketMatch, error) {
	buf, err := queryExtendedTable(procGetExtendedUdpTable, afInet, udpTableOwnerPID)
	if err != nil || len(buf) < 4 {
		return nil, err
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(mibUDPRowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return nil, nil
	}
	rows := unsafe.Slice((*mibUDPRowOwnerPID)(unsafe.Pointer(&buf[4])), count)
	var out []socketMatch
	for _, r := range rows {
		if ntohsPort(r.LocalPort) == port {
			out = append(out, socketMatch{
				pid:       int(r.OwningPID),
				protocol:  "udp",
				localAddr: formatIPv4(r.LocalAddr, port),
			})
		}
	}
	return out, nil
}

func queryUDP6(port int) ([]socketMatch, error) {
	buf, err := queryExtendedTable(procGetExtendedUdpTable, afInet6, udpTableOwnerPID)
	if err != nil || len(buf) < 4 {
		return nil, err
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(mibUDP6RowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return nil, nil
	}
	rows := unsafe.Slice((*mibUDP6RowOwnerPID)(unsafe.Pointer(&buf[4])), count)
	var out []socketMatch
	for _, r := range rows {
		if ntohsPort(r.LocalPort) == port {
			out = append(out, socketMatch{
				pid:       int(r.OwningPID),
				protocol:  "udp",
				localAddr: formatIPv6(r.LocalAddr, port),
			})
		}
	}
	return out, nil
}

func snapshotProcessNames() map[uint32]string {
	names := make(map[uint32]string)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return names
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return names
	}
	for {
		names[entry.ProcessID] = windows.UTF16ToString(entry.ExeFile[:])
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return names
}

func lookupProcessInfo(pid uint32, snapNames map[uint32]string) (name string, exePath string) {
	if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
		defer windows.CloseHandle(h)
		buf := make([]uint16, 1024)
		size := uint32(len(buf))
		if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err == nil && size > 0 {
			exePath = windows.UTF16ToString(buf[:size])
			if base := filepath.Base(exePath); base != "" && base != "." {
				name = base
			}
		}
	}
	if name == "" {
		name = snapNames[pid]
	}
	if name == "" && pid == 4 {
		name = "System"
	}
	if name == "" {
		name = fmt.Sprintf("PID %d", pid)
	}
	return name, exePath
}

func listRunningProcesses() ([]model.RunningProcess, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, err
	}

	selfPID := uint32(os.Getpid())
	type procAcc struct {
		name    string
		exePath string
		count   int
	}
	byKey := make(map[string]*procAcc)
	for {
		pid := entry.ProcessID
		rawName := strings.TrimSpace(windows.UTF16ToString(entry.ExeFile[:]))
		if pid > 4 && pid != selfPID && rawName != "" {
			key := strings.ToLower(rawName)
			acc, exists := byKey[key]
			if !exists {
				name, exePath := lookupProcessInfo(pid, map[uint32]string{pid: rawName})
				if name == "" {
					name = rawName
				}
				byKey[key] = &procAcc{
					name:    name,
					exePath: filepath.ToSlash(exePath),
					count:   1,
				}
			} else {
				acc.count++
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}

	out := make([]model.RunningProcess, 0, len(byKey))
	for _, acc := range byKey {
		out = append(out, model.RunningProcess{
			Name:    acc.name,
			ExePath: acc.exePath,
			Count:   acc.count,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}
