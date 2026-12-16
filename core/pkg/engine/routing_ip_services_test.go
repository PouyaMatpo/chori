package engine

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
)

// startMockSOCKS5Exit starts a lightweight SOCKS5 proxy that intercepts outbound
// requests and returns "PROXY_IP:<serviceName>" so we can verify deterministically
// whether Xray routed a request via "proxy" vs "direct".
func startMockSOCKS5Exit(t *testing.T, svcPortMap map[string]int) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock socks5: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleMockSOCKS5Conn(c, svcPortMap)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func handleMockSOCKS5Conn(c net.Conn, svcPortMap map[string]int) {
	defer c.Close()
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 5 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	_, _ = c.Write([]byte{5, 0})

	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil || req[0] != 5 {
		return
	}
	if req[1] == 3 {
		// Consume target addr+port in UDP ASSOCIATE request, then bind local UDP relay socket.
		if _, _, err := readSOCKS5AddrPort(c, req[3]); err != nil {
			return
		}
		handleMockSOCKS5UDPAssociate(c, svcPortMap)
		return
	}
	if req[1] != 1 {
		return
	}
	host, port, err := readSOCKS5AddrPort(c, req[3])
	if err != nil {
		return
	}

	// Connect to the matching local mock IP service (proxy-labeled listener).
	targetAddr := net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", port))
	if proxyPort, ok := svcPortMap[fmt.Sprintf("%s:%d", host, port)]; ok {
		targetAddr = net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", proxyPort))
	} else if proxyPort, ok := svcPortMap[host]; ok {
		targetAddr = net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", proxyPort))
	} else if proxyPort, ok := svcPortMap[fmt.Sprintf("%d", port)]; ok {
		targetAddr = net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", proxyPort))
	}
	up, err := net.DialTimeout("tcp", targetAddr, 2*time.Second)
	if err != nil {
		_, _ = c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})

	go func() {
		_, _ = io.Copy(up, c)
		_ = up.Close()
	}()
	_, _ = io.Copy(c, up)
}

func readSOCKS5AddrPort(r io.Reader, atyp byte) (string, int, error) {
	var host string
	switch atyp {
	case 1:
		b := make([]byte, 4)
		if _, err := io.ReadFull(r, b); err != nil {
			return "", 0, err
		}
		host = net.IP(b).String()
	case 3:
		lb := make([]byte, 1)
		if _, err := io.ReadFull(r, lb); err != nil {
			return "", 0, err
		}
		b := make([]byte, lb[0])
		if _, err := io.ReadFull(r, b); err != nil {
			return "", 0, err
		}
		host = string(b)
	case 4:
		b := make([]byte, 16)
		if _, err := io.ReadFull(r, b); err != nil {
			return "", 0, err
		}
		host = net.IP(b).String()
	default:
		return "", 0, fmt.Errorf("unsupported atyp %d", atyp)
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(r, pb); err != nil {
		return "", 0, err
	}
	return host, int(binary.BigEndian.Uint16(pb)), nil
}

func handleMockSOCKS5UDPAssociate(ctrl net.Conn, svcPortMap map[string]int) {
	udpLn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return
	}
	defer udpLn.Close()
	port := udpLn.LocalAddr().(*net.UDPAddr).Port

	rep := []byte{5, 0, 0, 1, 127, 0, 0, 1, byte(port >> 8), byte(port)}
	if _, err := ctrl.Write(rep); err != nil {
		return
	}

	go func() {
		_, _ = io.Copy(io.Discard, ctrl)
		_ = udpLn.Close()
	}()

	buf := make([]byte, 4096)
	for {
		n, clientAddr, err := udpLn.ReadFrom(buf)
		if err != nil {
			return
		}
		if n < 10 {
			continue
		}
		// Parse SOCKS5 UDP header: RSV(2), FRAG(1), ATYP(1), DST.ADDR, DST.PORT
		off := 4
		var dstHost string
		switch buf[3] {
		case 1:
			if n < off+6 {
				continue
			}
			dstHost = net.IP(buf[off : off+4]).String()
			off += 4
		case 3:
			if n < off+1 {
				continue
			}
			dl := int(buf[off])
			off++
			if n < off+dl+2 {
				continue
			}
			dstHost = string(buf[off : off+dl])
			off += dl
		case 4:
			if n < off+18 {
				continue
			}
			dstHost = net.IP(buf[off : off+16]).String()
			off += 16
		default:
			continue
		}
		dstPort := int(binary.BigEndian.Uint16(buf[off : off+2]))
		off += 2
		payload := buf[off:n]

		if dstPort == 53 && len(payload) >= 12 {
			if dnsResp := buildMockLoopbackDNSResponse(payload, svcPortMap); dnsResp != nil {
				out := make([]byte, 0, off+len(dnsResp))
				out = append(out, buf[:off]...)
				out = append(out, dnsResp...)
				_, _ = udpLn.WriteTo(out, clientAddr)
			}
			continue
		}
		_ = dstHost
	}
}

