//go:build windows

// Package capture 在热点接口用 WinDivert 捕获手机的上行数据包，并直接喂给
// tun.Device 的用户态 TCP 栈，绕开 TUN 默认路由捕获。
//
// 背景：Windows 按目标地址做路由选择，TUN 默认路由会同时捕获代理自己的上游
// dial（源=物理网卡 IP），导致上游 SYN 进 TUN → handleSYN 再拦截 → 无限自环
// （i/o timeout → WSAENOBUFS → PC 断网）。IP_UNICAST_IF 只影响源地址选择，
// 不强制出接口路由，无法绕开。因此改为：停用 TUN 默认路由，手机流量在热点口
// 用 WinDivert 捕获喂进用户态栈；上游 dial 走物理网卡默认路由，不再自环。
//
// 响应路径：用户态栈生成的响应包（dst=手机 192.168.137.x）通过 SetEgress 注入
// 的 WindivertSend(Outbound=1) 发回。Outbound=1 时 WinDivert 把包当作本地发送，
// OS 按目标地址路由出热点接口（192.168.137.0/24 on-link），直接到手机，不依赖
// TUN→热点转发（那需要 IP 转发且可能被 ICS NAT 丢弃）。
package capture

import (
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"hotspot-proxy/internal/tun"
)

var (
	winDivertDLL = syscall.NewLazyDLL("WinDivert.dll")
	procOpen     = winDivertDLL.NewProc("WinDivertOpen")
	procRecv     = winDivertDLL.NewProc("WinDivertRecv")
	procSend     = winDivertDLL.NewProc("WinDivertSend")
	procClose    = winDivertDLL.NewProc("WinDivertClose")
	procShutdown = winDivertDLL.NewProc("WinDivertShutdown")
)

const (
	layerNetwork       = 0     // WINDIVERT_LAYER_NETWORK（本机流量）
	layerNetworkForward = 1    // WINDIVERT_LAYER_NETWORK_FORWARD（转发流量）
	eventNetworkPacket = 0     // WINDIVERT_EVENT_NETWORK_PACKET
	shutdownRecv       = 0x1   // WINDIVERT_SHUTDOWN_RECV
	addrFlagOutbound   = 1 << 17 // WINDIVERT_ADDRESS 位域：Outbound 位于 bit 17
)

// windivertAddress 对应 WINDIVERT_ADDRESS（x64 布局，80 字节）。
// 位域（Layer:8, Event:8, Sniffed:1, Outbound:1, Loopback:1, Impostor:1,
// IPv6:1, IPChecksum:1, TCPChecksum:1, UDPChecksum:1, Reserved1:8）整体为一个
// UINT32（offset 8）。Network 联合体在 offset 16（IfIdx/SubIfIdx）。
// 注意：WinDivertRecv 会向 pAddr 写入完整 80 字节，结构体过小会缓冲区溢出。
type windivertAddress struct {
	Timestamp int64   // offset 0
	Flags     uint32  // offset 8：Layer:8, Event:8, Sniffed:1, Outbound:1, ...
	Reserved2 uint32  // offset 12
	IfIdx     uint32  // offset 16：Network.IfIdx
	SubIfIdx  uint32  // offset 20：Network.SubIfIdx
	Reserved  [56]byte // offset 24：联合体余下部分（共 64 字节）
}

// open 在指定层打开 WinDivert 句柄。
// flags=0：捕获+注入（不 reinject 即拦截，阻止 OS 转发/ICS 双处理）。
// layer=NETWORK_FORWARD 时抓转发流量（手机公网单播，pre-NAT 原始 src）；
// layer=NETWORK 时抓本机流量（用于注入回包）。
func open(filter string, layer uint32) (syscall.Handle, error) {
	f := append([]byte(filter), 0) // null-terminated
	r, _, callErr := procOpen.Call(
		uintptr(unsafe.Pointer(&f[0])),
		uintptr(layer),
		0, // priority
		0, // flags：0=捕获+注入（不 reinject 即拦截，阻止 OS 转发/ICS 双处理）
	)
	if r == 0 {
		return 0, callErr
	}
	return syscall.Handle(r), nil
}

