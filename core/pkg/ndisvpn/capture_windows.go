//go:build windows

package ndisvpn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/wiresock/ndisapi-go"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/policy"
	"github.com/xtls/xray-core/features/routing"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type flowMeta struct {
	adapter    ndisapi.Handle
	localMAC   [6]byte
	peerMAC    [6]byte
	hasVLAN    bool
	vlanHeader [2]byte
	etherType  uint16
	lastSeen   int64
}

type attachedAdapter struct {
	handle       ndisapi.Handle
	internalName string
	friendlyName string
	mac          [6]byte
	mtu          uint16
}

// Session manages a Windows NDISAPI packet capture/injection pipeline coupled
// with gVisor and an active Xray core.Instance.
type Session struct {
	api          *ndisapi.NdisApi
	bridge       *gvisorBridge
	pidTracker   *selfPIDTracker
	fragTracker  *FragmentTracker
	packetEvent  windows.Handle
	adapterEvent windows.Handle
	stopEvent    windows.Handle

	pinner runtime.Pinner

	readBufs    []ndisapi.IntermediateBuffer
	readReq     *ndisapi.EtherMultiRequest
	passAdapReq *ndisapi.EtherMultiRequest
	passMstcp   *ndisapi.EtherMultiRequest

	mstcpMu  sync.Mutex
	replyBuf *ndisapi.IntermediateBuffer
	replyReq *ndisapi.EtherRequest

	adaptersMu sync.RWMutex
	adapters   []attachedAdapter

	flowsMu sync.RWMutex
	flows   map[FlowKey]flowMeta
	ipFlows map[netip.Addr]flowMeta

	closed   atomic.Bool
	fatalErr atomic.Value // string
	wg       sync.WaitGroup
}

// CheckAvailable verifies that the Windows Packet Filter (ndisrd) driver is
// accessible (starting the service if needed) without altering adapter modes.
func CheckAvailable() error {
	api, err := openNdisAPIWithStart()
	if err != nil {
		return err
	}
	defer api.Close()
	if !api.IsDriverLoaded() {
		return fmt.Errorf("Windows Packet Filter (ndisrd) driver is not loaded")
	}
	if _, err := api.GetVersion(); err != nil {
		return fmt.Errorf("query NDISAPI driver version: %w", err)
	}
	return nil
}

// Start attaches NDISAPI packet capture/routing to the running Xray instance.
func Start(inst *core.Instance) (*Session, error) {
	if inst == nil {
		return nil, fmt.Errorf("xray instance is nil")
	}
	disp, ok := inst.GetFeature(routing.DispatcherType()).(routing.Dispatcher)
	if !ok || disp == nil {
		return nil, fmt.Errorf("xray routing dispatcher unavailable")
	}
	pm, _ := inst.GetFeature(policy.ManagerType()).(policy.Manager)

	api, err := openNdisAPIWithStart()
	if err != nil {
		return nil, err
	}
	if !api.IsDriverLoaded() {
		api.Close()
		return nil, fmt.Errorf("Windows Packet Filter (ndisrd) driver is not loaded")
	}
	if _, err := api.GetVersion(); err != nil {
		api.Close()
		return nil, fmt.Errorf("Windows Packet Filter driver unavailable: %w", err)
	}

	pktEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		api.Close()
		return nil, fmt.Errorf("create packet event: %w", err)
	}
	adpEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(pktEv)
		api.Close()
		return nil, fmt.Errorf("create adapter event: %w", err)
	}
	stpEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(adpEv)
		_ = windows.CloseHandle(pktEv)
		api.Close()
		return nil, fmt.Errorf("create stop event: %w", err)
	}

	s := &Session{
		api:          api,
		pidTracker:   newSelfPIDTracker(),
		fragTracker:  NewFragmentTracker(),
		packetEvent:  pktEv,
		adapterEvent: adpEv,
		stopEvent:    stpEv,
		readBufs:     make([]ndisapi.IntermediateBuffer, ndisapi.MaximumPacketBlock),
		readReq:      &ndisapi.EtherMultiRequest{},
		passAdapReq:  &ndisapi.EtherMultiRequest{},
		passMstcp:    &ndisapi.EtherMultiRequest{},
		replyBuf:     &ndisapi.IntermediateBuffer{},
		replyReq:     &ndisapi.EtherRequest{},
		flows:        make(map[FlowKey]flowMeta, 4096),
		ipFlows:      make(map[netip.Addr]flowMeta, 32),
	}

	s.pinner.Pin(&s.readBufs[0])
	s.pinner.Pin(s.readReq)
	s.pinner.Pin(s.passAdapReq)
	s.pinner.Pin(s.passMstcp)
	s.pinner.Pin(s.replyBuf)
	s.pinner.Pin(s.replyReq)
	for i := 0; i < ndisapi.MaximumPacketBlock; i++ {
		s.readReq.EthernetPackets[i].Buffer = &s.readBufs[i]
	}
	s.replyReq.EthernetPacket.Buffer = s.replyBuf

	bridge, err := newGVisorBridge(context.Background(), inst, disp, pm, s.writeL3ToMSTCP)
	if err != nil {
		s.cleanupHandles()
		return nil, fmt.Errorf("init gVisor NDIS bridge: %w", err)
	}
	s.bridge = bridge

	if err := s.refreshAdapters(); err != nil {
		_ = s.Close()
		return nil, err
	}
	_ = s.api.SetAdapterListChangeEvent(s.adapterEvent)

	s.wg.Add(2)
	go s.readLoop()
	go s.adapterMonitorLoop()

	return s, nil
}

