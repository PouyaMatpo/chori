package xraywrap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/xtls/xray-core/common/buf"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/infra/conf"
	"github.com/xtls/xray-core/transport"

	"github.com/choriconnect/chori-core/pkg/model"
)

// SplitTLSClientHelloRecord splits a TLS 0x16 ClientHello record into multiple
// valid TLS records inside a single byte buffer (zero inter-packet sleep) to evade DPI.
func SplitTLSClientHelloRecord(pkt []byte, tlsMode string, sni string) []byte {
	if len(pkt) < 6 || pkt[0] != 0x16 || pkt[5] != 0x01 {
		return pkt
	}
	recLen := int(pkt[3])<<8 | int(pkt[4])
	if recLen <= 1 || len(pkt) < 5+recLen {
		return pkt
	}

	ver1, ver2 := pkt[1], pkt[2]
	body := pkt[5 : 5+recLen]
	tail := pkt[5+recLen:]

	mode := strings.ToLower(strings.TrimSpace(tlsMode))
	if mode == "" {
		mode = "sni_split"
	}

	if strings.HasPrefix(mode, "record_") {
		sizeStr := strings.TrimPrefix(mode, "record_")
		chunkSize, err := strconv.Atoi(sizeStr)
		if err != nil || chunkSize < 4 {
			chunkSize = 24
		}
		var out []byte
		for pos := 0; pos < len(body); pos += chunkSize {
			end := pos + chunkSize
			if end > len(body) {
				end = len(body)
			}
			n := end - pos
			out = append(out, 0x16, ver1, ver2, byte(n>>8), byte(n))
			out = append(out, body[pos:end]...)
		}
		out = append(out, tail...)
		return out
	}

	splitOff := len(body) / 2
	if trimmedSNI := strings.TrimSpace(sni); trimmedSNI != "" {
		if idx := bytes.Index(body, []byte(trimmedSNI)); idx >= 0 {
			switch mode {
			case "sni_before":
				if idx > 5 {
					splitOff = idx - 5
				} else if idx > 0 {
					splitOff = idx
				}
			default: // "sni_split"
				splitOff = idx + len(trimmedSNI)/2
			}
		}
	}
	if splitOff <= 0 {
		splitOff = 1
	}
	if splitOff >= len(body) {
		splitOff = len(body) - 1
	}

	p1 := body[:splitOff]
	p2 := body[splitOff:]
	out := make([]byte, 0, len(pkt)+5)
	out = append(out, 0x16, ver1, ver2, byte(len(p1)>>8), byte(len(p1)))
	out = append(out, p1...)
	out = append(out, 0x16, ver1, ver2, byte(len(p2)>>8), byte(len(p2)))
	out = append(out, p2...)
	out = append(out, tail...)
	return out
}

type tlsSplitReader struct {
	inner     buf.Reader
	tlsMode   string
	sni       string
	splitDone bool
}

func (r *tlsSplitReader) ReadMultiBuffer() (buf.MultiBuffer, error) {
	mb, err := r.inner.ReadMultiBuffer()
	if r.splitDone || mb.IsEmpty() {
		return mb, err
	}
	r.splitDone = true

	total := mb.Len()
	raw := make([]byte, total)
	written := 0
	for _, b := range mb {
		n := copy(raw[written:], b.Bytes())
		written += n
	}
	raw = raw[:written]
	split := SplitTLSClientHelloRecord(raw, r.tlsMode, r.sni)
	if len(split) == len(raw) && bytes.Equal(split, raw) {
		// Rewrap original bytes cleanly? Keep original mb to avoid extra alloc.
		return mb, err
	}

	buf.ReleaseMulti(mb)
	out := make(buf.MultiBuffer, 0, (len(split)+buf.Size-1)/buf.Size)
	for pos := 0; pos < len(split); {
		b := buf.New()
		chunk := len(split) - pos
		if chunk > buf.Size {
			chunk = buf.Size
		}
		_, _ = b.Write(split[pos : pos+chunk])
		out = append(out, b)
		pos += chunk
	}
	return out, err
}

func (r *tlsSplitReader) Interrupt() {
	if ir, ok := r.inner.(interface{ Interrupt() }); ok {
		ir.Interrupt()
	}
}

