//go:build !linux && !windows

package netutil

import "syscall"

func control(network, address string, c syscall.RawConn) error { return nil }

// boundControl 非 Linux 平台不支持按接口绑定（DialBound 仍按 LocalAddr 拨号）。
func boundControl(ifName string) func(network, address string, c syscall.RawConn) error {
	return nil
}
