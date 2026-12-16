package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/parser"
	"github.com/choriconnect/chori-core/pkg/xraywrap"
	"github.com/xtls/xray-core/features/outbound"
)

func boolPtr(v bool) *bool {
	return &v
}

func TestConnectRejectsOccupiedPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	hopNode, _, ok := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	if !ok {
		t.Fatal("failed to parse hop URI")
	}

	eng := New()
	defer eng.Close()

	_, err = eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hopNode.ID,
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	})
	if err == nil {
		t.Fatal("expected error when port is already in use")
	}
	expected := fmt.Sprintf("port %d can't be used because it is already in use", port)
	if !strings.Contains(err.Error(), expected) {
		t.Fatalf("expected error containing %q, got %q", expected, err.Error())
	}
}

func TestConnectAllowLanAndSwitchMode(t *testing.T) {
	port := allocFreePort(t)

	hopNode, _, ok := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	if !ok {
		t.Fatal("failed to parse hop URI")
	}

	// Verify AllowLan defaults to true and selects 0.0.0.0 in generated config.
	defaultReq := model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hopNode.ID,
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
	}
	if !xraywrap.ResolveAllowLan(defaultReq) {
		t.Fatal("expected ResolveAllowLan to default to true")
	}
	cfgBytes, err := xraywrap.BuildRuntimeConfigJSON(defaultReq, hopNode, "", 0, "")
	if err != nil {
		t.Fatalf("BuildRuntimeConfigJSON default failed: %v", err)
	}
	var parsedCfg map[string]interface{}
	if err := json.Unmarshal(cfgBytes, &parsedCfg); err != nil {
		t.Fatalf("unmarshal runtime config: %v", err)
	}
	inbounds := parsedCfg["inbounds"].([]interface{})
	if listen := inbounds[0].(map[string]interface{})["listen"]; listen != "0.0.0.0" {
		t.Fatalf("expected default AllowLan listen=0.0.0.0, got %v", listen)
	}

	eng := New()
	defer eng.Close()

	// Binding a live 0.0.0.0 socket in an ephemeral go-test binary triggers
	// Windows Defender Firewall dialogs on every test run, so only bind
	// 0.0.0.0 live on non-Windows hosts or when explicitly opted in.
	if runtime.GOOS != "windows" || os.Getenv("CHORI_TEST_ALLOW_LAN") == "1" {
		st, err := eng.Connect(defaultReq)
		if err != nil {
			t.Fatalf("Connect local_proxy failed: %v", err)
		}
		if !st.Connected || !st.AllowLan || st.HttpPort != port || st.Mode != model.ModeLocalProxy {
			t.Fatalf("unexpected status: %+v", st)
		}

		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatalf("expected 127.0.0.1:%d to accept connection when AllowLan=true: %v", port, err)
		}
		_ = conn.Close()
	}

	// Connect / reconnect on same port with AllowLan=false should succeed cleanly
	st, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hopNode.ID,
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("Connect with AllowLan=false failed: %v", err)
	}
	if !st.Connected || st.AllowLan || st.HttpPort != port || st.Mode != model.ModeLocalProxy {
		t.Fatalf("expected AllowLan=false in status, got %+v", st)
	}
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("expected 127.0.0.1:%d to accept connection when AllowLan=false: %v", port, err)
	}
	_ = conn.Close()
}

func TestHotSwapBridgeKeepsInstanceAndListenerAlive(t *testing.T) {
	port := allocFreePort(t)

	hop1, _, ok := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	if !ok {
		t.Fatal("failed to parse hop1 URI")
	}
	hop2, _, ok := parser.ParseURI("vless://22222222-2222-2222-2222-222222222222@198.51.100.20:8443?security=tls&type=ws#Hop2")
	if !ok {
		t.Fatal("failed to parse hop2 URI")
	}

	eng := New()
	defer eng.Close()

	st1, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("initial Connect failed: %v", err)
	}
	instBefore := eng.xrayInst
	if instBefore == nil || !st1.Connected || st1.ActiveLabel != "Hop1" {
		t.Fatalf("unexpected initial status: %+v", st1)
	}

	st2, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop2.ID,
		Hop:      hop2,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("hot-swap Connect failed: %v", err)
	}
	if eng.xrayInst != instBefore {
		t.Fatal("expected hot-swap to keep the exact same running Xray instance without restart")
	}
	if !st2.Connected || st2.ActiveChainID != hop2.ID || st2.ActiveLabel != "Hop2" || st2.ActiveHopAddr != "198.51.100.20:8443" {
		t.Fatalf("unexpected post-swap status: %+v", st2)
	}

	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("expected proxy port %d to remain open after hot-swap: %v", port, err)
	}
	_ = conn.Close()
}

type fakeSysProxyMgr struct {
	mu    sync.Mutex
	set   bool
	port  int
	sets  int
	clear int
}

func (f *fakeSysProxyMgr) Set(httpPort, socksPort int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set = true
	f.port = httpPort
	f.sets++
	return nil
}

func (f *fakeSysProxyMgr) Clear() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set = false
	f.clear++
	return nil
}

func (f *fakeSysProxyMgr) SystemProxyForURL(_ *url.URL) *url.URL {
	return nil
}

func TestHotSwitchBetweenLocalAndSystemProxyKeepsInstanceAndPortOpen(t *testing.T) {
	port := allocFreePort(t)

	hop1, _, ok := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	if !ok {
		t.Fatal("failed to parse hop1 URI")
	}

	eng := New()
	fakeSP := &fakeSysProxyMgr{}
	eng.sysProxy = fakeSP
	defer eng.Close()

	st1, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("initial Connect failed: %v", err)
	}
	instBefore := eng.xrayInst
	if instBefore == nil || !st1.Connected || st1.Mode != model.ModeLocalProxy {
		t.Fatalf("unexpected initial status: %+v", st1)
	}

	st2, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeSystemProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("hot-switch LocalProxy -> SystemProxy failed: %v", err)
	}
	if eng.xrayInst != instBefore {
		t.Fatal("expected hot-switch to keep exact same running Xray instance without rebinding port")
	}
	if !st2.Connected || st2.Mode != model.ModeSystemProxy || !fakeSP.set || fakeSP.port != port {
		t.Fatalf("unexpected status/sysproxy after switch to SystemProxy: st=%+v fakeSP=%+v", st2, fakeSP)
	}

	st3, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("hot-switch SystemProxy -> LocalProxy failed: %v", err)
	}
	if eng.xrayInst != instBefore || st3.Mode != model.ModeLocalProxy || fakeSP.set {
		t.Fatalf("expected clean sysproxy clear and preserved instance: st=%+v fakeSP=%+v", st3, fakeSP)
	}
}

