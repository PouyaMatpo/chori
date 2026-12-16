package geodata

import (
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/xtls/xray-core/app/router"
	"google.golang.org/protobuf/proto"
)

//go:embed embedded/geoip-lite.dat.gz embedded/geosite-lite.dat.gz
var embeddedSeedFS embed.FS

const (
	DefaultProviderID      = "chocolate4u"
	DefaultAutoUpdateHours = 24
	metadataFileName       = "metadata.json"
)

type providerSpec struct {
	Option       model.GeoSourceOption
	GeoIPURLs    []string
	GeoSiteURLs  []string
	LiteVariant  bool
}

var builtInProviders = []providerSpec{
	{
		Option: model.GeoSourceOption{
			ID:          "chocolate4u",
			Name:        "Chocolate4U — Iran Rules (Full)",
			Description: "All-in-one Iran bypass, adblock & security lists (recommended)",
			URLTemplate: "https://github.com/Chocolate4U/Iran-v2ray-rules/releases/latest/download/{0}.dat",
		},
		GeoIPURLs: []string{
			"https://github.com/Chocolate4U/Iran-v2ray-rules/releases/latest/download/geoip.dat",
			"https://cdn.jsdelivr.net/gh/chocolate4u/Iran-v2ray-rules@release/geoip.dat",
		},
		GeoSiteURLs: []string{
			"https://github.com/Chocolate4U/Iran-v2ray-rules/releases/latest/download/geosite.dat",
			"https://cdn.jsdelivr.net/gh/chocolate4u/Iran-v2ray-rules@release/geosite.dat",
		},
	},
	{
		Option: model.GeoSourceOption{
			ID:          "chocolate4u_lite",
			Name:        "Chocolate4U — Iran Rules (Lite)",
			Description: "Compact Iran-only GeoIP & GeoSite (~2 MB total)",
			URLTemplate: "https://github.com/Chocolate4U/Iran-v2ray-rules/releases/latest/download/{0}-lite.dat",
		},
		GeoIPURLs: []string{
			"https://github.com/Chocolate4U/Iran-v2ray-rules/releases/latest/download/geoip-lite.dat",
			"https://cdn.jsdelivr.net/gh/chocolate4u/Iran-v2ray-rules@release/geoip-lite.dat",
		},
		GeoSiteURLs: []string{
			"https://github.com/Chocolate4U/Iran-v2ray-rules/releases/latest/download/geosite-lite.dat",
			"https://cdn.jsdelivr.net/gh/chocolate4u/Iran-v2ray-rules@release/geosite-lite.dat",
		},
		LiteVariant: true,
	},
	{
		Option: model.GeoSourceOption{
			ID:          "fdeghy",
			Name:        "FDeghy — Iran Rules (v2rayN)",
			Description: "v2rayN's built-in Iran rules source with CDN mirror",
			URLTemplate: "https://github.com/FDeghy/Iran-v2ray-rules/releases/latest/download/{0}.dat",
		},
		GeoIPURLs: []string{
			"https://github.com/FDeghy/Iran-v2ray-rules/releases/latest/download/geoip.dat",
			"https://cdn.jsdelivr.net/gh/FDeghy/Iran-v2ray-rules@release/geoip.dat",
		},
		GeoSiteURLs: []string{
			"https://github.com/FDeghy/Iran-v2ray-rules/releases/latest/download/geosite.dat",
			"https://cdn.jsdelivr.net/gh/FDeghy/Iran-v2ray-rules@release/geosite.dat",
		},
	},
	{
		Option: model.GeoSourceOption{
			ID:          "loyalsoldier",
			Name:        "Loyalsoldier — v2ray-rules-dat",
			Description: "v2rayN default global GeoIP & GeoSite ruleset",
			URLTemplate: "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/{0}.dat",
		},
		GeoIPURLs: []string{
			"https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat",
		},
		GeoSiteURLs: []string{
			"https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geosite.dat",
		},
	},
	{
		Option: model.GeoSourceOption{
			ID:          "runetfreedom",
			Name:        "Runetfreedom — Russia Rules",
			Description: "v2rayN Russia regional ruleset",
			URLTemplate: "https://github.com/runetfreedom/russia-v2ray-rules-dat/releases/latest/download/{0}.dat",
		},
		GeoIPURLs: []string{
			"https://github.com/runetfreedom/russia-v2ray-rules-dat/releases/latest/download/geoip.dat",
		},
		GeoSiteURLs: []string{
			"https://github.com/runetfreedom/russia-v2ray-rules-dat/releases/latest/download/geosite.dat",
		},
	},
	{
		Option: model.GeoSourceOption{
			ID:          "custom",
			Name:        "Custom URL",
			Description: "Use a custom {0}.dat URL template (e.g. https://host/{0}.dat)",
			URLTemplate: "",
		},
	},
}

