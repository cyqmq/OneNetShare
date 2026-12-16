//go:build windows

package esurfing

import (
	"math/bits"
	"net"
	"syscall"
)

// init 把 bindToDeviceFunc 覆盖为 Windows 的 IP_UNICAST_IF 绑定。
//
// Windows 没有 Linux 的 SO_BINDTODEVICE；等价物是 IP_UNICAST_IF（socket 选项
// 0x1F=31）：把 socket 的出接口锁定到指定网卡（按接口索引，网络字节序），在
// 路由/重定向（TUN、多 WAN、NAT 重定向）之前强制选择物理出接口。否则仅绑定
// 源 IP 时，报文仍按路由表选路，在 Wintun 全量 TUN / 多 WAN 下可能选错出接口，
// 被上游 uRPF 或认证 AC 丢弃（表现为探测/心跳黑洞）。移植自
// moonkagariqaq/Lunagi source/EsurfingGo/iface_windows.go。
//
// 设备不存在或 setsockopt 失败时降级为仅绑定源 IP（返回 nil），避免整体瘫痪。
func init() {
	bindToDeviceFunc = func(ifName string) func(network, address string, c syscall.RawConn) error {
		iface, err := net.InterfaceByName(ifName)
		if err != nil {
			// 设备不存在（如已改名）：退回仅绑源 IP 的旧行为
			return nil
		}
		index := iface.Index
		return func(network, address string, c syscall.RawConn) error {
			var sockErr error
			err := c.Control(func(fd uintptr) {
				// IP_UNICAST_IF 期望接口索引的网络字节序值（Windows 为小端，故反转字节）。
				sockErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.IPPROTO_IP, 31, int(bits.ReverseBytes32(uint32(index))))
			})
			if err != nil {
				return err
			}
			// EPERM（无权限）/EINVAL（索引非法）等：降级为不锁定设备，连接仍可建立
			return sockErr
		}
	}
}
