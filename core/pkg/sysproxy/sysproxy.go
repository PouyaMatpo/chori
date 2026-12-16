package sysproxy

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Manager configures and restores OS-level HTTP/SOCKS system proxy settings.
type Manager interface {
	Set(httpPort, socksPort int) error
	Clear() error
	// SystemProxyForURL returns the OS-configured proxy for targetURL, ignoring
	// any temporary proxy override managed by Chori itself.
	SystemProxyForURL(targetURL *url.URL) *url.URL
}

// Reconciler is optionally implemented by OS managers that persist ownership
// state across crashes so stale proxies can be cleaned or re-applied at startup.
type Reconciler interface {
	ReconcileStartup(expectSystemProxy bool, proxyPort int) error
}

func envProxyForURL(targetURL *url.URL) *url.URL {
	if targetURL == nil {
		return nil
	}
	req := &http.Request{URL: targetURL}
	u, err := http.ProxyFromEnvironment(req)
	if err != nil {
		return nil
	}
	return u
}

func parseProxyEndpoint(raw string, defaultScheme string) *url.URL {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if !strings.Contains(s, "://") {
		if defaultScheme == "" {
			defaultScheme = "http"
		}
		s = defaultScheme + "://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// parseWindowsProxyServer resolves Windows Internet Settings ProxyServer strings,
// supporting both single host:port values and "http=...;https=...;socks=..." maps.
func parseWindowsProxyServer(proxyServer, targetScheme string) *url.URL {
	s := strings.TrimSpace(proxyServer)
	if s == "" {
		return nil
	}
	if !strings.Contains(s, "=") {
		return parseProxyEndpoint(s, "http")
	}

	byProto := make(map[string]string)
	for _, entry := range strings.Split(s, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		byProto[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}

	scheme := strings.ToLower(strings.TrimSpace(targetScheme))
	var order []string
	if scheme == "https" {
		order = []string{"https", "http", "socks"}
	} else {
		order = []string{"http", "https", "socks"}
	}
	for _, k := range order {
		val := byProto[k]
		if val == "" {
			continue
		}
		defScheme := "http"
		if k == "socks" {
			defScheme = "socks5"
		}
		if u := parseProxyEndpoint(val, defScheme); u != nil {
			return u
		}
	}
	return nil
}

// proxyServerHasPort reports whether a Windows ProxyServer value (single endpoint
// or "http=...;https=...;socks=..." map) configures a proxy on the given port.
func proxyServerHasPort(proxyServer string, port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	s := strings.TrimSpace(proxyServer)
	if s == "" {
		return false
	}
	wantPort := strconv.Itoa(port)
	if !strings.Contains(s, "=") {
		u := parseProxyEndpoint(s, "http")
		return u != nil && u.Port() == wantPort
	}
	for _, entry := range strings.Split(s, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		defScheme := "http"
		if strings.EqualFold(strings.TrimSpace(k), "socks") {
			defScheme = "socks5"
		}
		if u := parseProxyEndpoint(v, defScheme); u != nil && u.Port() == wantPort {
			return true
		}
	}
	return false
}

func shouldBypassProxy(host, override string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || strings.TrimSpace(override) == "" {
		return false
	}
	isLocal := !strings.Contains(h, ".") || h == "localhost"
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		isLocal = true
	}

	for _, rawRule := range strings.Split(override, ";") {
		rule := strings.ToLower(strings.TrimSpace(rawRule))
		if rule == "" {
			continue
		}
		if rule == "<local>" {
			if isLocal {
				return true
			}
			continue
		}
		if matchWildcardHost(rule, h) {
			return true
		}
	}
	return false
}

func matchWildcardHost(pattern, host string) bool {
	if pattern == "*" || pattern == host {
		return true
	}
	if !strings.Contains(pattern, "*") {
		return false
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(host, parts[0]) {
		return false
	}
	rest := host[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		if parts[i] == "" {
			continue
		}
		idx := strings.Index(rest, parts[i])
		if idx < 0 {
			return false
		}
		rest = rest[idx+len(parts[i]):]
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}

// parsePACProxyResult parses WinHTTP's "PROXY host:port; SOCKS host:port; DIRECT" string.
func parsePACProxyResult(raw string) *url.URL {
	for _, entry := range strings.Split(raw, ";") {
		fields := strings.Fields(strings.TrimSpace(entry))
		if len(fields) == 0 {
			continue
		}
		kind := strings.ToUpper(fields[0])
		if kind == "DIRECT" {
			return nil
		}
		if len(fields) < 2 {
			continue
		}
		switch kind {
		case "PROXY", "HTTP", "HTTPS":
			if u := parseProxyEndpoint(fields[1], "http"); u != nil {
				return u
			}
		case "SOCKS", "SOCKS4", "SOCKS5":
			if u := parseProxyEndpoint(fields[1], "socks5"); u != nil {
				return u
			}
		}
	}
	return nil
}
