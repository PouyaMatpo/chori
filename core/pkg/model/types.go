package model

// PlaceholderConfigURI is a fake exit used only to check routing rules.
const PlaceholderConfigURI = "vless://11111111-1111-4111-8111-111111111111@main.invalid:443?encryption=none&security=tls&sni=main.invalid&type=ws&path=%2F#placeholder"

// TunnelMode controls how OS traffic enters the Xray core.
type TunnelMode string

const (
	ModeSystemProxy TunnelMode = "system_proxy"
	ModeLocalProxy  TunnelMode = "local_proxy"
	ModeTun         TunnelMode = "tun"
)

// FragmentConfig describes TCP-layer or TLS-layer DPI fragment evasion settings.
type FragmentConfig struct {
	Layer    string `json:"layer"`              // "tcp" or "tls"
	Packets  string `json:"packets,omitempty"`  // TCP: "tlshello", "1-1", "1-2", "1-3"
	Length   string `json:"length,omitempty"`   // TCP: e.g. "10-20"
	Interval string `json:"interval,omitempty"` // TCP: e.g. "1-3"
	TLSMode  string `json:"tlsMode,omitempty"`  // TLS: "sni_split", "sni_before", "record_16", ...
}

// ConfigNode is a normalized outbound proxy node parsed from a share URI.
type ConfigNode struct {
	ID          string `json:"id"`
	Protocol    string `json:"protocol"`
	Remark      string `json:"remark"`
	Address     string `json:"address"`
	Port        int    `json:"port"`
	RawURI      string `json:"rawUri"`
	UUID        string `json:"uuid,omitempty"`
	AlterID     int    `json:"alterId,omitempty"`
	Security    string `json:"security,omitempty"`
	Encryption  string `json:"encryption,omitempty"`
	Flow        string `json:"flow,omitempty"`
	Password    string `json:"password,omitempty"`
	Method      string `json:"method,omitempty"`
	Username    string `json:"username,omitempty"`
	Network     string `json:"network,omitempty"`
	HeaderType  string `json:"headerType,omitempty"`
	Host        string `json:"host,omitempty"`
	Path        string `json:"path,omitempty"`
	TLS         string `json:"tls,omitempty"`
	SNI         string `json:"sni,omitempty"`
	ALPN        string `json:"alpn,omitempty"`
	Fingerprint string `json:"fp,omitempty"`
	Insecure    bool   `json:"insecure,omitempty"`
	PublicKey   string `json:"pbk,omitempty"`
	ShortID     string `json:"sid,omitempty"`
	SpiderX     string `json:"spx,omitempty"`
	Mode        string `json:"mode,omitempty"`
	ServiceName string `json:"serviceName,omitempty"`
	Authority   string          `json:"authority,omitempty"`
	Extra       string          `json:"extra,omitempty"`
	Fragment    *FragmentConfig `json:"fragment,omitempty"`
}

// ProxyChainItem represents a verified healthy hop chained to the main exit config.
type ProxyChainItem struct {
	Index            int        `json:"index"`
	Label            string     `json:"label"`
	Hop              ConfigNode `json:"hop"`
	HopDelayMs       int        `json:"hopDelayMs"`
	ChainDelayMs     int        `json:"chainDelayMs"`
	SpeedBytesPerSec int64      `json:"speedBytesPerSec"`
	TestedAt         int64      `json:"testedAt"`
}

// ScanProgress tracks real-time progress across baseline speedtest, fetch, TCP pre-filter, real delay, chain ping, and bridge speedtest.
type ScanProgress struct {
	Phase                  string `json:"phase"` // idle, baseline_speed, fetching, prefilter, real_ping, chain_test, speed_test, done, error, stopped
	Message                string `json:"message,omitempty"`
	Error                  string `json:"error,omitempty"`
	TotalRaw               int    `json:"totalRaw"`
	TotalParsed            int    `json:"totalParsed"`
	TotalUnique            int    `json:"totalUnique"`
	TcpChecked             int    `json:"tcpChecked"`
	TcpAlive               int    `json:"tcpAlive"`
	PingChecked            int    `json:"pingChecked"`
	PingHealthy            int    `json:"pingHealthy"`
	ChainChecked           int    `json:"chainChecked"`
	ChainHealthy           int    `json:"chainHealthy"`
	SpeedChecked           int    `json:"speedChecked"`
	SpeedHealthy           int    `json:"speedHealthy"`
	DirectSpeedBytesPerSec int64  `json:"directSpeedBytesPerSec"`
	ElapsedMs              int64  `json:"elapsedMs"`
	Running                bool   `json:"running"`
	MainConfigRemark       string `json:"mainConfigRemark"`
}

