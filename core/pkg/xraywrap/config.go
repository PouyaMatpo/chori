package xraywrap

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"runtime"
	"strings"

	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/xtls/xray-core/infra/conf"
)

// BuildOutboundDetour converts a normalized ConfigNode into an Xray OutboundDetourConfig.
// If resolvedIP is non-empty, it preserves SNI/Host and dials resolvedIP directly to avoid
// extra DNS lookups and TUN routing loops.
func BuildOutboundDetour(node model.ConfigNode, tag string, dialerProxy string, resolvedIP string, sockMark int32, bindIface string) (*conf.OutboundDetourConfig, error) {
	obMap, err := BuildOutboundMap(node, tag, dialerProxy, resolvedIP, sockMark, bindIface)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(obMap)
	if err != nil {
		return nil, err
	}
	var out conf.OutboundDetourConfig
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// BuildOutboundMap builds a v2rayN-compatible Xray JSON outbound object.
func BuildOutboundMap(node model.ConfigNode, tag string, dialerProxy string, resolvedIP string, sockMark int32, bindIface string) (map[string]interface{}, error) {
	dialAddr := node.Address
	sni := node.SNI
	host := node.Host
	if resolvedIP != "" && net.ParseIP(node.Address) == nil {
		if (node.TLS == "tls" || node.TLS == "reality") && sni == "" {
			sni = node.Address
		}
		if (node.Network == "ws" || node.Network == "websocket" || node.Network == "httpupgrade" || node.Network == "xhttp" || node.Network == "splithttp") && host == "" && node.SNI == "" {
			host = node.Address
		}
		dialAddr = resolvedIP
	}

	var settings map[string]interface{}
	protoName := node.Protocol

	switch node.Protocol {
	case "vmess":
		scy := node.Security
		if scy == "" {
			scy = "auto"
		}
		settings = map[string]interface{}{
			"address":  dialAddr,
			"port":     node.Port,
			"id":       node.UUID,
			"security": scy,
		}
	case "vless":
		enc := node.Encryption
		if enc == "" {
			enc = "none"
		}
		if !isValidVLESSEncryption(enc) {
			return nil, fmt.Errorf("invalid vless encryption")
		}
		settings = map[string]interface{}{
			"address":    dialAddr,
			"port":       node.Port,
			"id":         node.UUID,
			"encryption": enc,
		}
		if node.Flow != "" {
			settings["flow"] = node.Flow
		}
	case "trojan":
		settings = map[string]interface{}{
			"address":  dialAddr,
			"port":     node.Port,
			"password": node.Password,
		}
	case "shadowsocks":
		settings = map[string]interface{}{
			"address":  dialAddr,
			"port":     node.Port,
			"method":   node.Method,
			"password": node.Password,
		}
	case "socks":
		s := map[string]interface{}{
			"address": dialAddr,
			"port":    node.Port,
		}
		if node.Username != "" || node.Password != "" {
			s["user"] = node.Username
			s["pass"] = node.Password
		}
		settings = s
	case "http":
		s := map[string]interface{}{
			"address": dialAddr,
			"port":    node.Port,
		}
		if node.Username != "" || node.Password != "" {
			s["user"] = node.Username
			s["pass"] = node.Password
		}
		settings = s
	case "hysteria":
		settings = map[string]interface{}{
			"version": 2,
			"address": dialAddr,
			"port":    node.Port,
		}
	default:
		return nil, fmt.Errorf("unsupported protocol: %s", node.Protocol)
	}

	stream, err := buildStreamSettings(node, sni, host, dialerProxy, sockMark, bindIface)
	if err != nil {
		return nil, err
	}

	ob := map[string]interface{}{
		"tag":            tag,
		"protocol":       protoName,
		"settings":       settings,
		"streamSettings": stream,
	}
	// Do not set targetStrategy on intermediate "hop" outbounds: their ob.Target is the
	// exit proxy address (often a domain), and resolving it via dns-module (which routes
	// through "proxy" -> "hop") causes a re-entrant singleflight DNS deadlock.
	if tag != "hop" {
		ob["targetStrategy"] = "UseIPv4"
	}
	return ob, nil
}

func buildStreamSettings(node model.ConfigNode, sni, host, dialerProxy string, sockMark int32, bindIface string) (map[string]interface{}, error) {
	netName := strings.ToLower(strings.TrimSpace(node.Network))
	switch netName {
	case "", "tcp", "raw":
		netName = "raw"
	case "ws", "websocket":
		netName = "ws"
	case "xhttp", "splithttp":
		netName = "splithttp"
	case "grpc":
		netName = "grpc"
	case "httpupgrade":
		netName = "httpupgrade"
	case "kcp", "mkcp":
		netName = "kcp"
	case "hysteria":
		netName = "hysteria"
	case "h2", "h3", "http", "quic":
		return nil, fmt.Errorf("transport %s is removed in xray-core v26", netName)
	default:
		return nil, fmt.Errorf("unsupported transport: %s", netName)
	}

	stream := map[string]interface{}{
		"network": netName,
	}

	switch netName {
	case "raw":
		if node.HeaderType == "http" {
			tcpCfg := map[string]interface{}{
				"header": map[string]interface{}{
					"type": "http",
				},
			}
			if host != "" || node.Path != "" {
				req := map[string]interface{}{}
				if node.Path != "" {
					req["path"] = []string{node.Path}
				}
				if host != "" {
					req["headers"] = map[string]interface{}{
						"Host": []string{host},
					}
				}
				tcpCfg["header"].(map[string]interface{})["request"] = req
			}
			stream["tcpSettings"] = tcpCfg
		}
	case "ws":
		ws := map[string]interface{}{
			"path": defaultStr(node.Path, "/"),
		}
		if host != "" {
			ws["host"] = host
		}
		stream["wsSettings"] = ws
	case "httpupgrade":
		hu := map[string]interface{}{
			"path": defaultStr(node.Path, "/"),
		}
		if host != "" {
			hu["host"] = host
		}
		stream["httpupgradeSettings"] = hu
	case "splithttp":
		sh := map[string]interface{}{
			"path": defaultStr(node.Path, "/"),
		}
		if host != "" {
			sh["host"] = host
		}
		if node.Mode != "" {
			sh["mode"] = node.Mode
		}
		stream["splithttpSettings"] = sh
	case "grpc":
		g := map[string]interface{}{
			"serviceName": defaultStr(node.ServiceName, node.Path),
			"multiMode":   node.Mode == "multi",
		}
		if node.Authority != "" {
			g["authority"] = node.Authority
		}
		stream["grpcSettings"] = g
	case "hysteria":
		hs := map[string]interface{}{
			"version": 2,
			"auth":    node.Password,
		}
		stream["hysteriaSettings"] = hs
	}

	sec := strings.ToLower(strings.TrimSpace(node.TLS))
	switch sec {
	case "tls":
		stream["security"] = "tls"
		tlsCfg := map[string]interface{}{
			"allowInsecure": node.Insecure,
		}
		if sni != "" {
			tlsCfg["serverName"] = sni
		} else if node.Address != "" && net.ParseIP(node.Address) == nil {
			tlsCfg["serverName"] = node.Address
		}
		if node.ALPN != "" {
			tlsCfg["alpn"] = splitTrim(node.ALPN)
		}
		if node.Fingerprint != "" {
			tlsCfg["fingerprint"] = node.Fingerprint
		}
		stream["tlsSettings"] = tlsCfg
	case "reality":
		stream["security"] = "reality"
		fp := node.Fingerprint
		if fp == "" {
			fp = "chrome"
		}
		rc := map[string]interface{}{
			"serverName":  defaultStr(sni, node.Address),
			"fingerprint": fp,
			"publicKey":   node.PublicKey,
			"shortId":     node.ShortID,
			"spiderX":     defaultStr(node.SpiderX, "/"),
		}
		stream["realitySettings"] = rc
	}

	sockopt := map[string]interface{}{
		"tcpKeepAliveIdle":     30,
		"tcpKeepAliveInterval": 10,
	}
	if dialerProxy != "" {
		sockopt["dialerProxy"] = dialerProxy
	}
	if sockMark > 0 {
		sockopt["mark"] = sockMark
	}
	if bindIface != "" {
		sockopt["interface"] = bindIface
	}
	stream["sockopt"] = sockopt

	return stream, nil
}

func cloneOutboundWithDialerProxy(ob *conf.OutboundDetourConfig, tag string, dialerProxy string) *conf.OutboundDetourConfig {
	cp := *ob
	cp.Tag = tag
	if cp.StreamSetting == nil {
		cp.StreamSetting = &conf.StreamConfig{}
	} else {
		ss := *cp.StreamSetting
		cp.StreamSetting = &ss
	}
	if cp.StreamSetting.SocketSettings == nil {
		cp.StreamSetting.SocketSettings = &conf.SocketConfig{}
	} else {
		so := *cp.StreamSetting.SocketSettings
		cp.StreamSetting.SocketSettings = &so
	}
	cp.StreamSetting.SocketSettings.DialerProxy = dialerProxy
	return &cp
}

// ResolveProxyPort returns the configured proxy port, defaulting to 2020.
func ResolveProxyPort(req model.ConnectRequest) int {
	if req.HttpPort > 0 {
		return req.HttpPort
	}
	if req.SocksPort > 0 {
		return req.SocksPort
	}
	return 2020
}

// ResolveAllowLan returns whether LAN connections are enabled (default true).
func ResolveAllowLan(req model.ConnectRequest) bool {
	if req.AllowLan == nil {
		return true
	}
	return *req.AllowLan
}

// SanitizeTunnelDNSServer guarantees the Xray DNS module never uses OS localhost
// or local-network resolvers, preventing direct DNS leaks outside the proxy chain.
func SanitizeTunnelDNSServer(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "localhost") || strings.EqualFold(s, "local") {
		return "1.1.1.1"
	}
	if ip := net.ParseIP(s); ip != nil {
		if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsPrivate() {
			return "1.1.1.1"
		}
	}
	return s
}