func startTestSocks5Server(t *testing.T, rewriteHost map[string]string, onConn func()) (int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen socks5: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if onConn != nil {
				onConn()
			}
			go handleTestSocks5(c, rewriteHost)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, func() { _ = ln.Close() }
}

func handleTestSocks5(c net.Conn, rewriteHost map[string]string) {
	defer c.Close()
	buf := make([]byte, 512)
	if _, err := io.ReadFull(c, buf[:2]); err != nil {
		return
	}
	nMethods := int(buf[1])
	if _, err := io.ReadFull(c, buf[:nMethods]); err != nil {
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
		return
	}
	if _, err := io.ReadFull(c, buf[:4]); err != nil {
		return
	}
	var host string
	switch buf[3] {
	case 0x01:
		if _, err := io.ReadFull(c, buf[:4]); err != nil {
			return
		}
		host = net.IP(buf[:4]).String()
	case 0x03:
		if _, err := io.ReadFull(c, buf[:1]); err != nil {
			return
		}
		dLen := int(buf[0])
		if _, err := io.ReadFull(c, buf[:dLen]); err != nil {
			return
		}
		host = string(buf[:dLen])
	case 0x04:
		if _, err := io.ReadFull(c, buf[:16]); err != nil {
			return
		}
		host = net.IP(buf[:16]).String()
	default:
		return
	}
	if _, err := io.ReadFull(c, buf[:2]); err != nil {
		return
	}
	port := int(buf[0])<<8 | int(buf[1])
	targetAddr := fmt.Sprintf("%s:%d", host, port)
	if mapped, ok := rewriteHost[host]; ok {
		targetAddr = mapped
	}
	upstream, err := net.DialTimeout("tcp", targetAddr, 3*time.Second)
	if err != nil {
		_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer upstream.Close()
	if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, c)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(c, upstream)
		done <- struct{}{}
	}()
	<-done
}

func TestHotSwapBridgeRoutesTrafficThroughNewHop(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer targetSrv.Close()
	targetAddr := targetSrv.Listener.Addr().String()

	var hop1Hits, hop2Hits atomic.Int64
	hop1Port, closeHop1 := startTestSocks5Server(t, nil, func() { hop1Hits.Add(1) })
	defer closeHop1()
	hop2Port, closeHop2 := startTestSocks5Server(t, nil, func() { hop2Hits.Add(1) })
	defer closeHop2()
	mainPort, closeMain := startTestSocks5Server(t, map[string]string{
		"198.51.100.99": targetAddr,
	}, nil)
	defer closeMain()

	mainURI := fmt.Sprintf("socks://127.0.0.1:%d#Main", mainPort)
	hop1, _, ok := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Hop1", hop1Port))
	if !ok {
		t.Fatal("parse hop1")
	}
	hop2, _, ok := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Hop2", hop2Port))
	if !ok {
		t.Fatal("parse hop2")
	}

	proxyPort := allocFreePort(t)

	eng := New()
	defer eng.Close()

	_, err := eng.Connect(model.ConnectRequest{
		ChainID:       hop1.ID,
		Hop:           hop1,
		MainConfigURI: mainURI,
		Mode:          model.ModeLocalProxy,
		HttpPort:      proxyPort,
		AllowLan:      boolPtr(false),
	})
	if err != nil {
		t.Fatalf("connect hop1: %v", err)
	}

	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Proxy:             http.ProxyURL(proxyURL),
		},
	}

	resp1, err := client.Get("http://198.51.100.99:80/")
	if err != nil {
		t.Fatalf("http via hop1 failed: %v", err)
	}
	_, _ = io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()

	if hop1Hits.Load() == 0 || hop2Hits.Load() != 0 {
		t.Fatalf("expected traffic via hop1 only, got hop1=%d hop2=%d", hop1Hits.Load(), hop2Hits.Load())
	}

	// Now hot-swap to hop2
	_, err = eng.Connect(model.ConnectRequest{
		ChainID:       hop2.ID,
		Hop:           hop2,
		MainConfigURI: mainURI,
		Mode:          model.ModeLocalProxy,
		HttpPort:      proxyPort,
		AllowLan:      boolPtr(false),
	})
	if err != nil {
		t.Fatalf("connect hop2: %v", err)
	}

	h1Before := hop1Hits.Load()
	resp2, err := client.Get("http://198.51.100.99:80/")
	if err != nil {
		t.Fatalf("http via hop2 failed: %v", err)
	}
	_, _ = io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()

	if hop1Hits.Load() != h1Before || hop2Hits.Load() == 0 {
		t.Fatalf("expected post-swap traffic via hop2 only, got hop1=%d (was %d) hop2=%d", hop1Hits.Load(), h1Before, hop2Hits.Load())
	}
}

