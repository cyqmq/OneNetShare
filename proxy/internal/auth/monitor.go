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

// Phases of the auto-login state machine.
const (
	PhaseDisabled        = "disabled"         // auth.enabled=false
	PhaseNotConfigured   = "not_configured"   // enabled but username/password empty
	PhaseStarting        = "starting"         // worker started, first check pending
	PhaseOnline          = "online"           // logged in, session kept alive
	PhaseOnlineUnmanaged = "online_unmanaged" // network is online but not logged in by us
	PhaseAuthInProgress  = "auth_in_progress" // an auth attempt is running
	PhaseAuthFailed      = "auth_failed"      // last auth attempt failed
	PhaseOffline         = "offline"          // network unreachable / session lost, no auth result yet
	PhaseStopped         = "stopped"          // worker exited
	PhasePartial         = "partial"          // 多线：部分线路已登录（Lines 里有逐线状态）
)

// LineStatus 是聚合状态（多线/多账号）中单条线路的摘要，写入聚合状态文件，
// 供健康检查 CLI / 管理页 / 诊断包读取（它们可能是独立进程）。
type LineStatus struct {
	Name            string    `json:"name"`
	Interface       string    `json:"interface,omitempty"`
	Weight          int       `json:"weight,omitempty"`
	Phase           string    `json:"phase"`
	LoggedIn        bool      `json:"logged_in"`
	UserIP          string    `json:"user_ip,omitempty"`
	LastAuthSuccess time.Time `json:"last_auth_success,omitempty"`
	LastAuthError   string    `json:"last_auth_error,omitempty"`
	LastHeartbeat   time.Time `json:"last_heartbeat,omitempty"`
	HeartbeatFails  int       `json:"heartbeat_fails,omitempty"`
	AuthAttempts    int       `json:"auth_attempts"`
	AuthSuccesses   int       `json:"auth_successes"`
	AuthFailures    int       `json:"auth_failures"`
	Verdict         Verdict   `json:"verdict"`
}

// Verdict states returned by Snapshot.Verdict.
const (
	StateDisabled        = "disabled"
	StateNotConfigured   = "not_configured"
	StateLoggedIn        = "logged_in"
	StateDegraded        = "degraded"
	StateOnlineUnmanaged = "online_unmanaged"
	StateInProgress      = "in_progress"
	StateAuthFailed      = "auth_failed"
	StateOffline         = "offline"
	StateStarting        = "starting"
	StateStopped         = "stopped"
	StateStale           = "stale"
	StateUnknown         = "unknown"
)

// Snapshot is the externally visible auto-login monitor state. It is written
// to a small state file so that the one-shot `-health` CLI and diagnostics zip
// (separate processes) can report whether login succeeded.
type Snapshot struct {
	Enabled    bool   `json:"enabled"`
	Configured bool   `json:"configured"`
	Provider   string `json:"provider,omitempty"`
	Running    bool   `json:"running"`

	Phase    string `json:"phase"`
	LoggedIn bool   `json:"logged_in"`
	UserIP   string `json:"user_ip,omitempty"`

	StartedAt       time.Time `json:"started_at,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
	LastAuthAttempt time.Time `json:"last_auth_attempt,omitempty"`
	LastAuthSuccess time.Time `json:"last_auth_success,omitempty"`
	LastAuthError   string    `json:"last_auth_error,omitempty"`
	LastAuthErrorAt time.Time `json:"last_auth_error_at,omitempty"`

	LastHeartbeat     time.Time `json:"last_heartbeat,omitempty"`
	HeartbeatInterval int       `json:"heartbeat_interval,omitempty"`
	HeartbeatFails    int       `json:"heartbeat_fails,omitempty"`
	LastHeartbeatErr  string    `json:"last_heartbeat_error,omitempty"`

	AuthAttempts  int `json:"auth_attempts"`
	AuthSuccesses int `json:"auth_successes"`
	AuthFailures  int `json:"auth_failures"`

	// Recent holds the last few non-routine lifecycle/log lines
	// ("01-02 15:04:05 [level] message"), most recent last.
	Recent []string `json:"recent,omitempty"`

	// Lines 多线/多账号聚合时各线路摘要（单线模式为空）。
	Lines []LineStatus `json:"lines,omitempty"`
}

// Verdict is the human-facing judgement derived from a Snapshot.
type Verdict struct {
	State  string `json:"state"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
	OK     bool   `json:"ok"`
	Warn   bool   `json:"warn"`
	Fail   bool   `json:"fail"`
}