func recv(h syscall.Handle, buf []byte) (int, uint32, error) {
	var addr windivertAddress
	var recvLen uint32
	r, _, callErr := procRecv.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&recvLen)),
		uintptr(unsafe.Pointer(&addr)),
	)
	if r == 0 {
		return 0, 0, callErr
	}
	return int(recvLen), addr.IfIdx, nil
}

// send 把响应包作为 **Inbound（Outbound=0）** 注入：模拟「公网→手机」的网络接收，
// src=公网IP（非本地地址）、dst=手机。OS 按目标地址路由（IP 转发开启）转发出热点口
// 直接到手机，不依赖 TUN→热点转发。
//
// 注意：不能 Outbound=1（本地发送），src=公网非本机地址会被源校验拒绝（此前
// src=192.168.137.1 注入不达即此）。Inbound 注入走转发路径，src=公网不在过滤
// 子网内，不会被 FORWARD 句柄再抓。
func send(h syscall.Handle, pkt []byte, ifIdx uint32) error {
	var addr windivertAddress
	addr.Flags = uint32(layerNetwork) | (uint32(eventNetworkPacket) << 8) // Outbound=0 → Inbound
	addr.IfIdx = ifIdx
	var sentLen uint32
	r, _, callErr := procSend.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&pkt[0])),
		uintptr(len(pkt)),
		uintptr(unsafe.Pointer(&sentLen)),
		uintptr(unsafe.Pointer(&addr)),
	)
	if r == 0 {
		return callErr
	}
	return nil
}

func closeHandle(h syscall.Handle) {
	procClose.Call(uintptr(h))
}

// phoneFilter 生成捕获手机上行流量的 WinDivert 过滤器。
// subnet 形如 192.168.137.0/24。捕获 src 在子网、dst 不在子网（去公网）的
// TCP/UDP。排除 DHCP（67/68）与受限广播 255.255.255.255（热点本地协议）。
//
// 关键：
//   - dst=网关（192.168.137.1）的 UDP:53 / TCP:80 **不捕获**：手机 DNS 查询和
//     Android 连通性探测走 Windows 正常栈，由本机真实监听应答——UDP:53（DNS
//     转发器）与 :80（HTTP 204）。OS 标准路径回包**一定达手机**，而 WinDivert
//     注入在 Wi-Fi Direct 热点上不达（src=192.168.137.1 被源校验丢弃）。
//   - 公网 TCP/UDP（dst 不在子网）捕获喂用户态栈；响应经 **TUN 写回**（不做
//     NAT，靠 IP 转发 TUN→热点口，源=公网IP 原样，绕开热点 NAT 反向丢包）。
//   - src=网关 排除，避免捕获 PC 自己从热点接口发出的包（响应/上游）。
func phoneFilter(subnet string, gateway net.IP) string {
	_, ipNet, err := net.ParseCIDR(subnet)
	if err != nil {
		return "false"
	}
	ip := ipNet.IP.To4()
	mask := ipNet.Mask
	if ip == nil || len(mask) != 4 {
		return "false"
	}
	netStr := ip.String()
	// 广播地址 = 网络地址 | ^掩码
	bcast := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		bcast[i] = ip[i] | ^mask[i]
	}
	bcastStr := bcast.String()

	gwStr := ""
	if gw := gateway.To4(); gw != nil {
		gwStr = gw.String()
	}

	// src 在子网内且 != 网关（排除 PC 从热点接口发包）
	srcCond := "(ip.SrcAddr >= " + netStr + ") and (ip.SrcAddr <= " + bcastStr + ")"
	if gwStr != "" {
		srcCond += " and (ip.SrcAddr != " + gwStr + ")"
	}
	// dst 不在子网（去公网，TCP/UDP 都捕获）。网关 :53/:80 走 Windows 栈本机监听。
	dstCond := "(ip.DstAddr < " + netStr + ") or (ip.DstAddr > " + bcastStr + ")"
	_ = gwStr

	return "((" + srcCond +
		") and ((" + dstCond +
		") and (ip.DstAddr != 255.255.255.255))" +
		" and (tcp or (udp and (udp.DstPort != 67) and (udp.DstPort != 68))))"
}

