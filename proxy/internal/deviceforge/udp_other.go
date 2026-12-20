//go:build !linux

package deviceforge

import (
	"encoding/binary"
	"fmt"
	"net"
)

func startUDPListeners(m *Manager, mode string) error {
	return fmt.Errorf("DeviceForge UDP 透明接管仅支持 Linux")
}

func markOutboundConn(conn *net.UDPConn) error { return nil }

// StartWindowsDNSServer 在 Windows 栈上监听 0.0.0.0:53（UDP），真实应答手机
// 发往网关 192.168.137.1:53 的 DNS 查询。响应经 Windows 栈正常回包（一定达
// 手机），绕开 WinDivert 注入不达（src=192.168.137.1 被源校验丢弃）。
// 前提：capture 过滤器不再捕获 dst=网关 UDP:53（让查询进 Windows 栈）。
func (m *Manager) StartWindowsDNSServer() error {
	addr := &net.UDPAddr{IP: net.IPv4zero, Port: 53}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return fmt.Errorf("监听 0.0.0.0:53 失败: %w", err)
	}
	m.logger.Printf("[deviceforge] Windows 栈 DNS 监听 0.0.0.0:53 已启动（手机查网关:53 走本机应答）")
	go func() {
		buf := make([]byte, 65535)
		for {
			n, raddr, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			pkt := append([]byte(nil), buf[:n]...)
			go m.handleWindowsDNS(conn, raddr, pkt)
		}
	}()
	return nil
}

func (m *Manager) handleWindowsDNS(conn *net.UDPConn, raddr *net.UDPAddr, pkt []byte) {
	cfg := m.loader.Get().DeviceForge
	if !cfg.Enabled || !cfg.UDP.Enabled || !cfg.DNS.Enabled {
		return
	}
	name := DNSQueryName(pkt)
	m.logger.Printf("[probe][DNS监控] 手机查询 client=%s dst=192.168.137.1:53 name=%s", raddr.IP, name)
	if cfg.DNS.IsEmbedded() && m.dns != nil {
		queryCfg := cfg.DNS
		queryCfg.ForceTCP = false
		q, _ := NormalizeDNSQuery(pkt, queryCfg)
		resp, hit, err := m.dns.resolve(q, cfg.DNS)
		if err != nil {
			m.logger.Printf("[probe][DNS证据] 手机查询 %s 已收到但上游查询失败: %v；判定=DNS 代理未转发成功", name, err)
			return
		}
		source := "上游"
		if hit {
			source = "缓存"
		}
		// 响应内容诊断：查询/响应事务 ID、QR、RCODE、长度、前 16 字节——
		// 判定手机"重试"到底是响应未达（方向丢）还是内容无效（ID/格式）。
		var qid, rid uint16
		if len(q) >= 2 {
			qid = binary.BigEndian.Uint16(q[0:2])
		}
		rcode := uint16(0)
		qr := 0
		if len(resp) >= 12 {
			rid = binary.BigEndian.Uint16(resp[0:2])
			fl := binary.BigEndian.Uint16(resp[2:4])
			qr = int((fl >> 15) & 1)
			rcode = fl & 0xF
		}
		hexLen := len(resp)
		if hexLen > 16 {
			hexLen = 16
		}
		m.logger.Printf("[probe][DNS诊断] name=%s client=%s source=%s queryID=%d respID=%d QR=%d RCODE=%d len=%d hex=%x",
			name, raddr.IP, source, qid, rid, qr, rcode, len(resp), resp[:hexLen])
		if _, err := conn.WriteToUDP(resp, raddr); err != nil {
			m.logger.Printf("[deviceforge] windows dns reply: %v", err)
		}
		return
	}
	m.logger.Printf("[probe][DNS代理] name=%s client=%s 非内嵌模式，跳过", name, raddr.IP)
}
