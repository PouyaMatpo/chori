//go:build windows

package ndisvpn

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/protocol/quic"
)

const (
	quicVersionDraft29 uint32 = 0xff00001d
	quicVersion1       uint32 = 0x00000001

	// quicPreSniffWaitTimeout bounds how long we wait for a second UDP datagram
	// when a QUIC ClientHello (e.g. Firefox Post-Quantum ML-KEM) spans two
	// Initial datagrams.
	quicPreSniffWaitTimeout = 200 * time.Millisecond
	quicPreSniffMaxPackets  = 6
	quicPreSniffMaxBytes    = 16 << 10
)

func readQUICVarint(b []byte) (val int, length int, ok bool) {
	if len(b) == 0 {
		return 0, 0, false
	}
	prefix := b[0] >> 6
	length = 1 << prefix
	if len(b) < length {
		return 0, 0, false
	}
	v := uint64(b[0] & 0x3f)
	for i := 1; i < length; i++ {
		v = (v << 8) | uint64(b[i])
	}
	if v > 1<<30 {
		return 0, 0, false
	}
	return int(v), length, true
}

// extractQUICInitialPackets walks coalesced QUIC Long Header packets inside a
// single UDP datagram and returns the Initial packets concatenated without any
// trailing zero-padding bytes or non-Initial coalesced packets.
//
// Browser stacks such as Firefox neqo pad Initial datagrams with trailing 0x00
// bytes outside packetLen, and split Post-Quantum (ML-KEM) ClientHellos across
// multiple Initial datagrams. Xray's built-in quic.SniffQUIC aborts with
// errNotQuicInitial when it encounters trailing 0x00 bytes after the first
// partial Initial packet. Stripping non-Initial tails before invoking
// quic.SniffQUIC recovers the SNI while leaving the forwarded UDP datagrams
// untouched (preserving >=1200B RFC 9000 datagram size on the wire).
func extractQUICInitialPackets(datagram []byte) (initials []byte, isQUICLongHeader bool) {
	b := datagram
	for len(b) >= 7 {
		typeByte := b[0]
		if (typeByte&0x80) == 0 || (typeByte&0x40) == 0 {
			break
		}
		version := binary.BigEndian.Uint32(b[1:5])
		if version == 0 {
			// Version Negotiation packet has no Length field.
			break
		}
		if version != quicVersion1 && version != quicVersionDraft29 {
			break
		}
		isQUICLongHeader = true
		packetType := (typeByte & 0x30) >> 4
		if packetType == 0x3 {
			// Retry packet has no Length field.
			break
		}

		dcidLen := int(b[5])
		if 6+dcidLen >= len(b) {
			break
		}
		scidLen := int(b[6+dcidLen])
		pos := 7 + dcidLen + scidLen
		if pos > len(b) {
			break
		}

		if packetType == 0x0 {
			tokLen, n, ok := readQUICVarint(b[pos:])
			if !ok || tokLen < 0 || pos+n+tokLen > len(b) {
				break
			}
			pos += n + tokLen
		}

		pktLen, n, ok := readQUICVarint(b[pos:])
		if !ok || pktLen < 4 || pos+n+pktLen > len(b) {
			break
		}
		end := pos + n + pktLen

		if packetType == 0x0 {
			initials = append(initials, b[:end]...)
		}
		b = b[end:]
	}
	return initials, isQUICLongHeader
}

// sniffQUICClientHelloDomain attempts to extract the TLS SNI from one or more
// QUIC UDP datagrams belonging to a new flow.
func sniffQUICClientHelloDomain(datagrams [][]byte) (domain string, err error) {
	var initials []byte
	for _, d := range datagrams {
		pktInitials, _ := extractQUICInitialPackets(d)
		if len(pktInitials) == 0 {
			continue
		}
		if len(initials)+len(pktInitials) > quicPreSniffMaxBytes {
			break
		}
		initials = append(initials, pktInitials...)
	}
	if len(initials) == 0 {
		return "", nil
	}
	// quic.SniffQUIC mutates its slice in place during header protection removal
	// and AEAD decryption, so always pass a copy.
	cp := make([]byte, len(initials))
	copy(cp, initials)
	hdr, err := quic.SniffQUIC(cp)
	if err != nil {
		return "", err
	}
	if hdr == nil {
		return "", nil
	}
	return hdr.Domain(), nil
}

// replayPreReadConn replays already-consumed initial datagrams before reading
// subsequent packets from the underlying net.Conn.
type replayPreReadConn struct {
	net.Conn
	buffered [][]byte
	idx      int
}

func (c *replayPreReadConn) Read(p []byte) (int, error) {
	if c.idx < len(c.buffered) {
		pkt := c.buffered[c.idx]
		c.buffered[c.idx] = nil
		c.idx++
		n := copy(p, pkt)
		return n, nil
	}
	return c.Conn.Read(p)
}

func readUDPDatagram(ctx context.Context, conn net.Conn, hasDeadline bool, deadline time.Time) ([]byte, error) {
	if uConn, ok := conn.(*ndisUDPConn); ok {
		return uConn.readDatagram(ctx, hasDeadline, deadline)
	}
	if hasDeadline {
		_ = conn.SetReadDeadline(deadline)
		defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	}
	buf := make([]byte, 65536)
	n, err := conn.Read(buf)
	if n > 0 {
		out := make([]byte, n)
		copy(out, buf[:n])
		return out, nil
	}
	return nil, err
}

// preSniffQUICFlow inspects the first datagram (and subsequent Initial datagrams
// within quicPreSniffWaitTimeout if needed) of a UDP flow to recover the TLS SNI
// even when Post-Quantum ClientHellos span multiple zero-padded UDP datagrams.
// All read datagrams are returned untouched so they can be replayed verbatim.
func preSniffQUICFlow(ctx context.Context, conn net.Conn) (domain string, buffered [][]byte, err error) {
	pkt1, err := readUDPDatagram(ctx, conn, false, time.Time{})
	if err != nil {
		return "", nil, err
	}
	buffered = append(buffered, pkt1)

	initials, isLongHeader := extractQUICInitialPackets(pkt1)
	if !isLongHeader || len(initials) == 0 {
		return "", buffered, nil
	}

	dom, sErr := sniffQUICClientHelloDomain(buffered)
	if dom != "" {
		return dom, buffered, nil
	}
	if !errors.Is(sErr, protocol.ErrProtoNeedMoreData) {
		return "", buffered, nil
	}

	deadline := time.Now().Add(quicPreSniffWaitTimeout)
	for len(buffered) < quicPreSniffMaxPackets && time.Now().Before(deadline) {
		pkt, rErr := readUDPDatagram(ctx, conn, true, deadline)
		if rErr != nil {
			if errors.Is(rErr, os.ErrDeadlineExceeded) || errors.Is(rErr, io.EOF) {
				break
			}
			var ne net.Error
			if errors.As(rErr, &ne) && ne.Timeout() {
				break
			}
			break
		}
		buffered = append(buffered, pkt)
		dom, sErr = sniffQUICClientHelloDomain(buffered)
		if dom != "" {
			return dom, buffered, nil
		}
		if sErr != nil && !errors.Is(sErr, protocol.ErrProtoNeedMoreData) {
			break
		}
	}
	return "", buffered, nil
}
