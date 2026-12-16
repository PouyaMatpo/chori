package tun

// Manager handles platform-specific system-wide tunnel capture, routing, DNS redirection, and privilege checks.
type Manager interface {
	IsElevated() bool
	PrepareBeforeStart(tunName string, tunFD int) (sockMark int32, bindIface string, err error)
	ConfigureAfterStart(tunName string, hopIP string, dnsServer string) error
	UpdateHopRoute(hopIP string) error
	Teardown() error
	VerifyTunnelHealth() error
	PhysicalInterfaceIndex() uint32
	DirectSocketMark() int32
}

// UserspaceCaptureManager is implemented on Windows (via NDISAPI) to attach
// packet capture directly to the running Xray core.Instance without a TUN adapter.
type UserspaceCaptureManager interface {
	AttachCore(inst any) error
	SwapCore(inst any) error
	ResetActiveConnections()
}
