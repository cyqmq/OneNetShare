package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadTestConfig(t *testing.T, text string) *Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	loader, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return loader.Get()
}

func TestCheckIdentityDefaultIsCoherent(t *testing.T) {
	cfg := loadTestConfig(t, DefaultJSON())
	result := CheckIdentity(cfg)
	if !result.OK() {
		t.Fatalf("默认画像不应有问题: %+v", result.Issues)
	}
	if result.Platform != "Windows" || result.Browser != "chrome" {
		t.Fatalf("画像解析错误: %+v", result)
	}
}

func TestDefaultJSONKeepsPrivacyProtectionsOff(t *testing.T) {
	cfg := loadTestConfig(t, DefaultJSON())
	if !cfg.Enabled || !cfg.Monitor.IsEnabled() {
		t.Fatalf("默认应保留代理与只读监控: enabled=%t monitor=%t", cfg.Enabled, cfg.Monitor.IsEnabled())
	}
	if cfg.Network.Enabled || cfg.TUN.Enabled || cfg.OutboundGuard.IsEnabled() {
		t.Fatalf("默认应关闭网络层与出站防护: network=%t tun=%t outbound=%t", cfg.Network.Enabled, cfg.TUN.Enabled, cfg.OutboundGuard.IsEnabled())
	}
	df := cfg.DeviceForge
	if df.Enabled || df.Headers || df.UDP.Enabled || df.DNS.Enabled || df.NTP.Enabled || df.MDNS.Enabled || df.DHCP.Enabled || df.Captive.Enabled {
		t.Fatalf("默认应关闭 DeviceForge 全部子模块: %+v", df)
	}
	for _, rule := range cfg.Rules {
		if rule.Enabled {
			t.Fatalf("默认规则应全部关闭: %s", rule.Name)
		}
	}
}

func TestCheckIdentityDetectsCrossProfileMismatch(t *testing.T) {
	cfg := loadTestConfig(t, `{
		"default_profile":"chrome-android",
		"ua_preset":"chrome-158-android",
		"tun":{"enabled":true,"ttl":128},
		"deviceforge":{"enabled":true,"target_os":"windows-11","dhcp":{"enabled":true,"vendor_class":"MSFT 5.0"}}
	}`)
	result := CheckIdentity(cfg)
	if result.OK() {
		t.Fatal("交叉画像应被识别为不一致")
	}
	joined := ""
	for i := range result.Issues {
		joined += result.IssueLine(i) + "\n"
	}
	for _, code := range []string{"target-os-mismatch", "ttl-mismatch", "dhcp-vendor-mismatch"} {
		if !strings.Contains(joined, code) {
			t.Fatalf("缺少 %s: %s", code, joined)
		}
	}
}
