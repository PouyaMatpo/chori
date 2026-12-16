package xraywrap

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/dns"
	"github.com/xtls/xray-core/features/dns/localdns"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/transport/internet"
)

// systemDialerInitMu serializes core.New + Bind calls so no goroutine observes
// xray-core's internal InitSystemDialer pointing at a transient Prober instance.
var systemDialerInitMu sync.Mutex

type sharedDialerRegistry struct {
	mu          sync.RWMutex
	tunnelOM    outbound.Manager
	tunnelDNS   dns.Client
	probers     map[uint64]outbound.Manager
	fallbackDNS dns.Client
}

var globalDialerRegistry = &sharedDialerRegistry{
	probers:     make(map[uint64]outbound.Manager),
	fallbackDNS: localdns.New(),
}

var globalProberID atomic.Uint64

// NewCoreWithSharedDialer creates a *core.Instance while keeping xray-core's global
// internet.InitSystemDialer bound to the shared registry rather than the last-created instance.
func NewCoreWithSharedDialer(cfg *core.Config) (*core.Instance, error) {
	systemDialerInitMu.Lock()
	defer systemDialerInitMu.Unlock()

	inst, err := core.New(cfg)
	registerDiagnosticLogHandler()
	if err != nil {
		internet.InitSystemDialer(globalDialerRegistry, globalDialerRegistry)
		return nil, err
	}
	internet.InitSystemDialer(globalDialerRegistry, globalDialerRegistry)
	return inst, nil
}

// BindTunnelSystemDialer registers the active tunnel's DNS client and outbound manager.
func BindTunnelSystemDialer(dc dns.Client, om outbound.Manager) {
	systemDialerInitMu.Lock()
	defer systemDialerInitMu.Unlock()

	globalDialerRegistry.mu.Lock()
	globalDialerRegistry.tunnelDNS = dc
	globalDialerRegistry.tunnelOM = om
	globalDialerRegistry.mu.Unlock()

	internet.InitSystemDialer(globalDialerRegistry, globalDialerRegistry)
}

// UnbindTunnelSystemDialer removes the tunnel's outbound manager if it matches om.
func UnbindTunnelSystemDialer(om outbound.Manager) {
	globalDialerRegistry.mu.Lock()
	if om == nil || globalDialerRegistry.tunnelOM == om {
		globalDialerRegistry.tunnelOM = nil
		globalDialerRegistry.tunnelDNS = nil
	}
	globalDialerRegistry.mu.Unlock()
}

func registerProberOutboundManager(om outbound.Manager) uint64 {
	id := globalProberID.Add(1)
	globalDialerRegistry.mu.Lock()
	globalDialerRegistry.probers[id] = om
	globalDialerRegistry.mu.Unlock()
	return id
}

func unregisterProberOutboundManager(id uint64) {
	if id == 0 {
		return
	}
	globalDialerRegistry.mu.Lock()
	delete(globalDialerRegistry.probers, id)
	globalDialerRegistry.mu.Unlock()
}

// Type implements common.HasType for outbound.Manager / dns.Client.
func (r *sharedDialerRegistry) Type() interface{} {
	return outbound.ManagerType()
}

func (r *sharedDialerRegistry) Start() error { return nil }
func (r *sharedDialerRegistry) Close() error { return nil }

func (r *sharedDialerRegistry) GetHandler(tag string) outbound.Handler {
	r.mu.RLock()
	tunnelOM := r.tunnelOM
	var proberOMs []outbound.Manager
	if len(r.probers) > 0 {
		proberOMs = make([]outbound.Manager, 0, len(r.probers))
		for _, om := range r.probers {
			if om != nil {
				proberOMs = append(proberOMs, om)
			}
		}
	}
	r.mu.RUnlock()

	if tunnelOM != nil {
		if h := tunnelOM.GetHandler(tag); h != nil {
			return h
		}
	}
	for _, om := range proberOMs {
		if h := om.GetHandler(tag); h != nil {
			return h
		}
	}
	return nil
}

func (r *sharedDialerRegistry) GetDefaultHandler() outbound.Handler {
	r.mu.RLock()
	om := r.tunnelOM
	r.mu.RUnlock()
	if om != nil {
		return om.GetDefaultHandler()
	}
	return nil
}

func (r *sharedDialerRegistry) AddHandler(ctx context.Context, handler outbound.Handler) error {
	r.mu.RLock()
	om := r.tunnelOM
	r.mu.RUnlock()
	if om != nil {
		return om.AddHandler(ctx, handler)
	}
	return nil
}

func (r *sharedDialerRegistry) RemoveHandler(ctx context.Context, tag string) error {
	r.mu.RLock()
	om := r.tunnelOM
	r.mu.RUnlock()
	if om != nil {
		return om.RemoveHandler(ctx, tag)
	}
	return nil
}

func (r *sharedDialerRegistry) ListHandlers(ctx context.Context) []outbound.Handler {
	r.mu.RLock()
	om := r.tunnelOM
	r.mu.RUnlock()
	if om != nil {
		return om.ListHandlers(ctx)
	}
	return nil
}

func (r *sharedDialerRegistry) Select(selectors []string) []string {
	r.mu.RLock()
	om := r.tunnelOM
	r.mu.RUnlock()
	if hs, ok := om.(outbound.HandlerSelector); ok {
		return hs.Select(selectors)
	}
	return nil
}

func (r *sharedDialerRegistry) LookupIP(domain string, option dns.IPOption) ([]net.IP, uint32, error) {
	r.mu.RLock()
	dc := r.tunnelDNS
	if dc == nil {
		dc = r.fallbackDNS
	}
	r.mu.RUnlock()
	if dc == nil {
		return nil, 0, dns.ErrEmptyResponse
	}
	return dc.LookupIP(domain, option)
}
