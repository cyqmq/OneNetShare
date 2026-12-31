// Package multiline 实现多线（一账号多终端 / 多账号多拨）带宽聚合：
//   - setup*.go：按配置创建/删除 macvlan 虚拟 WAN（OpenWrt UCI/netifd）
//   - dialer.go：透明代理出站拨号器，按权重（平滑加权轮询）把每条新 TCP 连接
//     绑定到不同线路（SO_BINDTODEVICE + 源 IP），实现连接级负载均衡/带宽叠加；
//     单条连接仍走单条线（多线程/多连接下载可叠加，单文件下载受单终端限速）
package multiline

import (
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hotspot-proxy/internal/config"
	"hotspot-proxy/internal/netutil"
)

// LineSpec 是一条出站线路（名称 / 接口 / 权重）。
type LineSpec struct {
	Name      string `json:"name"`
	Interface string `json:"interface"`
	Weight    int    `json:"weight"`
}

type line struct {
	spec    LineSpec
	conns   atomic.Uint64
	fails   atomic.Uint64
	active  atomic.Int64
	upBytes atomic.Uint64
	dnBytes atomic.Uint64
	lastAt  atomic.Int64 // UnixNano
	wrr     int64        // 平滑加权轮询当前值（由 d.wrrMu 保护）

	errMu   sync.Mutex
	lastErr string
}

func (l *line) setErr(s string) {
	l.errMu.Lock()
	l.lastErr = s
	l.errMu.Unlock()
}

func (l *line) err() string {
	l.errMu.Lock()
	defer l.errMu.Unlock()
	return l.lastErr
}

// Dialer 是出站拨号器；实现 proxy.Server 所需的 DialTimeout 方法。
type Dialer struct {
	mu          sync.RWMutex
	enabled     bool
	requireAuth bool
	strategy    string
	lines       []*line
	authOK      func(iface string) bool
	logger      *log.Logger

	wrrMu sync.Mutex

	fallbackLog atomic.Int64 // UnixNano，限频记录回退日志
}

// NewDialer 根据配置构建拨号器。lines 为已解析为真实 netdev 名的线路列表
// （至少 2 条且 cfg.Multiline.Enabled 时才启用聚合）。authOK 可为 nil：
// 返回 true 表示该接口已登录可用（require_auth=true 时用于过滤线路）。
func NewDialer(cfg *config.Config, lines []LineSpec, authOK func(iface string) bool, logger *log.Logger) *Dialer {
	d := &Dialer{authOK: authOK, logger: logger}
	d.apply(cfg, lines, false)
	return d
}

// SetConfig 热更新配置（保留同名/同接口线路的统计计数）。
func (d *Dialer) SetConfig(cfg *config.Config, lines []LineSpec) {
	d.apply(cfg, lines, true)
}

func (d *Dialer) apply(cfg *config.Config, lines []LineSpec, keepStats bool) {
	if cfg == nil {
		return
	}
	m := cfg.Multiline
	newLines := make([]*line, 0, len(lines))
	d.mu.Lock()
	old := map[string]*line{}
	if keepStats {
		for _, l := range d.lines {
			old[l.spec.Interface] = l
		}
	}
	for _, s := range lines {
		w := s.Weight
		if w <= 0 {
			if mw := m.Weights[s.Interface]; mw > 0 {
				w = mw
			}
		}
		if w <= 0 {
			w = 1
		}
		if w > 100 {
			w = 100
		}
		s.Weight = w
		if prev, ok := old[s.Interface]; ok {
			prev.spec = s
			newLines = append(newLines, prev)
			continue
		}
		newLines = append(newLines, &line{spec: s})
	}
	d.lines = newLines
	d.enabled = m.Enabled && len(newLines) >= 2
	d.requireAuth = m.IsRequireAuth()
	d.strategy = m.Strategy
	if d.strategy == "" {
		d.strategy = "weighted_rr"
	}
	d.mu.Unlock()
}

