package auth

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type recSink struct {
	mu     sync.Mutex
	events []Event
}

func (r *recSink) Emit(e Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func TestMonitorLoginLifecycle(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "auth-state.json")
	next := &recSink{}
	m := NewMonitor(state, next)
	m.Configure(true, true, "esurfing")

	s := m.Snapshot()
	if s.Phase != PhaseStarting || s.LoggedIn || !s.Enabled || !s.Configured {
		t.Fatalf("after Configure: %+v", s)
	}
	if v := s.Verdict(time.Now(), 5*time.Minute); v.State != StateStarting {
		t.Fatalf("verdict after configure = %+v", v)
	}

	m.Emit(Event{Level: LevelInfo, Kind: KindStart, Message: "启动"})
	m.Emit(Event{Level: LevelInfo, Kind: KindStatus, Status: "auth", Message: "status=auth"})
	m.Emit(Event{Level: LevelInfo, Kind: KindAuthStart, Message: "开始认证"})
	if s := m.Snapshot(); s.Phase != PhaseAuthInProgress || s.AuthAttempts != 1 || s.LoggedIn {
		t.Fatalf("after auth start: %+v", s)
	}

	m.Emit(Event{Level: LevelError, Kind: KindAuthFail, Err: "network unreachable", Message: "auth failed: network unreachable"})
	s = m.Snapshot()
	if s.Phase != PhaseAuthFailed || s.LoggedIn || s.AuthFailures != 1 || s.LastAuthError != "network unreachable" {
		t.Fatalf("after auth fail: %+v", s)
	}
	m.Emit(Event{Level: LevelInfo, Kind: KindStatus, Status: "offline", Message: "status=offline"})
	s = m.Snapshot()
	if s.Phase != PhaseAuthFailed {
		t.Fatalf("status offline must not hide auth_failed, got %s", s.Phase)
	}
	v := s.Verdict(time.Now(), 5*time.Minute)
	if v.State != StateAuthFailed || !v.Fail || v.Label != "登录失败" {
		t.Fatalf("verdict after auth fail = %+v", v)
	}

	// 第二次尝试成功
	m.Emit(Event{Level: LevelInfo, Kind: KindAuthStart, Message: "开始认证"})
	m.Emit(Event{Level: LevelOK, Kind: KindAuthOK, UserIP: "10.1.2.3", Message: "认证成功 user_ip=10.1.2.3"})
	s = m.Snapshot()
	if !s.LoggedIn || s.Phase != PhaseOnline || s.UserIP != "10.1.2.3" || s.AuthSuccesses != 1 || s.AuthAttempts != 2 || s.LastAuthError != "" || s.LastAuthSuccess.IsZero() {
		t.Fatalf("after auth ok: %+v", s)
	}
	v = s.Verdict(time.Now(), 5*time.Minute)
	if v.State != StateLoggedIn || !v.OK || v.Fail {
		t.Fatalf("verdict after auth ok = %+v", v)
	}

	// 心跳成功
	m.Emit(Event{Level: LevelInfo, Kind: KindHeartbeat, Interval: 60, Message: "心跳 interval=60s"})
	s = m.Snapshot()
	if s.HeartbeatInterval != 60 || s.LastHeartbeat.IsZero() || s.HeartbeatFails != 0 {
		t.Fatalf("after heartbeat: %+v", s)
	}

	// 心跳失败 1 次：仍算已登录但降级 WARN
	m.Emit(Event{Level: LevelWarn, Kind: KindHeartbeatFail, Err: "timeout", Consecutive: 1, Message: "send heartbeat error: timeout"})
	s = m.Snapshot()
	if !s.LoggedIn || s.HeartbeatFails != 1 {
		t.Fatalf("after 1 heartbeat fail: %+v", s)
	}
	if v = s.Verdict(time.Now(), 5*time.Minute); v.State != StateDegraded || !v.Warn {
		t.Fatalf("verdict degraded = %+v", v)
	}

	// 心跳连续失败 3 次：判定离线（会话失效）
	m.Emit(Event{Level: LevelWarn, Kind: KindHeartbeatFail, Err: "timeout", Consecutive: 3, Message: "send heartbeat error: timeout"})
	s = m.Snapshot()
	if s.LoggedIn || s.Phase != PhaseOffline {
		t.Fatalf("after 3 heartbeat fails: %+v", s)
	}
	if v = s.Verdict(time.Now(), 5*time.Minute); v.State != StateOffline || !v.Fail {
		t.Fatalf("verdict offline = %+v", v)
	}

	// 持久化文件可回读，且与内存一致
	loaded, err := LoadSnapshot(state)
	if err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	if loaded.Phase != PhaseOffline || loaded.AuthAttempts != 2 || loaded.AuthSuccesses != 1 || loaded.AuthFailures != 1 {
		t.Fatalf("loaded snapshot: %+v", loaded)
	}
	// 过期判定
	if v = loaded.Verdict(time.Now().Add(time.Hour), 5*time.Minute); v.State != StateStale || !v.Warn {
		t.Fatalf("verdict stale = %+v", v)
	}

	// 事件应转发给下一级 sink，且 lifecycle 事件均已记录
	next.mu.Lock()
	n := len(next.events)
	next.mu.Unlock()
	if n != 10 {
		t.Fatalf("forwarded events = %d, want 10", n)
	}
}

