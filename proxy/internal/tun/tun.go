package tun

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"hotspot-proxy/internal/headers"
	"hotspot-proxy/internal/monitor"
	"hotspot-proxy/internal/netutil"
	"hotspot-proxy/internal/outboundguard"
)

const (
	ipv4        = 0x45
	tcpProtocol = 6
	udpProtocol = 17
	finFlag     = 0x01
	synFlag     = 0x02
	rstFlag     = 0x04
	ackFlag     = 0x10
	pshFlag     = 0x08
)

type packetAdapter interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
	Name() string
}

type Options struct {
	Name              string
	IP                string
	GatewayIP         string
	UpstreamInterface string
	PrefixLen         int
	Route             bool
	DNSServers        []string
}

type downSeg struct {
	seq  uint32
	data []byte
}

type connection struct {
	key          string
	clientIP     net.IP
	clientPort   uint16
	dstIP        net.IP
	dstPort      uint16
	seq          uint32
	ack          uint32
	downSegs     []downSeg // 未确认的下行段（服务器→手机），供重传
	downSent     time.Time // 最后下行发送时间，重传判断
	captive      bool      // 发往网关 :80 的本地 captive 连接（回 204，不 dial 上游）
	stateMu      sync.Mutex
	connMu       sync.Mutex // 串行化同一连接下游→上游包处理
	upstream     net.Conn
	http         *httpStreamRewriter
	httpMu       sync.Mutex
	lastSeen     atomic.Int64 // unix 纳秒；atomic 供 StartCleanup 并发读
	closed       bool
	tlsInspected bool
	tlsBuf       []byte
}

type UDPHandler func(srcIP net.IP, srcPort uint16, dstIP net.IP, dstPort uint16, payload []byte)

type Device struct {
	iface          packetAdapter
	tunIP          net.IP
	gatewayIP      net.IP
	logger         *log.Logger
	conns          sync.Map
	recentOutbound sync.Map
	udpHandler     UDPHandler
	httpEngine     *headers.Engine
	monitor        *monitor.Tracker
	outbound       *outboundguard.Guard
	captiveMatch   func(host string) bool // Host 命中 captive 域名 → 本地回 204
	ipid           uint16
	ttl            byte
	mss            int
	mu             sync.Mutex
	egress         atomic.Pointer[egressFunc] // WinDivert 注入；nil 时用 TUN 写
	closeOnce      sync.Once
	wg             sync.WaitGroup
	quit           chan struct{}
	connsOpened    atomic.Int64
	connsClosed    atomic.Int64
	dialOK         atomic.Int64
	dialErr        atomic.Int64
	retx           atomic.Int64
	downBytes      atomic.Int64
}

// egressFunc 是自定义包写出函数（WinDivert 捕获注入用），返回错误即写失败。
type egressFunc func(pkt []byte) error

func New(tunName string, tunIP string, logger *log.Logger) (*Device, error) {
	ip := net.ParseIP(tunIP)
	if ip == nil || ip.To4() == nil {
		return nil, fmt.Errorf("无效 TUN IP: %s", tunIP)
	}
	iface, err := newAdapter(tunName, ip.To4().String(), logger)
	if err != nil {
		return nil, err
	}
	return &Device{
		iface:  iface,
		tunIP:  ip.To4(),
		logger: logger,
		ttl:    64,
		mss:    1460,
		quit:   make(chan struct{}),
	}, nil
}

func (d *Device) Name() string { return d.iface.Name() }

func (d *Device) LocalIP() net.IP { return d.tunIP }

// SetGateway 设置热点网关 IP（手机流量发往的目标，如 192.168.137.1）。
// 用户态栈对发往网关 :80 的 TCP（Android captive portal 探测）在本地回
// HTTP 204，而非 dial 上游（从校园网路由不到热点网关，会超时）。
func (d *Device) SetGateway(ip net.IP) {
	if v4 := ip.To4(); v4 != nil {
		d.gatewayIP = v4
	}
}

