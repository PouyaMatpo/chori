//go:build linux && !android

package xraywrap

import "syscall"

const linuxSOMark = 36

func makeDirectSocketControl(_ uint32, sockMark int32) func(network, address string, c syscall.RawConn) error {
	if sockMark <= 0 {
		return nil
	}
	return func(network, address string, c syscall.RawConn) error {
		var setErr error
		if ctrlErr := c.Control(func(fd uintptr) {
			setErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, linuxSOMark, int(sockMark))
		}); ctrlErr != nil {
			return ctrlErr
		}
		return setErr
	}
}
