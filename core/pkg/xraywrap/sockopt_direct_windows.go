//go:build windows

package xraywrap

import (
	"encoding/binary"
	"net"
	"strings"
	"syscall"
	"unsafe"
)

const (
	winIPUnicastIf   = 31
	winIPV6UnicastIf = 31
)

func makeDirectSocketControl(bindIfIndex uint32, _ int32) func(network, address string, c syscall.RawConn) error {
	if bindIfIndex == 0 {
		return nil
	}
	return func(network, address string, c syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		isV4 := strings.HasSuffix(network, "4")
		if err == nil {
			if ip := net.ParseIP(host); ip != nil {
				isV4 = ip.To4() != nil
			} else if strings.Contains(host, ".") {
				isV4 = true
			}
		}

		var setErr error
		if ctrlErr := c.Control(func(fd uintptr) {
			if isV4 {
				var b [4]byte
				binary.BigEndian.PutUint32(b[:], bindIfIndex)
				idx := *(*uint32)(unsafe.Pointer(&b[0]))
				setErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.IPPROTO_IP, winIPUnicastIf, int(idx))
			} else {
				setErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.IPPROTO_IPV6, winIPV6UnicastIf, int(bindIfIndex))
			}
		}); ctrlErr != nil {
			return ctrlErr
		}
		return setErr
	}
}