const maxRecent = 40

// DefaultStatePath returns the per-device auto-login state file path.
// On OpenWrt/Linux os.TempDir() is /tmp (tmpfs); on Windows %TMP%.
func DefaultStatePath() string {
	return filepath.Join(os.TempDir(), "oneshare-auth-state.json")
}

// Monitor is a Sink that tracks provider lifecycle events into a Snapshot,
// persists it to statePath (best effort) and forwards every event to next
// (usually the log sink).
type Monitor struct {
	mu        sync.Mutex
	statePath string
	next      Sink
	now       func() time.Time

	snap         Snapshot
	recent       []string
	prevState    string // last KindStatus value, for dedupe
	lastPlainMsg string // last plain-log message, for dedupe
	dirty        bool
	lastSave     time.Time
}

// NewMonitor creates a monitor persisting to statePath ("" disables
// persistence). next may be nil.
func NewMonitor(statePath string, next Sink) *Monitor {
	m := &Monitor{
		statePath: statePath,
		next:      next,
		now:       time.Now,
	}
	m.snap.Phase = PhaseStarting
	return m
}

// Configure records the configured auth settings before the worker starts.
func (m *Monitor) Configure(enabled, configured bool, provider string) {
	m.mu.Lock()
	m.snap.Enabled = enabled
	m.snap.Configured = configured
	m.snap.Provider = provider
	m.snap.Running = false
	m.snap.LoggedIn = false
	m.snap.HeartbeatFails = 0
	m.prevState = ""
	switch {
	case !enabled:
		m.snap.Phase = PhaseDisabled
	case !configured:
		m.snap.Phase = PhaseNotConfigured
	default:
		m.snap.Phase = PhaseStarting
	}
	m.dirty = true
	m.flushLocked(m.now())
	m.mu.Unlock()
}

// Stopped marks the worker as exited (err is the provider's return error, if any).
func (m *Monitor) Stopped(err error) {
	m.mu.Lock()
	m.snap.Running = false
	m.snap.LoggedIn = false
	m.snap.Phase = PhaseStopped
	if err != nil {
		m.snap.LastAuthError = err.Error()
		m.snap.LastAuthErrorAt = m.now()
	}
	m.prevState = ""
	m.appendRecentLocked(m.now(), "warn", "自动登录进程已停止")
	m.dirty = true
	m.flushLocked(m.now())
	m.mu.Unlock()
}

// Emit implements Sink.
func (m *Monitor) Emit(e Event) {
	now := m.now()
	if !e.Time.IsZero() {
		now = e.Time
	}
	m.mu.Lock()
	m.applyLocked(e, now)
	m.mu.Unlock()
	if m.next != nil {
		m.next.Emit(e)
	}
}

