package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadMultilineTestConfig(t *testing.T, raw string) *Config {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := NewLoader(p, func(*Config) {})
	if err != nil {
		t.Fatal(err)
	}
	return l.Get()
}

func TestDefaultJSONHasMultilineDefaults(t *testing.T) {
	raw := DefaultJSON()
	if !strings.Contains(raw, `"multiline"`) || !strings.Contains(raw, `"lines": []`) {
		t.Fatalf("DefaultJSON missing multiline defaults")
	}
	var cfg Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("DefaultJSON invalid: %v", err)
	}
	if cfg.Multiline.Enabled {
		t.Fatalf("multiline should be disabled by default")
	}
	if !cfg.Multiline.SetupMacvlan || cfg.Multiline.ParentInterface != "wan" || cfg.Multiline.Strategy != "weighted_rr" || cfg.Multiline.MacvlanMode != "bridge" {
		t.Fatalf("unexpected multiline defaults: %+v", cfg.Multiline)
	}
	if len(cfg.Multiline.VirtualInterfaces) != 1 || cfg.Multiline.VirtualInterfaces[0] != "wan2" {
		t.Fatalf("unexpected virtual interfaces: %v", cfg.Multiline.VirtualInterfaces)
	}
	if !cfg.Multiline.IsRequireAuth() {
		t.Fatalf("require_auth should default to true")
	}
}

func TestEffectiveAuthLinesMultilineDerived(t *testing.T) {
	cfg := loadMultilineTestConfig(t, `{
  "enabled": true, "mode": "redirect",
  "multiline": {"enabled": true, "parent_interface": "eth0.2", "virtual_interfaces": ["wan2", "wan3", "wan2", "bad name", "eth0.2"]},
  "auth": {"enabled": true, "provider": "esurfing", "username": "u", "password": "p"}
}`)
	lines := cfg.EffectiveAuthLines()
	if len(lines) != 3 {
		t.Fatalf("want 3 lines (parent + wan2 + wan3), got %d: %+v", len(lines), lines)
	}
	wantIfaces := []string{"eth0.2", "wan2", "wan3"}
	wantNames := []string{"eth0.2", "wan2", "wan3"}
	for i, l := range lines {
		if l.BindInterface != wantIfaces[i] || l.Name != wantNames[i] {
			t.Fatalf("line %d = %+v, want iface %s name %s", i, l, wantIfaces[i], wantNames[i])
		}
		if l.Username != "u" || l.Password != "p" || l.Weight != 1 {
			t.Fatalf("line %d did not inherit top-level auth/weight: %+v", i, l)
		}
	}
	ml := cfg.MultilineLines()
	if len(ml) != 3 {
		t.Fatalf("MultilineLines want 3, got %d", len(ml))
	}
}

func TestEffectiveAuthLinesExplicitLines(t *testing.T) {
	cfg := loadMultilineTestConfig(t, `{
  "enabled": true, "mode": "redirect",
  "multiline": {"enabled": true, "weights": {"wan3": 5}, "virtual_interfaces": ["wan2", "wan3"]},
  "auth": {
    "enabled": true, "provider": "esurfing", "username": "top", "password": "toppw",
    "lines": [
      {"name": "line1", "bind_interface": "wan", "username": "u1", "password": "p1", "weight": 3},
      {"name": "line2", "bind_interface": "wan2", "username": "u2", "password": "p2"},
      {"name": "line1", "bind_interface": "wan3"},
      {"name": "disabled", "bind_interface": "wan4", "enabled": false}
    ]
  }
}`)
	lines := cfg.EffectiveAuthLines()
	if len(lines) != 3 {
		t.Fatalf("want 3 enabled lines, got %d: %+v", len(lines), lines)
	}
	if lines[0].Name != "line1" || lines[0].Username != "u1" || lines[0].Password != "p1" || lines[0].Weight != 3 {
		t.Fatalf("line0 = %+v", lines[0])
	}
	if lines[1].Name != "line2" || lines[1].Username != "u2" || lines[1].Weight != 1 {
		t.Fatalf("line1 = %+v", lines[1])
	}
	if lines[2].Name != "line1-2" || lines[2].Username != "top" || lines[2].Password != "toppw" || lines[2].Weight != 5 {
		t.Fatalf("line2 = %+v", lines[2])
	}
	if cfg.MultilineLines() == nil {
		t.Fatalf("multiline enabled with 3 lines should produce MultilineLines")
	}

	// 关闭多线时 MultilineLines 必须为 nil，退化为单线出站
	cfg.Multiline.Enabled = false
	if cfg.MultilineLines() != nil {
		t.Fatalf("MultilineLines should be nil when disabled")
	}
}

func TestValidIfaceNameAndSanitize(t *testing.T) {
	good := []string{"wan", "wan2", "eth0.2", "br-lan", "pppoe_wan"}
	for _, s := range good {
		if !ValidIfaceName(s) {
			t.Fatalf("%q should be valid", s)
		}
	}
	bad := []string{"", ".", "..", "bad name", "a/b", "0123456789abcdef", "接口"}
	for _, s := range bad {
		if ValidIfaceName(s) {
			t.Fatalf("%q should be invalid", s)
		}
	}
}
