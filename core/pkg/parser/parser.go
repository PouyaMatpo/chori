package parser

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/choriconnect/chori-core/pkg/model"
)

// ParseResult holds parsed unique nodes and counters.
type ParseResult struct {
	Nodes       []model.ConfigNode
	TotalLines  int
	ParsedCount int
	UniqueCount int
	Skipped     map[string]int
}

// ParseLines parses raw multi-line subscription text (plain or base64-wrapped) and deduplicates nodes.
func ParseLines(raw string) ParseResult {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && !strings.Contains(trimmed, "://") {
		if decoded, err := decodeBase64Flexible(trimmed); err == nil && strings.Contains(decoded, "://") {
			raw = decoded
		}
	}

	lines := strings.Split(raw, "\n")
	res := ParseResult{
		Nodes:   make([]model.ConfigNode, 0, minInt(len(lines), 4096)),
		Skipped: make(map[string]int),
	}
	seen := make(map[string]struct{}, minInt(len(lines), 4096))

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		res.TotalLines++

		node, reason, ok := ParseURI(line)
		if !ok {
			res.Skipped[reason]++
			continue
		}
		res.ParsedCount++

		canon := canonicalKey(&node)
		if _, dup := seen[canon]; dup {
			res.Skipped["duplicate"]++
			continue
		}
		seen[canon] = struct{}{}
		res.Nodes = append(res.Nodes, node)
	}
	res.UniqueCount = len(res.Nodes)
	return res
}

// ParseURI parses a single share URI into a normalized ConfigNode.
func ParseURI(uri string) (model.ConfigNode, string, bool) {
	// Clone so substrings stored in ConfigNode never pin large raw subscription buffers in memory.
	uri = strings.Clone(strings.TrimSpace(uri))
	if strings.Contains(uri, "&amp;") {
		uri = html.UnescapeString(uri)
	}
	idx := strings.Index(uri, "://")
	if idx <= 0 {
		return model.ConfigNode{}, "invalid_scheme", false
	}
	scheme := strings.ToLower(uri[:idx])
	switch scheme {
	case "vmess":
		return parseVMess(uri)
	case "vless":
		return parseVLESS(uri)
	case "trojan":
		return parseTrojan(uri)
	case "ss":
		return parseShadowsocks(uri)
	case "socks", "socks5":
		return parseSocksOrHTTP(uri, "socks")
	case "http", "https":
		return parseSocksOrHTTP(uri, "http")
	case "hy2", "hysteria2":
		return parseHysteria2(uri)
	default:
		return model.ConfigNode{}, "unsupported_" + scheme, false
	}
}

type vmessJSON struct {
	V        interface{} `json:"v"`
	Ps       string      `json:"ps"`
	Add      string      `json:"add"`
	Port     interface{} `json:"port"`
	ID       string      `json:"id"`
	Aid      interface{} `json:"aid"`
	Scy      string      `json:"scy"`
	Net      string      `json:"net"`
	Type     string      `json:"type"`
	Host     string      `json:"host"`
	Path     string      `json:"path"`
	TLS      string      `json:"tls"`
	SNI      string      `json:"sni"`
	ALPN     string      `json:"alpn"`
	Fp       string      `json:"fp"`
	Insecure interface{} `json:"insecure"`
}