// findHotspotInterface 返回拥有 subnet 内 IP 的接口索引（热点接口）和该接口
// 在子网内的 IP（即热点网关，手机流量发往的目标）。
//
// 已知问题：Windows 上 Go 的 net.Interfaces()+Addrs() 对「移动热点 / Wi-Fi
// Direct 虚拟适配器」有时枚举不到其 IPv4（诊断 ipconfig 能看到 192.168.137.1，
// 但 API 返回空），导致返回 (0, nil) → 网关未知 → 过滤器退化、手机 DNS 不进栈。
// 因此若枚举失败，回退网关 = 子网网络地址 + 1（Windows 热点默认 .1），ifIdx=0
// （由 Start 的 recv 循环从实际捕获包学习真实接口索引后自愈）。
func findHotspotInterface(subnet string) (uint32, net.IP) {
	_, ipNet, err := net.ParseCIDR(subnet)
	if err != nil {
		return 0, nil
	}
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				ipnet, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				if ipnet.IP.To4() != nil && ipNet.Contains(ipnet.IP) {
					return uint32(iface.Index), ipnet.IP.To4()
				}
			}
		}
	}
	// 回退：网络地址 + 1（热点网关通常是 .1）
	ip := ipNet.IP.To4()
	if ip == nil || len(ipNet.Mask) != 4 {
		return 0, nil
	}
	gw := make(net.IP, 4)
	copy(gw, ip)
	gw[3]++
	return 0, gw
}

