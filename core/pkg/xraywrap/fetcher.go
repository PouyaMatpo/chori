package xraywrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// FetchHints supplies runtime proxy and physical-socket context from Engine to Scanner.
type FetchHints struct {
	SelfProxyURL      string
	SystemProxyForURL func(*url.URL) *url.URL
	DirectBindIfIndex uint32
	DirectSockMark    int32
}

type fetchAttempt struct {
	name              string
	proxyFunc         func(*http.Request) (*url.URL, error)
	usePhysicalDirect bool
	dialTimeout       time.Duration
	tlsTimeout        time.Duration
	totalTimeout      time.Duration
}

type httpStatusError struct {
	Code int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("HTTP %d", e.Code)
}

var errEmptyFetchBody = errors.New("empty response")

var urlTokenRegexp = regexp.MustCompile(`https?://[^\s"'<>)]+`)

func fetchConfigsText(ctx context.Context, srcURL string, bootstrapProxy string, hints FetchHints) (string, error) {
	targetURL, err := url.Parse(strings.TrimSpace(srcURL))
	if err != nil || targetURL.Scheme == "" || targetURL.Host == "" {
		return "", errors.New("Can't fetch config list: invalid source URL")
	}

	attempts := buildFetchAttempts(targetURL, bootstrapProxy, hints)
	if len(attempts) == 0 {
		return "", errors.New("Can't fetch config list")
	}

	var primaryAttempts, fallbackAttempts []fetchAttempt
	for _, att := range attempts {
		if att.name == "self_proxy" {
			fallbackAttempts = append(fallbackAttempts, att)
		} else {
			primaryAttempts = append(primaryAttempts, att)
		}
	}

	deadline := time.Now().Add(40 * time.Second)
	var lastErr error

	for pass := 0; pass < 2 && len(primaryAttempts) > 0; pass++ {
		if ctx.Err() != nil {
			return "", errors.New(formatFetchError(ctx.Err()))
		}
		if pass > 0 {
			if time.Now().After(deadline) {
				break
			}
			select {
			case <-ctx.Done():
				return "", errors.New(formatFetchError(ctx.Err()))
			case <-time.After(350 * time.Millisecond):
			}
		}

		for _, att := range primaryAttempts {
			if ctx.Err() != nil {
				return "", errors.New(formatFetchError(ctx.Err()))
			}
			if pass > 0 && time.Now().After(deadline) {
				break
			}

			body, attemptErr := executeFetchAttempt(ctx, srcURL, att, hints)
			if attemptErr == nil {
				return body, nil
			}
			lastErr = attemptErr
		}
	}

	for _, att := range fallbackAttempts {
		if ctx.Err() != nil {
			return "", errors.New(formatFetchError(ctx.Err()))
		}
		body, attemptErr := executeFetchAttempt(ctx, srcURL, att, hints)
		if attemptErr == nil {
			return body, nil
		}
		lastErr = attemptErr
	}

	if lastErr == nil {
		return "", errors.New("Can't fetch config list")
	}
	return "", errors.New(formatFetchError(lastErr))
}

func buildFetchAttempts(targetURL *url.URL, bootstrapProxy string, hints FetchHints) []fetchAttempt {
	attempts := make([]fetchAttempt, 0, 4)
	seen := make(map[string]bool)

	selfProxy := normalizeProxyURL(hints.SelfProxyURL)
	selfKey := proxyIdentity(selfProxy)

	if bp := normalizeProxyURL(bootstrapProxy); bp != nil {
		key := proxyIdentity(bp)
		seen[key] = true
		bpCopy := *bp
		attempts = append(attempts, fetchAttempt{
			name:         "bootstrap_proxy",
			proxyFunc:    http.ProxyURL(&bpCopy),
			dialTimeout:  5 * time.Second,
			tlsTimeout:   8 * time.Second,
			totalTimeout: 16 * time.Second,
		})
	}

	if sysProxy := resolveSystemProxy(targetURL, hints); sysProxy != nil {
		key := proxyIdentity(sysProxy)
		if key != selfKey && !seen[key] {
			seen[key] = true
			attempts = append(attempts, fetchAttempt{
				name: "system_proxy",
				proxyFunc: func(r *http.Request) (*url.URL, error) {
					if r == nil || r.URL == nil {
						return nil, nil
					}
					u := resolveSystemProxy(r.URL, hints)
					if u != nil && proxyIdentity(u) == selfKey {
						return nil, nil
					}
					return u, nil
				},
				dialTimeout:  5 * time.Second,
				tlsTimeout:   8 * time.Second,
				totalTimeout: 16 * time.Second,
			})
		}
	}

	attempts = append(attempts, fetchAttempt{
		name:              "direct",
		proxyFunc:         nil,
		usePhysicalDirect: true,
		dialTimeout:       7 * time.Second,
		tlsTimeout:        9 * time.Second,
		totalTimeout:      18 * time.Second,
	})

	if selfProxy != nil && !seen[selfKey] {
		selfCopy := *selfProxy
		attempts = append(attempts, fetchAttempt{
			name:         "self_proxy",
			proxyFunc:    http.ProxyURL(&selfCopy),
			dialTimeout:  3 * time.Second,
			tlsTimeout:   6 * time.Second,
			totalTimeout: 10 * time.Second,
		})
	}

	return attempts
}