func (m *Monitor) applyLocked(e Event, now time.Time) {
	msg := strings.TrimSpace(e.Message)
	level := e.Level
	if level == "" {
		level = LevelInfo
	}

	switch e.Kind {
	case KindStart:
		// 不清 logged_in：Start 总是先于恢复会话/认证发出；若上游顺序异常（如恢复成功
		// 后才发 Start）也不能把已确认的登录状态抹掉。新 worker 的 Monitor 初始本为 false。
		m.snap.Running = true
		if m.snap.StartedAt.IsZero() {
			m.snap.StartedAt = now
		}
		if !m.snap.LoggedIn && m.snap.Phase != PhaseDisabled && m.snap.Phase != PhaseNotConfigured {
			m.snap.Phase = PhaseStarting
		}
		m.prevState = ""
		m.appendRecentLocked(now, level, msg)
		m.dirty = true

	case KindStatus:
		st := e.Status
		if st == "" {
			st = strings.TrimPrefix(msg, "status=")
		}
		changedStatus := st != m.prevState
		m.prevState = st
		switch st {
		case "online":
			if m.snap.LoggedIn {
				m.snap.Phase = PhaseOnline
			} else {
				m.snap.Phase = PhaseOnlineUnmanaged
			}
		case "auth":
			m.snap.LoggedIn = false
			m.snap.Phase = PhaseAuthInProgress
		case "offline":
			m.snap.LoggedIn = false
			if m.snap.Phase != PhaseAuthFailed {
				m.snap.Phase = PhaseOffline
			}
		}
		if changedStatus {
			m.appendRecentLocked(now, level, msg)
			m.dirty = true
		}

	case KindAuthStart:
		m.snap.LastAuthAttempt = now
		m.snap.AuthAttempts++
		m.snap.LoggedIn = false
		m.snap.Phase = PhaseAuthInProgress
		m.lastPlainMsg = ""
		m.appendRecentLocked(now, level, msg)
		m.dirty = true

	case KindAuthOK:
		m.lastPlainMsg = ""
		m.snap.LoggedIn = true
		m.snap.Phase = PhaseOnline
		m.snap.AuthSuccesses++
		m.snap.LastAuthSuccess = now
		m.snap.HeartbeatFails = 0
		m.snap.LastHeartbeatErr = ""
		if e.UserIP != "" {
			m.snap.UserIP = e.UserIP
		}
		// 登录成功后清除上次失败错误（历史仍在 Recent 里）
		m.snap.LastAuthError = ""
		m.snap.LastAuthErrorAt = time.Time{}
		m.appendRecentLocked(now, level, msg)
		m.dirty = true

	case KindAuthFail:
		errStr := e.Err
		if errStr == "" {
			errStr = msg
		}
		m.snap.LoggedIn = false
		m.snap.Phase = PhaseAuthFailed
		m.snap.AuthFailures++
		m.snap.LastAuthError = errStr
		m.snap.LastAuthErrorAt = now
		m.appendRecentLocked(now, LevelError, msg)
		m.dirty = true

	case KindHeartbeat:
		m.snap.LastHeartbeat = now
		if e.Interval > 0 {
			m.snap.HeartbeatInterval = e.Interval
		}
		m.snap.HeartbeatFails = 0
		m.snap.LastHeartbeatErr = ""
		if m.snap.LoggedIn {
			m.snap.Phase = PhaseOnline
		}
		// 心跳是例行事件，不进 Recent；但仍定期落盘刷新 UpdatedAt。
		m.dirty = true

	case KindHeartbeatFail:
		n := e.Consecutive
		if n <= 0 {
			n = m.snap.HeartbeatFails + 1
		}
		m.snap.HeartbeatFails = n
		errStr := e.Err
		if errStr == "" {
			errStr = msg
		}
		m.snap.LastHeartbeatErr = errStr
		if n >= 3 {
			// 与 esurfing 客户端的强制重认证阈值一致：连续 3 次心跳失败视为会话失效。
			m.snap.LoggedIn = false
			m.snap.Phase = PhaseOffline
		}
		m.appendRecentLocked(now, LevelWarn, msg)
		m.dirty = true

	case KindSessionResume:
		m.appendRecentLocked(now, level, msg)

	case KindSessionResumeFail:
		m.snap.LastAuthError = msg
		m.snap.LastAuthErrorAt = now
		m.appendRecentLocked(now, LevelWarn, msg)
		m.dirty = true

	default:
		// 普通日志事件：warn/error/ok 进入 Recent 便于管理页回溯（连续相同内容只记一次）。
		if e.Kind == "" && (level == LevelWarn || level == LevelError || level == LevelOK) && msg != "" {
			if msg != m.lastPlainMsg {
				m.lastPlainMsg = msg
				m.appendRecentLocked(now, level, msg)
				m.dirty = true
			}
		}
	}

	m.flushLocked(now)
}

func (m *Monitor) appendRecentLocked(now time.Time, level, msg string) {
	msg = strings.ReplaceAll(msg, "\n", " | ")
	if len(msg) > 400 {
		msg = msg[:400] + "…"
	}
	line := fmt.Sprintf("%s [%s] %s", now.Format("01-02 15:04:05"), level, msg)
	m.recent = append(m.recent, line)
	if len(m.recent) > maxRecent {
		m.recent = m.recent[len(m.recent)-maxRecent:]
	}
}

