//go:build windows

package ndisvpn

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	driverFile   = "Windows.Packet.Filter.3.6.2.1.x64.msi"
	driverSHA256 = "9c388c0b7f189f7fa98720bae2caecf7d64f30910838b80b438ecf8956b8502c"
)

var driverDir = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), "driver")
}

// installDriver runs the vendor's installer unmodified, as its license requires.
func installDriver() error {
	path := filepath.Join(driverDir(), driverFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("VPN driver installer is missing, reinstall chori: %w", err)
	}
	want, _ := hex.DecodeString(driverSHA256)
	if sum := sha256.Sum256(data); !bytes.Equal(sum[:], want) {
		return fmt.Errorf("VPN driver installer is damaged, reinstall chori")
	}

	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(sys, "msiexec.exe"), "/i", path, "/qn", "/norestart")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch windows.Errno(exit.ExitCode()) {
		case windows.ERROR_SUCCESS_REBOOT_REQUIRED, windows.ERROR_SUCCESS_REBOOT_INITIATED:
			return nil
		}
		return fmt.Errorf("VPN driver setup failed (code %d)", exit.ExitCode())
	}
	return err
}
