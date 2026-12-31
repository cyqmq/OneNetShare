package auth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// LineConfig 是宿主为一条认证线路准备的运行时配置（多线/多账号聚合）。
type LineConfig struct {
	Name      string
	Interface string
	Weight    int
	Provider  string
	// Options 传给 provider 的专属选项（用户名/密码/bind_interface/ua/dns/...）。
	Options map[string]any
	// Primary 表示这是传统的单线配置：监控状态直接写 statePath（保持旧格式/旧路径）。
	Primary bool
}

// LineState 是单条线路的完整运行视图（管理页 /api/auth 逐线展示用）。
type LineState struct {
	Name      string   `json:"name"`
	Interface string   `json:"interface,omitempty"`
	Weight    int      `json:"weight,omitempty"`
	Snapshot  Snapshot `json:"snapshot"`
	Verdict   Verdict  `json:"verdict"`
}

type groupLine struct {
	cfg LineConfig
	mon *Monitor
}

// Group 管理一个或多个认证线路的 Monitor，并维护聚合状态：
//   - 单线（Primary）：行为与旧版完全一致（状态写 statePath，聚合快照==该线快照）。
//   - 多线：每条线独立 Monitor（独立状态文件 oneshare-auth-state-<name>.json），
//     聚合快照（含 Lines 摘要）写到 statePath，供健康检查 CLI（独立进程）读取；
//     某条线已登录（Verdict.OK）才允许出站流量走该线路。
type Group struct {
	mu        sync.Mutex
	statePath string
	next      Sink
	enabled   bool
	provider  string
	lines     []*groupLine
	lastSave  time.Time
	now       func() time.Time
}

// NewGroup 创建线路组。statePath 为聚合状态文件路径（"" 不持久化），next 通常为日志 Sink。
func NewGroup(statePath string, next Sink) *Group {
	return &Group{statePath: statePath, next: next, now: time.Now}
}

// Configure 设置全局开关与 provider（在 AddLine 之前调用；重置 enabled 状态）。
func (g *Group) Configure(enabled bool, provider string) {
	g.mu.Lock()
	g.enabled = enabled
	g.provider = provider
	g.mu.Unlock()
}

// AddLine 添加一条线路并返回其 Monitor；调用方用该 Monitor 作为 provider worker 的 Sink。
func (g *Group) AddLine(cfg LineConfig) *Monitor {
	configured := optionsConfigured(cfg.Options)
	enabled := g.enabled

	statePath := ""
	if cfg.Primary {
		statePath = g.statePath
	} else {
		statePath = lineStatePath(g.statePath, cfg.Name)
	}

	var mon *Monitor
	if cfg.Primary {
		mon = NewMonitor(statePath, g.next)
	} else {
		mon = NewMonitor(statePath, &lineSink{g: g, name: cfg.Name})
	}
	mon.Configure(enabled, configured, cfg.Provider)

	g.mu.Lock()
	g.lines = append(g.lines, &groupLine{cfg: cfg, mon: mon})
	multi := len(g.lines) > 1 || !cfg.Primary
	g.mu.Unlock()

	if multi {
		g.persistAggregate()
	}
	return mon
}

func optionsConfigured(opts map[string]any) bool {
	if opts == nil {
		return false
	}
	user, _ := opts["username"].(string)
	if strings.TrimSpace(user) == "" {
		return false
	}
	pw, _ := opts["password"].(string)
	dpapi, _ := opts["password_dpapi"].(string)
	return strings.TrimSpace(pw) != "" || strings.TrimSpace(dpapi) != ""
}

func lineStatePath(groupPath, name string) string {
	if groupPath == "" {
		return ""
	}
	safe := sanitizeName(name)
	dir := filepath.Dir(groupPath)
	return filepath.Join(dir, "oneshare-auth-state-"+safe+".json")
}

func sanitizeName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "line"
	}
	return b.String()
}

// lineSink 接收某条线路 Monitor 已处理过的事件：转发到日志（带线路前缀）并刷新聚合状态文件。
type lineSink struct {
	g    *Group
	name string
}

func (s *lineSink) Emit(e Event) {
	if s.g.next != nil {
		if e.Message != "" {
			e.Message = "[line:" + s.name + "] " + e.Message
		}
		s.g.next.Emit(e)
	}
	s.g.persistAggregate()
}

