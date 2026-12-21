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
// 响应路径：用户态栈生成的响应包（dst=手机 192.168.137.x）经 SetEgress →
// sendInjected 在 **NETWORK 层注入（Outbound=1，IfIdx=0 按 dst 路由）**：
// EasyHotspot 铁证（OnePlus 13 实测）——addr 标志 = 0xe2（Outbound bit17 +
// IP/TCP/UDP 校验和有效 bit21/22/23，即 32 位 Flags 0xE20000），IfIdx=SubIfIdx=0，
// 让 WinDivert 按 dst 路由**本地投递(L2)直达手机**，不碰 ICS 反向 NAT。
// v6 用 FORWARD 层注入虽 WinDivertSend 成功但包不达手机（被 ICS 反向 NAT 丢）；
// 根因正是 layer 用错（FORWARD 强制走转发路径）+ IfIdx 用错。改用 NETWORK 层 +
// IfIdx=0 即修正。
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
	winDivertDLL      = syscall.NewLazyDLL("WinDivert.dll")
	procOpen          = winDivertDLL.NewProc("WinDivertOpen")
	procRecv          = winDivertDLL.NewProc("WinDivertRecv")
	procSend          = winDivertDLL.NewProc("WinDivertSend")
	procClose         = winDivertDLL.NewProc("WinDivertClose")
	procShutdown      = winDivertDLL.NewProc("WinDivertShutdown")
	procCalcChecksums = winDivertDLL.NewProc("WinDivertHelperCalcChecksums")
)

const (
	layerNetwork        = 0     // WINDIVERT_LAYER_NETWORK（本机流量）
	layerNetworkForward = 1     // WINDIVERT_LAYER_NETWORK_FORWARD（转发流量）
	eventNetworkPacket  = 0     // WINDIVERT_EVENT_NETWORK_PACKET
	shutdownRecv        = 0x1   // WINDIVERT_SHUTDOWN_RECV
	addrFlagOutbound    = 1 << 17 // WINDIVERT_ADDRESS 位域：Outbound 位于 bit 17
	addrFlagIPChecksum  = 1 << 21 // WINDIVERT_ADDRESS 位域：IPChecksum 位于 bit 21
	addrFlagTCPChecksum = 1 << 22 // WINDIVERT_ADDRESS 位域：TCPChecksum 位于 bit 22
	addrFlagUDPChecksum = 1 << 23 // WINDIVERT_ADDRESS 位域：UDPChecksum 位于 bit 23
	// 注入回包用标志：Outbound + IP/TCP/UDP 校验和有效（= 0xE20000，对应
	// EasyHotspot 的 address[10]=0xe2）。告诉驱动三个校验和已由用户态
	// （gVisor + CalcChecksums）算好，驱动不再重算/校验。
	addrFlagInject = addrFlagOutbound | addrFlagIPChecksum | addrFlagTCPChecksum | addrFlagUDPChecksum
	flagSendOnly   = 0x0008 // WINDIVERT_FLAG_SEND_ONLY：句柄只注入不抓包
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
	return openFlags(filter, layer, 0)
}