// ScanRequest configures a discovery and chain-testing run.
type ScanRequest struct {
	SourceURL          string `json:"sourceUrl,omitempty"`
	RawContent         string `json:"rawContent,omitempty"`
	MainConfigURI      string `json:"mainConfigUri,omitempty"`
	TestURL            string `json:"testUrl,omitempty"`
	SpeedTestURL       string `json:"speedTestUrl,omitempty"`
	BootstrapProxy     string `json:"bootstrapProxy,omitempty"`
	TcpConcurrency     int    `json:"tcpConcurrency,omitempty"`
	PingWorkers        int    `json:"pingWorkers,omitempty"`
	PingConcurrency    int    `json:"pingConcurrency,omitempty"`
	ChainConcurrency   int    `json:"chainConcurrency,omitempty"`
	SpeedWorkers       int    `json:"speedWorkers,omitempty"`
	TcpTimeoutMs       int    `json:"tcpTimeoutMs,omitempty"`
	PingTimeoutMs      int    `json:"pingTimeoutMs,omitempty"`
	ChainTimeoutMs     int    `json:"chainTimeoutMs,omitempty"`
	SpeedTimeoutMs     int    `json:"speedTimeoutMs,omitempty"`
	MaxChainCandidates int    `json:"maxChainCandidates,omitempty"`
	MaxWorkingChains       int              `json:"maxWorkingChains,omitempty"`
	SkipTcpPrefilter       bool             `json:"skipTcpPrefilter,omitempty"`
	DirectSpeedBytesPerSec int64            `json:"directSpeedBytesPerSec,omitempty"`
	Items                  []ProxyChainItem `json:"items,omitempty"`
}

// CdnScanRequest configures a CDN endpoint scan across Cloudflare and Fastly variations.
type CdnScanRequest struct {
	CloudflareURI       string           `json:"cloudflareUri,omitempty"`
	FastlyURI           string           `json:"fastlyUri,omitempty"`
	CloudflareAddresses []string         `json:"cloudflareAddresses,omitempty"`
	FastlyAddresses     []string         `json:"fastlyAddresses,omitempty"`
	TestURL             string           `json:"testUrl,omitempty"`
	SpeedTestURL        string           `json:"speedTestUrl,omitempty"`
	PingWorkers         int              `json:"pingWorkers,omitempty"`
	SpeedWorkers        int              `json:"speedWorkers,omitempty"`
	PingTimeoutMs       int              `json:"pingTimeoutMs,omitempty"`
	SpeedTimeoutMs      int              `json:"speedTimeoutMs,omitempty"`
	Items               []ProxyChainItem `json:"items,omitempty"`
}

// FragmentScanRequest configures a TCP-layer and TLS-layer fragment method scan.
type FragmentScanRequest struct {
	CloudflareURI  string           `json:"cloudflareUri,omitempty"`
	Addresses      []string         `json:"addresses,omitempty"`
	TestURL        string           `json:"testUrl,omitempty"`
	SpeedTestURL   string           `json:"speedTestUrl,omitempty"`
	PingWorkers    int              `json:"pingWorkers,omitempty"`
	SpeedWorkers   int              `json:"speedWorkers,omitempty"`
	PingTimeoutMs  int              `json:"pingTimeoutMs,omitempty"`
	SpeedTimeoutMs int              `json:"speedTimeoutMs,omitempty"`
	Layer          string           `json:"layer,omitempty"` // "", "tcp", "tls"
	Items          []ProxyChainItem `json:"items,omitempty"`
}

