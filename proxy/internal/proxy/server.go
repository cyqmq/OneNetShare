package proxy

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"hotspot-proxy/internal/config"
	"hotspot-proxy/internal/headers"
	"hotspot-proxy/internal/monitor"
	"hotspot-proxy/internal/netutil"
	"hotspot-proxy/internal/redirect"
)

// Dialer 抽象出站拨号（生产环境传 *multiline.Dialer；为 nil 时走默认路由）。
type Dialer interface {
	DialTimeout(network, address string, timeout time.Duration) (net.Conn, error)
}

type Server struct {
	loader   *config.Loader
	engine   *headers.Engine
	logger   *log.Logger
	listener net.Listener
	wg       sync.WaitGroup
	quit     chan struct{}
	monitor  *monitor.Tracker
	dialer   Dialer
}

func NewServer(loader *config.Loader, logger *log.Logger, trackers ...*monitor.Tracker) *Server {
	tracker := monitor.New(logger, func() bool { return loader.Get().Monitor.IsEnabled() })
	if len(trackers) > 0 && trackers[0] != nil {
		tracker = trackers[0]
	}
	return &Server{
		loader:  loader,
		engine:  headers.NewEngine(loader, tracker),
		logger:  logger,
		quit:    make(chan struct{}),
		monitor: tracker,
	}
}

func (s *Server) SetHeaderEngine(engine *headers.Engine) {
	if engine != nil {
		s.engine = engine
	}
}

// SetDialer 设置出站拨号器（多线聚合时按权重把新连接分配到各 WAN 线路）。
func (s *Server) SetDialer(d Dialer) {
	if d != nil {
		s.dialer = d
	}
}

func (s *Server) handleCaptive(client net.Conn, req *headers.Request) bool {
	path := req.Path
	if idx := strings.Index(path, "://"); idx >= 0 {
		rest := path[idx+3:]
		if part := strings.IndexAny(rest, "/?"); part >= 0 {
			path = rest[part:]
		} else {
			path = "/"
		}
	}
	cfg := s.loader.Get()
	c := cfg.DeviceForge.Captive
	if !cfg.DeviceForge.Enabled || !config.CaptiveHTTPMatch(c, req.Host, path) {
		return false
	}
	label := captiveHTTPLabel(req.Host)
	if c.Mode == "drop" {
		s.logger.Printf("[probe] 拦截 %s -> 丢弃", label)
		return true
	}

	code := c.HTTPCode
	if code <= 0 {
		code = http.StatusNoContent
	}
	body := c.HTTPBody
	fmt.Fprintf(client, "HTTP/1.1 %d %s\r\nContent-Length: %d\r\nConnection: close\r\nCache-Control: no-store\r\n\r\n%s",
		code, http.StatusText(code), len(body), body)
	s.logger.Printf("[probe] 拦截 %s -> 伪造返回 %d", label, code)
	return true
}

func captiveHTTPLabel(host string) string {
	lower := strings.ToLower(host)
	switch {
	case strings.Contains(lower, "apple"):
		return "苹果 Captive 探针"
	case strings.Contains(lower, "msft") || strings.Contains(lower, "microsoft"):
		return "微软 Captive 探针"
	case strings.Contains(lower, "android") || strings.Contains(lower, "google") || strings.Contains(lower, "gstatic"):
		return "安卓 Captive 探针"
	case strings.Contains(lower, "firefox") || strings.Contains(lower, "mozill"):
		return "Firefox Captive 探针"
	case host == "":
		return "Captive 探针"
	default:
		return host
	}
}

func (s *Server) listen(addr string) (net.Listener, error) {
	if s.loader.Get().Mode == "tproxy" {
		return redirect.ListenTransparent(addr)
	}
	return net.Listen("tcp", addr)
}

func (s *Server) ListenHTTPS(addr string) error {
	ln, err := s.listen(addr)
	if err != nil {
		return fmt.Errorf("监听 HTTPS 端口 %s 失败: %w", addr, err)
	}
	go s.acceptLoop(ln, "https")
	return nil
}

func (s *Server) Run(addr string) error {
	ln, err := s.listen(addr)
	if err != nil {
		return fmt.Errorf("监听 HTTP 端口 %s 失败: %w", addr, err)
	}
	s.listener = ln
	s.acceptLoop(ln, "http")
	return nil
}

func (s *Server) Close() {
	close(s.quit)
	if s.listener != nil {
		s.listener.Close()
	}
	s.wg.Wait()
}

func (s *Server) acceptLoop(ln net.Listener, kind string) {
	s.logger.Printf("监听 %s 代理: %s", kind, ln.Addr())
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-s.quit:
				return
			default:
				s.logger.Printf("accept 错误: %v", err)
				time.Sleep(100 * time.Millisecond)
				continue
			}
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer conn.Close()
			s.handle(conn.(*net.TCPConn), kind)
		}()
	}
}