func resolveSystemProxy(targetURL *url.URL, hints FetchHints) *url.URL {
	if targetURL == nil {
		return nil
	}
	if hints.SystemProxyForURL != nil {
		if u := hints.SystemProxyForURL(targetURL); u != nil {
			return u
		}
	}
	u, err := http.ProxyFromEnvironment(&http.Request{URL: targetURL})
	if err != nil {
		return nil
	}
	return u
}

func normalizeProxyURL(raw string) *url.URL {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

func proxyIdentity(u *url.URL) string {
	if u == nil {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func executeFetchAttempt(ctx context.Context, srcURL string, att fetchAttempt, hints FetchHints) (string, error) {
	attCtx, cancel := context.WithTimeout(ctx, att.totalTimeout)
	defer cancel()

	var dialFn func(context.Context, string, string) (net.Conn, error)
	if att.usePhysicalDirect {
		dialFn = func(dCtx context.Context, network, addr string) (net.Conn, error) {
			return dialDirectSystemSocket(dCtx, network, addr, hints.DirectBindIfIndex, hints.DirectSockMark, att.dialTimeout)
		}
	} else {
		d := &net.Dialer{
			Timeout:   att.dialTimeout,
			KeepAlive: 15 * time.Second,
		}
		dialFn = d.DialContext
	}

	transport := &http.Transport{
		Proxy:                 att.proxyFunc,
		DialContext:           dialFn,
		TLSHandshakeTimeout:   att.tlsTimeout,
		ResponseHeaderTimeout: att.tlsTimeout,
		DisableKeepAlives:     true,
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   att.totalTimeout,
	}

	req, err := http.NewRequestWithContext(attCtx, http.MethodGet, srcURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ChoriConnect/1.0")
	req.Header.Set("Accept", "text/plain,*/*")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &httpStatusError{Code: resp.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 24*1024*1024))
	if err != nil {
		return "", err
	}
	body := string(b)
	if strings.TrimSpace(body) == "" {
		return "", errEmptyFetchBody
	}
	return body, nil
}

func dialDirectSystemSocket(ctx context.Context, network, addr string, bindIfIndex uint32, sockMark int32, dialTimeout time.Duration) (net.Conn, error) {
	control := makeDirectSocketControl(bindIfIndex, sockMark)
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 15 * time.Second,
		Control:   control,
	}

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return dialer.DialContext(ctx, network, addr)
	}
	if net.ParseIP(host) != nil {
		return dialer.DialContext(ctx, network, addr)
	}

	ips, dnsErr := resolveIPsResilient(ctx, host, bindIfIndex, sockMark)
	if len(ips) == 0 {
		if bindIfIndex == 0 && sockMark == 0 {
			return dialer.DialContext(ctx, network, addr)
		}
		return nil, dnsErr
	}

	ordered := orderIPsPreferV4(ips)
	return dialDirectWithIPs(ctx, dialer, network, port, ordered, dialTimeout)
}

func dialDirectWithIPs(ctx context.Context, dialer *net.Dialer, network, port string, ordered []net.IP, dialTimeout time.Duration) (net.Conn, error) {
	perIPTimeout := dialTimeout
	if len(ordered) > 1 && perIPTimeout > 4*time.Second {
		perIPTimeout = 4 * time.Second
	}

	var firstErr error
	for _, ip := range ordered {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		target := net.JoinHostPort(ip.String(), port)
		ipNetwork := network
		if network == "tcp" {
			if ip.To4() != nil {
				ipNetwork = "tcp4"
			} else {
				ipNetwork = "tcp6"
			}
		}
		ipCtx, cancel := context.WithTimeout(ctx, perIPTimeout)
		conn, dErr := dialer.DialContext(ipCtx, ipNetwork, target)
		cancel()
		if dErr == nil {
			return conn, nil
		}
		if firstErr == nil {
			firstErr = dErr
		}
	}
	return nil, firstErr
}

// ResolveIPv4Resilient resolves a hostname to an IPv4 address string, bypassing TUN via
// bindIfIndex/sockMark when active so switching to a domain bridge cannot stall on a dead hop.
func ResolveIPv4Resilient(ctx context.Context, host string, bindIfIndex uint32, sockMark int32) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	ips, err := resolveIPsResilient(ctx, host, bindIfIndex, sockMark)
	if err != nil || len(ips) == 0 {
		return ""
	}
	ordered := orderIPsPreferV4(ips)
	if len(ordered) == 0 || ordered[0] == nil {
		return ""
	}
	return ordered[0].String()
}

