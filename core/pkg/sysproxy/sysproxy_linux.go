//go:build linux && !android

package sysproxy

import (
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

type linuxManager struct {
	mu       sync.Mutex
	saved    bool
	setPort  int
	prevMode string
}

func New() Manager {
	return &linuxManager{}
}

func (m *linuxManager) Set(httpPort, socksPort int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := exec.LookPath("gsettings"); err == nil {
		if !m.saved {
			if out, err := exec.Command("gsettings", "get", "org.gnome.system.proxy", "mode").Output(); err == nil {
				m.prevMode = strings.Trim(strings.TrimSpace(string(out)), "'")
			}
			m.saved = true
		}
		cmds := [][]string{
			{"gsettings", "set", "org.gnome.system.proxy", "mode", "manual"},
			{"gsettings", "set", "org.gnome.system.proxy.http", "host", "127.0.0.1"},
			{"gsettings", "set", "org.gnome.system.proxy.http", "port", strconv.Itoa(httpPort)},
			{"gsettings", "set", "org.gnome.system.proxy.https", "host", "127.0.0.1"},
			{"gsettings", "set", "org.gnome.system.proxy.https", "port", strconv.Itoa(httpPort)},
			{"gsettings", "set", "org.gnome.system.proxy.socks", "host", "127.0.0.1"},
			{"gsettings", "set", "org.gnome.system.proxy.socks", "port", strconv.Itoa(socksPort)},
		}
		for _, args := range cmds {
			if err := exec.Command(args[0], args[1:]...).Run(); err != nil {
				return fmt.Errorf("gsettings %v: %w", args, err)
			}
		}
	}

	if kwrite, err := findKDEWriter(); err == nil {
		m.saved = true
		_ = exec.Command(kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "1").Run()
		_ = exec.Command(kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "httpProxy", fmt.Sprintf("http://127.0.0.1:%d", httpPort)).Run()
		_ = exec.Command(kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "httpsProxy", fmt.Sprintf("http://127.0.0.1:%d", httpPort)).Run()
		_ = exec.Command(kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "socksProxy", fmt.Sprintf("socks://127.0.0.1:%d", socksPort)).Run()
	}

	if m.saved {
		m.setPort = httpPort
	}
	return nil
}

func (m *linuxManager) Clear() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.saved {
		return nil
	}

	if _, err := exec.LookPath("gsettings"); err == nil {
		ownsGnome := true
		if out, err := exec.Command("gsettings", "get", "org.gnome.system.proxy", "mode").Output(); err == nil {
			curMode := strings.Trim(strings.TrimSpace(string(out)), "'")
			if curMode != "manual" {
				ownsGnome = false
			}
		}
		if ownsGnome && m.setPort > 0 {
			if hostOut, err := exec.Command("gsettings", "get", "org.gnome.system.proxy.http", "host").Output(); err == nil {
				curHost := strings.Trim(strings.TrimSpace(string(hostOut)), "'")
				if curHost != "127.0.0.1" {
					ownsGnome = false
				}
			}
			if portOut, err := exec.Command("gsettings", "get", "org.gnome.system.proxy.http", "port").Output(); err == nil {
				curPort := strings.TrimSpace(string(portOut))
				if curPort != strconv.Itoa(m.setPort) {
					ownsGnome = false
				}
			}
		}
		if ownsGnome {
			target := "none"
			if m.prevMode != "" {
				target = m.prevMode
			}
			_ = exec.Command("gsettings", "set", "org.gnome.system.proxy", "mode", target).Run()
		}
	}

	if kwrite, err := findKDEWriter(); err == nil {
		_ = exec.Command(kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "0").Run()
	}
	m.saved = false
	m.setPort = 0
	return nil
}

func (m *linuxManager) ReconcileStartup(expectSystemProxy bool, proxyPort int) error {
	if expectSystemProxy {
		if proxyPort < 1 || proxyPort > 65535 {
			proxyPort = 2020
		}
		return m.Set(proxyPort, proxyPort)
	}

	if err := m.Clear(); err != nil {
		return err
	}

	if proxyPort < 1 || proxyPort > 65535 {
		return nil
	}

	portStr := strconv.Itoa(proxyPort)
	if _, err := exec.LookPath("gsettings"); err == nil {
		if out, err := exec.Command("gsettings", "get", "org.gnome.system.proxy", "mode").Output(); err == nil {
			if strings.Trim(strings.TrimSpace(string(out)), "'") == "manual" {
				matchesPort := false
				for _, schema := range []string{
					"org.gnome.system.proxy.http",
					"org.gnome.system.proxy.https",
					"org.gnome.system.proxy.socks",
				} {
					if portOut, err := exec.Command("gsettings", "get", schema, "port").Output(); err == nil {
						if strings.TrimSpace(string(portOut)) == portStr {
							matchesPort = true
							break
						}
					}
				}
				if matchesPort {
					_ = exec.Command("gsettings", "set", "org.gnome.system.proxy", "mode", "none").Run()
				}
			}
		}
	}

	if kwrite, err := findKDEWriter(); err == nil {
		if kread, err := findKDEReader(); err == nil {
			if typeOut, err := exec.Command(kread, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType").Output(); err == nil &&
				strings.TrimSpace(string(typeOut)) == "1" {
				matchesPort := false
				for _, key := range []string{"httpProxy", "httpsProxy", "socksProxy"} {
					if valOut, err := exec.Command(kread, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", key).Output(); err == nil {
						if proxyServerHasPort(strings.TrimSpace(string(valOut)), proxyPort) {
							matchesPort = true
							break
						}
					}
				}
				if matchesPort {
					_ = exec.Command(kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "0").Run()
				}
			}
		}
	}
	return nil
}

func (m *linuxManager) SystemProxyForURL(targetURL *url.URL) *url.URL {
	return envProxyForURL(targetURL)
}

func findKDEWriter() (string, error) {
	if p, err := exec.LookPath("kwriteconfig6"); err == nil {
		return p, nil
	}
	return exec.LookPath("kwriteconfig5")
}

func findKDEReader() (string, error) {
	if p, err := exec.LookPath("kreadconfig6"); err == nil {
		return p, nil
	}
	return exec.LookPath("kreadconfig5")
}