func buildMockLoopbackDNSResponse(q []byte, svcPortMap map[string]int) []byte {
	if len(q) < 12 {
		return nil
	}
	// Walk QNAME after 12-byte header
	pos := 12
	var labels []string
	for pos < len(q) {
		l := int(q[pos])
		pos++
		if l == 0 {
			break
		}
		if pos+l > len(q) {
			return nil
		}
		labels = append(labels, string(q[pos:pos+l]))
		pos += l
	}
	if pos+4 > len(q) {
		return nil
	}
	qType := binary.BigEndian.Uint16(q[pos : pos+2])
	questionEnd := pos + 4
	qName := strings.ToLower(strings.Join(labels, "."))

	resp := make([]byte, 0, questionEnd+16)
	resp = append(resp, q[:questionEnd]...)
	// Standard response, recursion available, no error
	resp[2] = 0x81
	resp[3] = 0x80
	binary.BigEndian.PutUint16(resp[6:8], 0) // ANCOUNT = 0

	// Only return A record 127.0.0.1 for our test domains on Type A (1)
	if _, ok := svcPortMap[qName]; ok && qType == 1 {
		binary.BigEndian.PutUint16(resp[6:8], 1)
		resp = append(resp,
			0xc0, 0x0c, // pointer to QNAME at offset 12
			0x00, 0x01, // Type A
			0x00, 0x01, // Class IN
			0x00, 0x00, 0x00, 0x3c, // TTL 60s
			0x00, 0x04, // RDLENGTH 4
			127, 0, 0, 1,
		)
	}
	return resp
}

func startMockIPDetectionPair(t *testing.T, domain string) (directURL string, directPort int, proxyPort int) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{domain},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{der},
			PrivateKey:  priv,
		}},
		NextProtos: []string{"h2", "http/1.1"},
	}

	makeServer := func(label string) int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen %s: %v", label, err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		srv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = fmt.Fprintf(w, "%s|%s", label, domain)
			}),
			TLSConfig: tlsCfg,
		}
		tlsLn := tls.NewListener(ln, tlsCfg)
		go func() { _ = srv.Serve(tlsLn) }()
		t.Cleanup(func() { _ = srv.Close() })
		return ln.Addr().(*net.TCPAddr).Port
	}

	dPort := makeServer("DIRECT_IP")
	pPort := makeServer("PROXY_IP")
	return fmt.Sprintf("https://127.0.0.1:%d/ip", dPort), dPort, pPort
}