func resolveIPsResilient(ctx context.Context, host string, bindIfIndex uint32, sockMark int32) ([]net.IP, error) {
	osLookup := func() ([]net.IP, error) {
		rCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		addrs, err := net.DefaultResolver.LookupIPAddr(rCtx, host)
		if err != nil {
			return nil, err
		}
		out := make([]net.IP, 0, len(addrs))
		for _, a := range addrs {
			if a.IP != nil {
				out = append(out, a.IP)
			}
		}
		return out, nil
	}

	// Both servers are asked at once: either one may be blocked.
	publicLookup := func() ([]net.IP, error) {
		control := makeDirectSocketControl(bindIfIndex, sockMark)
		servers := []string{"1.1.1.1:53", "8.8.8.8:53"}
		rCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		results := make(chan []net.IP, len(servers))
		for _, dnsAddr := range servers {
			go func() {
				r := &net.Resolver{
					PreferGo: true,
					Dial: func(dCtx context.Context, network, _ string) (net.Conn, error) {
						d := &net.Dialer{Timeout: 2 * time.Second, Control: control}
						return d.DialContext(dCtx, network, dnsAddr)
					},
				}
				addrs, _ := r.LookupIPAddr(rCtx, host)
				out := make([]net.IP, 0, len(addrs))
				for _, a := range addrs {
					if a.IP != nil {
						out = append(out, a.IP)
					}
				}
				results <- out
			}()
		}
		for range servers {
			if ips := <-results; len(ips) > 0 {
				return ips, nil
			}
		}
		return nil, fmt.Errorf("DNS lookup failed")
	}

	// If TUN is active, query public DNS directly on the physical interface first so a dead TUN DNS won't stall.
	if bindIfIndex > 0 || sockMark > 0 {
		if ips, err := publicLookup(); err == nil && len(ips) > 0 {
			return ips, nil
		}
		return osLookup()
	}

	ips, err := osLookup()
	if err == nil && len(ips) > 0 {
		return ips, nil
	}
	if fallbackIPs, fbErr := publicLookup(); fbErr == nil && len(fallbackIPs) > 0 {
		return fallbackIPs, nil
	}
	return nil, err
}

func orderIPsPreferV4(ips []net.IP) []net.IP {
	v4 := make([]net.IP, 0, len(ips))
	v6 := make([]net.IP, 0, len(ips))
	for _, ip := range ips {
		if ip == nil {
			continue
		}
		if ip4 := ip.To4(); ip4 != nil {
			v4 = append(v4, ip4)
		} else {
			v6 = append(v6, ip)
		}
	}
	if len(v4) > 4 {
		v4 = v4[:4]
	}
	if len(v6) > 2 {
		v6 = v6[:2]
	}
	out := append(v4, v6...)
	if len(out) == 0 {
		return ips
	}
	return out
}

// formatFetchError converts any fetch/HTTP/URL error into a concise user-facing message
// without exposing full URLs or sensitive query parameters.
func formatFetchError(err error) string {
	if err == nil {
		return "Can't fetch config list"
	}
	if errors.Is(err, context.Canceled) {
		return "Scan canceled"
	}

	for {
		var ue *url.Error
		if errors.As(err, &ue) && ue.Err != nil {
			err = ue.Err
			continue
		}
		break
	}

	var statusErr *httpStatusError
	if errors.As(err, &statusErr) {
		return fmt.Sprintf("Can't fetch config list (HTTP %d)", statusErr.Code)
	}
	if errors.Is(err, errEmptyFetchBody) {
		return "Can't fetch config list (empty response)"
	}

	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "tls handshake timeout") {
		return "Can't fetch config list (TLS handshake timed out)"
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) ||
		(errors.As(err, &netErr) && netErr.Timeout()) ||
		strings.Contains(lower, "timeout") || strings.Contains(lower, "timed out") {
		return "Can't fetch config list (connection timed out)"
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) || strings.Contains(lower, "no such host") {
		return "Can't fetch config list (DNS lookup failed)"
	}
	if strings.Contains(lower, "connection refused") || strings.Contains(lower, "actively refused") {
		return "Can't fetch config list (connection refused)"
	}
	if strings.Contains(lower, "network is unreachable") || strings.Contains(lower, "no route to host") || strings.Contains(lower, "host is unreachable") {
		return "Can't fetch config list (no internet connection)"
	}
	if errors.Is(err, io.EOF) || strings.Contains(lower, "eof") ||
		strings.Contains(lower, "connection reset") || strings.Contains(lower, "forcibly closed") ||
		strings.Contains(lower, "broken pipe") {
		return "Can't fetch config list (connection interrupted)"
	}

	cleaned := strings.TrimSpace(urlTokenRegexp.ReplaceAllString(err.Error(), ""))
	cleaned = strings.Trim(cleaned, ": ")
	if cleaned == "" {
		return "Can't fetch config list"
	}
	return "Can't fetch config list: " + cleaned
}