func parseVMess(uri string) (model.ConfigNode, string, bool) {
	payload := strings.TrimPrefix(uri, "vmess://")
	if hash := strings.IndexByte(payload, '#'); hash >= 0 && !strings.Contains(payload, "@") {
		payload = payload[:hash]
	}

	// Standard base64 JSON vmess://
	if !strings.Contains(payload, "@") {
		decoded, err := decodeBase64Flexible(payload)
		if err != nil {
			return model.ConfigNode{}, "vmess_b64", false
		}
		var vj vmessJSON
		if err := json.Unmarshal([]byte(decoded), &vj); err != nil {
			return model.ConfigNode{}, "vmess_json", false
		}
		port := toInt(vj.Port)
		if vj.Add == "" || port <= 0 || port > 65535 || vj.ID == "" {
			return model.ConfigNode{}, "vmess_fields", false
		}
		netType := strings.ToLower(strings.TrimSpace(vj.Net))
		if netType == "" {
			netType = "tcp"
		}
		scy := strings.TrimSpace(vj.Scy)
		if scy == "" {
			scy = "auto"
		}
		tlsVal := strings.ToLower(strings.TrimSpace(vj.TLS))
		node := model.ConfigNode{
			Protocol:    "vmess",
			Remark:      sanitizeRemark(vj.Ps, vj.Add, port),
			Address:     strings.TrimSpace(vj.Add),
			Port:        port,
			RawURI:      uri,
			UUID:        strings.TrimSpace(vj.ID),
			AlterID:     toInt(vj.Aid),
			Security:    scy,
			Network:     netType,
			HeaderType:  strings.TrimSpace(vj.Type),
			Host:        strings.TrimSpace(vj.Host),
			Path:        strings.TrimSpace(vj.Path),
			TLS:         tlsVal,
			SNI:         strings.TrimSpace(vj.SNI),
			ALPN:        strings.TrimSpace(vj.ALPN),
			Fingerprint: strings.TrimSpace(vj.Fp),
			Insecure:    toBool(vj.Insecure),
		}
		node.ID = nodeHash(&node)
		return node, "", true
	}

	// Fallback URL-style vmess://uuid@host:port?...
	u, err := url.Parse(uri)
	if err != nil {
		return model.ConfigNode{}, "vmess_url", false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || u.Hostname() == "" || u.User == nil {
		return model.ConfigNode{}, "vmess_fields", false
	}
	q := u.Query()
	node := model.ConfigNode{
		Protocol:    "vmess",
		Remark:      sanitizeRemark(u.Fragment, u.Hostname(), port),
		Address:     u.Hostname(),
		Port:        port,
		RawURI:      uri,
		UUID:        u.User.Username(),
		Security:    firstNonEmpty(q.Get("scy"), q.Get("encryption"), "auto"),
		Network:     firstNonEmpty(strings.ToLower(q.Get("type")), "tcp"),
		HeaderType:  q.Get("headerType"),
		Host:        q.Get("host"),
		Path:        q.Get("path"),
		TLS:         strings.ToLower(q.Get("security")),
		SNI:         q.Get("sni"),
		ALPN:        q.Get("alpn"),
		Fingerprint: q.Get("fp"),
		ServiceName: q.Get("serviceName"),
		Mode:        q.Get("mode"),
		Insecure:    isTruthy(q.Get("allowInsecure")) || isTruthy(q.Get("insecure")),
	}
	node.ID = nodeHash(&node)
	return node, "", true
}

func parseVLESS(uri string) (model.ConfigNode, string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.User == nil {
		return model.ConfigNode{}, "vless_url", false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 || u.Hostname() == "" {
		return model.ConfigNode{}, "vless_fields", false
	}
	uuid := strings.TrimSpace(u.User.Username())
	if uuid == "" {
		return model.ConfigNode{}, "vless_uuid", false
	}
	q := u.Query()
	sec := strings.ToLower(q.Get("security"))
	netType := strings.ToLower(firstNonEmpty(q.Get("type"), "tcp"))
	node := model.ConfigNode{
		Protocol:    "vless",
		Remark:      sanitizeRemark(u.Fragment, u.Hostname(), port),
		Address:     u.Hostname(),
		Port:        port,
		RawURI:      uri,
		UUID:        uuid,
		Encryption:  firstNonEmpty(q.Get("encryption"), "none"),
		Flow:        q.Get("flow"),
		Network:     netType,
		HeaderType:  q.Get("headerType"),
		Host:        q.Get("host"),
		Path:        q.Get("path"),
		TLS:         sec,
		SNI:         q.Get("sni"),
		ALPN:        q.Get("alpn"),
		Fingerprint: q.Get("fp"),
		PublicKey:   q.Get("pbk"),
		ShortID:     q.Get("sid"),
		SpiderX:     q.Get("spx"),
		Mode:        q.Get("mode"),
		ServiceName: q.Get("serviceName"),
		Authority:   q.Get("authority"),
		Extra:       q.Get("extra"),
		Insecure:    isTruthy(q.Get("allowInsecure")) || isTruthy(q.Get("insecure")),
	}
	node.ID = nodeHash(&node)
	return node, "", true
}

func parseTrojan(uri string) (model.ConfigNode, string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.User == nil {
		return model.ConfigNode{}, "trojan_url", false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 || u.Hostname() == "" {
		return model.ConfigNode{}, "trojan_fields", false
	}
	password := u.User.Username()
	if p, ok := u.User.Password(); ok && p != "" {
		password = password + ":" + p
	}
	if password == "" {
		return model.ConfigNode{}, "trojan_pass", false
	}
	q := u.Query()
	sec := strings.ToLower(firstNonEmpty(q.Get("security"), "tls"))
	node := model.ConfigNode{
		Protocol:    "trojan",
		Remark:      sanitizeRemark(u.Fragment, u.Hostname(), port),
		Address:     u.Hostname(),
		Port:        port,
		RawURI:      uri,
		Password:    password,
		Network:     strings.ToLower(firstNonEmpty(q.Get("type"), "tcp")),
		HeaderType:  q.Get("headerType"),
		Host:        q.Get("host"),
		Path:        q.Get("path"),
		TLS:         sec,
		SNI:         firstNonEmpty(q.Get("sni"), q.Get("peer")),
		ALPN:        q.Get("alpn"),
		Fingerprint: q.Get("fp"),
		PublicKey:   q.Get("pbk"),
		ShortID:     q.Get("sid"),
		ServiceName: q.Get("serviceName"),
		Mode:        q.Get("mode"),
		Insecure:    isTruthy(q.Get("allowInsecure")) || isTruthy(q.Get("insecure")),
	}
	node.ID = nodeHash(&node)
	return node, "", true
}

func parseShadowsocks(uri string) (model.ConfigNode, string, bool) {
	raw := strings.TrimPrefix(uri, "ss://")
	remark := ""
	if idx := strings.IndexByte(raw, '#'); idx >= 0 {
		if unesc, err := url.QueryUnescape(raw[idx+1:]); err == nil {
			remark = unesc
		} else {
			remark = raw[idx+1:]
		}
		raw = raw[:idx]
	}
	// Strip plugin query if present
	rawNoQuery := raw
	if qIdx := strings.IndexByte(raw, '?'); qIdx >= 0 {
		rawNoQuery = raw[:qIdx]
	}

	var method, password, host string
	var port int

	if atIdx := strings.LastIndexByte(rawNoQuery, '@'); atIdx >= 0 {
		userPart := rawNoQuery[:atIdx]
		hostPart := rawNoQuery[atIdx+1:]
		h, pStr, err := net.SplitHostPort(hostPart)
		if err != nil {
			return model.ConfigNode{}, "ss_host", false
		}
		port, err = strconv.Atoi(pStr)
		if err != nil || port <= 0 || port > 65535 || h == "" {
			return model.ConfigNode{}, "ss_port", false
		}
		host = h

		if strings.Contains(userPart, ":") {
			parts := strings.SplitN(userPart, ":", 2)
			method, password = parts[0], parts[1]
		} else {
			dec, err := decodeBase64Flexible(userPart)
			if err != nil {
				return model.ConfigNode{}, "ss_b64", false
			}
			parts := strings.SplitN(dec, ":", 2)
			if len(parts) != 2 {
				return model.ConfigNode{}, "ss_userinfo", false
			}
			method, password = parts[0], parts[1]
		}
	} else {
		dec, err := decodeBase64Flexible(rawNoQuery)
		if err != nil {
			return model.ConfigNode{}, "ss_legacy_b64", false
		}
		at := strings.LastIndexByte(dec, '@')
		if at < 0 {
			return model.ConfigNode{}, "ss_legacy_at", false
		}
		parts := strings.SplitN(dec[:at], ":", 2)
		if len(parts) != 2 {
			return model.ConfigNode{}, "ss_legacy_cred", false
		}
		method, password = parts[0], parts[1]
		h, pStr, err := net.SplitHostPort(dec[at+1:])
		if err != nil {
			return model.ConfigNode{}, "ss_legacy_host", false
		}
		port, err = strconv.Atoi(pStr)
		if err != nil || port <= 0 || port > 65535 || h == "" {
			return model.ConfigNode{}, "ss_legacy_port", false
		}
		host = h
	}

	method = strings.TrimSpace(method)
	if method == "" || password == "" {
		return model.ConfigNode{}, "ss_empty_cred", false
	}

	node := model.ConfigNode{
		Protocol: "shadowsocks",
		Remark:   sanitizeRemark(remark, host, port),
		Address:  host,
		Port:     port,
		RawURI:   uri,
		Method:   method,
		Password: password,
		Network:  "tcp",
	}
	node.ID = nodeHash(&node)
	return node, "", true
}

func parseSocksOrHTTP(uri, proto string) (model.ConfigNode, string, bool) {
	u, err := url.Parse(uri)
	if err != nil {
		return model.ConfigNode{}, proto + "_url", false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 || u.Hostname() == "" {
		return model.ConfigNode{}, proto + "_fields", false
	}
	user := ""
	pass := ""
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
		if pass == "" && user != "" && !strings.Contains(uri, ":") {
			if dec, err := decodeBase64Flexible(user); err == nil && strings.Contains(dec, ":") {
				parts := strings.SplitN(dec, ":", 2)
				user, pass = parts[0], parts[1]
			}
		}
	}
	tlsVal := ""
	if strings.HasPrefix(strings.ToLower(uri), "https://") {
		tlsVal = "tls"
	}
	node := model.ConfigNode{
		Protocol: proto,
		Remark:   sanitizeRemark(u.Fragment, u.Hostname(), port),
		Address:  u.Hostname(),
		Port:     port,
		RawURI:   uri,
		Username: user,
		Password: pass,
		TLS:      tlsVal,
		Network:  "tcp",
	}
	node.ID = nodeHash(&node)
	return node, "", true
}

func parseHysteria2(uri string) (model.ConfigNode, string, bool) {
	norm := uri
	if strings.HasPrefix(strings.ToLower(norm), "hy2://") {
		norm = "hysteria2://" + norm[6:]
	}
	u, err := url.Parse(norm)
	if err != nil {
		return model.ConfigNode{}, "hy2_url", false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 || u.Hostname() == "" {
		return model.ConfigNode{}, "hy2_fields", false
	}
	auth := ""
	if u.User != nil {
		auth = u.User.String()
	}
	q := u.Query()
	node := model.ConfigNode{
		Protocol: "hysteria",
		Remark:   sanitizeRemark(u.Fragment, u.Hostname(), port),
		Address:  u.Hostname(),
		Port:     port,
		RawURI:   uri,
		Password: auth,
		Network:  "hysteria",
		TLS:      "tls",
		SNI:      q.Get("sni"),
		Insecure: isTruthy(q.Get("insecure")) || isTruthy(q.Get("allowInsecure")),
		Extra:    q.Get("obfs") + "|" + q.Get("obfs-password"),
	}
	node.ID = nodeHash(&node)
	return node, "", true
}

func decodeBase64Flexible(s string) (string, error) {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func sanitizeRemark(remark, host string, port int) string {
	if unesc, err := url.QueryUnescape(remark); err == nil && unesc != "" {
		remark = unesc
	}
	var b strings.Builder
	for _, r := range remark {
		if !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	clean := strings.TrimSpace(b.String())
	if clean == "" {
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	if len(clean) > 80 {
		clean = clean[:80]
	}
	return clean
}

func canonicalKey(n *model.ConfigNode) string {
	return strings.Join([]string{
		n.Protocol,
		strings.ToLower(n.Address),
		strconv.Itoa(n.Port),
		n.UUID,
		n.Password,
		n.Method,
		n.Network,
		strings.ToLower(n.Host),
		n.Path,
		strings.ToLower(n.SNI),
		n.TLS,
		n.PublicKey,
		n.ShortID,
		n.ServiceName,
	}, "|")
}

func nodeHash(n *model.ConfigNode) string {
	h := sha1.Sum([]byte(canonicalKey(n)))
	return hex.EncodeToString(h[:8])
}

func toInt(v interface{}) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}

func toBool(v interface{}) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return isTruthy(x)
	default:
		return false
	}
}

func isTruthy(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return s == "1" || s == "true" || s == "yes"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
