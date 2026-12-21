//go:build windows

// windivert-probe — 零成本验证：WinDivert 能否抓到手机公网单播的原始包。
//
// 背景：手机经 Windows 移动热点（ICS full NAT）上网，公网单播在 ICS NAT 层被处理。
// 现有 capture 用 NETWORK 层只抓本机流量（mDNS），抓不到手机转发单播。本工具用
// FORWARD 层（抓转发包）+ NETWORK 层（对比），验证手机单播在 WinDivert 可见层上
// 的 src 是「原始 192.168.137.x」（pre-NAT，子代理 2/3 主张）还是「NAT 后宿主 IP」
// （post-NAT，子代理 6 主张）——这是决定 Windows 方案可行性的关键。
//
// 用法：管理员运行。手机 curl https://connect.rom.miui.com/generate_204 期间观察。
//   windivert-probe.exe -ifidx 21 -seconds 60
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"
	"unsafe"
)

var (
	winDivertDLL = syscall.NewLazyDLL("WinDivert.dll")
	procOpen     = winDivertDLL.NewProc("WinDivertOpen")
	procRecv     = winDivertDLL.NewProc("WinDivertRecv")
	procClose    = winDivertDLL.NewProc("WinDivertClose")
)

const (
	layerNetwork = 0 // WINDIVERT_LAYER_NETWORK（本机流量）
	layerFwd     = 1 // WINDIVERT_LAYER_NETWORK_FORWARD（转发流量）
)

type wdAddr struct {
	Timestamp int64
	Flags     uint32
	Reserved2 uint32
	IfIdx     uint32
	SubIfIdx  uint32
	Reserved  [56]byte
}

func open(filter string, layer uint32) (syscall.Handle, error) {
	f := append([]byte(filter), 0)
	r, _, ce := procOpen.Call(uintptr(unsafe.Pointer(&f[0])), uintptr(layer), 0, 0)
	if r == 0 {
		return 0, ce
	}
	return syscall.Handle(r), nil
}

func recv(h syscall.Handle, buf []byte) (int, uint32, error) {
	var a wdAddr
	var n uint32
	r, _, ce := procRecv.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&n)),
		uintptr(unsafe.Pointer(&a)),
	)
	if r == 0 {
		return 0, 0, ce
	}
	return int(n), a.IfIdx, nil
}

func describe(pkt []byte) string {
	if len(pkt) < 24 {
		return "?"
	}
	src := net.IP(pkt[12:16]).String()
	dst := net.IP(pkt[16:20]).String()
	proto := pkt[9]
	pn := map[byte]string{6: "TCP", 17: "UDP", 1: "ICMP"}[proto]
	if pn == "" {
		pn = fmt.Sprintf("P%d", proto)
	}
	if proto != 6 && proto != 17 {
		return fmt.Sprintf("%s -> %s %s", src, dst, pn)
	}
	sp := binary.BigEndian.Uint16(pkt[20:22])
	dp := binary.BigEndian.Uint16(pkt[22:24])
	flags := ""
	if proto == 6 && len(pkt) >= 34 {
		f := pkt[33]
		if f&0x02 != 0 {
			flags += " SYN"
		}
		if f&0x10 != 0 {
			flags += " ACK"
		}
		if f&0x04 != 0 {
			flags += " RST"
		}
	}
	return fmt.Sprintf("%s:%d -> %s:%d %s%s", src, sp, dst, dp, pn, flags)
}

func pump(h syscall.Handle, label string) {
	buf := make([]byte, 65535)
	for {
		n, idx, err := recv(h, buf)
		if err != nil {
			return
		}
		if n < 24 {
			continue
		}
		fmt.Printf("[%s] %s ifIdx=%d\n", label, describe(buf[:n]), idx)
	}
}

func main() {
	ifIdx := flag.Uint("ifidx", 21, "Wi-Fi Direct 接口索引（诊断显示 21）")
	secs := flag.Int("seconds", 60, "运行秒数，0=直到 Ctrl+C")
	flag.Parse()

	subnetLo := "192.168.137.0"
	subnetHi := "192.168.137.255"
	filterSrc := fmt.Sprintf("((ip.SrcAddr >= %s) and (ip.SrcAddr <= %s)) and (tcp or udp)", subnetLo, subnetHi)
	filterIf := fmt.Sprintf("ifIdx == %d", *ifIdx)

	fmt.Println("=== OneNetShare WinDivert 手机单播探测 ===")
	fmt.Printf("接口索引=%d 运行=%d秒（Ctrl+C 提前停）\n", *ifIdx, *secs)
	fmt.Printf("filterSrc: %s\n", filterSrc)
	fmt.Printf("filterIf : %s\n", filterIf)
	fmt.Println("提示：运行期间手机 curl https://connect.rom.miui.com/generate_204，观察输出")
	fmt.Println("关键看 FORWARD/src 是否抓到 src=192.168.137.x -> 公网 的 TCP SYN")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	done := make(chan struct{})
	if *secs > 0 {
		time.AfterFunc(time.Duration(*secs)*time.Second, func() { close(done) })
	}

	type probe struct {
		label  string
		layer  uint32
		filter string
	}
	probes := []probe{
		{"FORWARD/src", layerFwd, filterSrc},   // 转发层 + src∈子网（核心：pre-NAT 原始）
		{"FORWARD/if", layerFwd, filterIf},     // 转发层 + ifIdx（看该接口转发包 src）
		{"NETWORK/src", layerNetwork, filterSrc}, // 网络层 + src∈子网（对比现有行为）
	}
	for _, p := range probes {
		hd, err := open(p.filter, p.layer)
		if err != nil {
			fmt.Printf("[%s] 打开失败（跳过）: %v\n", p.label, err)
			continue
		}
		go pump(hd, p.label)
	}

	select {
	case <-done:
	case <-stop:
	}
	fmt.Println("\n=== 结束 ===")
	os.Exit(0)
}