func (d *Device) isCaptiveTarget(dstIP net.IP, dstPort uint16) bool {
	return d.gatewayIP != nil && dstIP.Equal(d.gatewayIP) && dstPort == 80
}

func (d *Device) SetUDPHandler(h UDPHandler) { d.udpHandler = h }

func (d *Device) SetHTTPEngine(engine *headers.Engine) { d.httpEngine = engine }

// SetCaptiveMatch 设置 captive 域名匹配函数（Host 命中即本地回 204）。
// 处理小米/Android captive portal 探测（connect.rom.miui.com 等），不依赖
// 上游可达性——校园网可能对 :80 拦截/返回非 204，导致 Android 判「无法访问互联网」。
func (d *Device) SetCaptiveMatch(match func(host string) bool) { d.captiveMatch = match }

func (d *Device) SetMonitor(tracker *monitor.Tracker) { d.monitor = tracker }

func (d *Device) SetOutboundGuard(guard *outboundguard.Guard) { d.outbound = guard }

func (d *Device) SetTTL(ttl int) {
	if ttl < 1 || ttl > 255 {
		ttl = 64
	}
	d.ttl = byte(ttl)
}

func (d *Device) SetMSS(mss int) {
	if mss < 1 || mss > 65535 {
		mss = 1460
	}
	d.mss = mss
}

func (d *Device) Close() {
	d.closeOnce.Do(func() {
		close(d.quit)
		if err := d.iface.Close(); err != nil {
			d.logger.Printf("关闭 TUN 设备: %v", err)
		}
		d.wg.Wait()
	})
}

func connKey(srcIP net.IP, srcPort, dstPort uint16, dstIP net.IP) string {
	return fmt.Sprintf("%s:%d->%s:%d", srcIP, srcPort, dstIP, dstPort)
}

func (d *Device) nextIPID() uint16 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ipid++
	return d.ipid
}