// DownloadHints supplies optional proxy / direct-interface hints to reach GitHub/CDNs.
type DownloadHints struct {
	SelfProxyURL      string
	SystemProxyForURL func(*url.URL) *url.URL
}

type persistedMeta struct {
	ProviderID      string   `json:"providerId"`
	CustomURL       string   `json:"customUrl,omitempty"`
	AutoUpdateHours int      `json:"autoUpdateHours"`
	IsSeededLite    bool     `json:"isSeededLite"`
	LastUpdatedAt   int64    `json:"lastUpdatedAt"`
	LastError       string   `json:"lastError,omitempty"`
	GeoIPCodes      []string `json:"geoipCodes,omitempty"`
	GeoSiteCodes    []string `json:"geositeCodes,omitempty"`
}

// Manager owns the local geoip.dat / geosite.dat files, seeding, validation, and periodic updates.
type Manager struct {
	mu      sync.Mutex
	dataDir string
	meta    persistedMeta

	updating   bool
	updateStop chan struct{}
	onChange   func(model.GeoDataStatus)
}

// DefaultDataDir returns the writable per-user directory for geoip.dat and geosite.dat.
func DefaultDataDir() string {
	if env := strings.TrimSpace(os.Getenv("CHORI_DATA_DIR")); env != "" {
		return filepath.Join(env, "geodata")
	}
	switch runtime.GOOS {
	case "windows":
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			return filepath.Join(appData, "ChoriConnect", "geodata")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, "AppData", "Roaming", "ChoriConnect", "geodata")
		}
	case "linux":
		if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
			return filepath.Join(xdg, "chori-connect", "geodata")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".config", "chori-connect", "geodata")
		}
	}
	return filepath.Join(os.TempDir(), "chori-connect", "geodata")
}

// NewManager creates a Manager rooted at dataDir (or DefaultDataDir() if empty),
// seeds initial Chocolate4U lite databases if missing, and points Xray's asset location at dataDir.
func NewManager(dataDir string, onChange func(model.GeoDataStatus)) *Manager {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = DefaultDataDir()
	}
	m := &Manager{
		dataDir:  dataDir,
		onChange: onChange,
		meta: persistedMeta{
			ProviderID:      DefaultProviderID,
			AutoUpdateHours: DefaultAutoUpdateHours,
		},
	}
	m.initLocked()
	return m
}

// DataDir returns the directory containing geoip.dat and geosite.dat.
func (m *Manager) DataDir() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dataDir
}

// ConfigureXrayAssetEnv sets XRAY_LOCATION_ASSET so xray-core reads from this Manager's directory.
func (m *Manager) ConfigureXrayAssetEnv() {
	m.mu.Lock()
	dir := m.dataDir
	m.mu.Unlock()
	_ = os.Setenv("xray.location.asset", dir)
	_ = os.Setenv("XRAY_LOCATION_ASSET", dir)
}

