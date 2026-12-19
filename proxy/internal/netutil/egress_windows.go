//go:build windows

package netutil

import "syscall"

const (
	ipProtoIP   = 0
	ipUnicastIf = 31
)

// control 绑定出站接口（IP_UNICAST_IF），强制 dial 走上游物理网卡，绕过 TUN 默认路由。
// Windows 的 IP_UNICAST_IF 值是接口索引（DWORD，主机字节序），不要用 htonl——网络字节序会导致
// 绑定到错误接口/失效，TUN 接管默认路由后 dial 上游会走回 TUN 造成环路（i/o timeout）。
func control(network, address string, c syscall.RawConn) error {
	_, index, _ := Interface()
	if index <= 0 {
		return nil
	}
	var opErr error
	err := c.Control(func(fd uintptr) {
		opErr = syscall.SetsockoptInt(syscall.Handle(fd), ipProtoIP, ipUnicastIf, int(index))
	})
	if err != nil {
		return err
	}
	return opErr
}