func TestHotSwapWithKeepAliveAndProber(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer targetSrv.Close()
	targetAddr := targetSrv.Listener.Addr().String()

	var hop1Hits, hop2Hits atomic.Int64
	hop1Port, closeHop1 := startTestSocks5Server(t, nil, func() { hop1Hits.Add(1) })
	defer closeHop1()
	hop2Port, closeHop2 := startTestSocks5Server(t, nil, func() { hop2Hits.Add(1) })
	defer closeHop2()
	mainPort, closeMain := startTestSocks5Server(t, map[string]string{
		"198.51.100.99": targetAddr,
	}, nil)
	defer closeMain()

	mainURI := fmt.Sprintf("socks://127.0.0.1:%d#Main", mainPort)
	hop1, _, _ := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Hop1", hop1Port))
	hop2, _, _ := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Hop2", hop2Port))

	proxyPort := allocFreePort(t)

	eng := New()
	defer eng.Close()

	_, err := eng.Connect(model.ConnectRequest{
		ChainID:       hop1.ID,
		Hop:           hop1,
		MainConfigURI: mainURI,
		Mode:          model.ModeLocalProxy,
		HttpPort:      proxyPort,
		AllowLan:      boolPtr(false),
	})
	if err != nil {
		t.Fatalf("connect hop1: %v", err)
	}

	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))

	// Open a persistent HTTP CONNECT tunnel through hop1 (just like browsers do for HTTPS)
	tunnelConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", proxyPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial proxy for CONNECT: %v", err)
	}
	defer tunnelConn.Close()
	_, _ = io.WriteString(tunnelConn, "CONNECT 198.51.100.99:80 HTTP/1.1\r\nHost: 198.51.100.99:80\r\n\r\n")
	connBuf := make([]byte, 512)
	_ = tunnelConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := tunnelConn.Read(connBuf)
	if err != nil || !strings.Contains(string(connBuf[:n]), "200") {
		t.Fatalf("CONNECT handshake failed: n=%d err=%v resp=%q", n, err, string(connBuf[:n]))
	}
	_, _ = io.WriteString(tunnelConn, "GET / HTTP/1.1\r\nHost: 198.51.100.99\r\nConnection: keep-alive\r\n\r\n")
	_ = tunnelConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err = tunnelConn.Read(connBuf)
	if err != nil || !strings.Contains(string(connBuf[:n]), "ok") {
		t.Fatalf("GET inside CONNECT failed: n=%d err=%v resp=%q", n, err, string(connBuf[:n]))
	}
	if hop1Hits.Load() == 0 || hop2Hits.Load() != 0 {
		t.Fatalf("expected CONNECT tunnel on hop1 only, got hop1=%d hop2=%d", hop1Hits.Load(), hop2Hits.Load())
	}

	// Simulate running a scan (which creates and closes a Prober) while connected, then swap to hop2
	prober, err := xraywrap.NewProber("")
	if err != nil {
		t.Fatalf("NewProber failed: %v", err)
	}
	_ = prober.Close()

	_, err = eng.Connect(model.ConnectRequest{
		ChainID:       hop2.ID,
		Hop:           hop2,
		MainConfigURI: mainURI,
		Mode:          model.ModeLocalProxy,
		HttpPort:      proxyPort,
		AllowLan:      boolPtr(false),
	})
	if err != nil {
		t.Fatalf("connect hop2 after prober: %v", err)
	}

	// The old persistent CONNECT tunnel on hop1 must be interrupted so pooled client connections cannot stick to hop1
	_, _ = io.WriteString(tunnelConn, "GET / HTTP/1.1\r\nHost: 198.51.100.99\r\nConnection: keep-alive\r\n\r\n")
	_ = tunnelConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := tunnelConn.Read(connBuf); err == nil {
		t.Fatal("expected old CONNECT tunnel to close after bridge hot-swap, but it remained open")
	}

	// A fresh request after Prober + hot-swap must succeed and route 100% through hop2
	h1Before := hop1Hits.Load()
	freshClient := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Proxy:             http.ProxyURL(proxyURL),
		},
	}
	resp, err := freshClient.Get("http://198.51.100.99:80/")
	if err != nil {
		t.Fatalf("freshClient after prober + swap failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK after prober + swap, got %d", resp.StatusCode)
	}
	if hop1Hits.Load() != h1Before || hop2Hits.Load() == 0 {
		t.Fatalf("expected post-swap request through hop2 only, got hop1=%d (was %d) hop2=%d", hop1Hits.Load(), h1Before, hop2Hits.Load())
	}
}

func TestStartScanWhileConnectedToDeadBridgeUsesDirectConnection(t *testing.T) {
	// Start an unreachable hop endpoint so the connected local proxy cannot tunnel outbound.
	deadHopLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dead hop: %v", err)
	}
	deadHopPort := deadHopLn.Addr().(*net.TCPAddr).Port
	_ = deadHopLn.Close()

	hopURI := fmt.Sprintf("vless://11111111-1111-1111-1111-111111111111@127.0.0.1:%d?encryption=none&type=raw#DeadHop", deadHopPort)
	hopNode, _, ok := parser.ParseURI(hopURI)
	if !ok {
		t.Fatal("failed to parse dead hop URI")
	}

	// Pick a free port for the engine proxy
	proxyPort := allocFreePort(t)

	eng := New()
	defer eng.Close()

	st, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hopNode.ID,
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: proxyPort,
		AllowLan: boolPtr(false),
	})
	if err != nil || !st.Connected {
		t.Fatalf("Connect failed: st=%+v err=%v", st, err)
	}

	// Serve config list directly on localhost (simulating reachable upstream internet)
	srcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "vless://22222222-2222-2222-2222-222222222222@127.0.0.1:1?encryption=none&type=raw#Cfg1\n")
	}))
	defer srcSrv.Close()

	_, evCh := eng.Subscribe()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := eng.StartScan(ctx, model.ScanRequest{
		MainConfigURI: model.TestCloudflareURI,
		SourceURL:    srcSrv.URL + "/exec",
		TcpTimeoutMs: 400,
	}); err != nil {
		t.Fatalf("StartScan failed: %v", err)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-deadline:
			prog, _ := eng.ScanSnapshot()
			t.Fatalf("timed out waiting for scan progress after fetch; last=%+v", prog)
		case ev := <-evCh:
			if ev.Type != "progress" {
				continue
			}
			prog, ok := ev.Payload.(model.ScanProgress)
			if !ok {
				continue
			}
			if prog.Phase == "error" {
				t.Fatalf("expected fetch to bypass dead bridge and succeed, got error: %s", prog.Error)
			}
			if prog.TotalUnique > 0 {
				eng.StopScan()
				return
			}
		}
	}
}

func TestStatsLoopReportsBandwidthRate(t *testing.T) {
	payload := strings.Repeat("a", 64*1024)
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	}))
	defer targetSrv.Close()
	targetAddr := targetSrv.Listener.Addr().String()

	hopPort, closeHop := startTestSocks5Server(t, nil, nil)
	defer closeHop()
	mainPort, closeMain := startTestSocks5Server(t, map[string]string{
		"198.51.100.99": targetAddr,
	}, nil)
	defer closeMain()

	mainURI := fmt.Sprintf("socks://127.0.0.1:%d#Main", mainPort)
	hop, _, ok := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Hop1", hopPort))
	if !ok {
		t.Fatal("parse hop")
	}

	proxyPort := allocFreePort(t)

	eng := New()
	defer eng.Close()

	_, evCh := eng.Subscribe()
	if _, err := eng.Connect(model.ConnectRequest{
		ChainID:       hop.ID,
		Hop:           hop,
		MainConfigURI: mainURI,
		Mode:          model.ModeLocalProxy,
		HttpPort:      proxyPort,
		AllowLan:      boolPtr(false),
	}); err != nil {
		t.Fatalf("connect failed: %v", err)
	}

	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Proxy:             http.ProxyURL(proxyURL),
		},
	}
	resp, err := client.Get("http://198.51.100.99:80/")
	if err != nil {
		t.Fatalf("http get failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	deadline := time.After(4 * time.Second)
	for {
		select {
		case <-deadline:
			st := eng.Status()
			t.Fatalf("timed out waiting for non-zero bandwidth rate; last status=%+v", st)
		case ev := <-evCh:
			if ev.Type != "status" {
				continue
			}
			st, ok := ev.Payload.(model.EngineStatus)
			if !ok {
				continue
			}
			if st.DownlinkBytesPerSec > 0 && st.UplinkBytesPerSec > 0 {
				return
			}
		}
	}
}

type fakeTunManager struct {
	mu            sync.Mutex
	elevated      bool
	healthErr     error
	prepareErr    error
	teardownCount int
}

func (f *fakeTunManager) IsElevated() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.elevated
}

