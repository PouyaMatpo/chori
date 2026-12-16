//go:build android

package tun

import (
	"fmt"
	"os"
	"strconv"
)

type androidTunManager struct{}

func New() Manager {
	return &androidTunManager{}
}

func (m *androidTunManager) IsElevated() bool {
	return true
}

func (m *androidTunManager) PrepareBeforeStart(tunName string, tunFD int) (int32, string, error) {
	if tunFD <= 0 {
		return 0, "", fmt.Errorf("invalid Android VpnService tunFd: %d", tunFD)
	}
	if err := os.Setenv("xray.tun.fd", strconv.Itoa(tunFD)); err != nil {
		return 0, "", err
	}
	return 0, "", nil
}

func (m *androidTunManager) ConfigureAfterStart(tunName string, hopIP string, dnsServer string) error {
	return nil
}

func (m *androidTunManager) UpdateHopRoute(hopIP string) error {
	return nil
}

func (m *androidTunManager) Teardown() error {
	_ = os.Unsetenv("xray.tun.fd")
	return nil
}

func (m *androidTunManager) VerifyTunnelHealth() error {
	return nil
}

func (m *androidTunManager) PhysicalInterfaceIndex() uint32 {
	return 0
}

func (m *androidTunManager) DirectSocketMark() int32 {
	return 0
}
