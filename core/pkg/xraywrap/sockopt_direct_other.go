//go:build !windows && (!linux || android)

package xraywrap

import "syscall"

func makeDirectSocketControl(_ uint32, _ int32) func(network, address string, c syscall.RawConn) error {
	return nil
}