type tlsSplitHandler struct {
	inner   outbound.Handler
	tlsMode string
	sni     string
}

// WrapTLSRecordSplitHandler wraps an Xray outbound.Handler so the first TLS
// ClientHello passing through its Dispatch uplink reader is split into multiple
// TLS records on the wire according to tlsMode.
func WrapTLSRecordSplitHandler(inner outbound.Handler, tlsMode string, sni string) outbound.Handler {
	if inner == nil {
		return nil
	}
	return &tlsSplitHandler{
		inner:   inner,
		tlsMode: tlsMode,
		sni:     sni,
	}
}

func (h *tlsSplitHandler) Tag() string {
	return h.inner.Tag()
}

func (h *tlsSplitHandler) Start() error {
	return h.inner.Start()
}

func (h *tlsSplitHandler) Close() error {
	return h.inner.Close()
}

func (h *tlsSplitHandler) SenderSettings() *serial.TypedMessage {
	return h.inner.SenderSettings()
}

func (h *tlsSplitHandler) ProxySettings() *serial.TypedMessage {
	return h.inner.ProxySettings()
}

// Intentionally do NOT implement proxy.GetOutbound on tlsSplitHandler:
// probeOutboundHandler bypasses Dispatch() and calls Process() directly when
// GetOutbound() returns a non-nil proxy.Outbound, which would skip TLS splitting.

func (h *tlsSplitHandler) Dispatch(ctx context.Context, link *transport.Link) {
	if link == nil || link.Reader == nil {
		h.inner.Dispatch(ctx, link)
		return
	}
	wrappedLink := &transport.Link{
		Reader: &tlsSplitReader{
			inner:   link.Reader,
			tlsMode: h.tlsMode,
			sni:     h.sni,
		},
		Writer: link.Writer,
	}
	h.inner.Dispatch(ctx, wrappedLink)
}

// BuildFragmentFreedomOutboundMap constructs an Xray freedom outbound JSON map
// configured for either TCP-layer fragmentation or plain dialerProxy pass-through
// (when paired with WrapTLSRecordSplitHandler for TLS-layer splitting).
func BuildFragmentFreedomOutboundMap(tag string, frag *model.FragmentConfig, sockMark int32, bindIface string) map[string]interface{} {
	if tag == "" {
		tag = "hop"
	}
	sockopt := map[string]interface{}{
		"domainStrategy":       "UseIPv4",
		"tcpKeepAliveIdle":     30,
		"tcpKeepAliveInterval": 10,
	}
	if sockMark > 0 {
		sockopt["mark"] = sockMark
	}
	if bindIface != "" {
		sockopt["interface"] = bindIface
	}

	ob := map[string]interface{}{
		"tag":      tag,
		"protocol": "freedom",
		"streamSettings": map[string]interface{}{
			"sockopt": sockopt,
		},
	}

	if frag != nil && strings.EqualFold(strings.TrimSpace(frag.Layer), "tcp") {
		packets := strings.TrimSpace(frag.Packets)
		if packets == "" {
			packets = "tlshello"
		}
		length := strings.TrimSpace(frag.Length)
		if length == "" {
			length = "10-20"
		}
		interval := strings.TrimSpace(frag.Interval)
		if interval == "" {
			interval = "1-3"
		}
		ob["settings"] = map[string]interface{}{
			"fragment": map[string]interface{}{
				"packets":  packets,
				"length":   length,
				"interval": interval,
			},
		}
	}
	return ob
}

// BuildFragmentFreedomOutbound constructs a conf.OutboundDetourConfig for a
// freedom fragment hop outbound.
func BuildFragmentFreedomOutbound(tag string, frag *model.FragmentConfig, sockMark int32, bindIface string) (*conf.OutboundDetourConfig, error) {
	obMap := BuildFragmentFreedomOutboundMap(tag, frag, sockMark, bindIface)
	raw, err := json.Marshal(obMap)
	if err != nil {
		return nil, fmt.Errorf("marshal fragment outbound: %w", err)
	}
	var detour conf.OutboundDetourConfig
	if err := json.Unmarshal(raw, &detour); err != nil {
		return nil, fmt.Errorf("decode fragment outbound: %w", err)
	}
	return &detour, nil
}