func (m *Manager) initLocked() {
	m.mu.Lock()
	defer m.mu.Unlock()

	_ = os.MkdirAll(m.dataDir, 0o755)
	_ = os.Setenv("xray.location.asset", m.dataDir)
	_ = os.Setenv("XRAY_LOCATION_ASSET", m.dataDir)

	m.loadMetaLocked()
	if m.meta.ProviderID == "" {
		m.meta.ProviderID = DefaultProviderID
	}
	if m.meta.AutoUpdateHours < 0 {
		m.meta.AutoUpdateHours = DefaultAutoUpdateHours
	}

	geoipPath := filepath.Join(m.dataDir, "geoip.dat")
	geositePath := filepath.Join(m.dataDir, "geosite.dat")

	seeded := false
	if !fileExistsNonEmpty(geoipPath) {
		if err := extractEmbeddedGzip("embedded/geoip-lite.dat.gz", geoipPath); err == nil {
			seeded = true
		}
	}
	if !fileExistsNonEmpty(geositePath) {
		if err := extractEmbeddedGzip("embedded/geosite-lite.dat.gz", geositePath); err == nil {
			seeded = true
		}
	}
	if seeded {
		m.meta.IsSeededLite = true
	}

	if len(m.meta.GeoIPCodes) == 0 && fileExistsNonEmpty(geoipPath) {
		if codes, err := inspectGeoIPCodes(geoipPath); err == nil {
			m.meta.GeoIPCodes = codes
		}
	}
	if len(m.meta.GeoSiteCodes) == 0 && fileExistsNonEmpty(geositePath) {
		if codes, err := inspectGeoSiteCodes(geositePath); err == nil {
			m.meta.GeoSiteCodes = codes
		}
	}
	m.saveMetaLocked()
}

// BuiltInProviders returns the list of supported geodata providers.
func BuiltInProviders() []model.GeoSourceOption {
	out := make([]model.GeoSourceOption, 0, len(builtInProviders))
	for _, p := range builtInProviders {
		out = append(out, p.Option)
	}
	return out
}

// Status returns a snapshot of the current geodata files and update config.
func (m *Manager) Status() model.GeoDataStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.buildStatusLocked()
}

func (m *Manager) buildStatusLocked() model.GeoDataStatus {
	geoipPath := filepath.Join(m.dataDir, "geoip.dat")
	geositePath := filepath.Join(m.dataDir, "geosite.dat")
	var geoipSize, geositeSize int64
	if st, err := os.Stat(geoipPath); err == nil {
		geoipSize = st.Size()
	}
	if st, err := os.Stat(geositePath); err == nil {
		geositeSize = st.Size()
	}

	return model.GeoDataStatus{
		ProviderID:      m.meta.ProviderID,
		CustomURL:       m.meta.CustomURL,
		AutoUpdateHours: m.meta.AutoUpdateHours,
		DataDir:         m.dataDir,
		HasGeoIP:        geoipSize > 0,
		HasGeoSite:      geositeSize > 0,
		GeoIPSize:       geoipSize,
		GeoSiteSize:     geositeSize,
		IsSeededLite:    m.meta.IsSeededLite,
		LastUpdatedAt:   m.meta.LastUpdatedAt,
		Updating:        m.updating,
		LastError:       m.meta.LastError,
		GeoIPCodes:      append([]string(nil), m.meta.GeoIPCodes...),
		GeoSiteCodes:    append([]string(nil), m.meta.GeoSiteCodes...),
		Providers:       BuiltInProviders(),
	}
}

// SetConfig updates the provider ID, custom URL, and auto-update interval.
func (m *Manager) SetConfig(cfg model.GeoDataConfig) model.GeoDataStatus {
	m.mu.Lock()
	pid := strings.TrimSpace(cfg.ProviderID)
	if pid == "" {
		pid = DefaultProviderID
	}
	if findProvider(pid) == nil {
		pid = DefaultProviderID
	}
	m.meta.ProviderID = pid
	m.meta.CustomURL = strings.TrimSpace(cfg.CustomURL)
	if cfg.AutoUpdateHours >= 0 {
		m.meta.AutoUpdateHours = cfg.AutoUpdateHours
	}
	m.saveMetaLocked()
	st := m.buildStatusLocked()
	cb := m.onChange
	m.mu.Unlock()

	if cb != nil {
		cb(st)
	}
	return st
}