// Health returns an error if the NDIS session has stopped or failed unexpectedly.
func (s *Session) Health() error {
	if s.closed.Load() {
		return fmt.Errorf("NDIS packet filter closed")
	}
	if v := s.fatalErr.Load(); v != nil {
		if msg, ok := v.(string); ok && msg != "" {
			return errors.New(msg)
		}
	}
	if !s.api.IsDriverLoaded() {
		return fmt.Errorf("Windows Packet Filter driver unloaded")
	}
	return nil
}

// SwapCore atomically points this live NDIS session to a new Xray instance and
// resets existing TCP/UDP connections so new routing rules apply immediately
// without detaching NDIS adapters or leaking packets during rebuild.
func (s *Session) SwapCore(inst *core.Instance) error {
	if inst == nil {
		return fmt.Errorf("xray instance is nil")
	}
	if s.closed.Load() || s.bridge == nil {
		return fmt.Errorf("NDIS session is closed")
	}
	disp, ok := inst.GetFeature(routing.DispatcherType()).(routing.Dispatcher)
	if !ok || disp == nil {
		return fmt.Errorf("xray routing dispatcher unavailable")
	}
	pm, _ := inst.GetFeature(policy.ManagerType()).(policy.Manager)
	s.bridge.SwapCore(inst, disp, pm)
	return nil
}

// ResetActiveConnections aborts live TCP endpoints and sends ICMP Port Unreachable
// for active UDP sockets while NDIS adapters remain attached.
func (s *Session) ResetActiveConnections() {
	if s.closed.Load() || s.bridge == nil {
		return
	}
	s.bridge.ResetActiveConnections()
}

// Close tears down NDIS adapter hooks, closes gVisor + Xray links, and releases handles.
func (s *Session) Close() error {
	// Reset active TCP/UDP sockets BEFORE marking s.closed or detaching adapters
	// so RST and ICMP Port Unreachable frames actually reach Windows MSTCP.
	if !s.closed.Load() && s.bridge != nil {
		s.bridge.ResetActiveConnections()
		time.Sleep(25 * time.Millisecond)
	}
	if s.closed.Swap(true) {
		return nil
	}
	if s.stopEvent != 0 {
		_ = windows.SetEvent(s.stopEvent)
	}
	if s.packetEvent != 0 {
		_ = windows.SetEvent(s.packetEvent)
	}
	if s.adapterEvent != 0 {
		_ = windows.SetEvent(s.adapterEvent)
	}

	s.detachAllAdapters()
	s.wg.Wait()

	if s.bridge != nil {
		s.bridge.Close()
		s.bridge = nil
	}
	s.cleanupHandles()
	return nil
}

func (s *Session) cleanupHandles() {
	if s.api != nil {
		s.api.Close()
		s.api = nil
	}
	if s.stopEvent != 0 {
		_ = windows.CloseHandle(s.stopEvent)
		s.stopEvent = 0
	}
	if s.adapterEvent != 0 {
		_ = windows.CloseHandle(s.adapterEvent)
		s.adapterEvent = 0
	}
	if s.packetEvent != 0 {
		_ = windows.CloseHandle(s.packetEvent)
		s.packetEvent = 0
	}
	s.pinner.Unpin()
}