func (f *fakeTunManager) PrepareBeforeStart(tunName string, tunFD int) (int32, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prepareErr != nil {
		return 0, "", f.prepareErr
	}
	return 0, "", nil
}

func (f *fakeTunManager) ConfigureAfterStart(tunName string, hopIP string, dnsServer string) error {
	return nil
}

func (f *fakeTunManager) UpdateHopRoute(hopIP string) error { return nil }

func (f *fakeTunManager) Teardown() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.teardownCount++
	return nil
}

func (f *fakeTunManager) VerifyTunnelHealth() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.healthErr
}

func (f *fakeTunManager) PhysicalInterfaceIndex() uint32 { return 0 }
func (f *fakeTunManager) DirectSocketMark() int32        { return 0 }

func TestAppKillSwitchBlackholeFailClosedAndDisarm(t *testing.T) {
	hopNode, _, ok := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	if !ok {
		t.Fatal("parse hop")
	}

	proxyPort := allocFreePort(t)

	// Start a real local HTTP server to verify blackhole mode NEVER forwards to real/target internet
	var directHits atomic.Int64
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		_, _ = io.WriteString(w, "leaked")
	}))
	defer targetSrv.Close()

	fakeTun := &fakeTunManager{
		elevated:   true,
		prepareErr: fmt.Errorf("mock prepare failure"),
	}
	eng := New()
	eng.tunMgr = fakeTun
	defer eng.Close()

	// 1. Initial Connect failure when not previously connected must NOT lock kill switch
	st, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hopNode.ID,
		Hop:      hopNode,
		Mode:     model.ModeTun,
		HttpPort: proxyPort,
		AllowLan: boolPtr(false),
	})
	if err == nil {
		t.Fatal("expected initial connect error")
	}
	if st.KillSwitchActive || st.KillSwitchLocked {
		t.Fatalf("expected kill switch inactive after failed initial connect, got %+v", st)
	}

	// 2. Connect in ModeLocalProxy -> KillSwitchActive=true, KillSwitchLocked=false
	st, err = eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hopNode.ID,
		Hop:      hopNode,
		Mode:     model.ModeLocalProxy,
		HttpPort: proxyPort,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("connect local_proxy failed: %v", err)
	}
	if !st.Connected || !st.KillSwitchActive || st.KillSwitchLocked {
		t.Fatalf("expected active kill switch while connected, got %+v", st)
	}

	// 3. Reconnect from active session into ModeTun that fails -> engages blackhole KillSwitchLocked
	stFail, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hopNode.ID,
		Hop:      hopNode,
		Mode:     model.ModeTun,
		HttpPort: proxyPort,
		AllowLan: boolPtr(false),
	})
	if err == nil {
		t.Fatal("expected reconnect error into mock failing TUN")
	}
	if stFail.Connected || !stFail.KillSwitchLocked || !stFail.KillSwitchActive {
		t.Fatalf("expected app blackhole kill switch locked on failed reconnect, got %+v", stFail)
	}

	// Proxy port must STILL be open and actively blackholing requests (never leaking to targetSrv)
	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Proxy:             http.ProxyURL(proxyURL),
		},
	}
	if resp, reqErr := client.Get("http://198.51.100.99:80/"); reqErr == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected blackhole kill switch to reject proxied traffic with error or 503, got status %d", resp.StatusCode)
		}
	}
	if resp, reqErr := client.Get(targetSrv.URL); reqErr == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected blackhole kill switch to reject direct URL with error or 503, got status %d", resp.StatusCode)
		}
	}
	if directHits.Load() != 0 {
		t.Fatalf("expected zero leaked hits to targetSrv, got %d", directHits.Load())
	}

	// 4. Watchdog drop in ModeTun tears down TUN routes (doesn't kill PC network) & locks blackhole
	fakeTun.mu.Lock()
	fakeTun.prepareErr = nil
	fakeTun.mu.Unlock()
	_, evCh := eng.Subscribe()
	eng.mu.Lock()
	fakeTun.mu.Lock()
	fakeTun.healthErr = fmt.Errorf("wintun adapter missing")
	fakeTun.mu.Unlock()
	eng.status.Connected = true
	eng.status.Mode = model.ModeTun
	eng.mu.Unlock()

	// Note: startStatsLoopLocked isn't running on blackholeInst, so start it to test watchdog path
	eng.mu.Lock()
	eng.startStatsLoopLocked()
	eng.mu.Unlock()

	deadline := time.After(5 * time.Second)
	gotWatchdogLock := false
	for !gotWatchdogLock {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for watchdog app kill switch lock; status=%+v", eng.Status())
		case ev := <-evCh:
			if ev.Type != "status" {
				continue
			}
			s, ok := ev.Payload.(model.EngineStatus)
			if ok && !s.Connected && s.KillSwitchLocked && s.KillSwitchActive {
				gotWatchdogLock = true
			}
		}
	}
	fakeTun.mu.Lock()
	td := fakeTun.teardownCount
	fakeTun.mu.Unlock()
	if td == 0 {
		t.Fatal("expected TUN routes to be torn down on interruption so rest of PC network stays usable")
	}

	// 5. Explicit Disconnect disarms kill switch cleanly and closes blackhole listener
	stOff := eng.Disconnect()
	if stOff.KillSwitchActive || stOff.KillSwitchLocked || stOff.Connected {
		t.Fatalf("expected clean disarm after Disconnect, got %+v", stOff)
	}
}

type fakeSysProxyManager struct {
	mu      sync.Mutex
	actions []string
	enabled bool
	port    int
}

func (f *fakeSysProxyManager) Set(httpPort, socksPort int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enabled = true
	f.port = httpPort
	f.actions = append(f.actions, fmt.Sprintf("set:%d", httpPort))
	return nil
}

