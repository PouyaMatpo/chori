//go:build linux && !android

package tun

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
)

type linuxTunManager struct {
	mu             sync.Mutex
	tunName        string
	active         bool
	backedUpResolv bool
	prevResolv     []byte
}

func New() Manager {
	return &linuxTunManager{}
}

func (m *linuxTunManager) IsElevated() bool {
	return os.Geteuid() == 0
}

func (m *linuxTunManager) PrepareBeforeStart(tunName string, tunFD int) (int32, string, error) {
	if !m.IsElevated() {
		return 0, "", fmt.Errorf("root / CAP_NET_ADMIN privileges are required for Whole System Tunnel (TUN) mode on Linux")
	}
	m.mu.Lock()
	active := m.active
	m.mu.Unlock()
	if !active {
		_ = exec.Command("ip", "rule", "del", "not", "fwmark", "255", "lookup", "1001", "pref", "100").Run()
		_ = exec.Command("ip", "rule", "del", "lookup", "main", "suppress_prefixlength", "0", "pref", "90").Run()
		_ = exec.Command("ip", "route", "flush", "table", "1001").Run()
	}
	return 255, "", nil
}

func (m *linuxTunManager) ConfigureAfterStart(tunName string, hopIP string, dnsServer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if tunName == "" {
		tunName = "chori0"
	}
	if dnsServer == "" {
		dnsServer = "1.1.1.1"
	}

	cmds := [][]string{
		{"ip", "addr", "replace", "172.19.0.1/30", "dev", tunName},
		{"ip", "link", "set", "dev", tunName, "mtu", "1500", "up"},
		{"ip", "route", "replace", "default", "dev", tunName, "table", "1001"},
		{"ip", "rule", "add", "lookup", "main", "suppress_prefixlength", "0", "pref", "90"},
		{"ip", "rule", "add", "not", "fwmark", "255", "lookup", "1001", "pref", "100"},
	}
	for _, c := range cmds {
		if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
			m.teardownRoutesLocked()
			return fmt.Errorf("%v: %w (%s)", c, err, strings.TrimSpace(string(out)))
		}
	}

	// Route system DNS through TUN
	if _, err := exec.LookPath("resolvectl"); err == nil {
		if err := exec.Command("resolvectl", "dns", tunName, dnsServer, "8.8.8.8").Run(); err == nil {
			_ = exec.Command("resolvectl", "domain", tunName, "~.").Run()
			m.tunName = tunName
			m.active = true
			return nil
		}
	}

	if orig, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		m.prevResolv = orig
		m.backedUpResolv = true
		content := fmt.Sprintf("nameserver %s\nnameserver 8.8.8.8\n", dnsServer)
		_ = os.WriteFile("/etc/resolv.conf", []byte(content), 0644)
	}

	m.tunName = tunName
	m.active = true
	return nil
}

func (m *linuxTunManager) UpdateHopRoute(hopIP string) error {
	return nil
}

func (m *linuxTunManager) teardownRoutesLocked() {
	_ = exec.Command("ip", "rule", "del", "not", "fwmark", "255", "lookup", "1001", "pref", "100").Run()
	_ = exec.Command("ip", "rule", "del", "lookup", "main", "suppress_prefixlength", "0", "pref", "90").Run()
	_ = exec.Command("ip", "route", "flush", "table", "1001").Run()
	if m.tunName != "" {
		if _, err := exec.LookPath("resolvectl"); err == nil {
			_ = exec.Command("resolvectl", "revert", m.tunName).Run()
		}
	}
	if m.backedUpResolv {
		_ = os.WriteFile("/etc/resolv.conf", m.prevResolv, 0644)
		m.backedUpResolv = false
		m.prevResolv = nil
	}
	m.active = false
}

func (m *linuxTunManager) Teardown() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active {
		m.teardownRoutesLocked()
	}
	return nil
}

func (m *linuxTunManager) VerifyTunnelHealth() error {
	m.mu.Lock()
	active := m.active
	tunName := m.tunName
	m.mu.Unlock()

	if !active {
		return nil
	}
	iface, err := net.InterfaceByName(tunName)
	if err != nil {
		return fmt.Errorf("TUN interface %q missing: %w", tunName, err)
	}
	if iface.Flags&net.FlagUp == 0 {
		return fmt.Errorf("TUN interface %q is down", tunName)
	}
	return nil
}

func (m *linuxTunManager) PhysicalInterfaceIndex() uint32 {
	return 0
}

func (m *linuxTunManager) DirectSocketMark() int32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active {
		return 255
	}
	return 0
}
