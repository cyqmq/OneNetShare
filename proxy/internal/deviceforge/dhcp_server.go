//go:build !linux

package deviceforge

import (
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"sync"
	"time"
)

// DHCP 服务器：替代 Windows ICS 的 DHCP，让手机在 ICS 停止后仍能拿到 IP。
//
// 背景：Windows 移动热点（ICS/SharedAccess）会在 WinDivert 可见层之下 NAT 手机
// 单播，导致 WinDivert 抓不到手机公网包（pktmon 铁证：手机 SYN 被 ICS NAT 后
// SYN-ACK 不 un-NAT 回手机）。修法 = 停 ICS + proxy 自备 DHCP + proxy 转发。
// 此服务器监听 0.0.0.0:67，应答 DISCOVER→OFFER、REQUEST→ACK，网关/DNS 指向
// 热点网关（192.168.137.1），让手机继续用 proxy 的 DNS/portal/转发。

const (
	dhcpMagicCookie = 0x63825363
	dhcpPortServer  = 67
	dhcpPortClient  = 68
	dhcpLeaseTime   = 24 * 3600 // 秒
)

// DHCP 消息类型（option 53）
const (
	dhcpDiscover = 1
	dhcpOffer    = 2
	dhcpRequest  = 3
	dhcpDecline  = 4
	dhcpAck      = 5
	dhcpNak      = 6
	dhcpRelease  = 7
	dhcpInform   = 8
)

type dhcpServer struct {
	conn      *net.UDPConn
	gateway   net.IP
	dns       net.IP
	mask      net.IP
	poolLow   uint32
	poolHigh  uint32
	leaseSec  uint32
	logger    *log.Logger
	mu        sync.Mutex
	leases    map[string]uint32 // MAC 字符串 → 分配的 IP
	nextIP    uint32            // 下一个待分配 IP
	startedAt time.Time
}

// StartDHCPServer 启动 DHCP 服务器，监听 gateway:67（源 IP=网关，回包经 Windows
// 栈一定达手机）。subnetCIDR 形如 192.168.137.0/24；gateway/dns 为热点网关/DNS
// （通常都是 192.168.137.1）。返回停止函数与错误。
func StartDHCPServer(subnetCIDR string, gateway, dns net.IP, logger *log.Logger) (func(), error) {
	_, ipNet, err := net.ParseCIDR(subnetCIDR)
	if err != nil {
		return nil, fmt.Errorf("无效 DHCP 子网 %q: %w", subnetCIDR, err)
	}
	ip := ipNet.IP.To4()
	mask := ipNet.Mask
	if ip == nil || len(mask) != 4 {
		return nil, fmt.Errorf("无效 DHCP 子网 %q", subnetCIDR)
	}
	// 子网基础 IP（网络地址），如 192.168.137.0
	base := binary.BigEndian.Uint32(ip) & binary.BigEndian.Uint32(mask)
	// 地址池：base+100 .. base+200（避开 .1 网关与 .0 网络）
	poolLow := base + 100
	poolHigh := base + 200
	if poolHigh > base+250 {
		poolHigh = base + 250
	}
	gw := gateway.To4()
	if gw == nil {
		gw = net.IPv4(byte(base>>24), byte(base>>16), byte(base>>8), 1)
	}
	dnsIP := dns.To4()
	if dnsIP == nil {
		dnsIP = gw
	}

	s := &dhcpServer{
		gateway:  gw,
		dns:      dnsIP,
		mask:     net.IPv4(mask[0], mask[1], mask[2], mask[3]),
		poolLow:  poolLow,
		poolHigh: poolHigh,
		leaseSec: dhcpLeaseTime,
		logger:   logger,
		leases:   make(map[string]uint32),
		nextIP:   poolLow,
	}

	// 优先绑定网关 IP:67，使回包源 IP=网关（手机 DHCP 客户端接受服务器地址）。
	// 停 ICS 后热点适配器重建，网关 IP 可能短暂丢失；轮询等待恢复（最多 20s）
	// 再绑定，避免回包源 IP 变成上游 IP（手机丢弃）或干扰上游 DHCP。
	var conn *net.UDPConn
	var lastErr error
	for i := 0; i < 20; i++ {
		conn, lastErr = net.ListenUDP("udp", &net.UDPAddr{IP: gw, Port: dhcpPortServer})
		if lastErr == nil {
			break
		}
		time.Sleep(1 * time.Second)
	}
	if conn == nil {
		// 网关 IP 不可绑定（AP 掉/枚举问题）：退化 0.0.0.0:67。此时回包源 IP
		// 可能非网关，但 option 54 已设网关；且 MAC 过滤避免应答上游接口。
		conn, lastErr = net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero, Port: dhcpPortServer})
		if lastErr != nil {
			return nil, fmt.Errorf("监听 DHCP %s:%d 失败: %w", gw, dhcpPortServer, lastErr)
		}
	}
	s.conn = conn

	logger.Printf("[dhcp] 服务器已启动 %s:%d 池=%s-%s 网关=%s DNS=%s",
		gw, dhcpPortServer, ipToString(s.poolLow), ipToString(s.poolHigh), gw, dnsIP)

	go func() {
		buf := make([]byte, 1500)
		for {
			n, raddr, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			pkt := append([]byte(nil), buf[:n]...)
			go s.handlePacket(raddr, pkt)
		}
	}()

	return func() { conn.Close() }, nil
}

