package esurfing

import (
	"testing"
)

func TestProviderRegistered(t *testing.T) {
	p := Provider{}
	if p.Name() != "esurfing" {
		t.Fatalf("unexpected provider name %q", p.Name())
	}
}

func TestConfigFromOptions(t *testing.T) {
	opts := map[string]any{
		"username":       "user",
		"password":       "pass",
		"bind_interface": "eth0",
		"dns_address":    "1.1.1.1",
		"detection_url":  "http://portal.test/generate_204",
		"user_agent":     "auto",
		"check_interval": float64(10000),
		"retry_interval": float64(20000),
	}
	c, err := configFromOptions(opts)
	if err != nil {
		t.Fatal(err)
	}
	if c.Username != "user" || c.Password != "pass" || c.BindInterface != "eth0" || c.DnsAddress != "1.1.1.1" {
		t.Fatalf("string fields not parsed: %+v", c)
	}
	if c.DetectionURL != "http://portal.test/generate_204" {
		t.Fatalf("detection_url not parsed: %q", c.DetectionURL)
	}
	if c.CheckInterval != 10000 || c.RetryInterval != 20000 {
		t.Fatalf("int fields not parsed: %+v", c)
	}
}

func TestConfigFromOptionsInvalidUA(t *testing.T) {
	_, err := configFromOptions(map[string]any{"user_agent": "bad ua with spaces"})
	if err == nil {
		t.Fatal("expected error for invalid user_agent")
	}
}

func TestConfigFromOptionsNil(t *testing.T) {
	c, err := configFromOptions(nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Username != "" || c.CheckInterval != 0 {
		t.Fatalf("nil options should be zero values: %+v", c)
	}
}