// DirectSpeedRequest configures a standalone direct internet speed measurement.
type DirectSpeedRequest struct {
	SpeedTestURL   string `json:"speedTestUrl,omitempty"`
	SpeedTimeoutMs int    `json:"speedTimeoutMs,omitempty"`
}

// DirectSpeedStatus represents the current or latest direct internet speed measurement.
type DirectSpeedStatus struct {
	Running          bool   `json:"running"`
	SpeedBytesPerSec int64  `json:"speedBytesPerSec"`
	TestedAt         int64  `json:"testedAt"`
	Error            string `json:"error,omitempty"`
}

// SavedRetestRequest configures re-testing a mixed list of saved items.
type SavedRetestRequest struct {
	Items          []ProxyChainItem `json:"items"`
	MainConfigURI  string           `json:"mainConfigUri,omitempty"`
	TestURL        string           `json:"testUrl,omitempty"`
	SpeedTestURL   string           `json:"speedTestUrl,omitempty"`
	PingWorkers    int              `json:"pingWorkers,omitempty"`
	SpeedWorkers   int              `json:"speedWorkers,omitempty"`
	PingTimeoutMs  int              `json:"pingTimeoutMs,omitempty"`
	SpeedTimeoutMs int              `json:"speedTimeoutMs,omitempty"`
}

// SavedRetestResult reports the outcome of re-testing a single saved item.
type SavedRetestResult struct {
	Item  ProxyChainItem `json:"item"`
	Alive bool           `json:"alive"`
}

// ConnectRequest starts the Xray tunnel in clear system proxy (local), system proxy, or VPN (TUN) mode.
type ConnectRequest struct {
	ChainID       string         `json:"chainId"`
	Hop           ConfigNode     `json:"hop"`
	MainConfigURI string         `json:"mainConfigUri,omitempty"`
	Mode          TunnelMode     `json:"mode"`
	Direct        bool           `json:"direct,omitempty"`
	SocksPort     int            `json:"socksPort,omitempty"`
	HttpPort      int            `json:"httpPort,omitempty"`
	AllowLan      *bool          `json:"allowLan,omitempty"`
	TunName       string         `json:"tunName,omitempty"`
	TunFD         int            `json:"tunFd,omitempty"` // Android VpnService file descriptor
	DNSServer     string         `json:"dnsServer,omitempty"`
	Routing       *RoutingConfig `json:"routing,omitempty"`
}

// RoutingAction defines what happens when a routing rule matches.
type RoutingAction string

const (
	RouteProxy  RoutingAction = "proxy"
	RouteDirect RoutingAction = "direct"
	RouteBlock  RoutingAction = "block"
)

// RoutingRule represents one user-friendly routing rule (v2rayN-compatible fields + process matching).
type RoutingRule struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Enabled      bool          `json:"enabled"`
	Action       RoutingAction `json:"action"` // "proxy", "direct", "block"
	Domains      []string      `json:"domains,omitempty"`
	IPs          []string      `json:"ips,omitempty"`
	Processes    []string      `json:"processes,omitempty"`
	Ports        string        `json:"ports,omitempty"`
	Network      string        `json:"network,omitempty"` // "", "tcp", "udp", "tcp,udp"
	Protocols    []string      `json:"protocols,omitempty"`
	SystemPreset bool          `json:"systemPreset,omitempty"`
}

// RoutingConfig defines the active routing preset, domain strategy, fallback, and ordered rules.
type RoutingConfig struct {
	PresetID       string        `json:"presetId"`       // "iran_direct", "global_proxy", "direct_default", "custom"
	DomainStrategy string        `json:"domainStrategy"` // "IPIfNonMatch", "IPOnDemand", "AsIs"
	FinalAction    RoutingAction `json:"finalAction"`    // "proxy" or "direct"
	Rules          []RoutingRule `json:"rules"`
}

// GeoSourceOption describes a selectable geoip/geosite database provider.
type GeoSourceOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	URLTemplate string `json:"urlTemplate"`
}