// Start 启动 WinDivert 捕获，把手机数据包喂给 device.Feed，并把设备 egress
// 设为 WinDivert 注入（响应直接回手机，绕开 TUN）。
//
// 关键：手机公网单播在 **FORWARD 层**（NETWORK_FORWARD）能抓到 pre-NAT 原始包
// （src=192.168.137.x，零成本验证已铁证 2131/2138），NETWORK 层抓不到（现有
// pktmon 铁证）。因此：
//   - handle1 = FORWARD 层抓手机出向公网包，**drop 不 reinject** → ICS NAT 收不到
//     手机包 → 不会 NAT 出 WAN（手机 SYN 不会卡 SYN_SENT）。
//   - handle2 = NETWORK 层注入响应包（Outbound=1，src=公网IP→dst=手机），OS 按
//     目标地址路由出热点口直接达手机（src=公网非本地地址，可过源校验；此前
//     src=网关IP 被源校验丢弃是另一回事）。
//   - 不停 ICS：ICS 照常提供 DHCP（手机拿 192.168.137.x）；NAT 因手机包已被
//     FORWARD 层 drop 而无事可做。
//   - 无需 impostor-drop：我们完全 drop 手机出向包，NAT 收不到 → 不注入 NAT 副本。
func Start(device *tun.Device, subnet string, logger *log.Logger) (func(), error) {
	ifIdx, gwIP := findHotspotInterface(subnet)
	if gwIP == nil {
		return nil, fmt.Errorf("无法确定热点网关 IP（子网 %s 无接口或无效）", subnet)
	}
	filter := phoneFilter(subnet, gwIP)
	logger.Printf("capture: WinDivert FORWARD 过滤=%s 热点接口索引=%d 网关=%v", filter, ifIdx, gwIP)

	// 用户态栈需要知道网关 IP：发往网关:80 的 TCP（Android captive 探测）
	// 在本地回 204，不 dial 上游。
	device.SetGateway(gwIP)

	// handle1：FORWARD 层抓手机出向公网包（drop，不 reinject）。
	h1, err := open(filter, layerNetworkForward)
	if err != nil {
		return nil, err
	}
	// handle2：NETWORK 层注入回包（本地发送语义，不经 FORWARD，不触发再抓）。
	h2, err := open("false", layerNetwork)
	if err != nil {
		closeHandle(h1)
		return nil, fmt.Errorf("打开 NETWORK 注入句柄: %w", err)
	}
	logger.Printf("capture: WinDivert FORWARD 抓包 + NETWORK 注入已打开（手机流量喂用户态栈）")

	var captured atomic.Int64
	// 热点接口索引：初始为枚举值（可能 0），一旦 recv 捕获到手机包就用真实 IfIdx
	// 自愈（Go 有时枚举不到热点接口 IP，但 WinDivert 会填正确的 IfIdx）。
	var currentIfIdx atomic.Uint32
	currentIfIdx.Store(ifIdx)

	// 响应回包经 NETWORK 层注入（Inbound，Outbound=0）：src=公网IP 原样、dst=手机，
	// OS 按 dst 路由（IP 转发开启）转发出热点口直接达手机。不依赖 TUN 写回。
	// 注意：Outbound=1 注入 src=公网（非本机地址）会被源校验拒绝（之前实测 src=
	// 192.168.137.1 注入不达即此），故用 Inbound 模拟网络接收。
	var lastInjErr time.Time
	device.SetEgress(func(pkt []byte) error {
		err := send(h2, pkt, currentIfIdx.Load())
		if err != nil && time.Since(lastInjErr) > 5*time.Second {
			lastInjErr = time.Now()
			logger.Printf("capture: 注入回包失败: %v", err)
		}
		return err
	})
	logger.Printf("capture: 响应经 NETWORK 层注入（Inbound，src=公网→dst=手机）")

	stopCh := make(chan struct{})
	var wg sync.WaitGroup
	var lastCapLog time.Time
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, 65535)
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			n, idx, err := recv(h1, buf)
			if err != nil {
				// 句柄被 Shutdown/Close 时退出；其它错误记日志后继续。
				select {
				case <-stopCh:
					return
				default:
				}
				logger.Printf("capture: recv: %v", err)
				continue
			}
			if idx != 0 {
				currentIfIdx.Store(idx)
			}
			if n <= 20 {
				continue
			}
			captured.Add(1)
			// 诊断：捕获的包是什么（src/dst/协议/端口）——判定手机到底发了公网
			// TCP（SYN→应 conns>0）还是只有 UDP（QUIC/其他）。限流 5 秒一条。
			if time.Since(lastCapLog) > 5*time.Second {
				lastCapLog = time.Now()
				proto := "?"
				if buf[9] == 6 {
					proto = "TCP"
				} else if buf[9] == 17 {
					proto = "UDP"
				}
				src := net.IP(append([]byte(nil), buf[12:16]...))
				dst := net.IP(append([]byte(nil), buf[16:20]...))
				sp, dp := "?", "?"
				if n > 24 {
					sp = fmt.Sprintf("%d", binary.BigEndian.Uint16(buf[20:22]))
					dp = fmt.Sprintf("%d", binary.BigEndian.Uint16(buf[22:24]))
				}
				logger.Printf("capture: 捕获 src=%s:%s dst=%s:%s proto=%s len=%d", src, sp, dst, dp, proto, n)
			}
			pkt := append([]byte(nil), buf[:n]...)
			device.Feed(pkt)
		}
	}()

	// 统计日志：每 30 秒报告捕获量。
	statsStop := make(chan struct{})
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-statsStop:
				return
			case <-t.C:
				logger.Printf("capture: 已捕获 %d 包（FORWARD 层）", captured.Load())
			}
		}
	}()

	stop := func() {
		close(stopCh)
		close(statsStop)
		procShutdown.Call(uintptr(h1), uintptr(shutdownRecv))
		procShutdown.Call(uintptr(h2), uintptr(shutdownRecv))
		closeHandle(h1)
		closeHandle(h2)
		wg.Wait()
	}
	return stop, nil
}