// persistAggregate 把聚合快照（含逐线摘要）写到 statePath。
func (g *Group) persistAggregate() {
	g.mu.Lock()
	n := len(g.lines)
	primary := n == 1 && g.lines[0].cfg.Primary
	g.mu.Unlock()
	if primary || g.statePath == "" {
		return
	}
	now := g.now()
	snap := g.SnapshotAt(now)
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return
	}
	dir := filepath.Dir(g.statePath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	tmp := g.statePath + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, g.statePath); err != nil {
		_ = os.Remove(tmp)
		return
	}
	g.mu.Lock()
	g.lastSave = now
	g.mu.Unlock()
}

// Snapshot 返回聚合快照。
func (g *Group) Snapshot() Snapshot { return g.SnapshotAt(g.now()) }

// SnapshotAt 以给定时间计算聚合快照（逐线 Verdict 的新鲜度按 now 计算）。
func (g *Group) SnapshotAt(now time.Time) Snapshot {
	g.mu.Lock()
	lines := append([]*groupLine(nil), g.lines...)
	enabled := g.enabled
	provider := g.provider
	g.mu.Unlock()

	if len(lines) == 0 {
		phase := PhaseNotConfigured
		if !enabled {
			phase = PhaseDisabled
		}
		return Snapshot{Enabled: enabled, Provider: provider, Phase: phase, UpdatedAt: now}
	}
	if len(lines) == 1 && lines[0].cfg.Primary {
		return lines[0].mon.Snapshot()
	}

	agg := Snapshot{Enabled: enabled, Provider: provider}
	statuses := make([]LineStatus, 0, len(lines))
	configuredCount, loggedIn := 0, 0
	allConfigured := true
	for _, gl := range lines {
		snap := gl.mon.Snapshot()
		v := snap.Verdict(now, 5*time.Minute)
		configured := snap.Configured
		if configured {
			configuredCount++
		} else {
			allConfigured = false
		}
		if snap.Running {
			agg.Running = true
		}
		if snap.LoggedIn {
			loggedIn++
		}
		if agg.StartedAt.IsZero() || (!snap.StartedAt.IsZero() && snap.StartedAt.Before(agg.StartedAt)) {
			agg.StartedAt = snap.StartedAt
		}
		if snap.UpdatedAt.After(agg.UpdatedAt) {
			agg.UpdatedAt = snap.UpdatedAt
		}
		if snap.LastAuthAttempt.After(agg.LastAuthAttempt) {
			agg.LastAuthAttempt = snap.LastAuthAttempt
		}
		if snap.LastAuthSuccess.After(agg.LastAuthSuccess) {
			agg.LastAuthSuccess = snap.LastAuthSuccess
		}
		if snap.LastHeartbeat.After(agg.LastHeartbeat) {
			agg.LastHeartbeat = snap.LastHeartbeat
			if snap.HeartbeatInterval > 0 {
				agg.HeartbeatInterval = snap.HeartbeatInterval
			}
		}
		if snap.LastAuthError != "" && snap.LastAuthErrorAt.After(agg.LastAuthErrorAt) {
			agg.LastAuthError = snap.LastAuthError
			agg.LastAuthErrorAt = snap.LastAuthErrorAt
		}
		if snap.HeartbeatFails > agg.HeartbeatFails {
			agg.HeartbeatFails = snap.HeartbeatFails
			agg.LastHeartbeatErr = snap.LastHeartbeatErr
		}
		agg.AuthAttempts += snap.AuthAttempts
		agg.AuthSuccesses += snap.AuthSuccesses
		agg.AuthFailures += snap.AuthFailures
		if agg.LoggedIn == false && snap.LoggedIn && agg.UserIP == "" {
			agg.UserIP = snap.UserIP
		}
		statuses = append(statuses, LineStatus{
			Name:            gl.cfg.Name,
			Interface:       gl.cfg.Interface,
			Weight:          gl.cfg.Weight,
			Phase:           snap.Phase,
			LoggedIn:        snap.LoggedIn,
			UserIP:          snap.UserIP,
			LastAuthSuccess: snap.LastAuthSuccess,
			LastAuthError:   snap.LastAuthError,
			LastHeartbeat:   snap.LastHeartbeat,
			HeartbeatFails:  snap.HeartbeatFails,
			AuthAttempts:    snap.AuthAttempts,
			AuthSuccesses:   snap.AuthSuccesses,
			AuthFailures:    snap.AuthFailures,
			Verdict:         v,
		})
	}
	agg.Lines = statuses
	// Configured 表示至少有一条线路配置了账号密码（全部线路都未配置才是未配置）。
	agg.Configured = configuredCount > 0

	switch {
	case !enabled:
		agg.Phase = PhaseDisabled
		agg.LoggedIn = false
	case configuredCount == 0:
		agg.Phase = PhaseNotConfigured
		agg.LoggedIn = false
	case allConfigured && loggedIn == len(lines):
		agg.Phase = PhaseOnline
		agg.LoggedIn = true
	case loggedIn > 0:
		agg.Phase = PhasePartial
		agg.LoggedIn = false
	default:
		agg.LoggedIn = false
		agg.Phase = aggregateFailurePhase(statuses)
	}
	return agg
}

