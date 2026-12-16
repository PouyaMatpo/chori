//go:build linux

package portproc

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
)

type procNetEntry struct {
	inode     string
	protocol  string
	localAddr string
}

func findProcesses(port int) ([]model.PortProcess, error) {
	entries := make(map[string]procNetEntry)
	collectProcNet("/proc/net/tcp", "tcp", false, port, true, entries)
	collectProcNet("/proc/net/tcp6", "tcp", true, port, true, entries)
	collectProcNet("/proc/net/udp", "udp", false, port, false, entries)
	collectProcNet("/proc/net/udp6", "udp", true, port, false, entries)

	if len(entries) == 0 {
		return nil, nil
	}

	procDirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}

	byPID := make(map[int]int)
	var out []model.PortProcess

	for _, d := range procDirs {
		if !d.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(d.Name())
		if err != nil || pid <= 0 {
			continue
		}
		fdDir := filepath.Join("/proc", d.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil || !strings.HasPrefix(target, "socket:[") || !strings.HasSuffix(target, "]") {
				continue
			}
			inode := target[len("socket:[") : len(target)-1]
			entry, ok := entries[inode]
			if !ok {
				continue
			}
			if idx, exists := byPID[pid]; exists {
				if !strings.Contains(out[idx].Protocol, entry.protocol) {
					out[idx].Protocol = out[idx].Protocol + "/" + entry.protocol
				}
				continue
			}
			name := readLinuxProcName(pid)
			exePath, _ := os.Readlink(filepath.Join("/proc", d.Name(), "exe"))
			byPID[pid] = len(out)
			out = append(out, model.PortProcess{
				PID:       pid,
				Name:      name,
				ExePath:   exePath,
				Protocol:  entry.protocol,
				LocalAddr: entry.localAddr,
			})
		}
	}
	return out, nil
}

func collectProcNet(path, protocol string, ipv6 bool, port int, listenOnly bool, entries map[string]procNetEntry) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if first {
			first = false
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 10 {
			continue
		}
		// State 0A == TCP_LISTEN
		if listenOnly && fields[3] != "0A" {
			continue
		}
		addrStr, p, ok := parseProcAddr(fields[1], ipv6)
		if !ok || p != port {
			continue
		}
		inode := fields[9]
		if inode == "" || inode == "0" {
			continue
		}
		if _, exists := entries[inode]; !exists {
			entries[inode] = procNetEntry{
				inode:     inode,
				protocol:  protocol,
				localAddr: addrStr,
			}
		}
	}
}

func parseProcAddr(hexAddr string, ipv6 bool) (string, int, bool) {
	parts := strings.Split(hexAddr, ":")
	if len(parts) != 2 {
		return "", 0, false
	}
	pVal, err := strconv.ParseInt(parts[1], 16, 32)
	if err != nil {
		return "", 0, false
	}
	rawIP, err := hex.DecodeString(parts[0])
	if err != nil {
		return "", 0, false
	}
	if !ipv6 && len(rawIP) == 4 {
		ip := net.IPv4(rawIP[3], rawIP[2], rawIP[1], rawIP[0])
		return fmt.Sprintf("%s:%d", ip.String(), pVal), int(pVal), true
	}
	if ipv6 && len(rawIP) == 16 {
		ip := make(net.IP, 16)
		for word := 0; word < 4; word++ {
			off := word * 4
			ip[off+0] = rawIP[off+3]
			ip[off+1] = rawIP[off+2]
			ip[off+2] = rawIP[off+1]
			ip[off+3] = rawIP[off+0]
		}
		return fmt.Sprintf("[%s]:%d", ip.String(), pVal), int(pVal), true
	}
	return "", 0, false
}

func readLinuxProcName(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			return s
		}
	}
	return fmt.Sprintf("PID %d", pid)
}

func killProcess(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid PID %d", pid)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	procPath := fmt.Sprintf("/proc/%d", pid)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(procPath); os.IsNotExist(err) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

func isAccessDenied(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
}

func listRunningProcesses() ([]model.RunningProcess, error) {
	procDirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	selfPID := os.Getpid()
	type procAcc struct {
		name    string
		exePath string
		count   int
	}
	byKey := make(map[string]*procAcc)
	for _, d := range procDirs {
		if !d.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(d.Name())
		if err != nil || pid <= 1 || pid == selfPID {
			continue
		}
		exePath, _ := os.Readlink(filepath.Join("/proc", d.Name(), "exe"))
		name := ""
		if exePath != "" {
			name = filepath.Base(exePath)
		}
		if name == "" {
			name = readLinuxProcName(pid)
		}
		if name == "" || strings.HasPrefix(name, "PID ") {
			continue
		}
		key := strings.ToLower(name)
		if acc, ok := byKey[key]; ok {
			acc.count++
			if acc.exePath == "" && exePath != "" {
				acc.exePath = exePath
			}
			continue
		}
		byKey[key] = &procAcc{
			name:    name,
			exePath: exePath,
			count:   1,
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