func (s *Session) refreshAdapters() error {
	list, err := s.api.GetTcpipBoundAdaptersInfo()
	if err != nil {
		return fmt.Errorf("enumerate NDIS adapters: %w", err)
	}

	upByMAC := collectUpInterfacesByMAC()
	var selected []attachedAdapter
	var fallback []attachedAdapter

	count := int(list.AdapterCount)
	if count > ndisapi.ADAPTER_LIST_SIZE {
		count = ndisapi.ADAPTER_LIST_SIZE
	}

	for i := 0; i < count; i++ {
		rawName := list.AdapterNameList[i][:]
		if idx := bytes.IndexByte(rawName, 0); idx >= 0 {
			rawName = rawName[:idx]
		}
		internalName := string(rawName)
		if internalName == "" || s.api.IsNdiswanBh(internalName) {
			continue
		}
		friendly := s.api.ConvertWindows2000AdapterName(internalName)
		if shouldSkipVirtualAdapter(friendly) {
			continue
		}

		info := attachedAdapter{
			handle:       list.AdapterHandle[i],
			internalName: internalName,
			friendlyName: friendly,
			mac:          list.CurrentAddress[i],
			mtu:          list.MTU[i],
		}
		fallback = append(fallback, info)
		if info.mac != ([6]byte{}) && upByMAC[info.mac] {
			selected = append(selected, info)
		}
	}

	if len(selected) == 0 {
		selected = fallback
	}
	if len(selected) == 0 {
		return fmt.Errorf("no usable network adapters found for NDIS VPN")
	}

	s.adaptersMu.Lock()
	oldMap := make(map[ndisapi.Handle]struct{}, len(s.adapters))
	for _, old := range s.adapters {
		oldMap[old.handle] = struct{}{}
	}
	newMap := make(map[ndisapi.Handle]struct{}, len(selected))
	for _, cur := range selected {
		newMap[cur.handle] = struct{}{}
	}
	for _, old := range s.adapters {
		if _, keep := newMap[old.handle]; !keep {
			_ = s.api.SetAdapterMode(&ndisapi.AdapterMode{AdapterHandle: old.handle, Flags: 0})
			_ = s.api.SetPacketEvent(old.handle, 0)
			_ = s.api.FlushAdapterPacketQueue(old.handle)
		}
	}
	var attached []attachedAdapter
	for _, cur := range selected {
		if _, already := oldMap[cur.handle]; already {
			attached = append(attached, cur)
			continue
		}
		if err := s.api.SetPacketEvent(cur.handle, s.packetEvent); err != nil {
			continue
		}
		if err := s.api.SetAdapterMode(&ndisapi.AdapterMode{
			AdapterHandle: cur.handle,
			Flags:         ndisapi.MSTCP_FLAG_SENT_TUNNEL | ndisapi.MSTCP_FLAG_RECV_TUNNEL,
		}); err != nil {
			_ = s.api.SetPacketEvent(cur.handle, 0)
			continue
		}
		attached = append(attached, cur)
	}
	s.adapters = attached
	s.adaptersMu.Unlock()

	if len(attached) == 0 {
		return fmt.Errorf("failed to attach NDIS filter to any network adapter")
	}
	return nil
}

func (s *Session) detachAllAdapters() {
	s.adaptersMu.Lock()
	adapters := s.adapters
	s.adapters = nil
	s.adaptersMu.Unlock()

	for _, a := range adapters {
		_ = s.api.SetAdapterMode(&ndisapi.AdapterMode{AdapterHandle: a.handle, Flags: 0})
		_ = s.api.SetPacketEvent(a.handle, 0)
		_ = s.api.FlushAdapterPacketQueue(a.handle)
	}
}

func (s *Session) adapterMonitorLoop() {
	defer s.wg.Done()
	handles := []windows.Handle{s.stopEvent, s.adapterEvent}
	for !s.closed.Load() {
		ev, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		if err != nil || ev == windows.WAIT_OBJECT_0 || s.closed.Load() {
			return
		}
		_ = windows.ResetEvent(s.adapterEvent)
		if s.closed.Load() {
			return
		}
		_ = s.refreshAdapters()
	}
}