func TestMonitorOnlineUnmanagedAndStatusDedupe(t *testing.T) {
	m := NewMonitor("", nil)
	m.Configure(true, true, "esurfing")
	m.Emit(Event{Kind: KindStart, Level: LevelInfo, Message: "启动"})
	for i := 0; i < 5; i++ {
		m.Emit(Event{Kind: KindStatus, Status: "online", Level: LevelInfo, Message: "status=online"})
	}
	s := m.Snapshot()
	if s.Phase != PhaseOnlineUnmanaged || s.LoggedIn {
		t.Fatalf("snapshot: %+v", s)
	}
	if v := s.Verdict(time.Now(), 5*time.Minute); v.State != StateOnlineUnmanaged || !v.OK {
		t.Fatalf("verdict: %+v", v)
	}
	// 重复的 status=online 只记一次
	cnt := 0
	for _, r := range s.Recent {
		if strings.HasSuffix(r, "] status=online") {
			cnt++
		}
	}
	if cnt != 1 {
		t.Fatalf("status=online recorded %d times in recent: %v", cnt, s.Recent)
	}
}

// 回归：会话恢复成功（auth_ok）之后才收到 start + status=online 时，不能被判成
// online_unmanaged（N1 实机 r2 上的现象：last_auth_success 有值但 logged_in=false）。
func TestMonitorResumeKeepsLoggedInAcrossStartAndOnline(t *testing.T) {
	m := NewMonitor("", nil)
	m.Configure(true, true, "esurfing")
	m.Emit(Event{Kind: KindSessionResume, Level: LevelInfo, Message: "发现上次会话，尝试恢复"})
	m.Emit(Event{Kind: KindAuthOK, Level: LevelOK, UserIP: "172.17.69.195", Message: "认证成功 user_ip=172.17.69.195"})
	m.Emit(Event{Kind: KindSessionResume, Level: LevelInfo, Message: "会话恢复成功"})
	// 即便 start 晚到也不能清掉 logged_in
	m.Emit(Event{Kind: KindStart, Level: LevelInfo, Message: "启动"})
	m.Emit(Event{Kind: KindHeartbeat, Level: LevelInfo, Interval: 900, Message: "心跳 interval=900s"})
	m.Emit(Event{Kind: KindStatus, Status: "online", Level: LevelInfo, Message: "status=online"})

	s := m.Snapshot()
	if !s.LoggedIn || s.Phase != PhaseOnline || s.UserIP != "172.17.69.195" || s.HeartbeatInterval != 900 {
		t.Fatalf("after resume+start+online: %+v", s)
	}
	if v := s.Verdict(time.Now(), 5*time.Minute); v.State != StateLoggedIn || !v.OK || v.Fail {
		t.Fatalf("verdict = %+v", v)
	}
}

// N1 实机 r2 的事件顺序复现：Start → Resume → auth_ok → status=online。
func TestMonitorNormalOrderStartThenResume(t *testing.T) {
	m := NewMonitor("", nil)
	m.Configure(true, true, "esurfing")
	m.Emit(Event{Kind: KindStart, Level: LevelInfo, Message: "启动"})
	m.Emit(Event{Kind: KindSessionResume, Level: LevelInfo, Message: "发现上次会话，尝试恢复"})
	m.Emit(Event{Kind: KindAuthOK, Level: LevelOK, UserIP: "172.17.69.195", Message: "认证成功"})
	m.Emit(Event{Kind: KindStatus, Status: "online", Level: LevelInfo, Message: "status=online"})
	s := m.Snapshot()
	if !s.LoggedIn || s.Phase != PhaseOnline || s.AuthSuccesses != 1 || s.AuthAttempts != 0 {
		t.Fatalf("snapshot: %+v", s)
	}
	if v := s.Verdict(time.Now(), 0); v.State != StateLoggedIn || !v.OK {
		t.Fatalf("verdict: %+v", v)
	}
}

func TestMonitorDisabledAndStopped(t *testing.T) {
	m := NewMonitor("", nil)
	m.Configure(false, false, "")
	if v := m.Snapshot().Verdict(time.Now(), 0); v.State != StateDisabled {
		t.Fatalf("disabled verdict = %+v", v)
	}
	m.Configure(true, false, "esurfing")
	if v := m.Snapshot().Verdict(time.Now(), 0); v.State != StateNotConfigured || !v.Warn {
		t.Fatalf("not_configured verdict = %+v", v)
	}
	m.Configure(true, true, "esurfing")
	m.Emit(Event{Kind: KindStart, Level: LevelInfo, Message: "启动"})
	m.Stopped(nil)
	s := m.Snapshot()
	if s.Running || s.Phase != PhaseStopped {
		t.Fatalf("after Stopped: %+v", s)
	}
	if v := s.Verdict(time.Now(), 0); v.State != StateStopped || !v.Warn {
		t.Fatalf("stopped verdict = %+v", v)
	}
}
