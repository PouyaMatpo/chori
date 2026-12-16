//go:build android

package sysproxy

import "net/url"

type androidManager struct{}

func New() Manager {
	return &androidManager{}
}

func (m *androidManager) Set(httpPort, socksPort int) error {
	return nil
}

func (m *androidManager) Clear() error {
	return nil
}

func (m *androidManager) SystemProxyForURL(targetURL *url.URL) *url.URL {
	return envProxyForURL(targetURL)
}