// flushLocked persists the snapshot when state changed or at least 45s passed
// since the last write (keeps UpdatedAt fresh while routine events flow).
func (m *Monitor) flushLocked(now time.Time) {
	if m.statePath == "" {
		if m.dirty || now.Sub(m.lastSave) >= 45*time.Second {
			m.snap.UpdatedAt = now
			m.dirty = false
			m.lastSave = now
		}
		return
	}
	if !m.dirty && now.Sub(m.lastSave) < 45*time.Second {
		return
	}
	m.snap.UpdatedAt = now
	m.snap.Recent = append([]string(nil), m.recent...)
	data, err := json.MarshalIndent(m.snap, "", "  ")
	if err != nil {
		m.dirty = false
		return
	}
	dir := filepath.Dir(m.statePath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	tmp := m.statePath + ".tmp"
	if werr := os.WriteFile(tmp, append(data, '\n'), 0o644); werr != nil {
		m.dirty = false
		return
	}
	if rerr := os.Rename(tmp, m.statePath); rerr != nil {
		_ = os.Remove(tmp)
		m.dirty = false
		return
	}
	m.dirty = false
	m.lastSave = now
}

// Snapshot returns a copy of the current state.
func (m *Monitor) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.snap
	s.Recent = append([]string(nil), m.recent...)
	return s
}