// openFlags 在指定层按 flags 打开 WinDivert 句柄。flagSendOnly=0x8 时句柄只注入
// 不抓包（Captun 铁证：注入必须用独立 SEND-ONLY 句柄，filter 用 "false" 不匹配
// 任何抓包，避免注入包被自身句柄再抓）。
func openFlags(filter string, layer uint32, flags uint32) (syscall.Handle, error) {
	f := append([]byte(filter), 0) // null-terminated
	r, _, callErr := procOpen.Call(
		uintptr(unsafe.Pointer(&f[0])),
		uintptr(layer),
		0, // priority
		uintptr(flags),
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

// sendInjected 把响应包经 `layer` 层注入，**Outbound=1** + **IP/TCP/UDP 校验和
// 有效位**（EasyHotspot address[10]=0xe2），src=公网IP、dst=手机，IfIdx=0 按 dst
// 路由**本地投递(L2)直达手机**，不碰 ICS 反向 NAT。
//
// 关键（EasyHotspot 铁证）：addr 标志必须同时置 Outbound(bit17) 与三个
// checksum-valid(bit21/22/23) = 0xE20000，且 IfIdx=SubIfIdx=0（不设，让
// WinDivert 按 dst 路由）。v6 用 FORWARD 层 + IfIdx=热点口虽 WinDivertSend
// 成功但包被 ICS 反向 NAT 丢（down_bytes=0）；改 NETWORK 层 + IfIdx=0 即修正。
// 注入前必须 WinDivertHelperCalcChecksums 修校验和（WinDivert 不会自动算）。
//
// 回包 src=公网不在过滤子网（filter src∈192.168.137.0/24），不会被抓包句柄再抓。
func sendInjected(h syscall.Handle, pkt []byte, layer uint32, ifIdx uint32) error {
	var addr windivertAddress
	// Outbound + IP/TCP/UDP 校验和有效（0xE20000）。告诉驱动校验和已由用户态算好，
	// 不要重算（否则驱动可能因校验和"无效"丢弃或重复计算）。
	addr.Flags = layer | addrFlagInject
	addr.IfIdx = ifIdx // 0 = 按 dst 路由（回包 dst=手机 → 本地投递出热点口）
	// 注入前修 IP/TCP/UDP 校验和并标记 addr 位（WinDivert 发送时不再重复计算）。
	procCalcChecksums.Call(
		uintptr(unsafe.Pointer(&pkt[0])),
		uintptr(len(pkt)),
		uintptr(unsafe.Pointer(&addr)),
		uintptr(unsafe.Sizeof(addr)),
	)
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
	// 排除组播/保留（>=224.0.0.0）——手机 mDNS/SSDP 等组播不进用户态栈。
	// 注意：WinDivert 过滤语法严禁 not(...)（WinError 87），一律显式区间比较。
	dstCond := "(ip.DstAddr < " + netStr + ") or ((ip.DstAddr > " + bcastStr +
		") and (ip.DstAddr < 224.0.0.0))"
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
// 关键（EasyHotspot 铁证 + 子代理源码级分析）：
//   - 禁用热点口转发后（main.go），手机包**不再走 FORWARD 层**（转发路径被禁），
//     h1 必须改 **NETWORK 层 INBOUND**：在 IP 层入口、ICS/forward 之前看到手机
//     原始包（与转发开关无关），**消费掉不 reinject**（flags=0 = drop）→ ICS 拿
//     不到原包（无 impostor 泄漏、无 SYN 重复出 WAN）。EasyHotspot 用 NDIS/ETW
//     物理层抓包，Go 里用 WinDivert NETWORK-INBOUND 等效替代。
//   - handle2 = NETWORK 层注入响应包（Outbound=1 + 校验和位 + IfIdx=0 按 dst 路由），
//     src=公网IP→dst=手机，**本地投递(L2)直达手机**，绕过 ICS 反向 NAT。
//   - 不停 ICS：ICS 照常提供 DHCP（手机拿 192.168.137.x）；NAT 因手机包已被
//     NETWORK-INBOUND 消费而无事可做。
func Start(device *tun.Device, subnet string, logger *log.Logger) (func(), error) {
	ifIdx, gwIP := findHotspotInterface(subnet)
	if gwIP == nil {
		return nil, fmt.Errorf("无法确定热点网关 IP（子网 %s 无接口或无效）", subnet)
	}
	filter := phoneFilter(subnet, gwIP)
	// NETWORK 层抓手机入向公网包（inbound）：IP 层入口、ICS/forward 之前，与转发
	// 开关无关。禁用热点口转发后 FORWARD 层抓不到（子代理铁证），必须 NETWORK。
	filterInbound := filter + " and inbound"
	logger.Printf("capture: WinDivert NETWORK-INBOUND 过滤=%s 热点接口索引=%d 网关=%v", filterInbound, ifIdx, gwIP)

	// 用户态栈需要知道网关 IP：发往网关:80 的 TCP（Android captive 探测）
	// 在本地回 204，不 dial 上游。
	device.SetGateway(gwIP)

	// handle1：NETWORK-INBOUND 层抓手机出向公网包（drop，不 reinject → 消费掉）。
	// flags=0：捕获 + 不 reinject（WinDivert 默认拦截），ICS 拿不到原包。
	h1, err := open(filterInbound, layerNetwork)
	if err != nil {
		return nil, err
	}
	logger.Printf("capture: WinDivert NETWORK-INBOUND 抓包已打开（手机流量喂用户态栈）")

	// 注入句柄：独立 SEND-ONLY（filter="false" 不抓包只注入）。
	// EasyHotspot 铁证（OnePlus 13 实测）：回包注入用 **NETWORK 层**（layer=0），
	// Outbound=1 + 校验和位，**不设 IfIdx**（按 dst 路由出热点口）。v6 用 FORWARD
	// 层注入成功但包不达手机（被 ICS 反向 NAT 丢）；EasyHotspot 禁用热点口转发 +
	// NETWORK 注入能达。src=公网（非本机）在 NETWORK 层 Outbound 本会被源校验拒，
	// 但**禁用热点口转发后**源校验不拦（EasyHotspot 实测）。
	sendNet, err := openFlags("false", layerNetwork, flagSendOnly)
	if err != nil {
		closeHandle(h1)
		return nil, fmt.Errorf("打开 NETWORK 注入句柄: %w", err)
	}

	var captured atomic.Int64
	// 热点接口索引 = 枚举值（net.Interfaces 找含 192.168.137.x 的接口）。
	// 仅用于诊断日志（NETWORK-INBOUND 捕获包的 IfIdx = 接收接口 = 热点口）。
	// 注入**不用** IfIdx（IfIdx=0 按 dst 路由，EasyHotspot 铁证），故不覆盖。
	var currentIfIdx atomic.Uint32
	currentIfIdx.Store(ifIdx)
	if ifIdx == 0 {
		logger.Printf("capture: 警告 热点接口索引为 0（枚举失败），WinDivert 按 dst 路由出热点口")
	}

	// 响应回包经 **NETWORK 层注入**（Outbound=1，src=公网→dst=手机，IfIdx=0 按
	// dst 路由出热点口）。EasyHotspot 铁证：禁用热点口转发后 NETWORK 层注入
	// Outbound=1 + 校验和位能达手机（OnePlus 13 实测）。不用 FORWARD 层（v6 实测
	// 包被 ICS 反向 NAT 丢）、不用 TUN 写回（v3/v4 虚拟接口转发不达）。
	var lastInjErr time.Time
	var injCount atomic.Int64
	device.SetEgress(func(pkt []byte) error {
		// IfIdx=0：WinDivert NETWORK 层按 dst 路由出热点口（EasyHotspot 不设 IfIdx）。
		err := sendInjected(sendNet, pkt, layerNetwork, 0)
		if err != nil {
			if time.Since(lastInjErr) > 5*time.Second {
				lastInjErr = time.Now()
				logger.Printf("capture: NETWORK 层注入失败: %v", err)
			}
			return err
		}
		// 首次成功注入——确认 egress 被调用且注入成功（若 down_bytes 仍 0 且此
		// 日志出现，说明包被 WinDivert 接收但未达手机 = ICS/路径丢弃）。
		if injCount.Add(1) <= 3 {
			logger.Printf("capture: NETWORK 层注入成功 #%d（len=%d，确认注入路径可用）", injCount.Load(), len(pkt))
		}
		return nil
	})
	logger.Printf("capture: 响应经 NETWORK 层注入（Outbound=1，IfIdx=0 按 dst 路由，EasyHotspot 方式）")

	stopCh := make(chan struct{})
	var wg sync.WaitGroup
	var lastCapLog time.Time
	var lastIfLog time.Time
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
			// 诊断：NETWORK-INBOUND 层 IfIdx = 接收接口（热点口），仅记录不覆盖。
			// 注入不用 IfIdx（=0 按 dst 路由），故不覆盖 currentIfIdx。
			if idx != 0 && time.Since(lastIfLog) > 10*time.Second {
				lastIfLog = time.Now()
				logger.Printf("capture: NETWORK-INBOUND 捕获 IfIdx=%d（接收接口=热点口，枚举=%d）", idx, currentIfIdx.Load())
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
				logger.Printf("capture: 已捕获 %d 包（NETWORK-INBOUND 层）", captured.Load())
			}
		}
	}()

	stop := func() {
		close(stopCh)
		close(statsStop)
		procShutdown.Call(uintptr(h1), uintptr(shutdownRecv))
		closeHandle(h1)
		closeHandle(sendNet)
		wg.Wait()
	}
	return stop, nil
}