// HasGeoIPCode reports whether geoip.dat contains the given country/category code (case-insensitive).
func (m *Manager) HasGeoIPCode(code string) bool {
	target := strings.ToUpper(strings.TrimSpace(code))
	if target == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.meta.GeoIPCodes {
		if strings.EqualFold(c, target) {
			return true
		}
	}
	return false
}

// HasGeoSiteCode reports whether geosite.dat contains the given category code (ignoring optional @attr suffix).
func (m *Manager) HasGeoSiteCode(codeWithAttr string) bool {
	base := strings.TrimSpace(codeWithAttr)
	if idx := strings.IndexByte(base, '@'); idx >= 0 {
		base = base[:idx]
	}
	target := strings.ToUpper(strings.TrimSpace(base))
	if target == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.meta.GeoSiteCodes {
		if strings.EqualFold(c, target) {
			return true
		}
	}
	return false
}

// ShouldAutoUpdate returns true if periodic updates are enabled and the local files are due
// (either past AutoUpdateHours or still on the embedded lite seed when a full provider is selected).
func (m *Manager) ShouldAutoUpdate(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.updating || m.meta.AutoUpdateHours <= 0 {
		return false
	}
	geoipPath := filepath.Join(m.dataDir, "geoip.dat")
	geositePath := filepath.Join(m.dataDir, "geosite.dat")
	if !fileExistsNonEmpty(geoipPath) || !fileExistsNonEmpty(geositePath) {
		return true
	}
	if m.meta.IsSeededLite && m.meta.LastUpdatedAt == 0 && m.meta.ProviderID != "chocolate4u_lite" {
		return true
	}
	if m.meta.LastUpdatedAt <= 0 {
		return true
	}
	age := now.Sub(time.Unix(m.meta.LastUpdatedAt, 0))
	return age >= time.Duration(m.meta.AutoUpdateHours)*time.Hour
}

// StartAutoUpdater starts a background goroutine that periodically checks if geodata needs updating.
func (m *Manager) StartAutoUpdater(hintsFn func() DownloadHints) {
	m.mu.Lock()
	if m.updateStop != nil {
		m.mu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	m.updateStop = stopCh
	m.mu.Unlock()

	go func() {
		// Brief delay on startup so initial UI/tunnel boot isn't contended.
		select {
		case <-stopCh:
			return
		case <-time.After(15 * time.Second):
		}
		if m.ShouldAutoUpdate(time.Now()) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			var hints DownloadHints
			if hintsFn != nil {
				hints = hintsFn()
			}
			_, _ = m.UpdateNow(ctx, hints)
			cancel()
		}

		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				if m.ShouldAutoUpdate(time.Now()) {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					var hints DownloadHints
					if hintsFn != nil {
						hints = hintsFn()
					}
					_, _ = m.UpdateNow(ctx, hints)
					cancel()
				}
			}
		}
	}()
}