// LoadSnapshot reads a persisted snapshot from path.
func LoadSnapshot(path string) (*Snapshot, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "从未"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// Verdict judges whether auto-login succeeded from the snapshot. staleAfter is
// the maximum age of UpdatedAt before the snapshot is considered stale (the
// proxy process probably exited); <=0 means 5 minutes.
func (s Snapshot) Verdict(now time.Time, staleAfter time.Duration) Verdict {
	if staleAfter <= 0 {
		staleAfter = 5 * time.Minute
	}
	if !s.Enabled {
		return Verdict{State: StateDisabled, Label: "未启用", Detail: "config.auth.enabled=false"}
	}
	if !s.Configured {
		return Verdict{State: StateNotConfigured, Label: "未配置账号", Detail: "auth.username/password 为空，不会自动登录",
			Warn: true}
	}
	if s.UpdatedAt.IsZero() {
		return Verdict{State: StateUnknown, Label: "无运行状态", Detail: "未收到自动登录状态（proxy 未运行？）", Warn: true}
	}
	age := now.Sub(s.UpdatedAt)
	if age > staleAfter {
		last := "未登录"
		if s.LoggedIn {
			last = "最后已知已登录"
		}
		return Verdict{State: StateStale, Label: "状态过期",
			Detail: fmt.Sprintf("状态文件已 %s 未更新（最后更新 %s，proxy 可能已停/挂；%s）",
				age.Truncate(time.Second), fmtTime(s.UpdatedAt), last),
			Warn: true}
	}

	base := fmt.Sprintf("provider=%s", s.Provider)
	switch s.Phase {
	case PhaseOnline:
		if s.LoggedIn {
			if s.HeartbeatFails > 0 {
				return Verdict{State: StateDegraded, Label: "已登录但心跳异常",
					Detail: fmt.Sprintf("%s；已登录 user_ip=%s（认证于 %s），但连续 %d 次心跳失败: %s",
						base, dash(s.UserIP), fmtTime(s.LastAuthSuccess), s.HeartbeatFails, dash(s.LastHeartbeatErr)),
					Warn: true}
			}
			d := fmt.Sprintf("%s；已登录 user_ip=%s，认证于 %s，最近心跳 %s",
				base, dash(s.UserIP), fmtTime(s.LastAuthSuccess), fmtTime(s.LastHeartbeat))
			if s.HeartbeatInterval > 0 {
				d += fmt.Sprintf("（间隔 %ds）", s.HeartbeatInterval)
			}
			d += fmt.Sprintf("；累计尝试 %d 次，成功 %d 次", s.AuthAttempts, s.AuthSuccesses)
			label := "已登录成功"
			if len(s.Lines) > 0 {
				d += "；线路: " + summarizeLines(s.Lines)
				label = fmt.Sprintf("已登录成功（%d/%d 线路）", countLoggedIn(s.Lines), len(s.Lines))
			}
			return Verdict{State: StateLoggedIn, Label: label, Detail: d, OK: true}
		}
		return Verdict{State: StateUnknown, Label: "状态不一致", Detail: "phase=online 但 logged_in=false", Warn: true}

	case PhaseOnlineUnmanaged:
		d := fmt.Sprintf("%s；网络已通，未触发本机自动登录（可能由其他设备认证，或无需认证）", base)
		if s.LastAuthError != "" {
			d += fmt.Sprintf("；此前登录失败: %s（%s）", s.LastAuthError, fmtTime(s.LastAuthErrorAt))
		}
		return Verdict{State: StateOnlineUnmanaged, Label: "网络在线（未由本机登录）", Detail: d, OK: true}

	case PhaseAuthInProgress:
		d := fmt.Sprintf("%s；正在登录，最近尝试 %s（累计尝试 %d 次，成功 %d 次，失败 %d 次）",
			base, fmtTime(s.LastAuthAttempt), s.AuthAttempts, s.AuthSuccesses, s.AuthFailures)
		if s.LastAuthError != "" {
			d += fmt.Sprintf("；上次失败原因: %s", s.LastAuthError)
		}
		return Verdict{State: StateInProgress, Label: "正在登录…", Detail: d}

	case PhaseAuthFailed:
		d := fmt.Sprintf("%s；登录失败: %s（最近尝试 %s，累计失败 %d 次，成功 %d 次）",
			base, dash(s.LastAuthError), fmtTime(s.LastAuthErrorAt), s.AuthFailures, s.AuthSuccesses)
		return Verdict{State: StateAuthFailed, Label: "登录失败", Detail: d, Fail: true}

	case PhaseOffline:
		d := fmt.Sprintf("%s；未登录/离线（网络检查连续失败或会话心跳丢失）", base)
		if s.LastAuthError != "" {
			d += fmt.Sprintf("；最近错误: %s（%s）", s.LastAuthError, fmtTime(s.LastAuthErrorAt))
		}
		if s.LastHeartbeatErr != "" && s.HeartbeatFails > 0 {
			d += fmt.Sprintf("；心跳连续失败 %d 次: %s", s.HeartbeatFails, s.LastHeartbeatErr)
		}
		return Verdict{State: StateOffline, Label: "未登录（离线）", Detail: d, Fail: true}

	case PhaseStarting:
		d := fmt.Sprintf("%s；启动中，等待首次网络检查", base)
		if s.LastAuthError != "" {
			d += fmt.Sprintf("；最近错误: %s（%s）", s.LastAuthError, fmtTime(s.LastAuthErrorAt))
		}
		return Verdict{State: StateStarting, Label: "启动中", Detail: d}

	case PhasePartial:
		ok := countLoggedIn(s.Lines)
		d := fmt.Sprintf("%s；%d/%d 条线路已登录（未登录线路不参与流量分配）", base, ok, len(s.Lines))
		if len(s.Lines) > 0 {
			d += "；" + summarizeLines(s.Lines)
		}
		return Verdict{State: StateDegraded, Label: fmt.Sprintf("部分线路已登录（%d/%d）", ok, len(s.Lines)),
			Detail: d, Warn: true}

	case PhaseStopped:
		d := fmt.Sprintf("%s；自动登录进程已停止", base)
		if s.LastAuthError != "" {
			d += "；" + s.LastAuthError
		}
		return Verdict{State: StateStopped, Label: "自动登录已停止", Detail: d, Warn: true}

	case PhaseDisabled:
		return Verdict{State: StateDisabled, Label: "未启用", Detail: "config.auth.enabled=false"}
	case PhaseNotConfigured:
		return Verdict{State: StateNotConfigured, Label: "未配置账号", Detail: "auth.username/password 为空", Warn: true}
	}
	return Verdict{State: StateUnknown, Label: "未知状态", Detail: fmt.Sprintf("phase=%q", s.Phase), Warn: true}
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func countLoggedIn(lines []LineStatus) int {
	n := 0
	for _, l := range lines {
		if l.LoggedIn {
			n++
		}
	}
	return n
}

// summarizeLines 把逐线状态压成一行可读文本："wan=已登录(user_ip) / wan2=登录失败"。
func summarizeLines(lines []LineStatus) string {
	parts := make([]string, 0, len(lines))
	for _, l := range lines {
		name := l.Name
		if l.Interface != "" && l.Interface != l.Name {
			name += "(" + l.Interface + ")"
		}
		var st string
		switch {
		case l.LoggedIn:
			st = "已登录"
			if l.UserIP != "" {
				st += " " + l.UserIP
			}
		case l.Verdict.Label != "":
			st = l.Verdict.Label
		default:
			st = l.Phase
		}
		parts = append(parts, name+"="+st)
	}
	return strings.Join(parts, " / ")
}