func (s *Server) handle(client *net.TCPConn, kind string) {
	client.SetNoDelay(true)
	cfg := s.loader.Get()
	if s.monitor != nil {
		defer s.monitor.RecordClose(client.RemoteAddr().String())
	}

	var dst string
	if cfg.Mode == "forward" {
		// forward mode determines destination from HTTP request / CONNECT
		dst = ""
	} else {
		var err error
		dst, err = redirect.OriginalDst(client)
		if err != nil {
			s.logger.Printf("获取原始目标失败: %v", err)
			return
		}
	}

	if kind == "https" {
		if cfg.Mode == "forward" {
			s.handleForwardConnect(client)
		} else {
			s.handleTunnel(client, dst)
		}
		return
	}

	if cfg.Mode == "forward" {
		s.handleForwardHTTP(client)
		return
	}
	s.handleTransparentHTTP(client, dst)
}

func (s *Server) dial(dst string) (net.Conn, error) {
	var conn net.Conn
	var err error
	if s.dialer != nil {
		conn, err = s.dialer.DialTimeout("tcp", dst, 15*time.Second)
	} else {
		conn, err = netutil.DialTimeout("tcp", dst, 15*time.Second)
	}
	if err != nil {
		return nil, fmt.Errorf("连接目标 %s 失败: %w", dst, err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.SetNoDelay(true)
	} else if tc, ok := conn.(interface{ SetNoDelay(bool) error }); ok {
		tc.SetNoDelay(true)
	}
	return conn, nil
}

func isLocalTarget(dst string) bool {
	host, _, err := net.SplitHostPort(dst)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if ipnet, ok := addr.(*net.IPNet); ok && ipnet.IP.Equal(ip) {
			return true
		}
	}
	return false
}

func (s *Server) handleTunnel(client *net.TCPConn, dst string) {
	s.tunnel(client, bufio.NewReaderSize(client, 32768), dst)
}

// tunnel 把已缓冲的 reader + client 原样透传到 dst（TLS/任意非 HTTP TCP）。
func (s *Server) tunnel(client *net.TCPConn, reader *bufio.Reader, dst string) {
	if isLocalTarget(dst) {
		return
	}
	target, err := s.dial(dst)
	if err != nil {
		s.logger.Printf("[tunnel] %v", err)
		return
	}
	defer target.Close()

	if s.monitor != nil {
		s.monitor.InspectTLS(client, reader, client.RemoteAddr().String(), dst)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		io.Copy(target, reader)
		if c, ok := target.(interface{ CloseWrite() error }); ok {
			_ = c.CloseWrite()
		}
	}()
	go func() { defer wg.Done(); io.Copy(client, target); client.CloseWrite() }()
	wg.Wait()
}

// looksLikeHTTPStart 判断首字节是否可能是 HTTP 请求行开头：HTTP 方法均为大写字母
// （GET/POST/CONNECT/...）；TLS ClientHello 是 0x16，SSH 是 'S'（会被当 HTTP 解析后失败，
// 极少见，不影响）。非大写字母的流量一律按原始 TCP 隧道透传。
func looksLikeHTTPStart(b byte) bool { return b >= 'A' && b <= 'Z' }

func (s *Server) handleTransparentHTTP(client *net.TCPConn, dst string) {
	reader := bufio.NewReader(client)
	// redirect 模式把 br-lan 的全部 TCP 重定向到本端口；只有明文 HTTP 才能解析改写。
	// 首字节非大写字母（TLS ClientHello=0x16、SSH、其它二进制协议）→ 按原始 TCP 隧道
	// 透传到原目标（SO_ORIGINAL_DST），否则手机 HTTPS 会被当作 HTTP 解析失败断开。
	head, perr := reader.Peek(1)
	if perr != nil {
		return
	}
	if !looksLikeHTTPStart(head[0]) {
		s.tunnel(client, reader, dst)
		return
	}
	req, err := headers.ParseRequest(reader)
	if err != nil {
		s.logger.Printf("[http] %v", err)
		return
	}
	if s.handleCaptive(client, req) {
		return
	}

	_, rewritten, err := s.engine.RewriteWithClient(req, dst, client.RemoteAddr().String())
	if err != nil {
		s.logger.Printf("[http] rewrite: %v", err)
		return
	}

	target, err := s.dial(dst)
	if err != nil {
		s.logger.Printf("[http] %v", err)
		return
	}
	defer target.Close()

	if _, err := io.WriteString(target, rewritten); err != nil {
		s.logger.Printf("[http] 写请求失败: %v", err)
		return
	}
	if err := headers.CopyRequestBody(target, reader, req.Headers); err != nil {
		s.logger.Printf("[http] 写 Body 失败: %v", err)
		return
	}

	respReader := bufio.NewReader(target)
	if _, err := s.relayResponse(client, respReader); err != nil {
		s.logger.Printf("[http] 响应转发失败: %v", err)
	}
}