func checksum(data []byte) uint16 {
	var sum uint32
	for i := 0; i < len(data)-1; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if len(data)%2 == 1 {
		sum += uint32(data[len(data)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func (d *Device) writePacket(pkt []byte) error {
	if fn := d.egress.Load(); fn != nil {
		return (*fn)(pkt)
	}
	_, err := d.iface.Write(pkt)
	return err
}

// SetEgress 设置自定义包写出函数。WinDivert 捕获时用它把响应包注入热点接口
// （Outbound=1，按目标地址路由出热点口，直接到手机），替代 TUN 写。
// 传 nil 恢复默认 TUN 写。
func (d *Device) SetEgress(fn func(pkt []byte) error) {
	if fn == nil {
		d.egress.Store(nil)
		return
	}
	f := egressFunc(fn)
	d.egress.Store(&f)
}

func (d *Device) sendPacket(dstIP net.IP, dstPort uint16, srcIP net.IP, srcPort uint16,
	seq, ack uint32, flags byte, payload []byte) error {

	optLen := 0
	if flags&synFlag != 0 && flags&ackFlag != 0 && d.mss > 0 {
		optLen = 4
	}
	tcpLen := 20 + optLen + len(payload)
	totalLen := 20 + tcpLen

	pkt := make([]byte, totalLen)
	pkt[0] = ipv4
	pkt[1] = 0
	binary.BigEndian.PutUint16(pkt[2:4], uint16(totalLen))
	binary.BigEndian.PutUint16(pkt[4:6], d.nextIPID())
	binary.BigEndian.PutUint16(pkt[6:8], 0x4000)
	pkt[8] = d.ttl
	pkt[9] = tcpProtocol
	copy(pkt[12:16], srcIP.To4())
	copy(pkt[16:20], dstIP.To4())
	binary.BigEndian.PutUint16(pkt[10:12], checksum(pkt[:20]))

	t := pkt[20:]
	binary.BigEndian.PutUint16(t[0:2], srcPort)
	binary.BigEndian.PutUint16(t[2:4], dstPort)
	binary.BigEndian.PutUint32(t[4:8], seq)
	binary.BigEndian.PutUint32(t[8:12], ack)
	t[12] = byte(((20 + optLen) / 4) << 4)
	t[13] = flags
	binary.BigEndian.PutUint16(t[14:16], 8192)
	binary.BigEndian.PutUint16(t[16:18], 0)
	binary.BigEndian.PutUint16(t[18:20], 0)
	if optLen == 4 {
		t[20] = 2
		t[21] = 4
		binary.BigEndian.PutUint16(t[22:24], uint16(d.mss))
	}
	copy(t[20+optLen:], payload)

	ph := make([]byte, 12+tcpLen)
	copy(ph[0:4], srcIP.To4())
	copy(ph[4:8], dstIP.To4())
	ph[8] = 0
	ph[9] = tcpProtocol
	binary.BigEndian.PutUint16(ph[10:12], uint16(tcpLen))
	copy(ph[12:], t)
	binary.BigEndian.PutUint16(t[16:18], checksum(ph))

	return d.writePacket(pkt)
}

func (d *Device) SendUDP(srcIP net.IP, srcPort uint16, dstIP net.IP, dstPort uint16, payload []byte) error {
	udpLen := 8 + len(payload)
	totalLen := 20 + udpLen
	pkt := make([]byte, totalLen)
	pkt[0] = ipv4
	binary.BigEndian.PutUint16(pkt[2:4], uint16(totalLen))
	binary.BigEndian.PutUint16(pkt[4:6], d.nextIPID())
	binary.BigEndian.PutUint16(pkt[6:8], 0x4000)
	pkt[8] = d.ttl
	pkt[9] = udpProtocol
	copy(pkt[12:16], srcIP.To4())
	copy(pkt[16:20], dstIP.To4())
	binary.BigEndian.PutUint16(pkt[10:12], checksum(pkt[:20]))

	u := pkt[20:]
	binary.BigEndian.PutUint16(u[0:2], srcPort)
	binary.BigEndian.PutUint16(u[2:4], dstPort)
	binary.BigEndian.PutUint16(u[4:6], uint16(udpLen))
	binary.BigEndian.PutUint16(u[6:8], 0)
	copy(u[8:], payload)

	ph := make([]byte, 12+udpLen)
	copy(ph[0:4], srcIP.To4())
	copy(ph[4:8], dstIP.To4())
	ph[8] = 0
	ph[9] = udpProtocol
	binary.BigEndian.PutUint16(ph[10:12], uint16(udpLen))
	copy(ph[12:], u)
	binary.BigEndian.PutUint16(u[6:8], checksum(ph))

	d.recentOutbound.Store(hashPacket(pkt), time.Now().UnixNano())
	return d.writePacket(pkt)
}

func hashPacket(pkt []byte) uint64 {
	h := fnv.New64a()
	h.Write(pkt)
	return h.Sum64()
}

func (d *Device) isRecentOutbound(pkt []byte) bool {
	key := hashPacket(pkt)
	v, ok := d.recentOutbound.Load(key)
	if !ok {
		return false
	}
	ts, ok := v.(int64)
	if ok && time.Since(time.Unix(0, ts)) < 10*time.Second {
		return true
	}
	d.recentOutbound.Delete(key)
	return false
}

// Feed 把外部捕获的数据包喂给用户态 TCP 栈，绕过 TUN 默认路由捕获。
//
// 背景：TUN 默认路由会同时捕获代理自己的上游 dial（Windows 按 dst 路由，
// 无法区分手机流量与代理 dial），导致上游 SYN 进 TUN → handleSYN 再拦截 →
// 无限自环（dial 全超时 → WSAENOBUFS → PC 断网）。正确做法是在热点口用
// WinDivert 直接捕获手机流量喂进这里，并停用 TUN 默认路由，使上游 dial 走物理网卡。
func (d *Device) Feed(pkt []byte) {
	// 与 Run() 一致：每包起 goroutine，避免阻塞捕获循环。
	go d.handlePacket(pkt)
}

func (d *Device) Run() error {
	buf := make([]byte, 65535)
	d.logger.Printf("TUN 设备 %s 已启动 (IP=%s)", d.iface.Name(), d.tunIP)

	for {
		select {
		case <-d.quit:
			return nil
		default:
		}
		n, err := d.iface.Read(buf)
		if err != nil {
			select {
			case <-d.quit:
				return nil
			default:
			}
			d.logger.Printf("TUN 读取错误: %v", err)
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		go d.handlePacket(pkt)
	}
}

func (d *Device) handlePacket(pkt []byte) {
	if len(pkt) < 20 || pkt[0] != ipv4 || d.isRecentOutbound(pkt) {
		return
	}
	ihl := int(pkt[0]&0x0f) * 4
	if len(pkt) < ihl+8 {
		return
	}

	srcIP := net.IP(append([]byte(nil), pkt[12:16]...))
	dstIP := net.IP(append([]byte(nil), pkt[16:20]...))
	if d.outbound != nil && d.outbound.DropIPv4(pkt) {
		return
	}
	t := pkt[ihl:]

	if pkt[9] == udpProtocol {
		if len(t) < 8 {
			return
		}
		udpLen := int(binary.BigEndian.Uint16(t[4:6]))
		if udpLen < 8 || udpLen > len(t) {
			return
		}
		if d.udpHandler != nil {
			d.udpHandler(srcIP, binary.BigEndian.Uint16(t[0:2]), dstIP, binary.BigEndian.Uint16(t[2:4]), t[8:udpLen])
		}
		return
	}
	if pkt[9] != tcpProtocol || len(t) < 20 {
		return
	}

	srcPort := binary.BigEndian.Uint16(t[0:2])
	dstPort := binary.BigEndian.Uint16(t[2:4])
	seq := binary.BigEndian.Uint32(t[4:8])
	dataOff := int((t[12]>>4)&0x0f) * 4
	if dataOff < 20 || dataOff > len(t) {
		return
	}
	flags := t[13]
	payload := t[dataOff:]

	key := connKey(srcIP, srcPort, dstPort, dstIP)

	if flags&synFlag != 0 && flags&ackFlag == 0 {
		d.handleSYN(key, srcIP, srcPort, dstIP, dstPort, seq)
		return
	}

	val, ok := d.conns.Load(key)
	if !ok {
		if flags&rstFlag == 0 {
			d.sendPacket(srcIP, srcPort, dstIP, dstPort, 0, seq+uint32(len(payload)), rstFlag|ackFlag, nil)
		}
		return
	}
	c := val.(*connection)
	c.lastSeen.Store(time.Now().UnixNano())

	// 串行化同一连接的包处理：Run 为每包起 goroutine，若无锁则同一 TCP 连接的
	// 多个段会并发处理，导致上游写入乱序（破坏 HTTP 流）、tlsBuf/tlsInspected/
	// ack 数据竞态（go test -race 可复现）。connMu 保证下游→上游按到达顺序执行。
	c.connMu.Lock()
	defer c.connMu.Unlock()

	// 处理手机 ACK：确认已收到的下行段；若手机在等更早段（快重传）或发送超时，补发。
	if flags&ackFlag != 0 {
		ackNum := binary.BigEndian.Uint32(t[8:12])
		c.stateMu.Lock()
		pending := c.ackDown(ackNum)
		if pending && (ackNum < c.downSegs[0].seq || time.Since(c.downSent) > 300*time.Millisecond) {
			c.retransmitDown(d)
		}
		c.stateMu.Unlock()
	}

	if dstPort == 443 && !c.tlsInspected && d.monitor != nil {
		d.inspectTLS(c, payload, dstIP, dstPort)
	}

	if flags&rstFlag != 0 || flags&finFlag != 0 {
		d.closeConnection(c, key)
		return
	}

	if len(payload) > 0 {
		// 本地 captive 连接（手机→网关:80）：回 HTTP 204 + FIN，让连通性检测通过。
		if c.captive {
			d.sendCaptiveResponse(c)
			return
		}
		if c.upstream == nil {
			return
		}
		// 上行去重：只接受期望序列号（seq == c.ack）。手机因下行丢包重传或乱序时
		// seq != c.ack，直接丢弃只回 ACK，避免重复/乱序数据写坏上游协议流。
		c.stateMu.Lock()
		expSeq := c.ack
		c.stateMu.Unlock()
		if seq != expSeq {
			c.stateMu.Lock()
			ack := c.ack
			nextSeq := c.seq
			c.stateMu.Unlock()
			d.sendPacket(srcIP, srcPort, dstIP, dstPort, nextSeq, ack, ackFlag, nil)
			return
		}
		data := payload
		if dstPort == 80 && d.httpEngine != nil {
			c.httpMu.Lock()
			if c.http == nil {
				c.http = &httpStreamRewriter{engine: d.httpEngine, clientIP: c.clientIP.String(), captiveMatch: d.captiveMatch}
			}
			rewritten, err := c.http.Rewrite(payload)
			captive := c.http.captive
			c.httpMu.Unlock()
			// 小米/Android captive portal 探测（Host=connect.rom.miui.com 等）：
			// 本地回 HTTP 204 让连通性检测通过，不转发上游（校园网可能拦 :80）。
			if captive {
				c.stateMu.Lock()
				c.ack = seq + uint32(len(payload))
				c.stateMu.Unlock()
				d.logger.Printf("[tun] captive HTTP 探测 %s:%d -> %s:%d 回 204（Host 命中）",
					srcIP, srcPort, dstIP, dstPort)
				if c.upstream != nil {
					c.upstream.Close()
				}
				d.sendCaptiveResponse(c)
				return
			}
			if err == nil && len(rewritten) > 0 {
				data = rewritten
			}
		}
		if _, err := c.upstream.Write(data); err != nil {
			d.logger.Printf("[tun] upstream write: %v", err)
			d.closeConnection(c, key)
			return
		}
		c.stateMu.Lock()
		c.ack = seq + uint32(len(payload))
		ack := c.ack
		nextSeq := c.seq
		c.stateMu.Unlock()
		d.sendPacket(srcIP, srcPort, dstIP, dstPort, nextSeq, ack, ackFlag, nil)
	}
}

func (d *Device) inspectTLS(c *connection, payload []byte, dstIP net.IP, dstPort uint16) {
	if len(payload) == 0 {
		return
	}
	if len(c.tlsBuf) == 0 && payload[0] != 0x16 {
		c.tlsInspected = true
		return
	}
	if len(c.tlsBuf) < 32768 {
		c.tlsBuf = append(c.tlsBuf, payload...)
	}
	hello, ok := monitor.ParseClientHello(c.tlsBuf)
	if ok {
		d.monitor.RecordTLS(c.clientIP.String(), fmt.Sprintf("%s:%d", dstIP, dstPort), hello.SNI, hello.JA3)
		c.tlsInspected = true
		c.tlsBuf = nil
		return
	}
	if len(c.tlsBuf) >= 32768 {
		c.tlsInspected = true
		c.tlsBuf = nil
	}
}

func (d *Device) handleSYN(key string, srcIP net.IP, srcPort uint16, dstIP net.IP, dstPort uint16, seq uint32) {
	if _, exists := d.conns.Load(key); exists {
		return
	}

	c := &connection{
		key: key, clientIP: srcIP, clientPort: srcPort,
		dstIP: dstIP, dstPort: dstPort,
		seq: atomic.AddUint32(&globalISN, 1), ack: seq + 1,
	}
	c.lastSeen.Store(time.Now().UnixNano())
	d.conns.Store(key, c)

	d.sendPacket(dstIP, dstPort, srcIP, srcPort, c.seq, c.ack, synFlag|ackFlag, nil)

	// 发往网关 :80 的 TCP = Android captive portal / 连通性探测。
	// 本机应回 HTTP 204 让其通过，而不是用物理网卡源去 dial 上游（从校园网
	// 路由不到热点网关，i/o timeout，手机永远卡在检测）。注意：热点网关 IP
	// 在 Wi-Fi Direct 虚拟适配器上 Windows 可能不认为是可绑定本地地址，
	// 无法用真实监听，必须在用户态栈本地回包。
	if d.isCaptiveTarget(dstIP, dstPort) {
		c.captive = true
		d.logger.Printf("[tun] captive 探测 %s:%d -> 网关:80 本地回 204", srcIP, srcPort)
		return
	}

	dst := net.JoinHostPort(dstIP.String(), fmt.Sprintf("%d", dstPort))
	upstream, err := netutil.DialTimeout("tcp", dst, 10*time.Second)
	if err != nil {
		d.dialErr.Add(1)
		d.logger.Printf("[tun] dial %s: %v", dst, err)
		d.conns.Delete(key)
		d.connsClosed.Add(1)
		d.sendPacket(srcIP, srcPort, dstIP, dstPort, c.seq, c.ack, rstFlag|ackFlag, nil)
		return
	}
	d.dialOK.Add(1)
	d.connsOpened.Add(1)
	d.logger.Printf("[tun] dial ok %s (client=%s:%d)", dst, srcIP, srcPort)
	c.upstream = upstream
	d.wg.Add(1)
	go d.pumpUpstream(c)
}

var globalISN uint32 = 0x1a2b3c4d

// sendCaptiveResponse 对发往网关:80 的本地连接回 HTTP 204 No Content + FIN，
// 让 Android captive portal / 连通性检测判定网络可用，手机才会走公网 TCP。
func (d *Device) sendCaptiveResponse(c *connection) {
	resp := []byte("HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
	c.stateMu.Lock()
	seq := c.seq
	ack := c.ack
	c.seq += uint32(len(resp))
	c.stateMu.Unlock()
	d.logger.Printf("[tun] captive %s:%d 回 204 (%d 字节)", c.clientIP, c.clientPort, len(resp))
	if err := d.sendPacket(c.dstIP, c.dstPort, c.clientIP, c.clientPort, seq, ack, pshFlag|ackFlag, resp); err != nil {
		d.logger.Printf("[tun] captive 回 204: %v", err)
	}
	d.closeConnection(c, c.key)
}

func (d *Device) pumpUpstream(c *connection) {
	defer d.wg.Done()
	buf := make([]byte, 65535)
	for {
		n, err := c.upstream.Read(buf)
		if n > 0 {
			c.sendDown(d, buf[:n])
		}
		if err != nil {
			break
		}
	}
	d.closeConnection(c, c.key)
}

// sendDown 把服务器下行的数据按 MSS 分片发送给手机，并记录未确认段供重传。
// TUN 用户态 TCP 栈自身不依赖内核重传，必须自己实现：无线（Wi-Fi Direct）丢包时，
// 若只发一次，手机永远等不到丢失的段 → 长连接（微信）挂死、大流量（抖音）卡。
func (c *connection) sendDown(d *Device, payload []byte) {
	mss := d.mss
	if mss < 536 {
		mss = 1460
	}
	for off := 0; off < len(payload); {
		end := off + mss
		if end > len(payload) {
			end = len(payload)
		}
		chunk := payload[off:end]
		c.stateMu.Lock()
		seq := c.seq
		c.seq += uint32(len(chunk))
		ack := c.ack
		c.downSegs = append(c.downSegs, downSeg{seq: seq, data: append([]byte(nil), chunk...)})
		c.downSent = time.Now()
		c.stateMu.Unlock()
		d.downBytes.Add(int64(len(chunk)))
		if err := d.sendPacket(c.dstIP, c.dstPort, c.clientIP, c.clientPort, seq, ack, pshFlag|ackFlag, chunk); err != nil {
			d.logger.Printf("[tun] down send: %v", err)
		}
		off = end
	}
}

// ackDown 根据手机 ACK 号移除已确认的下行段，返回是否有未确认数据。
func (c *connection) ackDown(ackNum uint32) bool {
	for len(c.downSegs) > 0 {
		seg := c.downSegs[0]
		if seg.seq+uint32(len(seg.data)) <= ackNum {
			c.downSegs = c.downSegs[1:]
			continue
		}
		break
	}
	return len(c.downSegs) > 0
}

// retransmitDown 重传所有未确认下行段（快重传或超时重传）。
func (c *connection) retransmitDown(d *Device) {
	if len(c.downSegs) == 0 {
		return
	}
	d.retx.Add(int64(len(c.downSegs)))
	for _, seg := range c.downSegs {
		if err := d.sendPacket(c.dstIP, c.dstPort, c.clientIP, c.clientPort, seg.seq, c.ack, pshFlag|ackFlag, seg.data); err != nil {
			d.logger.Printf("[tun] down retransmit: %v", err)
		}
	}
	c.downSent = time.Now()
}

func (d *Device) closeConnection(c *connection, key string) {
	c.stateMu.Lock()
	if c.closed {
		c.stateMu.Unlock()
		return
	}
	c.closed = true
	seq, ack := c.seq, c.ack
	c.downSegs = nil
	c.stateMu.Unlock()
	d.connsClosed.Add(1)
	if d.monitor != nil {
		d.monitor.RecordClose(c.clientIP.String())
	}
	d.conns.Delete(key)
	if c.upstream != nil {
		c.upstream.Close()
	}
	d.sendPacket(c.dstIP, c.dstPort, c.clientIP, c.clientPort,
		seq, ack+1, finFlag|ackFlag, nil)
}

func (d *Device) StartCleanup() {
	go func() {
		// 快速重传：TUN 用户态 TCP 无内核重传，须定时补发未确认下行段。
		// 手机若一段时间不发包（纯下载、长连接心跳），ACK 不会进来，
		// 仅靠 handlePacket 触发重传会漏；这里兜底。
		rt := time.NewTicker(250 * time.Millisecond)
		defer rt.Stop()
		cleanup := time.NewTicker(30 * time.Second)
		defer cleanup.Stop()
		stats := time.NewTicker(5 * time.Second)
		defer stats.Stop()
		for {
			select {
			case <-d.quit:
				return
			case <-stats.C:
				d.logger.Printf("[tun][stats] conns=%d dial_ok=%d dial_err=%d retx=%d down_bytes=%d closed=%d",
					d.connsOpened.Load(), d.dialOK.Load(), d.dialErr.Load(), d.retx.Load(), d.downBytes.Load(), d.connsClosed.Load())
			case <-rt.C:
				d.conns.Range(func(k, v interface{}) bool {
					c := v.(*connection)
					c.stateMu.Lock()
					if len(c.downSegs) > 0 && time.Since(c.downSent) > 500*time.Millisecond {
						c.retransmitDown(d)
					}
					c.stateMu.Unlock()
					return true
				})
			case <-cleanup.C:
				now := time.Now()
				d.conns.Range(func(k, v interface{}) bool {
					c := v.(*connection)
					lastSeen := time.Unix(0, c.lastSeen.Load())
					if now.Sub(lastSeen) > 5*time.Minute {
						d.closeConnection(c, c.key)
					}
					return true
				})
				d.recentOutbound.Range(func(k, v interface{}) bool {
					ts, ok := v.(int64)
					if !ok || time.Since(time.Unix(0, ts)) > 30*time.Second {
						d.recentOutbound.Delete(k)
					}
					return true
				})
			}
		}
	}()
}
