//go:build windows

package netutil

import "syscall"

const (
	ipProtoIP   = 0
	ipUnicastIf = 31
)

// control 绑定出站接口（IP_UNICAST_IF），强制 dial 走上游物理网卡，绕过 TUN 默认路由。
// 实测确认：Windows 的 IP_UNICAST_IF 值需要网络字节序（htonl）；用主机字节序会绑定到错误接口，
// 导致 "The requested address is not valid in its context"（源 IP 不在该接口上）。
func control(network, address string, c syscall.RawConn) error {
	_, index, _ := Interface()
	if index <= 0 {
		return nil
	}
	var opErr error
	err := c.Control(func(fd uintptr) {
		opErr = syscall.SetsockoptInt(syscall.Handle(fd), ipProtoIP, ipUnicastIf, int(htonl(uint32(index))))
	})
	if err != nil {
		return err
	}
	return opErr
}

// boundControl Windows 不支持按接口名绑定：退回 control（IP_UNICAST_IF）。
func boundControl(ifName string) func(network, address string, c syscall.RawConn) error {
	return control
}

func htonl(v uint32) uint32 {
	return (v&0xff)<<24 | (v&0xff00)<<8 | (v>>8)&0xff00 | (v>>24)&0xff
}