// StopAutoUpdater halts the periodic geodata update goroutine.
func (m *Manager) StopAutoUpdater() {
	m.mu.Lock()
	ch := m.updateStop
	m.updateStop = nil
	m.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// UpdateNow downloads fresh geoip.dat and geosite.dat from the configured provider,
// validates both protobuf databases, and atomically replaces the active files.
func (m *Manager) UpdateNow(ctx context.Context, hints DownloadHints) (model.GeoDataStatus, error) {
	m.mu.Lock()
	if m.updating {
		st := m.buildStatusLocked()
		m.mu.Unlock()
		return st, fmt.Errorf("geodata update already in progress")
	}
	m.updating = true
	m.meta.LastError = ""
	providerID := m.meta.ProviderID
	customURL := m.meta.CustomURL
	dataDir := m.dataDir
	cb := m.onChange
	stStart := m.buildStatusLocked()
	m.mu.Unlock()

	if cb != nil {
		cb(stStart)
	}

	geoipURLs, geositeURLs, err := resolveProviderURLs(providerID, customURL)
	if err != nil {
		return m.finishUpdateWithError(err)
	}

	geoipTmp := filepath.Join(dataDir, "geoip.dat.tmp")
	geositeTmp := filepath.Join(dataDir, "geosite.dat.tmp")
	defer func() {
		_ = os.Remove(geoipTmp)
		_ = os.Remove(geositeTmp)
	}()

	if err := downloadFirstValid(ctx, geoipURLs, geoipTmp, hints, false); err != nil {
		return m.finishUpdateWithError(fmt.Errorf("download geoip.dat: %w", err))
	}
	geoipCodes, err := inspectGeoIPCodes(geoipTmp)
	if err != nil {
		return m.finishUpdateWithError(fmt.Errorf("validate geoip.dat: %w", err))
	}

	if err := downloadFirstValid(ctx, geositeURLs, geositeTmp, hints, true); err != nil {
		return m.finishUpdateWithError(fmt.Errorf("download geosite.dat: %w", err))
	}
	geositeCodes, err := inspectGeoSiteCodes(geositeTmp)
	if err != nil {
		return m.finishUpdateWithError(fmt.Errorf("validate geosite.dat: %w", err))
	}

	geoipPath := filepath.Join(dataDir, "geoip.dat")
	geositePath := filepath.Join(dataDir, "geosite.dat")
	if err := replaceFileAtomic(geoipTmp, geoipPath); err != nil {
		return m.finishUpdateWithError(fmt.Errorf("install geoip.dat: %w", err))
	}
	if err := replaceFileAtomic(geositeTmp, geositePath); err != nil {
		return m.finishUpdateWithError(fmt.Errorf("install geosite.dat: %w", err))
	}

	spec := findProvider(providerID)
	isLite := spec != nil && spec.LiteVariant

	m.mu.Lock()
	m.updating = false
	m.meta.IsSeededLite = isLite
	m.meta.LastUpdatedAt = time.Now().Unix()
	m.meta.LastError = ""
	m.meta.GeoIPCodes = geoipCodes
	m.meta.GeoSiteCodes = geositeCodes
	m.saveMetaLocked()
	stDone := m.buildStatusLocked()
	cbDone := m.onChange
	m.mu.Unlock()

	if cbDone != nil {
		cbDone(stDone)
	}
	return stDone, nil
}

func (m *Manager) finishUpdateWithError(err error) (model.GeoDataStatus, error) {
	m.mu.Lock()
	m.updating = false
	m.meta.LastError = err.Error()
	m.saveMetaLocked()
	st := m.buildStatusLocked()
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(st)
	}
	return st, err
}

func resolveProviderURLs(providerID, customURL string) (geoipURLs, geositeURLs []string, err error) {
	if providerID == "custom" {
		tpl := strings.TrimSpace(customURL)
		if tpl == "" {
			return nil, nil, fmt.Errorf("custom geo database URL is empty")
		}
		if strings.Contains(tpl, "{0}") {
			return []string{strings.ReplaceAll(tpl, "{0}", "geoip")}, []string{strings.ReplaceAll(tpl, "{0}", "geosite")}, nil
		}
		trimmed := strings.TrimRight(tpl, "/")
		return []string{trimmed + "/geoip.dat"}, []string{trimmed + "/geosite.dat"}, nil
	}
	spec := findProvider(providerID)
	if spec == nil {
		spec = findProvider(DefaultProviderID)
	}
	if spec == nil {
		return nil, nil, fmt.Errorf("unknown geo provider %q", providerID)
	}
	return spec.GeoIPURLs, spec.GeoSiteURLs, nil
}

func findProvider(id string) *providerSpec {
	for i := range builtInProviders {
		if builtInProviders[i].Option.ID == id {
			return &builtInProviders[i]
		}
	}
	return nil
}

func downloadFirstValid(ctx context.Context, urls []string, destPath string, hints DownloadHints, isSite bool) error {
	var lastErr error
	for _, rawURL := range urls {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := downloadWithProxyFallback(ctx, rawURL, destPath, hints); err != nil {
			lastErr = err
			continue
		}
		if isSite {
			if _, err := inspectGeoSiteCodes(destPath); err != nil {
				lastErr = err
				continue
			}
		} else {
			if _, err := inspectGeoIPCodes(destPath); err != nil {
				lastErr = err
				continue
			}
		}
		return nil
	}
	if lastErr == nil {
		return fmt.Errorf("no download URLs configured")
	}
	return lastErr
}