func (s *Session) readLoop() {
	defer s.wg.Done()
	handles := []windows.Handle{s.stopEvent, s.packetEvent}
	lastSweep := time.Now()

	for !s.closed.Load() {
		_ = windows.ResetEvent(s.packetEvent)

		s.adaptersMu.RLock()
		adapters := append([]attachedAdapter(nil), s.adapters...)
		s.adaptersMu.RUnlock()

		for _, adp := range adapters {
			if s.closed.Load() {
				return
			}
			for !s.closed.Load() {
				s.readReq.AdapterHandle = adp.handle
				s.readReq.PacketsNumber = ndisapi.MaximumPacketBlock
				s.readReq.PacketsSuccess = 0

				if s.readPacketsBatch(s.readReq) || s.readReq.PacketsSuccess == 0 {
					break
				}
				s.processBatch(adp.handle, s.readReq.PacketsSuccess)
			}
		}

		if now := time.Now(); now.Sub(lastSweep) > 30*time.Second {
			s.sweepFlows(now)
			lastSweep = now
		}

		if s.closed.Load() {
			return
		}
		ev, err := windows.WaitForMultipleObjects(handles, false, 2000)
		if err != nil {
			if !s.closed.Load() {
				s.fatalErr.Store(fmt.Sprintf("NDIS wait failed: %v", err))
			}
			return
		}
		if ev == windows.WAIT_OBJECT_0 {
			return
		}
	}
}

func (s *Session) processBatch(handle ndisapi.Handle, count uint32) {
	if count > ndisapi.MaximumPacketBlock {
		count = ndisapi.MaximumPacketBlock
	}
	now := time.Now()
	nowUnix := now.Unix()
	var passAdapN uint32
	var passMstcpN uint32

	s.passAdapReq.AdapterHandle = handle
	s.passMstcp.AdapterHandle = handle

	for i := uint32(0); i < count; i++ {
		ib := &s.readBufs[i]
		plen := int(ib.Length)
		if plen <= 0 || plen > len(ib.Buffer) {
			continue
		}
		frame := ib.Buffer[:plen]

		if (ib.DeviceFlags & ndisapi.PACKET_FLAG_ON_SEND) != 0 {
			parsed, ok := ParseEthernetFrame(frame)
			if !ok {
				s.passAdapReq.EthernetPackets[passAdapN].Buffer = ib
				passAdapN++
				continue
			}

			act := ClassifyOutbound(parsed, s.pidTracker.IsSelf, s.fragTracker, now)
			switch act {
			case ActionCapture:
				meta := flowMeta{
					adapter:    handle,
					localMAC:   parsed.SrcMAC,
					peerMAC:    parsed.DstMAC,
					hasVLAN:    parsed.HasVLAN,
					vlanHeader: parsed.VLANHeader,
					etherType:  parsed.EtherType,
					lastSeen:   nowUnix,
				}
				s.recordFlow(parsed, meta)
				if parsed.L3Len > 0 && parsed.L3Offset+parsed.L3Len <= len(frame) {
					s.bridge.DeliverL3(frame[parsed.L3Offset : parsed.L3Offset+parsed.L3Len])
				}
			case ActionPass:
				s.passAdapReq.EthernetPackets[passAdapN].Buffer = ib
				passAdapN++
			case ActionDrop:
			}
		} else {
			// Inbound from physical NIC to MSTCP.
			s.passMstcp.EthernetPackets[passMstcpN].Buffer = ib
			passMstcpN++
		}
	}

	if passAdapN > 0 {
		s.passAdapReq.PacketsNumber = passAdapN
		_ = s.sendPacketsToAdapterBatch(s.passAdapReq)
	}
	if passMstcpN > 0 {
		s.passMstcp.PacketsNumber = passMstcpN
		s.mstcpMu.Lock()
		_ = s.sendPacketsToMstcpBatch(s.passMstcp)
		s.mstcpMu.Unlock()
	}
}

func (s *Session) recordFlow(p ParsedPacket, meta flowMeta) {
	s.flowsMu.Lock()
	if p.HasL4Ports {
		key := FlowKey{
			Proto:   p.Proto,
			SrcIP:   p.SrcIP,
			SrcPort: p.SrcPort,
			DstIP:   p.DstIP,
			DstPort: p.DstPort,
		}
		s.flows[key] = meta
	}
	if p.SrcIP.IsValid() {
		s.ipFlows[p.SrcIP] = meta
	}
	s.flowsMu.Unlock()
}

