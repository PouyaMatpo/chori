//go:build windows

package ndisvpn

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestBundledDriverMatchesHash(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "driver", driverFile))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != driverSHA256 {
		t.Fatalf("hash = %s", got)
	}
}

// Installs a kernel driver, so it only runs where CI asks for it.
func TestDriverInstallsOnCleanWindows(t *testing.T) {
	if os.Getenv("CHORI_DRIVER_TEST") == "" {
		t.Skip("CHORI_DRIVER_TEST is not set")
	}
	dir, err := filepath.Abs(filepath.Join("..", "..", "driver"))
	if err != nil {
		t.Fatal(err)
	}
	driverDir = func() string { return dir }
	if driverServiceExists() {
		t.Fatal("driver is already installed")
	}
	if err := CheckAvailable(); err != nil {
		t.Fatal(err)
	}
}
