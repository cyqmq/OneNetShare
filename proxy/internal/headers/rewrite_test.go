package headers

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hotspot-proxy/internal/config"
)

func TestRewriteFallsBackWhenProfileMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"enabled":true,"mode":"forward","default_profile":"legacy-profile","rules":[],"deviceforge":{"enabled":true,"headers":true},"profiles":{"custom":{"description":"custom","headers":{"Accept":"*/*"}}}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := config.NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(loader)
	req := &Request{
		Method: "GET",
		URI:    "http://example.com/probe",
		Proto:  "HTTP/1.1",
		Host:   "example.com",
		Path:   "/probe",
		Headers: []Header{
			{Key: "User-Agent", Value: "OneNetShare-Unprobed/1.0"},
			{Key: "Via", Value: "1.1 unprobed"},
		},
	}
	_, rewritten, err := engine.Rewrite(req, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rewritten, "OneNetShare-Unprobed") {
		t.Fatalf("UA 未被改写: %s", rewritten)
	}
	if !strings.Contains(rewritten, "User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64)") {
		t.Fatalf("未回退到内置 Chrome 画像: %s", rewritten)
	}
	if strings.Contains(rewritten, "Via:") {
		t.Fatalf("Via 未清除: %s", rewritten)
	}
}

func TestRewriteForcesUAWhenProfileHasNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"enabled":true,"mode":"forward","default_profile":"custom","rules":[{"name":"all","enabled":true,"domains":["*"],"profile":"custom"}],"deviceforge":{"enabled":true,"headers":true},"profiles":{"custom":{"description":"custom","headers":{"Accept":"*/*"}}}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := config.NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(loader)
	req := &Request{
		Method:  "GET",
		URI:     "http://example.com/probe",
		Proto:   "HTTP/1.1",
		Host:    "example.com",
		Path:    "/probe",
		Headers: []Header{{Key: "User-Agent", Value: "OneNetShare-Unprobed/1.0"}},
	}
	_, rewritten, err := engine.Rewrite(req, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rewritten, "OneNetShare-Unprobed") {
		t.Fatalf("UA 未被强制改写: %s", rewritten)
	}
	if !strings.Contains(rewritten, "User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64)") {
		t.Fatalf("UA 未回退到内置画像: %s", rewritten)
	}
}

func TestBuiltinMobileAliases(t *testing.T) {
	profiles := config.BuiltinProfiles()
	if profiles["mobile-android"].Headers["User-Agent"] != profiles["chrome-android"].Headers["User-Agent"] {
		t.Fatal("mobile-android 别名未生效")
	}
	if profiles["mobile-ios"].Headers["User-Agent"] != profiles["safari-ios"].Headers["User-Agent"] {
		t.Fatal("mobile-ios 别名未生效")
	}
}

func TestRewriteNormalizesFingerprintHeaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"enabled":true,"mode":"forward","default_profile":"chrome-win11","rules":[{"name":"all","enabled":true,"domains":["*"],"profile":"chrome-win11"}],"deviceforge":{"enabled":true,"headers":true},"profiles":{}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := config.NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(loader)
	req := &Request{
		Method: "GET", URI: "http://example.com/", Proto: "HTTP/1.1", Host: "example.com", Path: "/",
		Headers: []Header{
			{Key: "User-Agent", Value: "Mozilla/5.0 Android"},
			{Key: "Accept-Language", Value: "en-US,en;q=0.5"},
			{Key: "Accept-Encoding", Value: "gzip"},
		},
	}
	_, rewritten, err := engine.Rewrite(req, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rewritten, "Accept-Language: zh-CN,zh;q=0.9,en;q=0.8") {
		t.Fatalf("Accept-Language 未归一: %s", rewritten)
	}
	if !strings.Contains(rewritten, "Accept-Encoding: gzip, deflate, br, zstd") {
		t.Fatalf("Accept-Encoding 未归一: %s", rewritten)
	}
}

func TestRewriteStripsRefererOnCaptiveProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"enabled":true,"mode":"forward","default_profile":"chrome-win11","rules":[{"name":"all","enabled":true,"domains":["*"],"profile":"chrome-win11"}],"deviceforge":{"enabled":true,"headers":true,"captive":{"enabled":true,"domains":["captive.apple.com"],"dns_domains":["captive.apple.com"],"paths":["/hotspot-detect.html"]}},"profiles":{}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := config.NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(loader)
	req := &Request{
		Method: "GET", URI: "http://captive.apple.com/hotspot-detect.html", Proto: "HTTP/1.1", Host: "captive.apple.com", Path: "/hotspot-detect.html",
		Headers: []Header{{Key: "Referer", Value: "http://captive.apple.com/"}, {Key: "Origin", Value: "http://captive.apple.com"}},
	}
	_, rewritten, err := engine.Rewrite(req, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(rewritten), "\r\nreferer:") || strings.Contains(strings.ToLower(rewritten), "\r\norigin:") {
		t.Fatalf("captive probe Referer/Origin 未清除: %s", rewritten)
	}
}

