//go:build linux

package netutil

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func control(network, address string, c syscall.RawConn) error {
	var opErr error
	err := c.Control(func(fd uintptr) {
		opErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK, 2)
	})
	if err != nil {
		return err
	}
	return opErr
}

// boundControl 返回把 socket 绑定到指定出接口（SO_BINDTODEVICE）的 Control 回调；
// ifName 为空时退化为原有的 SO_MARK 控制。同时保留 SO_MARK=2（与已有 tproxy
// 策略路由 `fwmark 0x2 lookup main` 兼容；失败不致命）。
func boundControl(ifName string) func(network, address string, c syscall.RawConn) error {
	if ifName == "" {
		return control
	}
	return func(network, address string, c syscall.RawConn) error {
		var bindErr error
		err := c.Control(func(fd uintptr) {
			_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK, 2)
			bindErr = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, ifName)
		})
		if err != nil {
			return err
		}
		return bindErr
	}
}