func (s *Server) relayResponse(client net.Conn, resp *bufio.Reader) (int64, error) {
	statusLine, err := resp.ReadString('\n')
	if err != nil {
		return 0, err
	}
	if _, err := io.WriteString(client, statusLine); err != nil {
		return 0, err
	}

	var respHeaders []headers.Header
	for {
		line, err := resp.ReadString('\n')
		if err != nil {
			return 0, err
		}
		line = strings.TrimRight(line, "\r\n")
		if _, err := io.WriteString(client, line+"\r\n"); err != nil {
			return 0, err
		}
		if line == "" {
			break
		}
		if idx := strings.IndexByte(line, ':'); idx > 0 {
			respHeaders = append(respHeaders, headers.Header{Key: line[:idx], Value: strings.TrimSpace(line[idx+1:])})
		}
	}
	if err := headers.CopyResponseBody(client, resp, respHeaders); err != nil {
		return 0, err
	}
	return 0, nil
}

func (s *Server) handleForwardHTTP(client *net.TCPConn) {
	reader := bufio.NewReader(client)
	req, err := headers.ParseRequest(reader)
	if err != nil {
		s.logger.Printf("[forward] %v", err)
		return
	}

	if strings.EqualFold(req.Method, "CONNECT") {
		s.relayConnect(client, reader, req.URI)
		return
	}
	if s.handleCaptive(client, req) {
		return
	}

	host, port, err := extractForwardDst(req)
	if err != nil {
		s.logger.Printf("[forward] %v", err)
		return
	}
	dst := net.JoinHostPort(host, port)

	_, rewritten, err := s.engine.RewriteWithClient(req, dst, client.RemoteAddr().String())
	if err != nil {
		s.logger.Printf("[forward] rewrite: %v", err)
		return
	}

	target, err := s.dial(dst)
	if err != nil {
		s.logger.Printf("[forward] %v", err)
		return
	}
	defer target.Close()

	if _, err := io.WriteString(target, rewritten); err != nil {
		return
	}
	if err := headers.CopyRequestBody(target, reader, req.Headers); err != nil {
		return
	}

	resp := bufio.NewReader(target)
	if _, err := s.relayResponse(client, resp); err != nil {
		s.logger.Printf("[forward] 响应失败: %v", err)
	}
}

func extractForwardDst(req *headers.Request) (string, string, error) {
	if strings.HasPrefix(req.URI, "http://") {
		rest := req.URI[len("http://"):]
		idx := strings.IndexAny(rest, "/?")
		hostport := rest
		if idx > 0 {
			hostport = rest[:idx]
		}
		host, port, err := net.SplitHostPort(hostport)
		if err != nil {
			return hostport, "80", nil
		}
		return host, port, nil
	}
	if req.Host != "" {
		host, port, err := net.SplitHostPort(req.Host)
		if err != nil {
			return req.Host, "80", nil
		}
		return host, port, nil
	}
	return "", "", fmt.Errorf("无法确定目标主机")
}

func (s *Server) handleForwardConnect(client *net.TCPConn) {
	reader := bufio.NewReader(client)
	line, err := reader.ReadString('\n')
	if err != nil {
		return
	}
	parts := strings.Fields(line)
	if len(parts) < 2 || !strings.EqualFold(parts[0], "CONNECT") {
		io.WriteString(client, "HTTP/1.1 400 Bad Request\r\n\r\n")
		return
	}
	for {
		h, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		if strings.TrimRight(h, "\r\n") == "" {
			break
		}
	}
	s.relayConnect(client, reader, parts[1])
}

func (s *Server) relayConnect(client *net.TCPConn, reader *bufio.Reader, dst string) {
	if _, _, err := net.SplitHostPort(dst); err != nil {
		dst = net.JoinHostPort(dst, "443")
	}
	// captive 域名 HTTPS 探测（CONNECT connect.rom.miui.com:443）不静默丢弃：
	// 丢弃会让 Android 收连接重置 → 判探测失败 → 「无法访问互联网」→ 拦 App。
	// 转发到真实服务器（可达时返回真实 204，Android 判定网络可用）；若不可达
	// dial 失败回 502，Android 换下一个探测（HTTP 探测已由 handleCaptive 回 204）。
	target, err := s.dial(dst)
	if err != nil {
		io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer target.Close()
	io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
	if s.monitor != nil {
		s.monitor.InspectTLS(client, reader, client.RemoteAddr().String(), dst)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); io.Copy(target, reader) }()
	go func() { defer wg.Done(); io.Copy(client, target) }()
	wg.Wait()
}