func TestRewriteScrubsCaptiveHeadersAndCountsPlane(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"enabled":true,"mode":"forward","default_profile":"chrome-win11","rules":[],"deviceforge":{"enabled":true,"headers":true,"captive":{"enabled":true,"domains":["captive.apple.com"],"dns_domains":["captive.apple.com"],"paths":["/hotspot-detect.html"]}},"profiles":{}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := config.NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(loader)
	req := &Request{
		Method: "GET", URI: "http://captive.apple.com/hotspot-detect.html", Proto: "HTTP/1.1", Host: "captive.apple.com", Path: "/hotspot-detect.html",
		Headers: []Header{
			{Key: "User-Agent", Value: "Mozilla/5.0"},
			{Key: "Referer", Value: "http://captive.apple.com/"},
			{Key: "Origin", Value: "http://captive.apple.com"},
			{Key: "Accept-Language", Value: "en-US"},
			{Key: "Accept-Encoding", Value: "gzip"},
			{Key: "Sec-Fetch-Site", Value: "none"},
			{Key: "X-Forwarded-For", Value: "203.0.113.9"},
		},
	}
	_, rewritten, err := engine.RewriteWithClient(req, "", "127.0.0.1:1234")
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(rewritten)
	for _, name := range []string{"\r\nreferer:", "\r\norigin:", "\r\naccept-language:", "\r\naccept-encoding:", "\r\nsec-fetch-site:", "\r\nx-forwarded-for:"} {
		if strings.Contains(lower, name) {
			t.Fatalf("captive 探针仍包含 %s: %s", name, rewritten)
		}
	}
	stats := engine.Stats()
	if stats.Local != 1 || stats.Forward != 0 {
		t.Fatalf("本机面统计错误: %+v", stats)
	}
	if stats.CaptiveScrub < 5 || stats.LeakScrub != 1 {
		t.Fatalf("清理计数错误: %+v", stats)
	}
	forwardReq := &Request{
		Method: "GET", URI: "http://example.com/", Proto: "HTTP/1.1", Host: "example.com", Path: "/",
		Headers: []Header{{Key: "User-Agent", Value: "Mozilla/5.0"}},
	}
	if _, _, err := engine.RewriteWithClient(forwardReq, "", "192.168.137.2:5555"); err != nil {
		t.Fatal(err)
	}
	stats = engine.Stats()
	if stats.Forward != 1 || stats.Local != 1 {
		t.Fatalf("转发面统计错误: %+v", stats)
	}
}

func TestRewriteWithClientExactPreservesHeaderLength(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"enabled":true,"mode":"tun","default_profile":"chrome-win11","rules":[],"deviceforge":{"enabled":true,"headers":true},"profiles":{}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := config.NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(loader)
	oldUA := strings.Repeat("A", 180)
	raw := "GET / HTTP/1.1\r\nHost: example.com\r\nUser-Agent: " + oldUA + "\r\nAccept: */*\r\n\r\n"
	req, err := ParseRequest(bufio.NewReader(strings.NewReader(raw)))
	if err != nil {
		t.Fatal(err)
	}
	_, rewritten, err := engine.RewriteWithClientExact(req, "", "192.168.137.2")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseRequest(bufio.NewReader(strings.NewReader(rewritten)))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.RawHeader) != len(req.RawHeader) {
		t.Fatalf("Header 长度变化: old=%d new=%d\n%s", len(req.RawHeader), len(parsed.RawHeader), rewritten)
	}
	if strings.Contains(rewritten, oldUA) {
		t.Fatalf("UA 未被改写: %s", rewritten)
	}
}

func TestRewriteForwardAbsoluteURIToOriginForm(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"enabled":true,"mode":"forward","default_profile":"chrome-win11","rules":[],"deviceforge":{"enabled":true,"headers":true}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := config.NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(loader)
	cases := []struct {
		uri  string
		want string
	}{
		{"http://example.com/path", "/path"},
		{"http://example.com", "/"},
		{"http://example.com?x=1", "/?x=1"},
		{"http://example.com/", "/"},
	}
	for _, c := range cases {
		req := &Request{
			Method: "GET",
			URI:    c.uri,
			Proto:  "HTTP/1.1",
			Host:   "example.com",
			Path:   c.want,
			Headers: []Header{
				{Key: "User-Agent", Value: "probe/1.0"},
			},
		}
		_, rewritten, err := engine.Rewrite(req, "")
		if err != nil {
			t.Fatalf("%s: %v", c.uri, err)
		}
		if !strings.HasPrefix(rewritten, "GET "+c.want+" HTTP/1.1\r\n") {
			t.Fatalf("uri=%s 期望请求行 GET %s，实际: %s", c.uri, c.want, strings.SplitN(rewritten, "\r\n", 2)[0])
		}
	}
}