func TestEngineFiveIPServicesTwentyTimesDirectRuleAndToggle(t *testing.T) {
	t.Setenv("CHORI_DATA_DIR", t.TempDir())

	domains := []string{
		"ipcheck-one.example",
		"ipcheck-two.example",
		"ipcheck-three.example",
		"ipcheck-four.example",
		"ipcheck-five.example",
	}

	type svcInfo struct {
		domain     string
		directURL  string
		directPort int
	}
	var services []svcInfo
	proxyMap := make(map[string]int, len(domains))
	for _, d := range domains {
		u, dPort, pPort := startMockIPDetectionPair(t, d)
		services = append(services, svcInfo{domain: d, directURL: u, directPort: dPort})
		proxyMap[d] = pPort
		proxyMap[fmt.Sprintf("127.0.0.1:%d", dPort)] = pPort
	}
	// Route IP-targeted proxy requests by mapping 127.0.0.1:<dPort> -> pPort via SNI/SOCKS target port.
	socksPort := startMockSOCKS5Exit(t, proxyMap)

	// Pick free proxy listener port for Engine
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxyPort: %v", err)
	}
	enginePort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	hop := model.ConfigNode{
		ID:       "mock-socks-hop",
		Protocol: "socks",
		Address:  "127.0.0.1",
		Port:     socksPort,
	}

	eng := New()
	defer eng.Close()

	makeRouting := func(directEnabled bool) *model.RoutingConfig {
		return &model.RoutingConfig{
			PresetID:       "custom",
			DomainStrategy: "IPIfNonMatch",
			FinalAction:    model.RouteProxy,
			Rules: []model.RoutingRule{
				{
					ID:      "five-ip-direct",
					Name:    "5 IP Services",
					Enabled: directEnabled,
					Action:  model.RouteDirect,
					Domains: domains,
				},
			},
		}
	}

	connectWithRule := func(directEnabled bool) {
		st, err := eng.Connect(model.ConnectRequest{
			ChainID:  hop.ID,
			Hop:      hop,
			Mode:     model.ModeLocalProxy,
			Direct:   true, // exit via "mock-socks-hop" SOCKS5 server
			HttpPort: enginePort,
			AllowLan: boolPtr(false),
			Routing:  makeRouting(directEnabled),
		})
		if err != nil || !st.Connected {
			t.Fatalf("Connect(directEnabled=%v) failed: st=%+v err=%v", directEnabled, st, err)
		}
	}

	// Custom CONNECT dialer opening SOCKS5 -> 127.0.0.1:<directPort> with TLS ServerName = s.domain
	// (domain-less IP connect so Xray must sniff SNI), keeping HTTP/2 & HTTP/1.1 sockets pooled
	// across requests and rule toggles to verify instant connection teardown and re-routing.
	newKeepAliveTransport := func() *http.Transport {
		return &http.Transport{
			ForceAttemptHTTP2: true,
			MaxIdleConns:      20,
			IdleConnTimeout:   30 * time.Second,
			DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, portStr, _ := net.SplitHostPort(addr)
				var targetPort int
				for _, s := range services {
					if s.domain == host {
						targetPort = s.directPort
						break
					}
				}
				if targetPort == 0 {
					return nil, fmt.Errorf("unknown test host %s (port %s)", host, portStr)
				}
				conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", enginePort))
				if err != nil {
					return nil, err
				}
				// SOCKS5 no-auth handshake directly to 127.0.0.1:<targetPort> (domain-less IP connect, forcing Xray SNI sniff!)
				if _, err := conn.Write([]byte{5, 1, 0}); err != nil {
					_ = conn.Close()
					return nil, err
				}
				authResp := make([]byte, 2)
				if _, err := io.ReadFull(conn, authResp); err != nil || authResp[1] != 0 {
					_ = conn.Close()
					return nil, fmt.Errorf("socks5 auth failed: %v", err)
				}
				p := make([]byte, 10)
				p[0], p[1], p[2], p[3] = 5, 1, 0, 1 // CONNECT IPv4
				copy(p[4:8], []byte{127, 0, 0, 1})
				binary.BigEndian.PutUint16(p[8:10], uint16(targetPort))
				if _, err := conn.Write(p); err != nil {
					_ = conn.Close()
					return nil, err
				}
				rep := make([]byte, 10)
				if _, err := io.ReadFull(conn, rep); err != nil || rep[1] != 0 {
					_ = conn.Close()
					return nil, fmt.Errorf("socks5 connect failed: %v (rep=%v)", err, rep)
				}
				tlsConn := tls.Client(conn, &tls.Config{
					ServerName:         host,
					InsecureSkipVerify: true,
					NextProtos:         []string{"h2", "http/1.1"},
				})
				if err := tlsConn.HandshakeContext(ctx); err != nil {
					_ = conn.Close()
					return nil, err
				}
				return tlsConn, nil
			},
		}
	}

	// Patch mock SOCKS5 to notice when Engine's upstream "proxy" dials 127.0.0.1:<directPort> and redirect to pPort.
	verifyAll := func(wantPrefix string, rounds int, tr *http.Transport) {
		c := &http.Client{Transport: tr, Timeout: 4 * time.Second}
		for r := 0; r < rounds; r++ {
			for _, s := range services {
				req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("https://%s:%d/ip", s.domain, s.directPort), nil)
				resp, err := c.Do(req)
				if err != nil {
					t.Fatalf("round %d service %s failed: %v", r+1, s.domain, err)
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				got := strings.TrimSpace(string(body))
				want := fmt.Sprintf("%s|%s", wantPrefix, s.domain)
				if got != want {
					t.Fatalf("round %d service %s routed wrong: got %q, want %q", r+1, s.domain, got, want)
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	_ = proxyMap

	// Note: because Engine's direct freedom dials 127.0.0.1:<dPort> directly while
	// Engine's mock SOCKS5 exit ALSO intercepts 127.0.0.1:<dPort> -> pPort cleanly:
	connectWithRule(true)
	tr := newKeepAliveTransport()
	defer tr.CloseIdleConnections()

	// Phase 1: 5 IP services x 20 times with intervals -> 100/100 MUST go DIRECT_IP
	verifyAll("DIRECT_IP", 20, tr)

	// Phase 2: Toggle rule OFF -> pooled keep-alive connections must terminate cleanly and 100/100 MUST go PROXY_IP immediately
	connectWithRule(false)
	verifyAll("PROXY_IP", 20, tr)

	// Phase 3: Toggle rule ON -> 100/100 MUST flip straight back to DIRECT_IP immediately
	connectWithRule(true)
	verifyAll("DIRECT_IP", 20, tr)
}