func (f *fakeSysProxyManager) Clear() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.enabled {
		return nil
	}
	f.enabled = false
	f.port = 0
	f.actions = append(f.actions, "clear")
	return nil
}

func (f *fakeSysProxyManager) SystemProxyForURL(targetURL *url.URL) *url.URL {
	return nil
}

type countingSysProxyManager struct {
	mu         sync.Mutex
	setCalls   int
	clearCalls int
	actions    []string
}

func (c *countingSysProxyManager) Set(httpPort, socksPort int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setCalls++
	c.actions = append(c.actions, fmt.Sprintf("set:%d", httpPort))
	return nil
}

func (c *countingSysProxyManager) Clear() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearCalls++
	c.actions = append(c.actions, "clear")
	return nil
}

func (c *countingSysProxyManager) SystemProxyForURL(targetURL *url.URL) *url.URL {
	return nil
}

func allocFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral: %v", err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return p
}

func TestModeLocalProxyNeverCallsSysProxyClearOrSet(t *testing.T) {
	hop1, _, _ := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	hop2, _, _ := parser.ParseURI("vless://22222222-2222-2222-2222-222222222222@198.51.100.20:8443?security=tls&type=ws#Hop2")
	port := allocFreePort(t)

	sp := &countingSysProxyManager{}
	eng := New()
	eng.sysProxy = sp
	defer eng.Close()

	// 1. Connect in ModeLocalProxy
	if _, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	}); err != nil {
		t.Fatalf("Connect local_proxy failed: %v", err)
	}

	// 2. Hot-swap bridge in ModeLocalProxy
	if _, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop2.ID,
		Hop:      hop2,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	}); err != nil {
		t.Fatalf("Hot-swap local_proxy failed: %v", err)
	}

	// 3. Interrupt into in-place kill switch, then recover back to ModeLocalProxy
	eng.mu.Lock()
	eng.enterAppKillSwitchLocked(model.ModeLocalProxy, port, false, "simulated interrupt")
	eng.mu.Unlock()

	if st := eng.Status(); st.Connected || !st.KillSwitchLocked {
		t.Fatalf("expected KillSwitchLocked after interrupt, got %+v", st)
	}
	if _, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	}); err != nil {
		t.Fatalf("Recover from kill switch failed: %v", err)
	}
	if st := eng.Status(); !st.Connected || st.KillSwitchLocked {
		t.Fatalf("expected Connected after recovery, got %+v", st)
	}

	// 4. Disconnect
	eng.Disconnect()

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.setCalls != 0 || sp.clearCalls != 0 {
		t.Fatalf("ModeLocalProxy must never touch OS system proxy, got set=%d clear=%d actions=%v", sp.setCalls, sp.clearCalls, sp.actions)
	}
}

func TestModeSystemProxyKeepsProxyArmedAcrossPortChangeAndClearsOnLocalMode(t *testing.T) {
	hop1, _, _ := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	p1 := allocFreePort(t)
	p2 := allocFreePort(t)

	sp := &fakeSysProxyManager{}
	eng := New()
	eng.sysProxy = sp
	defer eng.Close()

	if _, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeSystemProxy,
		HttpPort: p1,
		AllowLan: boolPtr(false),
	}); err != nil {
		t.Fatalf("Connect p1 failed: %v", err)
	}

	// Change port while staying in ModeSystemProxy -> must NOT flash Clear() before Set(p2)
	if _, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeSystemProxy,
		HttpPort: p2,
		AllowLan: boolPtr(false),
	}); err != nil {
		t.Fatalf("Connect p2 failed: %v", err)
	}

	// Switch to ModeLocalProxy -> should clear Chori's own system proxy
	if _, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeLocalProxy,
		HttpPort: p2,
		AllowLan: boolPtr(false),
	}); err != nil {
		t.Fatalf("Switch to local_proxy failed: %v", err)
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	want := []string{fmt.Sprintf("set:%d", p1), fmt.Sprintf("set:%d", p2), "clear"}
	if strings.Join(sp.actions, ",") != strings.Join(want, ",") {
		t.Fatalf("unexpected sysproxy transitions: got %v, want %v", sp.actions, want)
	}
}

func TestHotSwapConcurrentTrafficZeroMissingOutboundErrors(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer targetSrv.Close()
	targetAddr := targetSrv.Listener.Addr().String()

	hop1Port, closeHop1 := startTestSocks5Server(t, nil, nil)
	defer closeHop1()
	hop2Port, closeHop2 := startTestSocks5Server(t, nil, nil)
	defer closeHop2()
	mainPort, closeMain := startTestSocks5Server(t, map[string]string{
		"198.51.100.99": targetAddr,
	}, nil)
	defer closeMain()

	mainURI := fmt.Sprintf("socks://127.0.0.1:%d#Main", mainPort)
	hop1, _, _ := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Hop1", hop1Port))
	hop2, _, _ := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Hop2", hop2Port))
	proxyPort := allocFreePort(t)

	eng := New()
	defer eng.Close()

	if _, err := eng.Connect(model.ConnectRequest{
		ChainID:       hop1.ID,
		Hop:           hop1,
		MainConfigURI: mainURI,
		Mode:          model.ModeLocalProxy,
		HttpPort:      proxyPort,
		AllowLan:      boolPtr(false),
	}); err != nil {
		t.Fatalf("initial connect failed: %v", err)
	}

	// Verify outbound.Manager never loses "proxy" or "hop" handlers during rapid swaps.
	ohm := eng.xrayInst.GetFeature(outbound.ManagerType()).(outbound.Manager)
	var missingSlot atomic.Int64
	stopCheck := make(chan struct{})
	var checkWG sync.WaitGroup
	checkWG.Add(1)
	go func() {
		defer checkWG.Done()
		for {
			select {
			case <-stopCheck:
				return
			default:
				if ohm.GetHandler("proxy") == nil || ohm.GetHandler("hop") == nil {
					missingSlot.Add(1)
				}
			}
		}
	}()

	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Proxy:             http.ProxyURL(proxyURL),
		},
	}

	for i := 0; i < 10; i++ {
		targetHop := hop2
		if i%2 == 1 {
			targetHop = hop1
		}
		if _, err := eng.Connect(model.ConnectRequest{
			ChainID:       targetHop.ID,
			Hop:           targetHop,
			MainConfigURI: mainURI,
			Mode:          model.ModeLocalProxy,
			HttpPort:      proxyPort,
			AllowLan:      boolPtr(false),
		}); err != nil {
			close(stopCheck)
			checkWG.Wait()
			t.Fatalf("swap %d failed: %v", i, err)
		}

		// Immediately after each swap, requests must succeed with zero gap.
		resp, err := client.Get("http://198.51.100.99:80/")
		if err != nil {
			close(stopCheck)
			checkWG.Wait()
			t.Fatalf("post-swap %d request failed: %v", i, err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			close(stopCheck)
			checkWG.Wait()
			t.Fatalf("post-swap %d unexpected status %d", i, resp.StatusCode)
		}
	}
	close(stopCheck)
	checkWG.Wait()

	if missed := missingSlot.Load(); missed != 0 {
		t.Fatalf("expected outbound.Manager to keep proxy/hop registered continuously, missed %d times", missed)
	}
}