// GeoDataConfig configures which geodata provider to use and how often to update it.
type GeoDataConfig struct {
	ProviderID      string `json:"providerId"`
	CustomURL       string `json:"customUrl,omitempty"`
	AutoUpdateHours int    `json:"autoUpdateHours"` // 0 disables periodic auto-update
}

// GeoDataStatus reports current geodata files, available categories, and update state.
type GeoDataStatus struct {
	ProviderID      string            `json:"providerId"`
	CustomURL       string            `json:"customUrl,omitempty"`
	AutoUpdateHours int               `json:"autoUpdateHours"`
	DataDir         string            `json:"dataDir"`
	HasGeoIP        bool              `json:"hasGeoip"`
	HasGeoSite      bool              `json:"hasGeosite"`
	GeoIPSize       int64             `json:"geoipSize"`
	GeoSiteSize     int64             `json:"geositeSize"`
	IsSeededLite    bool              `json:"isSeededLite"`
	LastUpdatedAt   int64             `json:"lastUpdatedAt"`
	Updating        bool              `json:"updating"`
	LastError       string            `json:"lastError,omitempty"`
	GeoIPCodes      []string          `json:"geoipCodes,omitempty"`
	GeoSiteCodes    []string          `json:"geositeCodes,omitempty"`
	Providers       []GeoSourceOption `json:"providers,omitempty"`
}

// RunningProcess describes a desktop OS process available for per-app routing selection.
type RunningProcess struct {
	Name    string `json:"name"`
	ExePath string `json:"exePath,omitempty"`
	Count   int    `json:"count"`
}

// EngineStatus describes the active connection and system privilege state.
type EngineStatus struct {
	Connected       bool       `json:"connected"`
	Connecting      bool       `json:"connecting"`
	Mode            TunnelMode `json:"mode,omitempty"`
	ActiveChainID   string     `json:"activeChainId,omitempty"`
	ActiveLabel     string     `json:"activeLabel,omitempty"`
	ActiveHopAddr   string     `json:"activeHopAddr,omitempty"`
	SocksPort       int        `json:"socksPort,omitempty"`
	HttpPort        int        `json:"httpPort,omitempty"`
	AllowLan            bool       `json:"allowLan"`
	DNSThroughProxy     bool       `json:"dnsThroughProxy"`
	KillSwitchActive    bool       `json:"killSwitchActive"`
	KillSwitchLocked    bool       `json:"killSwitchLocked"`
	IsElevated          bool       `json:"isElevated"`
	Platform        string     `json:"platform"`
	UplinkBytes         int64      `json:"uplinkBytes"`
	DownlinkBytes       int64      `json:"downlinkBytes"`
	UplinkBytesPerSec   int64      `json:"uplinkBytesPerSec"`
	DownlinkBytesPerSec int64      `json:"downlinkBytesPerSec"`
	Error               string     `json:"error,omitempty"`
}

// EventEnvelope wraps SSE / mobile event notifications.
type EventEnvelope struct {
	Type    string      `json:"type"` // progress, chain_found, status, log
	Payload interface{} `json:"payload"`
}

// PortProcess describes an OS process currently bound to a local port.
type PortProcess struct {
	PID       int    `json:"pid"`
	Name      string `json:"name"`
	ExePath   string `json:"exePath,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
	LocalAddr string `json:"localAddr,omitempty"`
	Protected bool   `json:"protected,omitempty"`
	Self      bool   `json:"self,omitempty"`
}

// PortFreeRequest inspects or terminates processes occupying a local port.
type PortFreeRequest struct {
	Port     int  `json:"port"`
	AllowLan bool `json:"allowLan"`
	Kill     bool `json:"kill"`
}

// PortFreeResult reports processes found on a port, termination results, and whether the port is now free.
type PortFreeResult struct {
	Port         int           `json:"port"`
	Processes    []PortProcess `json:"processes,omitempty"`
	Killed       []PortProcess `json:"killed,omitempty"`
	AccessDenied []PortProcess `json:"accessDenied,omitempty"`
	Blocked      []PortProcess `json:"blocked,omitempty"`
	PortFree     bool          `json:"portFree"`
	Error        string        `json:"error,omitempty"`
}
