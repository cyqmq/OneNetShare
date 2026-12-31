package multiline

import (
	"testing"

	"hotspot-proxy/internal/config"
)

func TestPickWeightedRoundRobin(t *testing.T) {
	d := &Dialer{}
	l1 := &line{spec: LineSpec{Name: "a", Interface: "wan", Weight: 1}}
	l2 := &line{spec: LineSpec{Name: "b", Interface: "wan2", Weight: 2}}
	avail := []*line{l1, l2}
	counts := map[string]int{}
	for i := 0; i < 300; i++ {
		got := d.pick(avail)
		if got == nil {
			t.Fatal("pick returned nil")
		}
		counts[got.spec.Name]++
	}
	if counts["a"] != 100 || counts["b"] != 200 {
		t.Fatalf("SWRR weights 1:2 over 300 picks = %v, want a=100 b=200", counts)
	}
	// 序列应均匀分散：不能连续 3 次选中同一条线
	last, run := "", 0
	for i := 0; i < 30; i++ {
		got := d.pick(avail).spec.Name
		if got == last {
			run++
		} else {
			last, run = got, 1
		}
		if run >= 3 {
			t.Fatalf("weighted round robin not smooth: %s picked %d times in a row", got, run)
		}
	}
}

func TestNewDialerAndSetConfig(t *testing.T) {
	cfg := &config.Config{}
	cfg.Multiline.Enabled = true
	cfg.Multiline.Strategy = "weighted_rr"
	cfg.Multiline.RequireAuth = boolPtr(true)

	specs := []LineSpec{
		{Name: "line1", Interface: "wan", Weight: 1},
		{Name: "line2", Interface: "wan2", Weight: 3},
	}
	authOK := func(iface string) bool { return iface == "wan2" }
	d := NewDialer(cfg, specs, authOK, nil)
	if !d.Enabled() {
		t.Fatal("dialer should be enabled with 2 lines")
	}
	snap := d.Stats()
	if !snap.Enabled || snap.Strategy != "weighted_rr" || !snap.RequireAuth || len(snap.Lines) != 2 {
		t.Fatalf("unexpected stats: %+v", snap)
	}
	if snap.Lines[0].LoggedIn == nil || *snap.Lines[0].LoggedIn {
		t.Fatalf("line0 logged_in should be false: %+v", snap.Lines[0].LoggedIn)
	}
	if snap.Lines[1].LoggedIn == nil || !*snap.Lines[1].LoggedIn {
		t.Fatalf("line1 logged_in should be true: %+v", snap.Lines[1].LoggedIn)
	}
	if d.Summary() == "" {
		t.Fatal("summary empty")
	}

	// 热更新：保留同名/同接口线路的统计计数
	d.mu.Lock()
	d.lines[1].conns.Add(7)
	d.lines[1].upBytes.Add(1234)
	d.mu.Unlock()
	d.SetConfig(cfg, []LineSpec{
		{Name: "line1", Interface: "wan", Weight: 2},
		{Name: "line2", Interface: "wan2", Weight: 1},
	})
	snap = d.Stats()
	if snap.Lines[1].Conns != 7 || snap.Lines[1].BytesUp != 1234 || snap.Lines[1].Weight != 1 || snap.Lines[0].Weight != 2 {
		t.Fatalf("stats not preserved/updated after SetConfig: %+v", snap.Lines)
	}

	// 只剩一条线路时自动关闭聚合
	d.SetConfig(cfg, []LineSpec{{Name: "line1", Interface: "wan", Weight: 1}})
	if d.Enabled() {
		t.Fatal("dialer should disable itself with <2 lines")
	}
	// 配置禁用
	d.SetConfig(cfg, specs)
	cfg.Multiline.Enabled = false
	d.SetConfig(cfg, specs)
	if d.Enabled() {
		t.Fatal("dialer should be disabled when multiline.enabled=false")
	}
}

func TestNilDialerSafe(t *testing.T) {
	var d *Dialer
	if d.Enabled() {
		t.Fatal("nil dialer enabled")
	}
	if snap := d.Stats(); len(snap.Lines) != 0 || snap.Enabled {
		t.Fatalf("nil dialer stats: %+v", snap)
	}
	if s := d.Summary(); s == "" {
		t.Fatal("nil dialer summary should be non-empty")
	}
}

func boolPtr(b bool) *bool { return &b }