func downloadWithProxyFallback(ctx context.Context, rawURL, destPath string, hints DownloadHints) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("invalid URL %q", rawURL)
	}

	type attempt struct {
		proxyFunc func(*http.Request) (*url.URL, error)
	}
	var attempts []attempt

	// Prefer active Chori tunnel proxy when connected (works cleanly even when GitHub is blocked),
	// then direct / OS system proxy as fallback.
	if p := strings.TrimSpace(hints.SelfProxyURL); p != "" {
		if pu, pErr := url.Parse(p); pErr == nil {
			attempts = append(attempts, attempt{proxyFunc: http.ProxyURL(pu)})
		}
	}
	if hints.SystemProxyForURL != nil {
		attempts = append(attempts, attempt{
			proxyFunc: func(r *http.Request) (*url.URL, error) {
				if r == nil || r.URL == nil {
					return nil, nil
				}
				return hints.SystemProxyForURL(r.URL), nil
			},
		})
	}
	attempts = append(attempts, attempt{proxyFunc: nil})

	var lastErr error
	for _, att := range attempts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := downloadOnce(ctx, rawURL, destPath, att.proxyFunc)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func downloadOnce(ctx context.Context, rawURL, destPath string, proxyFunc func(*http.Request) (*url.URL, error)) error {
	tr := &http.Transport{
		Proxy: proxyFunc,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 15 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   12 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   90 * time.Second,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "chori-connect/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, 128<<20))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written < 64 {
		return fmt.Errorf("downloaded file too small (%d bytes)", written)
	}
	return nil
}

func inspectGeoIPCodes(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list router.GeoIPList
	if err := proto.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	if len(list.Entry) == 0 {
		return nil, fmt.Errorf("empty geoip database")
	}
	seen := make(map[string]struct{}, len(list.Entry))
	codes := make([]string, 0, len(list.Entry))
	for _, e := range list.Entry {
		code := strings.ToUpper(strings.TrimSpace(e.CountryCode))
		if code == "" {
			continue
		}
		if _, ok := seen[code]; !ok {
			seen[code] = struct{}{}
			codes = append(codes, code)
		}
	}
	sort.Strings(codes)
	return codes, nil
}

func inspectGeoSiteCodes(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list router.GeoSiteList
	if err := proto.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	if len(list.Entry) == 0 {
		return nil, fmt.Errorf("empty geosite database")
	}
	seen := make(map[string]struct{}, len(list.Entry))
	codes := make([]string, 0, len(list.Entry))
	for _, e := range list.Entry {
		code := strings.ToUpper(strings.TrimSpace(e.CountryCode))
		if code == "" {
			continue
		}
		if _, ok := seen[code]; !ok {
			seen[code] = struct{}{}
			codes = append(codes, code)
		}
	}
	sort.Strings(codes)
	return codes, nil
}

func extractEmbeddedGzip(embedPath, destPath string) error {
	rawGz, err := embeddedSeedFS.ReadFile(embedPath)
	if err != nil {
		return err
	}
	zr, err := gzip.NewReader(bytes.NewReader(rawGz))
	if err != nil {
		return err
	}
	defer zr.Close()
	data, err := io.ReadAll(zr)
	if err != nil {
		return err
	}
	tmpPath := destPath + ".seedtmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	return replaceFileAtomic(tmpPath, destPath)
}

func replaceFileAtomic(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return err
	}
	_ = os.Remove(src)
	return nil
}

func fileExistsNonEmpty(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func (m *Manager) loadMetaLocked() {
	b, err := os.ReadFile(filepath.Join(m.dataDir, metadataFileName))
	if err != nil {
		return
	}
	var loaded persistedMeta
	if err := json.Unmarshal(b, &loaded); err == nil {
		m.meta = loaded
	}
}

func (m *Manager) saveMetaLocked() {
	b, err := json.MarshalIndent(m.meta, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(m.dataDir, metadataFileName), b, 0o644)
}
