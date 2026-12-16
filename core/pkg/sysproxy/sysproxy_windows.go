//go:build windows

package sysproxy

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

const (
	internetSettingsKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	choriSysProxyKey    = `Software\ChoriConnect`
	choriSysProxyVal    = `SysProxyOwner`
	defaultBypass       = "localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*;<local>"

	internetOptionSettingsChanged = 39
	internetOptionRefresh         = 37

	winHttpAccessTypeNoProxy  = 1
	winHttpAutoProxyConfigURL = 0x00000002
)

var (
	wininet                = syscall.NewLazyDLL("wininet.dll")
	procInternetSetOptionW = wininet.NewProc("InternetSetOptionW")

	winhttp                    = syscall.NewLazyDLL("winhttp.dll")
	procWinHttpOpen            = winhttp.NewProc("WinHttpOpen")
	procWinHttpGetProxyForUrl  = winhttp.NewProc("WinHttpGetProxyForUrl")
	procWinHttpCloseHandle     = winhttp.NewProc("WinHttpCloseHandle")
	kernel32                   = syscall.NewLazyDLL("kernel32.dll")
	procGlobalFree             = kernel32.NewProc("GlobalFree")
)

type winHttpAutoProxyOptions struct {
	dwFlags                uint32
	dwAutoDetectFlags      uint32
	lpszAutoConfigUrl      *uint16
	lpvReserved            uintptr
	dwReserved             uint32
	fAutoLogonIfChallenged int32
}

type winHttpProxyInfo struct {
	dwAccessType    uint32
	lpszProxy       *uint16
	lpszProxyBypass *uint16
}

type winProxyState struct {
	ProxyEnable   uint32
	ProxyServer   string
	HasServer     bool
	ProxyOverride string
	HasBypass     bool
	AutoConfigURL string
}

type winProxyMarker struct {
	SetServer  string `json:"setServer"`
	PrevEnable uint32 `json:"prevEnable"`
	PrevServer string `json:"prevServer"`
	HasServer  bool   `json:"hasServer"`
	PrevBypass string `json:"prevBypass"`
	HasBypass  bool   `json:"hasBypass"`
}

type winProxyStore interface {
	Read() (winProxyState, error)
	Write(enable uint32, server *string, bypass *string) error
	Notify()
}

type winProxyMarkerStore interface {
	LoadMarker() (winProxyMarker, bool)
	SaveMarker(m winProxyMarker)
	ClearMarker()
}

type registryProxyStore struct{}

func (registryProxyStore) Read() (winProxyState, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsKey, registry.QUERY_VALUE)
	if err != nil {
		return winProxyState{}, err
	}
	defer k.Close()

	var st winProxyState
	if v, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		st.ProxyEnable = uint32(v)
	}
	if v, _, err := k.GetStringValue("ProxyServer"); err == nil {
		st.ProxyServer = v
		st.HasServer = true
	}
	if v, _, err := k.GetStringValue("ProxyOverride"); err == nil {
		st.ProxyOverride = v
		st.HasBypass = true
	}
	if v, _, err := k.GetStringValue("AutoConfigURL"); err == nil {
		st.AutoConfigURL = strings.TrimSpace(v)
	}
	return st, nil
}

func (registryProxyStore) Write(enable uint32, server *string, bypass *string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, internetSettingsKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open registry key: %w", err)
	}
	defer k.Close()

	if err := k.SetDWordValue("ProxyEnable", enable); err != nil {
		return err
	}
	if server != nil {
		if err := k.SetStringValue("ProxyServer", *server); err != nil {
			return err
		}
	} else {
		_ = k.DeleteValue("ProxyServer")
	}
	if bypass != nil {
		if err := k.SetStringValue("ProxyOverride", *bypass); err != nil {
			return err
		}
	} else {
		_ = k.DeleteValue("ProxyOverride")
	}
	return nil
}

func (registryProxyStore) Notify() {
	notifyWinINet()
}

func (registryProxyStore) LoadMarker() (winProxyMarker, bool) {
	k, err := registry.OpenKey(registry.CURRENT_USER, choriSysProxyKey, registry.QUERY_VALUE)
	if err != nil {
		return winProxyMarker{}, false
	}
	defer k.Close()
	raw, _, err := k.GetStringValue(choriSysProxyVal)
	if err != nil || strings.TrimSpace(raw) == "" {
		return winProxyMarker{}, false
	}
	var m winProxyMarker
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m.SetServer == "" {
		return winProxyMarker{}, false
	}
	return m, true
}

func (registryProxyStore) SaveMarker(m winProxyMarker) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, choriSysProxyKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if b, err := json.Marshal(m); err == nil {
		_ = k.SetStringValue(choriSysProxyVal, string(b))
	}
}

