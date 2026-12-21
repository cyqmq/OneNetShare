//go:build windows

package capture

import (
	"net"
	"testing"
	"unsafe"
)

func TestPhoneFilter(t *testing.T) {
	f := phoneFilter("192.168.137.0/24", net.ParseIP("192.168.137.1"))
	t.Logf("filter = %s", f)
	// 括号平衡
	open, close := 0, 0
	for _, c := range f {
		if c == '(' {
			open++
		} else if c == ')' {
			close++
		}
	}
	if open != close {
		t.Fatalf("括号不平衡: open=%d close=%d\n%s", open, close, f)
	}
	if f == "false" {
		t.Fatalf("无效子网返回 false")
	}
	// 应包含关键条件（dst=网关的 :53/:80 已移除，走 Windows 栈本机监听）
	for _, want := range []string{"ip.SrcAddr >= 192.168.137.0", "ip.SrcAddr <= 192.168.137.255", "ip.DstAddr != 255.255.255.255", "udp.DstPort != 67", "udp.DstPort != 68", "tcp or", "ip.SrcAddr != 192.168.137.1", "ip.DstAddr < 192.168.137.0", "ip.DstAddr > 192.168.137.255", "ip.DstAddr < 224.0.0.0"} {
		if !contains(f, want) {
			t.Fatalf("过滤缺少 %q\n%s", want, f)
		}
	}
	// 不应再捕获网关:53/:80（走 Windows 栈真实监听）
	for _, banned := range []string{"ip.DstAddr == 192.168.137.1", "udp.DstPort == 53", "tcp.DstPort == 80"} {
		if contains(f, banned) {
			t.Fatalf("过滤不应含 %q（网关:53/:80 应走 Windows 栈）\n%s", banned, f)
		}
	}
	t.Logf("OK: 括号平衡 open=%d, 含关键条件", open)
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestFindHotspotInterface(t *testing.T) {
	// 本机可能没有热点接口，返回 0 即可（不报错）。
	idx, gw := findHotspotInterface("192.168.137.0/24")
	t.Logf("hotspot ifIdx = %d gw = %v", idx, gw)
}

func TestAddressSize(t *testing.T) {
	// WINDIVERT_ADDRESS 在 x64 是 80 字节（16 头 + 64 联合体）。结构体过小会
	// 导致 WinDivertRecv/Send 写越界。
	if got := unsafe.Sizeof(windivertAddress{}); got != 80 {
		t.Fatalf("WINDIVERT_ADDRESS 大小应为 80 字节，实际 %d", got)
	}
	// Outbound 位在 bit 17（Layer:8 + Event:8 + Sniffed:1）。
	if addrFlagOutbound != 1<<17 {
		t.Fatalf("Outbound 位应为 1<<17，实际 %#x", addrFlagOutbound)
	}
	// 注入标志 = Outbound | IP/TCP/UDP 校验和有效 = 0xE20000（EasyHotspot addr[10]=0xe2）。
	if addrFlagInject != 0xE20000 {
		t.Fatalf("注入标志应为 0xE20000，实际 %#x", addrFlagInject)
	}
	t.Logf("OK: address=80 字节, outbound bit=0x%x, inject flags=0x%x", addrFlagOutbound, addrFlagInject)
}