// Enabled 报告是否处于多线聚合模式。
func (d *Dialer) Enabled() bool {
	if d == nil {
		return false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.enabled
}

func isLoopbackTarget(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// DialTimeout 选择一条可用线路拨号；选中线路拨号失败时自动换下一条线路重试。
// 没有可用线路（未登录/未拿到 IP/聚合未启用）时回退默认路由，保证不掉线。
func (d *Dialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	if d == nil || isLoopbackTarget(address) {
		return netutil.DialTimeout(network, address, timeout)
	}
	d.mu.RLock()
	enabled := d.enabled
	requireAuth := d.requireAuth
	specs := append([]*line(nil), d.lines...)
	authOK := d.authOK
	logger := d.logger
	d.mu.RUnlock()
	if !enabled {
		return netutil.DialTimeout(network, address, timeout)
	}

	avail := make([]*line, 0, len(specs))
	for _, l := range specs {
		if InterfaceIPv4(l.spec.Interface) == nil {
			continue
		}
		if requireAuth && authOK != nil && !authOK(l.spec.Interface) {
			continue
		}
		avail = append(avail, l)
	}
	if len(avail) == 0 {
		if logger != nil {
			now := time.Now().UnixNano()
			if prev := d.fallbackLog.Load(); now-prev > int64(30*time.Second) {
				d.fallbackLog.Store(now)
				msg := "[multiline] 暂无已登录的可用线路"
				if requireAuth && authOK == nil {
					msg += "（未配置自动登录/require_auth=true）"
				}
				logger.Printf("%s，回退默认路由出站", msg)
			}
		}
		return netutil.DialTimeout(network, address, timeout)
	}

	remaining := append([]*line(nil), avail...)
	var lastErr error
	for len(remaining) > 0 {
		l := d.pick(remaining)
		if l == nil {
			break
		}
		ip := InterfaceIPv4(l.spec.Interface)
		if ip == nil {
			remaining = removeLine(remaining, l)
			continue
		}
		conn, err := netutil.DialBound(network, address, timeout, l.spec.Interface, ip)
		if err != nil {
			l.fails.Add(1)
			l.setErr(err.Error())
			lastErr = err
			if logger != nil {
				logger.Printf("[multiline] 线路 %s(%s) 拨号失败: %v，切换下一条线路", l.spec.Name, l.spec.Interface, err)
			}
			remaining = removeLine(remaining, l)
			continue
		}
		l.conns.Add(1)
		l.active.Add(1)
		l.lastAt.Store(time.Now().UnixNano())
		l.setErr("")
		return &countingConn{Conn: conn, l: l}, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用线路")
	}
	return nil, fmt.Errorf("多线拨号 %s 失败: %w", address, lastErr)
}

func removeLine(list []*line, target *line) []*line {
	out := list[:0]
	for _, l := range list {
		if l != target {
			out = append(out, l)
		}
	}
	return out
}

// pick 平滑加权轮询（nginx SWRR 算法）：权重高的线路被选中的频率更高，
// 且选择序列均匀分散，避免连续多个连接压在同一线路。
func (d *Dialer) pick(avail []*line) *line {
	d.wrrMu.Lock()
	defer d.wrrMu.Unlock()
	total := 0
	var best *line
	for _, l := range avail {
		w := l.spec.Weight
		if w <= 0 {
			w = 1
		}
		l.wrr += int64(w)
		total += w
		if best == nil || l.wrr > best.wrr {
			best = l
		}
	}
	if best == nil {
		return nil
	}
	best.wrr -= int64(total)
	return best
}

// countingConn 统计每条线路的流量与活动连接数。
type countingConn struct {
	net.Conn
	l       *line
	closed  atomic.Bool
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.l.dnBytes.Add(uint64(n))
	}
	return n, err
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if n > 0 {
		c.l.upBytes.Add(uint64(n))
	}
	return n, err
}

// SetNoDelay 透传到底层 TCP 连接（proxy 会对拨号结果尝试设置 TCP_NODELAY）。
func (c *countingConn) SetNoDelay(noDelay bool) error {
	if t, ok := c.Conn.(interface{ SetNoDelay(bool) error }); ok {
		return t.SetNoDelay(noDelay)
	}
	return nil
}

func (c *countingConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (c *countingConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		c.l.active.Add(-1)
	}
	return c.Conn.Close()
}

// LineStats 是单条线路的运行统计（管理页 /api/multiline、诊断包）。
type LineStats struct {
	Name      string `json:"name"`
	Interface string `json:"interface"`
	Weight    int    `json:"weight"`
	IPv4      string `json:"ipv4,omitempty"`
	LinkUp    bool   `json:"link_up"`
	LoggedIn  *bool  `json:"logged_in,omitempty"`
	Online    bool   `json:"online"`
	Conns     uint64 `json:"conns"`
	DialFails uint64 `json:"dial_fails"`
	Active    int64  `json:"active"`
	BytesUp   uint64 `json:"bytes_up"`
	BytesDown uint64 `json:"bytes_down"`
	LastUsed  string `json:"last_used,omitempty"`
	LastError string `json:"last_error,omitempty"`
}

// Snapshot 是拨号器整体状态。
type Snapshot struct {
	Enabled     bool        `json:"enabled"`
	Strategy    string      `json:"strategy"`
	RequireAuth bool        `json:"require_auth"`
	Lines       []LineStats `json:"lines"`
	UpdatedAt   string      `json:"updated_at"`
}

// Stats 返回每条线路的当前状态与累计统计。
func (d *Dialer) Stats() Snapshot {
	snap := Snapshot{UpdatedAt: time.Now().Format(time.RFC3339)}
	if d == nil {
		return snap
	}
	d.mu.RLock()
	enabled := d.enabled
	strategy := d.strategy
	requireAuth := d.requireAuth
	specs := append([]*line(nil), d.lines...)
	authOK := d.authOK
	d.mu.RUnlock()
	snap.Enabled = enabled
	snap.Strategy = strategy
	snap.RequireAuth = requireAuth
	for _, l := range specs {
		ip := InterfaceIPv4(l.spec.Interface)
		st := LineStats{
			Name:      l.spec.Name,
			Interface: l.spec.Interface,
			Weight:    l.spec.Weight,
			LinkUp:    ip != nil,
			Conns:     l.conns.Load(),
			DialFails: l.fails.Load(),
			Active:    l.active.Load(),
			BytesUp:   l.upBytes.Load(),
			BytesDown: l.dnBytes.Load(),
			LastError: l.err(),
		}
		if ip != nil {
			st.IPv4 = ip.String()
		}
		online := ip != nil
		if authOK != nil {
			ok := authOK(l.spec.Interface)
			st.LoggedIn = &ok
			if requireAuth && !ok {
				online = false
			}
		}
		st.Online = online
		if ts := l.lastAt.Load(); ts > 0 {
			st.LastUsed = time.Unix(0, ts).Format(time.RFC3339)
		}
		snap.Lines = append(snap.Lines, st)
	}
	return snap
}

// Summary 返回一行可读摘要（日志/健康检查）。
func (d *Dialer) Summary() string {
	snap := d.Stats()
	if !snap.Enabled {
		return "未启用"
	}
	var parts []string
	for _, l := range snap.Lines {
		state := "离线"
		if l.Online {
			state = "在线"
		}
		if l.IPv4 != "" {
			state += " " + l.IPv4
		}
		parts = append(parts, fmt.Sprintf("%s(w=%d,%s,conns=%d,fails=%d,active=%d,↑%dB,↓%dB)",
			l.Interface, l.Weight, state, l.Conns, l.DialFails, l.Active, l.BytesUp, l.BytesDown))
	}
	return strings.Join(parts, " | ")
}