func (registryProxyStore) ClearMarker() {
	k, err := registry.OpenKey(registry.CURRENT_USER, choriSysProxyKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	_ = k.DeleteValue(choriSysProxyVal)
}

type windowsManager struct {
	mu         sync.Mutex
	store      winProxyStore
	saved      bool
	setServer  string
	prevEnable uint32
	prevServer string
	hasServer  bool
	prevBypass string
	hasBypass  bool
}

func New() Manager {
	return &windowsManager{store: registryProxyStore{}}
}

func newWindowsManagerWithStore(store winProxyStore) *windowsManager {
	return &windowsManager{store: store}
}

func ownsWinProxy(cur winProxyState, setServer string) bool {
	if setServer == "" || cur.ProxyEnable != 1 {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(cur.ProxyServer), strings.TrimSpace(setServer))
}

func winProxyMatchesPort(cur winProxyState, port int) bool {
	if cur.ProxyEnable == 0 {
		return false
	}
	return proxyServerHasPort(cur.ProxyServer, port)
}

func portFromProxyServer(proxyServer string) int {
	u := parseWindowsProxyServer(proxyServer, "http")
	if u == nil {
		return 0
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil || p < 1 || p > 65535 {
		return 0
	}
	return p
}

func (m *windowsManager) saveMarkerLocked() {
	if ms, ok := m.store.(winProxyMarkerStore); ok {
		ms.SaveMarker(winProxyMarker{
			SetServer:  m.setServer,
			PrevEnable: m.prevEnable,
			PrevServer: m.prevServer,
			HasServer:  m.hasServer,
			PrevBypass: m.prevBypass,
			HasBypass:  m.hasBypass,
		})
	}
}

func (m *windowsManager) clearMarkerLocked() {
	if ms, ok := m.store.(winProxyMarkerStore); ok {
		ms.ClearMarker()
	}
}

func (m *windowsManager) loadMarkerIfNeededLocked() {
	if m.saved {
		return
	}
	if ms, ok := m.store.(winProxyMarkerStore); ok {
		if marker, found := ms.LoadMarker(); found {
			m.saved = true
			m.setServer = marker.SetServer
			m.prevEnable = marker.PrevEnable
			m.prevServer = marker.PrevServer
			m.hasServer = marker.HasServer
			m.prevBypass = marker.PrevBypass
			m.hasBypass = marker.HasBypass
		}
	}
}

func (m *windowsManager) Set(httpPort, socksPort int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, err := m.store.Read()
	if err != nil && !m.saved {
		// Key may not exist yet; default previous state to disabled.
		cur = winProxyState{}
	}

	// Capture pre-Chori state if we haven't saved yet, or if an external manager
	// (such as v2rayN) took over the system proxy since our last Set().
	if !m.saved || (err == nil && !ownsWinProxy(cur, m.setServer)) {
		if err == nil && (winProxyMatchesPort(cur, httpPort) || winProxyMatchesPort(cur, socksPort)) {
			// A leftover system proxy on Chori's own port should not be restored on Clear().
			m.prevEnable = 0
			m.prevServer = ""
			m.hasServer = false
			m.prevBypass = ""
			m.hasBypass = false
		} else {
			m.prevEnable = cur.ProxyEnable
			m.prevServer = cur.ProxyServer
			m.hasServer = cur.HasServer
			m.prevBypass = cur.ProxyOverride
			m.hasBypass = cur.HasBypass
		}
		m.saved = true
	}

	proxyAddr := fmt.Sprintf("127.0.0.1:%d", httpPort)
	if err == nil && ownsWinProxy(cur, proxyAddr) && cur.HasBypass && cur.ProxyOverride == defaultBypass {
		m.setServer = proxyAddr
		m.saveMarkerLocked()
		return nil
	}

	bypass := defaultBypass
	if err := m.store.Write(1, &proxyAddr, &bypass); err != nil {
		return err
	}
	m.setServer = proxyAddr
	m.saveMarkerLocked()
	m.store.Notify()
	return nil
}

func (m *windowsManager) Clear() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.loadMarkerIfNeededLocked()
	if !m.saved {
		return nil
	}

	cur, err := m.store.Read()
	if err == nil && !ownsWinProxy(cur, m.setServer) {
		// Another process or user already cleared or replaced the system proxy.
		// Never clobber external proxy settings (e.g. v2rayN).
		m.saved = false
		m.setServer = ""
		m.clearMarkerLocked()
		return nil
	}

	prevEnable := m.prevEnable
	var srvPtr *string
	var bypassPtr *string
	if prevPort := portFromProxyServer(m.setServer); prevEnable != 0 &&
		prevPort > 0 &&
		winProxyMatchesPort(winProxyState{ProxyEnable: prevEnable, ProxyServer: m.prevServer, HasServer: m.hasServer}, prevPort) {
		prevEnable = 0
	} else {
		if m.hasServer {
			s := m.prevServer
			srvPtr = &s
		}
		if m.hasBypass {
			b := m.prevBypass
			bypassPtr = &b
		}
	}
	if err := m.store.Write(prevEnable, srvPtr, bypassPtr); err != nil {
		return err
	}
	m.saved = false
	m.setServer = ""
	m.clearMarkerLocked()
	m.store.Notify()
	return nil
}

func (m *windowsManager) ReconcileStartup(expectSystemProxy bool, proxyPort int) error {
	m.mu.Lock()
	m.loadMarkerIfNeededLocked()
	m.mu.Unlock()

	if expectSystemProxy {
		if proxyPort < 1 || proxyPort > 65535 {
			proxyPort = 2020
		}
		return m.Set(proxyPort, proxyPort)
	}

	if err := m.Clear(); err != nil {
		return err
	}

	// Even without a saved ownership marker (e.g. crashed/legacy state or
	// mode switched while disconnected), recognize any OS system proxy on
	// Chori's current proxy port as ours and remove it.
	if proxyPort >= 1 && proxyPort <= 65535 {
		m.mu.Lock()
		defer m.mu.Unlock()
		if cur, err := m.store.Read(); err == nil && winProxyMatchesPort(cur, proxyPort) {
			if err := m.store.Write(0, nil, nil); err != nil {
				return err
			}
			m.saved = false
			m.setServer = ""
			m.clearMarkerLocked()
			m.store.Notify()
		}
	}
	return nil
}

func (m *windowsManager) SystemProxyForURL(targetURL *url.URL) *url.URL {
	if targetURL == nil {
		return nil
	}

	cur, readErr := m.store.Read()

	m.mu.Lock()
	useSaved := m.saved && (readErr != nil || ownsWinProxy(cur, m.setServer))
	prevEnable := m.prevEnable
	prevServer := m.prevServer
	prevBypass := m.prevBypass
	m.mu.Unlock()

	var (
		proxyEnabled  bool
		proxyServer   string
		proxyOverride string
		autoConfigURL string
	)

	if useSaved {
		proxyEnabled = prevEnable != 0
		proxyServer = prevServer
		proxyOverride = prevBypass
	} else if readErr == nil {
		proxyEnabled = cur.ProxyEnable != 0
		proxyServer = cur.ProxyServer
		proxyOverride = cur.ProxyOverride
		autoConfigURL = cur.AutoConfigURL
	}

	if proxyEnabled && strings.TrimSpace(proxyServer) != "" {
		if !shouldBypassProxy(targetURL.Hostname(), proxyOverride) {
			if u := parseWindowsProxyServer(proxyServer, targetURL.Scheme); u != nil {
				return u
			}
		}
		return envProxyForURL(targetURL)
	}

	if !useSaved && autoConfigURL != "" {
		if u := winHttpProxyForPAC(targetURL.String(), autoConfigURL); u != nil {
			return u
		}
	}

	return envProxyForURL(targetURL)
}

func winHttpProxyForPAC(targetURL, pacURL string) *url.URL {
	uaPtr, err := syscall.UTF16PtrFromString("ChoriConnect/1.0")
	if err != nil {
		return nil
	}
	session, _, _ := procWinHttpOpen.Call(
		uintptr(unsafe.Pointer(uaPtr)),
		winHttpAccessTypeNoProxy,
		0,
		0,
		0,
	)
	if session == 0 {
		return nil
	}
	defer procWinHttpCloseHandle.Call(session)

	targetPtr, err := syscall.UTF16PtrFromString(targetURL)
	if err != nil {
		return nil
	}
	pacPtr, err := syscall.UTF16PtrFromString(pacURL)
	if err != nil {
		return nil
	}

	opts := winHttpAutoProxyOptions{
		dwFlags:           winHttpAutoProxyConfigURL,
		lpszAutoConfigUrl: pacPtr,
	}
	var info winHttpProxyInfo
	r1, _, _ := procWinHttpGetProxyForUrl.Call(
		session,
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(unsafe.Pointer(&opts)),
		uintptr(unsafe.Pointer(&info)),
	)
	if info.lpszProxy != nil {
		defer procGlobalFree.Call(uintptr(unsafe.Pointer(info.lpszProxy)))
	}
	if info.lpszProxyBypass != nil {
		defer procGlobalFree.Call(uintptr(unsafe.Pointer(info.lpszProxyBypass)))
	}
	if r1 == 0 || info.lpszProxy == nil {
		return nil
	}
	proxyList := syscall.UTF16ToString((*[4096]uint16)(unsafe.Pointer(info.lpszProxy))[:])
	return parsePACProxyResult(proxyList)
}

func notifyWinINet() {
	_, _, _ = procInternetSetOptionW.Call(0, internetOptionSettingsChanged, 0, 0)
	_, _, _ = procInternetSetOptionW.Call(0, internetOptionRefresh, 0, 0)
}
