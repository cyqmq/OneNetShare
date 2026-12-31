package auth

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGroupMultilineAggregatesAndPersists(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "oneshare-auth-state.json")
	sink := &recSink{}
	g := NewGroup(state, sink)
	g.Configure(true, "esurfing")

	opts := map[string]any{"username": "u", "password": "p", "bind_interface": "wan"}
	m1 := g.AddLine(LineConfig{Name: "wan", Interface: "wan", Weight: 1, Provider: "esurfing", Options: opts})
	m2 := g.AddLine(LineConfig{Name: "wan2", Interface: "wan2", Weight: 2, Provider: "esurfing", Options: map[string]any{"username": "u", "password": "p", "bind_interface": "wan2"}})

	if len(g.Lines()) != 2 {
		t.Fatalf("want 2 lines, got %d", len(g.Lines()))
	}

	// line1 登录成功，line2 认证失败 -> 聚合为 partial
	m1.Emit(Event{Level: LevelOK, Kind: KindAuthOK, UserIP: "10.0.0.1", Message: "认证成功 user_ip=10.0.0.1"})
	m2.Emit(Event{Level: LevelError, Kind: KindAuthFail, Err: "bad password", Message: "auth failed: bad password"})

	snap := g.Snapshot()
	if snap.Phase != PhasePartial || snap.LoggedIn {
		t.Fatalf("aggregate should be partial, got %+v", snap)
	}
	if len(snap.Lines) != 2 {
		t.Fatalf("snapshot should include 2 line statuses, got %d", len(snap.Lines))
	}
	if !snap.Lines[0].LoggedIn || snap.Lines[0].UserIP != "10.0.0.1" || snap.Lines[0].Weight != 1 {
		t.Fatalf("line0 status = %+v", snap.Lines[0])
	}
	if snap.Lines[1].LoggedIn || snap.Lines[1].LastAuthError != "bad password" || snap.Lines[1].Weight != 2 {
		t.Fatalf("line1 status = %+v", snap.Lines[1])
	}
	v := g.Verdict()
	if v.State != StateDegraded || !v.Warn || v.OK {
		t.Fatalf("partial verdict = %+v", v)
	}
	if !g.LineUsable("wan") || g.LineUsable("wan2") {
		t.Fatalf("LineUsable wan=%v wan2=%v", g.LineUsable("wan"), g.LineUsable("wan2"))
	}
	if ls, ok := g.LineState("wan2"); !ok || ls.Verdict.State == "" {
		t.Fatalf("LineState wan2 = %+v ok=%v", ls, ok)
	}

	// 聚合状态文件含逐线 Lines，独立进程（健康检查 CLI）可读
	disk, err := LoadSnapshot(state)
	if err != nil || disk == nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	if len(disk.Lines) != 2 || disk.Phase != PhasePartial {
		t.Fatalf("persisted aggregate = %+v", disk)
	}
	// 逐线状态文件独立落盘
	for _, n := range []string{"wan", "wan2"} {
		p := filepath.Join(dir, "oneshare-auth-state-"+n+".json")
		if _, statErr := os.Stat(p); statErr != nil {
			t.Fatalf("per-line state file %s missing: %v", p, statErr)
		}
	}

	// line2 也登录成功 -> 聚合 online / loggedIn
	m2.Emit(Event{Level: LevelOK, Kind: KindAuthOK, UserIP: "10.0.0.2", Message: "认证成功 user_ip=10.0.0.2"})
	snap = g.Snapshot()
	if snap.Phase != PhaseOnline || !snap.LoggedIn {
		t.Fatalf("all lines logged in should be online, got %+v", snap)
	}
	v = g.Verdict()
	if v.State != StateLoggedIn || !v.OK {
		t.Fatalf("online verdict = %+v", v)
	}
	if !g.LineUsable("wan") || !g.LineUsable("wan2") {
		t.Fatalf("both lines should be usable")
	}
	if snap.UserIP == "" {
		t.Fatalf("aggregate user_ip should be filled from logged-in lines")
	}

	// 状态未刷新过期（now 超过 stale）时 LineUsable 应为 false
	g.now = func() time.Time { return time.Now().Add(10 * time.Minute) }
	now := g.now()
	if s := g.SnapshotAt(now); s.Verdict(now, 5*time.Minute).State != StateStale {
		t.Fatalf("stale verdict expected, got %+v", s.Verdict(now, 5*time.Minute))
	}
	if g.LineUsable("wan") {
		t.Fatal("stale line must not be usable")
	}

	// 日志带线路前缀
	found := false
	sink.mu.Lock()
	for _, e := range sink.events {
		if e.Message != "" && (len(e.Message) > 6 && e.Message[:6] == "[line:") {
			found = true
		}
	}
	sink.mu.Unlock()
	if !found {
		t.Fatal("line events should be prefixed with [line:<name>]")
	}
}

func TestGroupSinglePrimaryLegacy(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "oneshare-auth-state.json")
	g := NewGroup(state, &recSink{})
	g.Configure(true, "esurfing")
	mon := g.AddLine(LineConfig{Name: "main", Weight: 1, Provider: "esurfing", Options: map[string]any{"username": "u", "password": "p"}, Primary: true})
	if pre, err := LoadSnapshot(state); err == nil && pre != nil && len(pre.Lines) != 0 {
		t.Fatalf("primary single-line group must not write aggregate Lines, got %+v", pre)
	}
	mon.Emit(Event{Level: LevelOK, Kind: KindAuthOK, UserIP: "1.2.3.4", Message: "ok"})
	snap := g.Snapshot()
	if !snap.LoggedIn || len(snap.Lines) != 0 {
		t.Fatalf("primary snapshot should equal legacy single-line snapshot: %+v", snap)
	}
	v := g.Verdict()
	if v.State != StateLoggedIn || v.Label != "已登录成功" {
		t.Fatalf("primary verdict = %+v", v)
	}
	if !g.LineUsable("main") {
		t.Fatal("primary line should be usable via name")
	}
	disk, err := LoadSnapshot(state)
	if err != nil || disk == nil || !disk.LoggedIn {
		t.Fatalf("primary state file should still be legacy format: %+v err=%v", disk, err)
	}
}

func TestGroupDisabledAndUnconfigured(t *testing.T) {
	g := NewGroup("", nil)
	g.Configure(false, "esurfing")
	g.AddLine(LineConfig{Name: "wan", Options: map[string]any{}})
	snap := g.Snapshot()
	if snap.Phase != PhaseDisabled || snap.Verdict(time.Now(), 0).State != StateDisabled {
		t.Fatalf("disabled group snapshot = %+v", snap)
	}
	g.Configure(true, "esurfing")
	if st := g.Snapshot().Verdict(time.Now(), 0).State; st != StateNotConfigured {
		t.Fatalf("unconfigured verdict state = %s", st)
	}
}