func (s *Session) lookupReplyMeta(proto uint8, srcIP, dstIP netip.Addr, srcPort, dstPort uint16) (flowMeta, bool) {
	// Reply packet has src=remote, dst=local; reverse it to look up the outbound flow.
	key := FlowKey{
		Proto:   proto,
		SrcIP:   dstIP,
		SrcPort: dstPort,
		DstIP:   srcIP,
		DstPort: srcPort,
	}
	s.flowsMu.RLock()
	meta, ok := s.flows[key]
	if !ok && dstIP.IsValid() {
		meta, ok = s.ipFlows[dstIP]
	}
	s.flowsMu.RUnlock()
	return meta, ok
}

func (s *Session) sweepFlows(now time.Time) {
	cutoff := now.Add(-3 * time.Minute).Unix()
	s.flowsMu.Lock()
	if len(s.flows) > 4096 {
		for k, v := range s.flows {
			if v.lastSeen < cutoff {
				delete(s.flows, k)
			}
		}
	}
	s.flowsMu.Unlock()
}

func (s *Session) writeL3ToMSTCP(l3 []byte) {
	if s.closed.Load() || len(l3) == 0 {
		return
	}
	proto, srcIP, dstIP, srcPort, dstPort, ok := ParseL3Packet(l3)
	if !ok {
		return
	}
	meta, found := s.lookupReplyMeta(proto, srcIP, dstIP, srcPort, dstPort)
	if !found {
		return
	}

	etherType := meta.etherType
	if etherType == 0 {
		if dstIP.Is4() {
			etherType = EtherTypeIPv4
		} else {
			etherType = EtherTypeIPv6
		}
	}

	s.mstcpMu.Lock()
	defer s.mstcpMu.Unlock()
	if s.closed.Load() || s.api == nil {
		return
	}
	n, fits := WriteEthernetReply(s.replyBuf.Buffer[:], meta.localMAC, meta.peerMAC, meta.hasVLAN, meta.vlanHeader, etherType, l3)
	if !fits {
		return
	}
	s.replyBuf.HAdapterQLinkUnion.SetAdapter(meta.adapter)
	s.replyBuf.DeviceFlags = ndisapi.PACKET_FLAG_ON_RECEIVE
	s.replyBuf.Length = uint32(n)
	s.replyBuf.Flags = 0
	s.replyBuf.M8021q = 0
	s.replyBuf.FilterID = 0
	s.replyReq.AdapterHandle = meta.adapter
	_ = s.sendPacketToMstcpSingle(s.replyReq)
}

// multiRequestSize computes the exact C ETHER_MULTI_REQUEST byte size without
// overflowing ndisapi.EtherMultiRequest (ndisapi-go@v1.0.1's ReadPackets and
// SendPacketsTo* incorrectly add sizeof(EthernetPacket)*(N-1) onto a struct that
// already embeds [MaximumPacketBlock]EthernetPacket, reading/writing past 4096 bytes).
func multiRequestSize(packetsNumber uint32) uint32 {
	if packetsNumber == 0 {
		packetsNumber = 1
	}
	if packetsNumber > ndisapi.MaximumPacketBlock {
		packetsNumber = ndisapi.MaximumPacketBlock
	}
	hdr := uint32(unsafe.Offsetof(ndisapi.EtherMultiRequest{}.EthernetPackets))
	elem := uint32(unsafe.Sizeof(ndisapi.EthernetPacket{}))
	return hdr + packetsNumber*elem
}

func (s *Session) readPacketsBatch(req *ndisapi.EtherMultiRequest) bool {
	if req == nil || req.PacketsNumber == 0 || req.PacketsNumber > ndisapi.MaximumPacketBlock {
		return true
	}
	size := multiRequestSize(req.PacketsNumber)
	var bytesRet uint32
	err := s.api.DeviceIoControl(
		ndisapi.IOCTL_NDISRD_READ_PACKETS,
		unsafe.Pointer(req),
		size,
		unsafe.Pointer(req),
		size,
		&bytesRet,
		nil,
	)
	return err != nil
}