func (s *dhcpServer) handlePacket(raddr *net.UDPAddr, pkt []byte) {
	if len(pkt) < 240 {
		return
	}
	op := pkt[0]
	if op != 1 { // BOOTREQUEST
		return
	}
	xid := binary.BigEndian.Uint32(pkt[4:8])
	flags := binary.BigEndian.Uint16(pkt[10:12])
	chaddr := pkt[28:44]
	clientMAC := macString(chaddr[:6])

	// 忽略宿主自身接口的 DHCP（以太网续租、vEthernet 等），避免 proxy DHCP
	// server 应答上游接口、干扰校园网 DHCP。实测：绑定退化到 0.0.0.0:67 时
	// 收到以太网（MAC b0:25:aa:84:00:10）的 DISCOVER，必须过滤。
	if isLocalMAC(chaddr[:6]) {
		s.logger.Printf("[dhcp] 忽略本地接口 DHCP 请求（chaddr=%s）", clientMAC)
		return
	}

	msgType, requestedIP := parseDHCPOptions(pkt[240:])
	s.logger.Printf("[dhcp] %s %s xid=%08x flags=%04x requested=%s",
		dhcpTypeName(msgType), clientMAC, xid, flags, ipToString(requestedIP))

	now := uint32(time.Now().Unix())

	switch msgType {
	case dhcpDiscover:
		ip := s.allocateIP(clientMAC)
		if ip == 0 {
			return // 无可用 IP
		}
		resp := s.buildReply(pkt, dhcpOffer, xid, flags, chaddr, ip, now)
		s.sendReply(raddr, flags, chaddr, uint32ToIP(ip), resp)
	case dhcpRequest:
		ip := s.requestedOrLease(clientMAC, requestedIP)
		if ip == 0 {
			// 未分配 → NAK
			resp := s.buildReply(pkt, dhcpNak, xid, flags, chaddr, 0, now)
			s.sendReply(raddr, flags, chaddr, nil, resp)
			return
		}
		s.mu.Lock()
		s.leases[clientMAC] = ip
		s.mu.Unlock()
		resp := s.buildReply(pkt, dhcpAck, xid, flags, chaddr, ip, now)
		s.sendReply(raddr, flags, chaddr, uint32ToIP(ip), resp)
	case dhcpDecline, dhcpRelease:
		s.mu.Lock()
		delete(s.leases, clientMAC)
		s.mu.Unlock()
	}
}

func (s *dhcpServer) allocateIP(mac string) uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ip, ok := s.leases[mac]; ok {
		return ip
	}
	// 找一个未占用的 IP
	for i := uint32(0); i <= s.poolHigh-s.poolLow; i++ {
		candidate := s.poolLow + ((s.nextIP - s.poolLow + i) % (s.poolHigh - s.poolLow + 1))
		used := false
		for _, v := range s.leases {
			if v == candidate {
				used = true
				break
			}
		}
		if !used {
			s.nextIP = candidate + 1
			s.leases[mac] = candidate
			return candidate
		}
	}
	return 0
}

func (s *dhcpServer) requestedOrLease(mac string, requested uint32) uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ip, ok := s.leases[mac]; ok {
		return ip
	}
	if requested >= s.poolLow && requested <= s.poolHigh && requested != s.gatewayUint() {
		s.leases[mac] = requested
		return requested
	}
	return 0
}

func (s *dhcpServer) gatewayUint() uint32 {
	return binary.BigEndian.Uint32(s.gateway.To4())
}