// aggregateFailurePhase 在所有线路都未登录时，按最严重的线路阶段归类。
func aggregateFailurePhase(statuses []LineStatus) string {
	rank := map[string]int{
		PhaseAuthFailed:     6,
		PhaseStopped:        5,
		PhaseOffline:        4,
		PhaseAuthInProgress: 3,
		PhaseStarting:       2,
		PhaseOnlineUnmanaged: 1,
	}
	best, bestRank := PhaseStarting, 0
	for _, s := range statuses {
		if s.Phase == PhaseOnlineUnmanaged {
			// 网络在线但非本机登录：线路可用（Verdict.OK），聚合仍按未登录处理但不算失败。
			continue
		}
		if r := rank[s.Phase]; r > bestRank {
			best, bestRank = s.Phase, r
		}
	}
	if bestRank == 0 {
		for _, s := range statuses {
			if s.Phase == PhaseOnlineUnmanaged {
				return PhaseOnlineUnmanaged
			}
		}
	}
	return best
}

// Verdict 返回聚合判定。
func (g *Group) Verdict() Verdict {
	now := g.now()
	snap := g.SnapshotAt(now)
	return snap.Verdict(now, 5*time.Minute)
}

// Lines 返回逐线完整状态（按添加顺序）。
func (g *Group) Lines() []LineState {
	g.mu.Lock()
	lines := append([]*groupLine(nil), g.lines...)
	g.mu.Unlock()
	now := g.now()
	states := make([]LineState, 0, len(lines))
	for _, gl := range lines {
		snap := gl.mon.Snapshot()
		states = append(states, LineState{
			Name:      gl.cfg.Name,
			Interface: gl.cfg.Interface,
			Weight:    gl.cfg.Weight,
			Snapshot:  snap,
			Verdict:   snap.Verdict(now, 5*time.Minute),
		})
	}
	return states
}

// LineUsable 判断绑定到 iface（或名为 name）的线路当前是否可用：已登录成功
// （或网络在线且由他处认证）、且状态文件未过期。未找到匹配线路时返回 false。
func (g *Group) LineUsable(iface string) bool {
	g.mu.Lock()
	lines := append([]*groupLine(nil), g.lines...)
	g.mu.Unlock()
	now := g.now()
	for _, gl := range lines {
		if gl.cfg.Interface != iface && gl.cfg.Name != iface {
			continue
		}
		snap := gl.mon.Snapshot()
		v := snap.Verdict(now, 5*time.Minute)
		return snap.Enabled && snap.Configured && v.OK
	}
	return false
}

// LineState 返回指定接口/名称线路的快照与判定。
func (g *Group) LineState(nameOrIface string) (LineState, bool) {
	for _, ls := range g.Lines() {
		if ls.Interface == nameOrIface || ls.Name == nameOrIface {
			return ls, true
		}
	}
	return LineState{}, false
}

// Persist 立即把聚合状态写入状态文件（供 worker 退出后刷新）。
func (g *Group) Persist() { g.persistAggregate() }

// UpdatedAt 返回最近一次聚合刷新时间。
func (g *Group) UpdatedAt() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.lines) == 0 {
		return time.Time{}
	}
	if len(g.lines) == 1 && g.lines[0].cfg.Primary {
		return g.lines[0].mon.Snapshot().UpdatedAt
	}
	return g.lastSave
}

// Summary 返回一行摘要（诊断/日志用）。
func (g *Group) Summary() string {
	lines := g.Lines()
	if len(lines) == 0 {
		return "no auth lines"
	}
	var parts []string
	for _, l := range lines {
		state := l.Verdict.State
		if state == "" {
			state = l.Snapshot.Phase
		}
		parts = append(parts, fmt.Sprintf("%s(%s)=%s", l.Name, l.Interface, state))
	}
	return strings.Join(parts, " ")
}