func (s *Session) sendPacketsToAdapterBatch(req *ndisapi.EtherMultiRequest) error {
	if req == nil || req.PacketsNumber == 0 || req.PacketsNumber > ndisapi.MaximumPacketBlock {
		return nil
	}
	size := multiRequestSize(req.PacketsNumber)
	var bytesRet uint32
	return s.api.DeviceIoControl(
		ndisapi.IOCTL_NDISRD_SEND_PACKETS_TO_ADAPTER,
		unsafe.Pointer(req),
		size,
		nil,
		0,
		&bytesRet,
		nil,
	)
}

func (s *Session) sendPacketsToMstcpBatch(req *ndisapi.EtherMultiRequest) error {
	if req == nil || req.PacketsNumber == 0 || req.PacketsNumber > ndisapi.MaximumPacketBlock {
		return nil
	}
	size := multiRequestSize(req.PacketsNumber)
	var bytesRet uint32
	return s.api.DeviceIoControl(
		ndisapi.IOCTL_NDISRD_SEND_PACKETS_TO_MSTCP,
		unsafe.Pointer(req),
		size,
		nil,
		0,
		&bytesRet,
		nil,
	)
}

func (s *Session) sendPacketToMstcpSingle(req *ndisapi.EtherRequest) error {
	if req == nil {
		return nil
	}
	var bytesRet uint32
	return s.api.DeviceIoControl(
		ndisapi.IOCTL_NDISRD_SEND_PACKET_TO_MSTCP,
		unsafe.Pointer(req),
		uint32(unsafe.Sizeof(ndisapi.EtherRequest{})),
		nil,
		0,
		&bytesRet,
		nil,
	)
}

func openNdisAPIWithStart() (*ndisapi.NdisApi, error) {
	api, err := ndisapi.NewNdisApi()
	if err == nil {
		return api, nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, fmt.Errorf("administrator privileges are required for System VPN (NDIS) mode")
	}
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		if !driverServiceExists() {
			if err := installDriver(); err != nil {
				return nil, err
			}
		}
		if err := ensureNdisrdServiceRunning(); err != nil {
			return nil, fmt.Errorf("start VPN driver: %w", err)
		}
		retryAPI, retryErr := ndisapi.NewNdisApi()
		if retryErr != nil {
			return nil, fmt.Errorf("open VPN driver: %w", retryErr)
		}
		return retryAPI, nil
	}
	return nil, fmt.Errorf("open NDISAPI driver: %w", err)
}

func driverServiceExists() bool {
	m, err := mgr.Connect()
	if err != nil {
		return false
	}
	defer m.Disconnect()
	srv, err := m.OpenService("ndisrd")
	if err != nil {
		return false
	}
	srv.Close()
	return true
}

func ensureNdisrdServiceRunning() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	srv, err := m.OpenService("ndisrd")
	if err != nil {
		return err
	}
	defer srv.Close()

	st, err := srv.Query()
	if err == nil && st.State == svc.Running {
		return nil
	}
	if err := srv.Start(); err != nil {
		return err
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, err := srv.Query()
		if err == nil && st.State == svc.Running {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for ndisrd service")
}

func collectUpInterfacesByMAC() map[[6]byte]bool {
	out := make(map[[6]byte]bool)
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if len(iface.HardwareAddr) != 6 {
			continue
		}
		if shouldSkipVirtualAdapter(iface.Name) {
			continue
		}
		var mac [6]byte
		copy(mac[:], iface.HardwareAddr)
		out[mac] = true
	}
	return out
}

func shouldSkipVirtualAdapter(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, skip := range []string{
		"loopback",
		"vethernet",
		"hyper-v",
		"wsl",
		"vmware",
		"virtualbox",
		"vboxnet",
		"wintun",
		"wireguard",
		"tap-windows",
		"tailscale",
		"zerotier",
		"chori",
	} {
		if strings.Contains(lower, skip) {
			return true
		}
	}
	for _, skip := range []string{
		"wiresock",
		"openvpn",
		"radmin",
		"hamachi",
		"km-test",
		"bluetooth",
		"npcap",
		"teredo",
		"isatap",
	} {
		if strings.Contains(lower, skip) {
			return true
		}
	}
	return false
}

// Unused compile-time check ensuring unsafe import stays valid for struct sizing.
var _ = unsafe.Sizeof(ndisapi.IntermediateBuffer{})