func (s *dhcpServer) buildReply(req []byte, msgType byte, xid uint32, flags uint16, chaddr []byte, yiaddr uint32, now uint32) []byte {
	// 复制 BOOTP 头，改写为 BOOTREPLY
	resp := make([]byte, 240)
	copy(resp, req[:240])
	resp[0] = 2 // BOOTREPLY
	resp[1] = 1 // htype ethernet
	resp[2] = 6 // hlen
	resp[3] = 0
	binary.BigEndian.PutUint32(resp[4:8], xid)
	binary.BigEndian.PutUint16(resp[8:10], 0) // secs
	// flags：保留请求的广播标志；若无则置 0x8000（广播）
	if flags&0x8000 == 0 {
		binary.BigEndian.PutUint16(resp[10:12], 0x8000)
	}
	binary.BigEndian.PutUint32(resp[12:16], 0)      // ciaddr
	binary.BigEndian.PutUint32(resp[16:20], yiaddr) // yiaddr（分配的 IP）
	copy(resp[20:24], s.gateway.To4())              // siaddr=服务器
	binary.BigEndian.PutUint32(resp[24:28], 0)      // giaddr
	copy(resp[28:44], chaddr)                       // chaddr
	// sname/file 保持 0

	// magic cookie
	binary.BigEndian.PutUint32(resp[236:240], dhcpMagicCookie)

	// options
	opts := make([]byte, 0, 128)
	opts = appendOpt(opts, 53, 1, []byte{msgType}) // message type
	opts = appendOpt(opts, 54, 4, s.gateway.To4()) // server ID = 网关
	if msgType == dhcpOffer || msgType == dhcpAck {
		opts = appendOpt(opts, 51, 4, uint32ToBytes(s.leaseSec)) // lease time
		opts = appendOpt(opts, 1, 4, s.mask.To4())               // subnet mask
		opts = appendOpt(opts, 3, 4, s.gateway.To4())            // router
		opts = appendOpt(opts, 6, 4, s.dns.To4())                // DNS
		// 广播地址
		bcast := uint32ToBytes(binary.BigEndian.Uint32(s.gateway.To4())&binary.BigEndian.Uint32(s.mask.To4()) | ^binary.BigEndian.Uint32(s.mask.To4()))
		opts = appendOpt(opts, 28, 4, bcast)
	}
	opts = append(opts, 255) // end

	return append(resp, opts...)
}

func (s *dhcpServer) sendReply(raddr *net.UDPAddr, flags uint16, chaddr []byte, ip net.IP, resp []byte) {
	// 广播到 255.255.255.255:68（手机 DHCP 客户端在拿到 IP 前监听广播）。
	dst := &net.UDPAddr{IP: net.IPv4bcast, Port: dhcpPortClient}
	if flags&0x8000 == 0 && ip != nil {
		// 客户端支持单播且已知道 IP：尝试单播，失败则广播。
		dst = &net.UDPAddr{IP: ip, Port: dhcpPortClient}
	}
	if _, err := s.conn.WriteToUDP(resp, dst); err != nil {
		// 单播失败 → 广播
		if _, err2 := s.conn.WriteToUDP(resp, &net.UDPAddr{IP: net.IPv4bcast, Port: dhcpPortClient}); err2 != nil {
			s.logger.Printf("[dhcp] 发送失败: %v / %v", err, err2)
		}
	}
}

func parseDHCPOptions(opts []byte) (msgType byte, requestedIP uint32) {
	for i := 0; i < len(opts); {
		code := opts[i]
		if code == 255 {
			break
		}
		if i+1 >= len(opts) {
			break
		}
		length := int(opts[i+1])
		if i+2+length > len(opts) {
			break
		}
		data := opts[i+2 : i+2+length]
		switch code {
		case 53:
			if len(data) >= 1 {
				msgType = data[0]
			}
		case 50:
			if len(data) >= 4 {
				requestedIP = binary.BigEndian.Uint32(data[:4])
			}
		}
		i += 2 + length
	}
	return
}

func appendOpt(out []byte, code byte, length byte, data []byte) []byte {
	out = append(out, code, length)
	return append(out, data...)
}

func uint32ToBytes(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func uint32ToIP(v uint32) net.IP {
	return net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

func ipToString(v uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

func macString(b []byte) string {
	if len(b) < 6 {
		return ""
	}
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

// isLocalMAC 判断 MAC 是否属于宿主任一本地接口（以太网、vEthernet、热点等）。
// DHCP server 用它过滤宿主自身接口的续租/广播请求，只应答手机等外部客户端。
func isLocalMAC(mac []byte) bool {
	if len(mac) < 6 {
		return false
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, ifc := range ifs {
		if len(ifc.HardwareAddr) != 6 {
			continue
		}
		equal := true
		for i := 0; i < 6; i++ {
			if ifc.HardwareAddr[i] != mac[i] {
				equal = false
				break
			}
		}
		if equal {
			return true
		}
	}
	return false
}

func dhcpTypeName(t byte) string {
	switch t {
	case dhcpDiscover:
		return "DISCOVER"
	case dhcpRequest:
		return "REQUEST"
	case dhcpDecline:
		return "DECLINE"
	case dhcpRelease:
		return "RELEASE"
	case dhcpInform:
		return "INFORM"
	default:
		return fmt.Sprintf("TYPE%d", t)
	}
}