func TestDirectCdnConnectAndHotSwapWithBridge(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer targetSrv.Close()
	targetAddr := targetSrv.Listener.Addr().String()

	var cdnHits, hopHits atomic.Int64
	cdnPort, closeCdn := startTestSocks5Server(t, map[string]string{
		"198.51.100.99": targetAddr,
	}, func() { cdnHits.Add(1) })
	defer closeCdn()
	hopPort, closeHop := startTestSocks5Server(t, nil, func() { hopHits.Add(1) })
	defer closeHop()
	mainPort, closeMain := startTestSocks5Server(t, map[string]string{
		"198.51.100.99": targetAddr,
	}, nil)
	defer closeMain()

	cdnNode, _, ok := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Cloudflare-Test", cdnPort))
	if !ok {
		t.Fatal("parse cdn node")
	}
	hopNode, _, ok := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#BridgeHop", hopPort))
	if !ok {
		t.Fatal("parse hop node")
	}
	mainURI := fmt.Sprintf("socks://127.0.0.1:%d#MainExit", mainPort)
	proxyPort := allocFreePort(t)

	eng := New()
	defer eng.Close()

	// 1. Connect in Direct CDN mode (no MainConfigURI chaining)
	st, err := eng.Connect(model.ConnectRequest{
		ChainID:  cdnNode.ID,
		Hop:      cdnNode,
		Mode:     model.ModeLocalProxy,
		Direct:   true,
		HttpPort: proxyPort,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("direct CDN connect failed: %v", err)
	}
	if !st.Connected || st.ActiveChainID != cdnNode.ID {
		t.Fatalf("unexpected CDN connect status: %+v", st)
	}
	instBefore := eng.xrayInst

	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
	client := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Proxy:             http.ProxyURL(proxyURL),
		},
	}

	resp1, err := client.Get("http://198.51.100.99:80/")
	if err != nil {
		t.Fatalf("http via direct CDN failed: %v", err)
	}
	_, _ = io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if cdnHits.Load() == 0 || hopHits.Load() != 0 {
		t.Fatalf("expected traffic through CDN only, got cdn=%d hop=%d", cdnHits.Load(), hopHits.Load())
	}

	// 2. Hot-swap from Direct CDN to Bridge chain
	st2, err := eng.Connect(model.ConnectRequest{
		ChainID:       hopNode.ID,
		Hop:           hopNode,
		MainConfigURI: mainURI,
		Mode:          model.ModeLocalProxy,
		Direct:        false,
		HttpPort:      proxyPort,
		AllowLan:      boolPtr(false),
	})
	if err != nil {
		t.Fatalf("hot-swap CDN -> Bridge failed: %v", err)
	}
	if eng.xrayInst != instBefore {
		t.Fatal("expected hot-swap CDN -> Bridge to keep same Xray instance")
	}
	if !st2.Connected || st2.ActiveChainID != hopNode.ID {
		t.Fatalf("unexpected status after swap to bridge: %+v", st2)
	}

	cdnBefore := cdnHits.Load()
	resp2, err := client.Get("http://198.51.100.99:80/")
	if err != nil {
		t.Fatalf("http via Bridge after swap failed: %v", err)
	}
	_, _ = io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if cdnHits.Load() != cdnBefore || hopHits.Load() == 0 {
		t.Fatalf("expected traffic through Bridge only, got cdn=%d (was %d) hop=%d", cdnHits.Load(), cdnBefore, hopHits.Load())
	}

	// 3. Hot-swap back from Bridge to Direct CDN
	st3, err := eng.Connect(model.ConnectRequest{
		ChainID:  cdnNode.ID,
		Hop:      cdnNode,
		Mode:     model.ModeLocalProxy,
		Direct:   true,
		HttpPort: proxyPort,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("hot-swap Bridge -> CDN failed: %v", err)
	}
	if eng.xrayInst != instBefore || !st3.Connected || st3.ActiveChainID != cdnNode.ID {
		t.Fatalf("unexpected status after swap back to CDN: %+v", st3)
	}

	hopBefore := hopHits.Load()
	resp3, err := client.Get("http://198.51.100.99:80/")
	if err != nil {
		t.Fatalf("http via direct CDN after swap back failed: %v", err)
	}
	_, _ = io.ReadAll(resp3.Body)
	_ = resp3.Body.Close()
	if hopHits.Load() != hopBefore || cdnHits.Load() <= cdnBefore {
		t.Fatalf("expected traffic back through CDN only, got cdn=%d hop=%d (was %d)", cdnHits.Load(), hopHits.Load(), hopBefore)
	}
}