// BuildRuntimeConfigJSON generates the full Xray core configuration for Clear System Proxy
// (local proxy), System Proxy, or VPN (TUN) mode.
func BuildRuntimeConfigJSON(req model.ConnectRequest, mainNode model.ConfigNode, hopResolvedIP string, sockMark int32, bindIface string) ([]byte, error) {
	return BuildRuntimeConfigJSONWithGeo(req, mainNode, hopResolvedIP, sockMark, bindIface, nil)
}

// BuildRuntimeConfigJSONWithGeo generates the full Xray core configuration using the
// active geodata checker to validate geosite:/geoip: rules safely.
func BuildRuntimeConfigJSONWithGeo(req model.ConnectRequest, mainNode model.ConfigNode, hopResolvedIP string, sockMark int32, bindIface string, geoChecker GeoCodeChecker) ([]byte, error) {
	proxyPort := ResolveProxyPort(req)
	allowLan := ResolveAllowLan(req)
	listenAddr := "127.0.0.1"
	if allowLan {
		listenAddr = "0.0.0.0"
	}
	dnsServer := SanitizeTunnelDNSServer(req.DNSServer)

	var hopMap map[string]interface{}
	var proxyMap map[string]interface{}
	var err error
	if req.Direct && req.Hop.Fragment != nil {
		hopMap = BuildFragmentFreedomOutboundMap("hop", req.Hop.Fragment, sockMark, bindIface)
		proxyMap, err = BuildOutboundMap(req.Hop, "proxy", "hop", hopResolvedIP, 0, "")
		if err != nil {
			return nil, fmt.Errorf("invalid fragment proxy node: %w", err)
		}
	} else if req.Direct {
		proxyMap, err = BuildOutboundMap(req.Hop, "proxy", "", hopResolvedIP, sockMark, bindIface)
		if err != nil {
			return nil, fmt.Errorf("invalid CDN node: %w", err)
		}
		hopMap = map[string]interface{}{
			"tag":      "hop",
			"protocol": "blackhole",
		}
	} else {
		hopMap, err = BuildOutboundMap(req.Hop, "hop", "", hopResolvedIP, sockMark, bindIface)
		if err != nil {
			return nil, fmt.Errorf("invalid hop node: %w", err)
		}
		// Main exit chains over "hop" using v2rayN's dialerProxy mechanism.
		proxyMap, err = BuildOutboundMap(mainNode, "proxy", "hop", "", 0, "")
		if err != nil {
			return nil, fmt.Errorf("invalid main config: %w", err)
		}
	}

	directSockopt := map[string]interface{}{
		"domainStrategy":       "UseIPv4",
		"tcpKeepAliveIdle":     30,
		"tcpKeepAliveInterval": 10,
	}
	if sockMark > 0 {
		directSockopt["mark"] = sockMark
	}
	if bindIface != "" {
		directSockopt["interface"] = bindIface
	}

	inbounds := []map[string]interface{}{
		{
			"tag":      "mixed-in",
			"listen":   listenAddr,
			"port":     proxyPort,
			"protocol": "mixed",
			"sniffing": map[string]interface{}{
				"enabled":      true,
				"destOverride": []string{"http", "tls", "quic"},
				"routeOnly":    false,
			},
			"settings": map[string]interface{}{
				"auth": "noauth",
				"udp":  true,
			},
			"streamSettings": map[string]interface{}{
				"sockopt": map[string]interface{}{
					"tcpKeepAliveIdle":     30,
					"tcpKeepAliveInterval": 10,
				},
			},
		},
	}

	if req.Mode == model.ModeTun && runtime.GOOS != "windows" {
		tunName := strings.TrimSpace(req.TunName)
		if tunName == "" {
			tunName = "chori0"
		}
		inbounds = append(inbounds, map[string]interface{}{
			"tag":      "tun-in",
			"port":     0,
			"protocol": "tun",
			"sniffing": map[string]interface{}{
				"enabled":      true,
				"destOverride": []string{"http", "tls", "quic"},
				"routeOnly":    false,
			},
			"settings": map[string]interface{}{
				"name": tunName,
				"MTU":  1500,
			},
		})
	}

	hosts := map[string]interface{}{
		"localhost": "127.0.0.1",
	}
	if hopResolvedIP != "" && net.ParseIP(req.Hop.Address) == nil {
		hosts[req.Hop.Address] = hopResolvedIP
	}

	cfg := map[string]interface{}{
		"log": map[string]interface{}{
			"loglevel": "warning",
			"access":   "none",
			"error":    "none",
		},
		"stats": map[string]interface{}{},
		"policy": map[string]interface{}{
			"levels": map[string]interface{}{
				"0": map[string]interface{}{
					"handshake":    8,
					"connIdle":     90,
					"uplinkOnly":   2,
					"downlinkOnly": 2,
				},
			},
			"system": map[string]interface{}{
				"statsOutboundUplink":   true,
				"statsOutboundDownlink": true,
			},
		},
		"dns": map[string]interface{}{
			"tag":           "dns-module",
			"hosts":         hosts,
			"queryStrategy": "UseIPv4",
			"servers": []interface{}{
				dnsServer,
				"8.8.8.8",
			},
		},
		"inbounds": inbounds,
		"outbounds": []interface{}{
			proxyMap,
			hopMap,
			map[string]interface{}{
				"tag":      "direct",
				"protocol": "freedom",
				"streamSettings": map[string]interface{}{
					"sockopt": directSockopt,
				},
			},
			map[string]interface{}{
				"tag":      "block",
				"protocol": "blackhole",
			},
			map[string]interface{}{
				"tag":      "dns-out",
				"protocol": "dns",
			},
		},
		"routing": BuildXrayRouting(req.Routing, req.Mode, geoChecker),
	}

	return json.Marshal(cfg)
}