func TestDirectFragmentConnectAndHotSwapBetweenTCPAndTLS(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "fragment-ok")
	}))
	defer targetSrv.Close()
	targetAddr := targetSrv.Listener.Addr().String()

	var proxy1Hits, proxy2Hits atomic.Int64
	p1Port, closeP1 := startTestSocks5Server(t, map[string]string{
		"198.51.100.88": targetAddr,
	}, func() { proxy1Hits.Add(1) })
	defer closeP1()
	p2Port, closeP2 := startTestSocks5Server(t, map[string]string{
		"198.51.100.88": targetAddr,
	}, func() { proxy2Hits.Add(1) })
	defer closeP2()

	tcpFragNode, _, _ := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#TCPFrag", p1Port))
	tcpFragNode.ID = "frag-tcp-tlshello-10-20-1-3"
	tcpFragNode.Fragment = &model.FragmentConfig{
		Layer:    "tcp",
		Packets:  "tlshello",
		Length:   "10-20",
		Interval: "1-3",
	}

	tlsFragNode, _, _ := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#TLSFrag", p2Port))
	tlsFragNode.ID = "frag-tls-sni-split"
	tlsFragNode.SNI = "game.exmpl.test"
	tlsFragNode.Fragment = &model.FragmentConfig{
		Layer:   "tls",
		TLSMode: "sni_split",
	}

	proxyPort := allocFreePort(t)

	eng := New()
	defer eng.Close()

	// 1. Connect via TLS-layer fragment node (Direct=true, wrapped freedom hop)
	st, err := eng.Connect(model.ConnectRequest{
		ChainID:  tlsFragNode.ID,
		Hop:      tlsFragNode,
		Mode:     model.ModeLocalProxy,
		Direct:   true,
		HttpPort: proxyPort,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("TLS fragment connect failed: %v", err)
	}
	if !st.Connected || st.ActiveChainID != tlsFragNode.ID {
		t.Fatalf("unexpected TLS fragment status: %+v", st)
	}
	instBefore := eng.xrayInst

	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
	client := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Proxy:             http.ProxyURL(proxyURL),
		},
	}

	resp1, err := client.Get("http://198.51.100.88:80/")
	if err != nil {
		t.Fatalf("http via TLS fragment failed: %v", err)
	}
	_, _ = io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if proxy2Hits.Load() == 0 {
		t.Fatalf("expected traffic through TLS fragment proxy, got 0 hits")
	}

	// 2. Hot-swap to TCP-layer fragment node
	st2, err := eng.Connect(model.ConnectRequest{
		ChainID:  tcpFragNode.ID,
		Hop:      tcpFragNode,
		Mode:     model.ModeLocalProxy,
		Direct:   true,
		HttpPort: proxyPort,
		AllowLan: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("hot-swap TLS -> TCP fragment failed: %v", err)
	}
	if eng.xrayInst != instBefore || !st2.Connected || st2.ActiveChainID != tcpFragNode.ID {
		t.Fatalf("unexpected status after swap to TCP fragment: %+v", st2)
	}

	p2Before := proxy2Hits.Load()
	resp2, err := client.Get("http://198.51.100.88:80/")
	if err != nil {
		t.Fatalf("http via TCP fragment after swap failed: %v", err)
	}
	_, _ = io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if proxy1Hits.Load() == 0 || proxy2Hits.Load() != p2Before {
		t.Fatalf("expected traffic via TCP fragment only, p1=%d p2=%d (was %d)", proxy1Hits.Load(), proxy2Hits.Load(), p2Before)
	}
}

func TestChainedBridgeDomainTargetDoesNotDeadlockAndReconnectsCleanly(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "bridge-domain-ok")
	}))
	defer targetSrv.Close()
	targetAddr := targetSrv.Listener.Addr().String()

	// Chain simulates: local proxy (2020) -> "proxy" (SOCKS with DOMAIN address
	// "main-exit.invalid", mimicking tonami.exmpl.test) -> "hop" (SOCKS bridge).
	// Before the fix, "hop" had targetStrategy=UseIPv4, which caused
	// LookupForIP("main-exit.invalid") -> dns-module -> "proxy" -> "hop" ->
	// re-entrant singleflight deadlock (8s stall/failure).
	var mainHits, hopHits atomic.Int64
	mainPort, closeMain := startTestSocks5Server(t, map[string]string{
		"198.51.100.77": targetAddr,
	}, func() { mainHits.Add(1) })
	defer closeMain()

	hopPort, closeHop := startTestSocks5Server(t, map[string]string{
		"main-exit.invalid": fmt.Sprintf("127.0.0.1:%d", mainPort),
	}, func() { hopHits.Add(1) })
	defer closeHop()

	hopNode, reason, ok := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#HopBridge", hopPort))
	if !ok {
		t.Fatalf("parse hop node failed: %s", reason)
	}
	hopNode.ID = "bridge-test"

	mainURI := fmt.Sprintf("socks://main-exit.invalid:%d#MainDomain", mainPort)

	proxyPort := allocFreePort(t)

	eng := New()
	defer eng.Close()

	for round := 0; round < 3; round++ {
		start := time.Now()
		st, err := eng.Connect(model.ConnectRequest{
			ChainID:       fmt.Sprintf("chain-round-%d", round),
			Hop:           hopNode,
			MainConfigURI: mainURI,
			Mode:          model.ModeLocalProxy,
			HttpPort:      proxyPort,
			AllowLan:      boolPtr(false),
		})
		if err != nil {
			t.Fatalf("round %d connect failed: %v", round, err)
		}
		if !st.Connected {
			t.Fatalf("round %d expected connected status, got %+v", round, st)
		}

		proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
		client := &http.Client{
			Timeout: 3 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				Proxy:             http.ProxyURL(proxyURL),
			},
		}
		resp, err := client.Get("http://198.51.100.77:80/")
		if err != nil {
			t.Fatalf("round %d traffic via chained bridge failed in %v: %v", round, time.Since(start), err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != "bridge-domain-ok" {
			t.Fatalf("round %d unexpected response %q", round, string(body))
		}
		if elapsed := time.Since(start); elapsed >= 3*time.Second {
			t.Fatalf("round %d took %v (suspected singleflight DNS stall)", round, elapsed)
		}
		if logs := eng.RecentLogs(); logs == nil {
			t.Fatalf("round %d expected non-nil RecentLogs slice", round)
		}

		dis := eng.Disconnect()
		if dis.Connected {
			t.Fatalf("round %d expected disconnected after Disconnect, got %+v", round, dis)
		}
	}

	if hopHits.Load() < 3 || mainHits.Load() < 3 {
		t.Fatalf("expected at least 3 hits on both hop and main across reconnect rounds, got hop=%d main=%d", hopHits.Load(), mainHits.Load())
	}
}

type reconcilingSysProxyManager struct {
	mu           sync.Mutex
	osEnabled    bool
	osPort       int
	actions      []string
	reconcileLog []string
}

func (r *reconcilingSysProxyManager) Set(httpPort, socksPort int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.osEnabled = true
	r.osPort = httpPort
	r.actions = append(r.actions, fmt.Sprintf("set:%d", httpPort))
	return nil
}

func (r *reconcilingSysProxyManager) Clear() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.actions = append(r.actions, "clear")
	return nil
}

func (r *reconcilingSysProxyManager) ReconcileStartup(expectSystemProxy bool, proxyPort int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reconcileLog = append(r.reconcileLog, fmt.Sprintf("%v:%d", expectSystemProxy, proxyPort))
	if expectSystemProxy {
		r.osEnabled = true
		r.osPort = proxyPort
		return nil
	}
	if r.osEnabled && r.osPort == proxyPort {
		r.osEnabled = false
		r.osPort = 0
	}
	return nil
}