// BuildKillSwitchConfigJSON generates a fail-closed blackhole Xray config that keeps the
// app's mixed proxy listener open while dropping all traffic (no freedom/direct outbound),
// preventing browsers or local apps from falling back to direct internet.
func BuildKillSwitchConfigJSON(proxyPort int, allowLan bool) ([]byte, error) {
	if proxyPort < 1 || proxyPort > 65535 {
		proxyPort = 2020
	}
	listenAddr := "127.0.0.1"
	if allowLan {
		listenAddr = "0.0.0.0"
	}
	cfg := map[string]interface{}{
		"log": map[string]interface{}{
			"loglevel": "none",
			"access":   "none",
			"error":    "none",
		},
		"inbounds": []map[string]interface{}{
			{
				"tag":      "mixed-in",
				"listen":   listenAddr,
				"port":     proxyPort,
				"protocol": "mixed",
				"settings": map[string]interface{}{
					"auth": "noauth",
					"udp":  true,
				},
			},
		},
		"outbounds": []interface{}{
			map[string]interface{}{
				"tag":      "block",
				"protocol": "blackhole",
			},
		},
		"routing": map[string]interface{}{
			"domainStrategy": "AsIs",
			"rules": []interface{}{
				map[string]interface{}{
					"type":        "field",
					"port":        "0-65535",
					"outboundTag": "block",
				},
			},
		},
	}
	return json.Marshal(cfg)
}

func defaultStr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func splitTrim(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// isValidVLESSEncryption mirrors xray-core's VLessOutboundConfig.Build encryption checks
// while guarding against out-of-bounds slicing when padding/key segments are truncated.
func isValidVLESSEncryption(enc string) bool {
	if enc == "none" {
		return true
	}
	s := strings.Split(enc, ".")
	if len(s) < 4 || s[0] != "mlkem768x25519plus" {
		return false
	}
	switch s[1] {
	case "native", "xorpub", "random":
	default:
		return false
	}
	switch s[2] {
	case "1rtt", "0rtt":
	default:
		return false
	}
	padding := 0
	hasKey := false
	for _, r := range s[3:] {
		if len(r) < 20 {
			padding += len(r) + 1
			continue
		}
		b, _ := base64.RawURLEncoding.DecodeString(r)
		if len(b) != 32 && len(b) != 1184 {
			return false
		}
		hasKey = true
	}
	prefixLen := 27 + len(s[2])
	return hasKey && prefixLen+padding <= len(enc)
}