func (r *reconcilingSysProxyManager) SystemProxyForURL(_ *url.URL) *url.URL {
	return nil
}

func TestShutdownAndLocalModeRemoveMatchingPortSystemProxy(t *testing.T) {
	hop1, _, _ := parser.ParseURI("vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?security=tls&type=ws#Hop1")
	port := allocFreePort(t)

	// 1. Connecting in ModeLocalProxy clears a leftover OS system proxy on the same port.
	sp := &reconcilingSysProxyManager{osEnabled: true, osPort: port}
	eng := New()
	eng.sysProxy = sp
	defer eng.Close()

	if _, err := eng.Connect(model.ConnectRequest{
		MainConfigURI: model.TestCloudflareURI,
		ChainID:  hop1.ID,
		Hop:      hop1,
		Mode:     model.ModeLocalProxy,
		HttpPort: port,
		AllowLan: boolPtr(false),
	}); err != nil {
		t.Fatalf("Connect local_proxy failed: %v", err)
	}
	sp.mu.Lock()
	if sp.osEnabled {
		sp.mu.Unlock()
		t.Fatal("expected Connect in ModeLocalProxy to remove OS system proxy matching port")
	}
	sp.mu.Unlock()

	// 2. ReconcileStartupProxy(false, port) while connected in ModeLocalProxy still clears matching proxy.
	sp.mu.Lock()
	sp.osEnabled = true
	sp.osPort = port
	sp.mu.Unlock()
	if err := eng.ReconcileStartupProxy(false, port); err != nil {
		t.Fatalf("ReconcileStartupProxy failed: %v", err)
	}
	sp.mu.Lock()
	if sp.osEnabled {
		sp.mu.Unlock()
		t.Fatal("expected ReconcileStartupProxy(false) while in ModeLocalProxy to clear matching OS proxy")
	}
	sp.mu.Unlock()

	// 3. Shutdown(port) while disconnected removes matching OS proxy, but preserves another port.
	eng.Disconnect()
	sp.mu.Lock()
	sp.osEnabled = true
	sp.osPort = port
	sp.mu.Unlock()
	eng.Shutdown(port)
	sp.mu.Lock()
	if sp.osEnabled {
		sp.mu.Unlock()
		t.Fatal("expected Shutdown(port) to remove matching OS system proxy")
	}
	sp.osEnabled = true
	sp.osPort = port + 1
	sp.mu.Unlock()
	eng.Shutdown(port)
	sp.mu.Lock()
	if !sp.osEnabled || sp.osPort != port+1 {
		sp.mu.Unlock()
		t.Fatal("expected Shutdown(port) not to touch OS system proxy on a different port")
	}
	sp.mu.Unlock()
}

func TestConnectAndHotSwapKeepScanRunning(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer targetSrv.Close()
	targetAddr := targetSrv.Listener.Addr().String()

	var hop1Hits, hop2Hits atomic.Int64
	hop1Port, closeHop1 := startTestSocks5Server(t, nil, func() { hop1Hits.Add(1) })
	defer closeHop1()
	hop2Port, closeHop2 := startTestSocks5Server(t, nil, func() { hop2Hits.Add(1) })
	defer closeHop2()
	mainPort, closeMain := startTestSocks5Server(t, map[string]string{
		"198.51.100.99": targetAddr,
	}, nil)
	defer closeMain()

	mainURI := fmt.Sprintf("socks://127.0.0.1:%d#Main", mainPort)
	hop1, _, _ := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Hop1", hop1Port))
	hop2, _, _ := parser.ParseURI(fmt.Sprintf("socks://127.0.0.1:%d#Hop2", hop2Port))

	var rawBuilder strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&rawBuilder, "vless://22222222-2222-2222-2222-2222222222%02d@192.0.2.%d:443?encryption=none&type=raw#Slow%d\n", i, i, i)
	}

	eng := New()
	defer eng.Close()

	if err := eng.StartScan(context.Background(), model.ScanRequest{
		MainConfigURI:  mainURI,
		RawContent:     rawBuilder.String(),
		TcpConcurrency: 1,
		TcpTimeoutMs:   2000,
	}); err != nil {
		t.Fatalf("StartScan failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if prog, _ := eng.ScanSnapshot(); prog.Running && prog.Phase == "prefilter" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if prog, _ := eng.ScanSnapshot(); !prog.Running {
		t.Fatalf("expected scan to be running, got phase=%q", prog.Phase)
	}

	proxyPort := allocFreePort(t)
	st1, err := eng.Connect(model.ConnectRequest{
		ChainID:       hop1.ID,
		Hop:           hop1,
		MainConfigURI: mainURI,
		Mode:          model.ModeLocalProxy,
		HttpPort:      proxyPort,
		AllowLan:      boolPtr(false),
	})
	if err != nil || !st1.Connected {
		t.Fatalf("initial Connect during scan failed: st=%+v err=%v", st1, err)
	}
	if prog, _ := eng.ScanSnapshot(); !prog.Running {
		t.Fatalf("expected scan to stay running after Connect, got phase=%q running=%v", prog.Phase, prog.Running)
	}

	instBefore := eng.xrayInst

	// Hot-swap to hop2 while scan is still running.
	st2, err := eng.Connect(model.ConnectRequest{
		ChainID:       hop2.ID,
		Hop:           hop2,
		MainConfigURI: mainURI,
		Mode:          model.ModeLocalProxy,
		HttpPort:      proxyPort,
		AllowLan:      boolPtr(false),
	})
	if err != nil || !st2.Connected || st2.ActiveChainID != hop2.ID {
		t.Fatalf("hot-swap during scan failed: st=%+v err=%v", st2, err)
	}
	if eng.xrayInst != instBefore {
		t.Fatal("expected hot-swap during scan to keep the same Xray instance alive")
	}
	if prog, _ := eng.ScanSnapshot(); !prog.Running {
		t.Fatalf("expected scan to stay running after hot-swap, got phase=%q running=%v", prog.Phase, prog.Running)
	}

	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
	client := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Proxy:             http.ProxyURL(proxyURL),
		},
	}
	resp, err := client.Get("http://198.51.100.99:80/")
	if err != nil {
		t.Fatalf("http via hot-swapped hop2 failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if hop2Hits.Load() == 0 {
		t.Fatalf("expected traffic through hop2 after hot-swap, got hop1=%d hop2=%d", hop1Hits.Load(), hop2Hits.Load())
	}

	eng.StopScan()
}
