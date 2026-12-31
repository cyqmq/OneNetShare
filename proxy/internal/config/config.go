package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type Config struct {
	Enabled           bool                `json:"enabled"`
	GUIGeneration     string              `json:"gui_generation,omitempty"`
	Mode              string              `json:"mode"`
	ListenHTTP        string              `json:"listen_http"`
	ListenHTTPS       string              `json:"listen_https"`
	DefaultProfile    string              `json:"default_profile"`
	UAPreset          string              `json:"ua_preset,omitempty"`
	UserAgentOverride string              `json:"user_agent_override,omitempty"`
	Profiles          map[string]Profile  `json:"profiles"`
	Rules             []Rule              `json:"rules"`
	Log               LogConfig           `json:"log"`
	AutoReload        bool                `json:"auto_reload"`
	Network           NetworkConfig       `json:"network"`
	TUN               TUNConfig           `json:"tun"`
	DeviceForge       DeviceForgeConfig   `json:"deviceforge"`
	Monitor           MonitorConfig       `json:"monitor"`
	OutboundGuard     OutboundGuardConfig `json:"outbound_guard"`
	Auth              AuthConfig          `json:"auth"`
	Multiline         MultilineConfig     `json:"multiline"`
}

type MonitorConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
	TTL     *bool `json:"ttl,omitempty"`
	UA      *bool `json:"ua,omitempty"`
	TLS     *bool `json:"tls,omitempty"`
}

func (c MonitorConfig) IsEnabled() bool { return boolOr(c.Enabled, true) }
func (c MonitorConfig) IsTTL() bool     { return c.IsEnabled() && boolOr(c.TTL, true) }
func (c MonitorConfig) IsUA() bool      { return c.IsEnabled() && boolOr(c.UA, true) }
func (c MonitorConfig) IsTLS() bool     { return c.IsEnabled() && boolOr(c.TLS, true) }

func boolOr(value *bool, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return *value
}

type NetworkConfig struct {
	Enabled  bool `json:"enabled"`
	MtuClamp bool `json:"mtu_clamp_enabled"`
	MssClamp int  `json:"mss_clamp"`
}

type TUNConfig struct {
	Enabled           bool   `json:"enabled"`
	Name              string `json:"name"`
	IP                string `json:"ip"`
	GatewayIP         string `json:"gateway_ip"`
	UpstreamInterface string `json:"upstream_interface"`
	PrefixLen         int    `json:"prefix_len"`
	Route             *bool  `json:"route"`
	TTL               int    `json:"ttl"`
	// HotspotSubnet 是手机所在热点子网（CIDR）。WinDivert 捕获手机流量用，
	// 默认 192.168.137.0/24（ICS 热点默认段）。
	HotspotSubnet string `json:"hotspot_subnet"`
	// StopICS 停止 Windows ICS（SharedAccess），避免 ICS 在 WinDivert 可见层
	// 之下 NAT 手机单播。**方案 A 判死**：停服务会永久拆热点 AP（21:20 实测），
	// 不要再停。当前方案用 FORWARD 层 drop 手机公网包（NAT 收不到，不会 NAT），
	// ICS 保留提供 DHCP。默认 false；仅显式设 true 才停（不推荐，会拆 AP）。
	StopICS *bool `json:"stop_ics,omitempty"`
}

// ShouldStopICS 返回是否停止 Windows ICS（默认 false——方案 A 判死，停服务拆 AP）。
func (c TUNConfig) ShouldStopICS() bool { return boolOr(c.StopICS, false) }

type DeviceForgeConfig struct {
	Enabled  bool            `json:"enabled"`
	TargetOS string          `json:"target_os"`
	UDP      UDPForgeConfig  `json:"udp"`
	DNS      DNSForgeConfig  `json:"dns"`
	NTP      NTPForgeConfig  `json:"ntp"`
	MDNS     MDNSForgeConfig `json:"mdns"`
	DHCP     DHCPForgeConfig `json:"dhcp"`
	Captive  CaptiveConfig   `json:"captive"`
	Headers  bool            `json:"headers"`
}

type OutboundGuardConfig struct {
	Enabled        bool  `json:"enabled"`
	UDPPorts       []int `json:"udp_ports,omitempty"`
	TCPPorts       []int `json:"tcp_ports,omitempty"`
	BlockBroadcast bool  `json:"block_broadcast,omitempty"`
	BlockMulticast bool  `json:"block_multicast,omitempty"`
}

func (c OutboundGuardConfig) IsEnabled() bool {
	return c.Enabled && (len(c.UDPPorts) > 0 || len(c.TCPPorts) > 0 || c.BlockBroadcast || c.BlockMulticast)
}

// AuthConfig 校园网自动认证（框架 + 插件：provider 选择协议插件）配置。
// 启用后 hotspot-proxy 会作为常驻 worker 检测网络、认证并心跳保活。
// provider 留空时默认 "esurfing"（广东天翼 CCTP 客户端协议）。
type AuthConfig struct {
	Enabled       bool   `json:"enabled"`
	Provider      string `json:"provider,omitempty"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	BindInterface string `json:"bind_interface,omitempty"`
	DnsAddress    string `json:"dns_address,omitempty"`
	DetectionURL  string `json:"detection_url,omitempty"`
	UserAgent     string `json:"user_agent,omitempty"`
	CheckInterval int    `json:"check_interval,omitempty"`
	RetryInterval int    `json:"retry_interval,omitempty"`
	SessionsDir   string `json:"sessions_dir,omitempty"`

	// Lines 多线/多账号认证线路（可选）。留空时：multiline.enabled=true 自动按
	// 物理 WAN + virtual_interfaces 派生（同一账号各线独立认证，即“一账号多终端”叠加）；
	// 否则退化为单线（bind_interface）。
	// 每条线路可单独指定账号/密码（多账号聚合），未填字段继承顶层 auth.*。
	Lines []AuthLine `json:"lines,omitempty"`
}

// AuthLine 是一条认证/出口线路。每个线路是独立终端（独立 MAC/IP）：独立 DHCP、
// 独立认证会话与心跳；多线聚合时由出站拨号器按权重分配新连接。
type AuthLine struct {
	Name          string `json:"name,omitempty"`
	BindInterface string `json:"bind_interface,omitempty"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	UserAgent     string `json:"user_agent,omitempty"`
	DnsAddress    string `json:"dns_address,omitempty"`
	DetectionURL  string `json:"detection_url,omitempty"`
	Weight        int    `json:"weight,omitempty"`
	Enabled       *bool  `json:"enabled,omitempty"`
}

// MultilineConfig 多线聚合（一账号双终端 / 多账号多拨）配置。
// Linux 路由器（OpenWrt 21.02 fw3 / 25.12 fw4）上通过 macvlan 虚拟出第二条
// WAN（同一物理口、不同 MAC → 各拿一个 DHCP IP），每条线各自登录校园网，
// 透明代理的新 TCP 出站连接按权重轮询绑定到各线（连接级负载均衡/带宽叠加）。
type MultilineConfig struct {
	Enabled      bool `json:"enabled"`
	// SetupMacvlan 自动通过 uci 创建/删除虚拟 WAN（macvlan）接口并 reload network。
	// 依赖内核模块 kmod-macvlan；关闭则需自行准备好 virtual_interfaces 中的接口。
	SetupMacvlan      bool           `json:"setup_macvlan"`
	ParentInterface   string         `json:"parent_interface,omitempty"` // 物理 WAN 口（netdev 名，逻辑名 wan 会自动解析为默认路由设备）
	VirtualInterfaces []string       `json:"virtual_interfaces,omitempty"` // 额外虚拟 WAN 接口名，如 ["wan2"]
	MacvlanMode       string         `json:"macvlan_mode,omitempty"` // bridge（默认）/ private / vepa / passthru
	Strategy          string         `json:"strategy,omitempty"` // weighted_rr（默认）
	RequireAuth       *bool          `json:"require_auth,omitempty"` // 仅使用已登录的线路（默认 true）
	Weights           map[string]int `json:"weights,omitempty"` // 按接口覆盖权重（默认 1，与 auth.lines[].weight 二选一）
}

// IsRequireAuth 返回是否只把流量分配到已登录成功的线路（默认 true）。
func (c MultilineConfig) IsRequireAuth() bool { return boolOr(c.RequireAuth, true) }

// ValidIfaceName 校验 Linux 网络接口名（<=15 字符，不含空白/斜杠）。
func ValidIfaceName(name string) bool {
	if name == "" || len(name) > 15 {
		return false
	}
	if name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_', r == '-', r == '.':
		default:
			return false
		}
	}
	return true
}

// EffectiveAuthLines 返回实际生效的认证/线路列表：展开派生线路、去掉禁用的、
// 继承顶层 auth.* 字段、补全 name/weight/bind_interface。
func (c *Config) EffectiveAuthLines() []AuthLine {
	var raw []AuthLine
	if len(c.Auth.Lines) > 0 {
		for _, l := range c.Auth.Lines {
			if l.Enabled != nil && !*l.Enabled {
				continue
			}
			raw = append(raw, l)
		}
	} else if c.Multiline.Enabled {
		first := AuthLine{BindInterface: c.Auth.BindInterface}
		if first.BindInterface == "" {
			first.BindInterface = c.Multiline.ParentInterface
		}
		raw = append(raw, first)
		parent := c.Multiline.ParentInterface
		for _, v := range c.Multiline.VirtualInterfaces {
			if v == "" || v == parent || v == first.BindInterface {
				continue
			}
			raw = append(raw, AuthLine{BindInterface: v})
		}
	} else {
		raw = append(raw, AuthLine{BindInterface: c.Auth.BindInterface})
	}

	out := make([]AuthLine, 0, len(raw))
	seenName := map[string]bool{}
	for i, l := range raw {
		l.BindInterface = strings.TrimSpace(l.BindInterface)
		l.Username = strings.TrimSpace(l.Username)
		l.Password = strings.TrimSpace(l.Password)
		if l.Username == "" {
			l.Username = c.Auth.Username
		}
		if l.Password == "" {
			l.Password = c.Auth.Password
		}
		if l.UserAgent == "" {
			l.UserAgent = c.Auth.UserAgent
		}
		if l.DnsAddress == "" {
			l.DnsAddress = c.Auth.DnsAddress
		}
		if l.DetectionURL == "" {
			l.DetectionURL = c.Auth.DetectionURL
		}
		if l.BindInterface == "" && c.Multiline.Enabled && i == 0 {
			l.BindInterface = c.Multiline.ParentInterface
		}
		if l.Weight <= 0 {
			if w := c.Multiline.Weights[l.BindInterface]; w > 0 {
				l.Weight = w
			}
		}
		if l.Weight <= 0 {
			l.Weight = 1
		}
		if l.Weight > 100 {
			l.Weight = 100
		}
		l.Name = strings.TrimSpace(l.Name)
		if l.Name == "" {
			switch {
			case l.BindInterface != "" && l.BindInterface != "sys_default":
				l.Name = l.BindInterface
			case i == 0:
				l.Name = "main"
			default:
				l.Name = fmt.Sprintf("line%d", i+1)
			}
		}
		base := l.Name
		for n := 2; seenName[l.Name]; n++ {
			l.Name = fmt.Sprintf("%s-%d", base, n)
		}
		seenName[l.Name] = true
		out = append(out, l)
	}
	return out
}

// MultilineLines 返回参与多线聚合拨号的线路（multiline.enabled 且至少两条）。
// 返回空表示按单线/默认路由出站。
func (c *Config) MultilineLines() []AuthLine {
	if !c.Multiline.Enabled {
		return nil
	}
	lines := c.EffectiveAuthLines()
	if len(lines) < 2 {
		return nil
	}
	return lines
}

type UDPForgeConfig struct {
	Enabled     bool           `json:"enabled"`
	Listen      string         `json:"listen"`
	AllPorts    bool           `json:"all_ports"`
	TargetPorts []int          `json:"target_ports"`
	ListenPorts map[string]int `json:"listen_ports"`
}

type DNSForgeConfig struct {
	Enabled         bool     `json:"enabled"`
	Embedded        *bool    `json:"embedded,omitempty"`
	CacheSize       int      `json:"cache_size,omitempty"`
	StripEDNS       bool     `json:"strip_edns"`
	ForceTCP        bool     `json:"force_tcp"`
	MinTTL          uint32   `json:"min_ttl"`
	MaxTTL          uint32   `json:"max_ttl"`
	UpstreamServers []string `json:"upstream_servers,omitempty"`
}

func (c DNSForgeConfig) IsEmbedded() bool { return c.Enabled && boolOr(c.Embedded, true) }

type NTPForgeConfig struct {
	Enabled      bool   `json:"enabled"`
	Server       string `json:"server"`
	RewriteRefID bool   `json:"rewrite_refid"`
}

type MDNSForgeConfig struct {
	Enabled  bool   `json:"enabled"`
	Hostname string `json:"hostname"`
	Service  string `json:"service"`
}

type DHCPForgeConfig struct {
	Enabled     bool   `json:"enabled"`
	VendorClass string `json:"vendor_class"`
	ClientID    string `json:"client_id"`
}

type CaptiveConfig struct {
	Enabled    bool     `json:"enabled"`
	Mode       string   `json:"mode"`
	Domains    []string `json:"domains"`
	DNSDomains []string `json:"dns_domains"`
	Paths      []string `json:"paths"`
	ReplyIP    string   `json:"reply_ip"`
	TTL        uint32   `json:"ttl"`
	HTTPCode   int      `json:"http_code"`
	HTTPBody   string   `json:"http_body"`
}

type Profile struct {
	Description string            `json:"description"`
	Headers     map[string]string `json:"headers"`
}

type Rule struct {
	Name          string            `json:"name"`
	Enabled       bool              `json:"enabled"`
	Domains       []string          `json:"domains"`
	PathPrefix    string            `json:"path_prefix,omitempty"`
	Profile       string            `json:"profile,omitempty"`
	SetHeaders    map[string]string `json:"set_headers,omitempty"`
	RemoveHeaders []string          `json:"remove_headers,omitempty"`
	AddHeaders    map[string]string `json:"add_headers,omitempty"`
}

type LogConfig struct {
	Level string `json:"level"`
	File  string `json:"file"`
}

type Loader struct {
	mu       sync.RWMutex
	path     string
	cfg      *Config
	modTime  int64
	onChange func(*Config)
}

func NewLoader(path string, onChange func(*Config)) (*Loader, error) {
	l := &Loader{path: path, onChange: onChange}
	if err := l.Reload(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Loader) Get() *Config {
	l.mu.RLock()
	defer l.mu.RUnlock()
	c := *l.cfg
	c.Profiles = make(map[string]Profile, len(l.cfg.Profiles))
	for k, v := range l.cfg.Profiles {
		c.Profiles[k] = v
	}
	c.Rules = append([]Rule(nil), l.cfg.Rules...)
	return &c
}

func (l *Loader) Path() string { return l.path }

func (l *Loader) Reload() error {
	data, err := os.ReadFile(l.path)
	if err != nil {
		return fmt.Errorf("读取配置失败 %s: %w", l.path, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("解析配置失败 %s: %w", l.path, err)
	}
	l.applyDefaults(&cfg)

	info, _ := os.Stat(l.path)
	var mt int64
	if info != nil {
		mt = info.ModTime().UnixNano()
	}

	l.mu.Lock()
	l.cfg = &cfg
	l.modTime = mt
	l.mu.Unlock()

	if l.onChange != nil {
		l.onChange(&cfg)
	}
	return nil
}

func (l *Loader) ReloadIfChanged() (bool, error) {
	info, err := os.Stat(l.path)
	if err != nil {
		return false, err
	}
	l.mu.RLock()
	changed := info.ModTime().UnixNano() != l.modTime
	l.mu.RUnlock()
	if !changed {
		return false, nil
	}
	return true, l.Reload()
}

func (l *Loader) applyDefaults(cfg *Config) {
	if cfg.Mode == "" {
		cfg.Mode = "redirect"
	}
	// 透明重定向（redirect/tproxy）依赖 IP_TRANSPARENT/OriginalDst，仅 Linux 支持。
	// Windows 上 config.json 若残留 redirect（手动改过/来自 Linux 配置），代理每次连接
	// 都会报「获取原始目标失败」并关闭，手机流量无法转发。Windows 强制 forward。
	if runtime.GOOS == "windows" && (cfg.Mode == "redirect" || cfg.Mode == "tproxy") {
		cfg.Mode = "forward"
	}
	if cfg.ListenHTTP == "" {
		cfg.ListenHTTP = "0.0.0.0:18080"
	}
	if cfg.ListenHTTPS == "" {
		cfg.ListenHTTPS = "0.0.0.0:18443"
	}
	if cfg.DefaultProfile == "" {
		cfg.DefaultProfile = "chrome-win11"
	}
	if cfg.Log.Level == "" {
		cfg.Log.Level = "info"
	}
	if cfg.Auth.CheckInterval <= 0 {
		cfg.Auth.CheckInterval = 10000
	}
	if cfg.Auth.RetryInterval == 0 {
		cfg.Auth.RetryInterval = 10000
	}
	if cfg.Network.MssClamp <= 0 || cfg.Network.MssClamp > 65535 {
		cfg.Network.MssClamp = 1460
	}
	if cfg.TUN.Name == "" {
		if runtime.GOOS == "windows" {
			cfg.TUN.Name = "OneNetShare Tunnel"
		} else {
			cfg.TUN.Name = "tun0"
		}
	}
	if cfg.TUN.IP == "" {
		cfg.TUN.IP = "10.66.0.1"
	}
	if cfg.TUN.GatewayIP == "" {
		cfg.TUN.GatewayIP = "10.66.0.2"
	}
	if cfg.TUN.PrefixLen <= 0 || cfg.TUN.PrefixLen > 32 {
		cfg.TUN.PrefixLen = 24
	}
	if cfg.TUN.TTL <= 0 || cfg.TUN.TTL > 255 {
		cfg.TUN.TTL = RecommendedTTL(cfg.DefaultProfile)
	}
	if cfg.TUN.HotspotSubnet == "" {
		cfg.TUN.HotspotSubnet = "192.168.137.0/24"
	}
	if cfg.DeviceForge.TargetOS == "" {
		cfg.DeviceForge.TargetOS = "windows-11"
	}
	if cfg.DeviceForge.UDP.Listen == "" {
		cfg.DeviceForge.UDP.Listen = "0.0.0.0:18500"
	}
	if cfg.DeviceForge.UDP.ListenPorts == nil {
		cfg.DeviceForge.UDP.ListenPorts = map[string]int{}
	}
	if cfg.DeviceForge.DNS.MinTTL == 0 {
		cfg.DeviceForge.DNS.MinTTL = 60
	}
	if cfg.DeviceForge.DNS.MaxTTL == 0 {
		cfg.DeviceForge.DNS.MaxTTL = 86400
	}
	if cfg.DeviceForge.DNS.CacheSize <= 0 {
		cfg.DeviceForge.DNS.CacheSize = 4096
	}
	cfg.DeviceForge.DNS.UpstreamServers = normalizeDNSServers(cfg.DeviceForge.DNS.UpstreamServers)
	if cfg.DeviceForge.NTP.Server == "" {
		cfg.DeviceForge.NTP.Server = "pool.ntp.org"
	}
	if cfg.DeviceForge.MDNS.Hostname == "" {
		cfg.DeviceForge.MDNS.Hostname = "gateway"
	}
	if cfg.DeviceForge.MDNS.Service == "" {
		cfg.DeviceForge.MDNS.Service = "_workstation._tcp.local"
	}
	applyCaptiveDefaults(&cfg.DeviceForge.Captive)
	applyOutboundGuardDefaults(&cfg.OutboundGuard)
	applyMultilineDefaults(cfg)
	if len(cfg.Profiles) == 0 {
		cfg.Profiles = BuiltinProfiles()
	}
	for name, p := range BuiltinProfiles() {
		if _, ok := cfg.Profiles[name]; !ok {
			cfg.Profiles[name] = p
		}
	}
	for i := range cfg.Rules {
		if cfg.Rules[i].Name == "" {
			cfg.Rules[i].Name = fmt.Sprintf("rule-%d", i+1)
		}
		if cfg.Rules[i].Profile == "" || cfg.Rules[i].Profile == "default" || (cfg.Rules[i].Name == "default-all" && cfg.Rules[i].Profile == "chrome-win11") {
			cfg.Rules[i].Profile = cfg.DefaultProfile
		}
		if len(cfg.Rules[i].Domains) == 0 {
			cfg.Rules[i].Domains = []string{"*"}
		}
	}
	if selected, ok := LookupUAPreset(cfg.UAPreset); ok {
		p := cfg.Profiles[cfg.DefaultProfile]
		if p.Headers == nil {
			p.Headers = map[string]string{}
		}
		for key, value := range BuildHeaders(selected.Preset) {
			p.Headers[key] = value
		}
		p.Description = selected.Label
		cfg.Profiles[cfg.DefaultProfile] = p
	} else if cfg.UserAgentOverride != "" {
		p := cfg.Profiles[cfg.DefaultProfile]
		if p.Headers == nil {
			p.Headers = map[string]string{}
		}
		p.Headers["User-Agent"] = cfg.UserAgentOverride
		if preset, ok := ParseUserAgent(cfg.UserAgentOverride); ok {
			ApplyClientHints(p.Headers, preset)
		} else {
			RemoveClientHints(p.Headers)
		}
		cfg.Profiles[cfg.DefaultProfile] = p
	}
}

func applyMultilineDefaults(cfg *Config) {
	m := &cfg.Multiline
	m.ParentInterface = strings.TrimSpace(m.ParentInterface)
	if m.ParentInterface == "" {
		m.ParentInterface = "wan"
	}
	if !ValidIfaceName(m.ParentInterface) {
		m.ParentInterface = "wan"
	}
	if m.Strategy == "" {
		m.Strategy = "weighted_rr"
	}
	switch m.MacvlanMode {
	case "bridge", "private", "vepa", "passthru":
	default:
		m.MacvlanMode = "bridge"
	}
	// 虚拟接口名去重、剔除父接口/非法名，最多 8 条。
	seen := map[string]bool{m.ParentInterface: true}
	var virt []string
	for _, v := range m.VirtualInterfaces {
		v = strings.TrimSpace(v)
		if !ValidIfaceName(v) || seen[v] {
			continue
		}
		seen[v] = true
		virt = append(virt, v)
		if len(virt) >= 8 {
			break
		}
	}
	m.VirtualInterfaces = virt

	for i := range cfg.Auth.Lines {
		l := &cfg.Auth.Lines[i]
		l.Name = strings.TrimSpace(l.Name)
		l.BindInterface = strings.TrimSpace(l.BindInterface)
		if l.BindInterface != "" && l.BindInterface != "sys_default" && !ValidIfaceName(l.BindInterface) {
			l.BindInterface = ""
		}
	}
}

func applyOutboundGuardDefaults(c *OutboundGuardConfig) {
	if !c.Enabled {
		return
	}
	if len(c.UDPPorts) == 0 && len(c.TCPPorts) == 0 && !c.BlockBroadcast && !c.BlockMulticast {
		c.UDPPorts = []int{443, 137, 138, 5355, 3702, 853}
		c.TCPPorts = []int{139, 445, 853}
		c.BlockBroadcast = true
		c.BlockMulticast = true
	}
	c.UDPPorts = normalizePortList(c.UDPPorts)
	c.TCPPorts = normalizePortList(c.TCPPorts)
}

func normalizePortList(ports []int) []int {
	var result []int
	seen := map[int]bool{}
	for _, port := range ports {
		if port < 1 || port > 65535 || seen[port] {
			continue
		}
		seen[port] = true
		result = append(result, port)
	}
	return result
}

func normalizeDNSServers(servers []string) []string {
	var result []string
	seen := make(map[string]bool)
	for _, server := range servers {
		server = strings.TrimSpace(server)
		if server == "" || seen[server] {
			continue
		}
		if ip := net.ParseIP(server); ip == nil {
			continue
		}
		result = append(result, server)
		seen[server] = true
		if len(result) == 3 {
			break
		}
	}
	if len(result) == 0 {
		result = []string{"223.5.5.5"}
	}
	return result
}

func RecommendedTTL(profile string) int {
	name := strings.ToLower(profile)
	if strings.Contains(name, "win") || strings.Contains(name, "windows") {
		return 128
	}
	return 64
}

func MatchDomain(pattern, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	pattern = strings.ToLower(pattern)
	if pattern == "*" || pattern == "" {
		return true
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[2:]
		return host == suffix || strings.HasSuffix(host, "."+suffix)
	}
	if strings.HasPrefix(pattern, ".") {
		return host == pattern[1:] || strings.HasSuffix(host, pattern)
	}
	return host == pattern
}

func LoadRaw(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func DefaultJSON() string {
	return `{
  "enabled": true,
  "mode": "redirect",
  "listen_http": "0.0.0.0:18080",
  "listen_https": "0.0.0.0:18443",
  "default_profile": "chrome-win11",
  "auto_reload": true,
  "network": {"enabled": false, "mtu_clamp_enabled": false, "mss_clamp": 1460},
  "log": {"level": "info", "file": ""},
  "auth": {
    "enabled": false,
    "provider": "esurfing",
    "username": "",
    "password": "",
    "bind_interface": "",
    "dns_address": "",
    "detection_url": "",
    "user_agent": "auto",
    "check_interval": 10000,
    "retry_interval": 10000,
    "sessions_dir": "",
    "lines": []
  },
  "multiline": {
    "enabled": false,
    "setup_macvlan": true,
    "parent_interface": "wan",
    "virtual_interfaces": ["wan2"],
    "macvlan_mode": "bridge",
    "strategy": "weighted_rr",
    "require_auth": true,
    "weights": {}
  },
  "tun": {
    "enabled": false,
    "name": "OneNetShare Tunnel",
    "ip": "10.66.0.1",
    "gateway_ip": "10.66.0.2",
    "prefix_len": 24,
    "route": true,
    "upstream_interface": "",
    "ttl": 128
  },
  "monitor": {"enabled": true, "ttl": true, "ua": true, "tls": true, "dns": true},
  "outbound_guard": {
    "enabled": false,
    "udp_ports": [443, 137, 138, 5355, 3702, 853],
    "tcp_ports": [139, 445, 853],
    "block_broadcast": true,
    "block_multicast": true
  },
  "deviceforge": {
    "enabled": false,
    "target_os": "windows-11",
    "headers": false,
    "udp": {
      "enabled": false,
      "listen": "0.0.0.0:18500",
      "all_ports": true,
      "target_ports": [53, 123, 443, 5353],
      "listen_ports": {"53": 18053, "123": 18123, "443": 18443, "5353": 23353}
    },
    "dns": {"enabled": false, "embedded": true, "cache_size": 4096, "strip_edns": true, "force_tcp": false, "min_ttl": 60, "max_ttl": 86400, "upstream_servers": ["223.5.5.5", "114.114.114.114"]},
    "ntp": {"enabled": false, "server": "pool.ntp.org", "rewrite_refid": true},
    "mdns": {"enabled": false, "hostname": "gateway", "service": "_workstation._tcp.local"},
    "dhcp": {"enabled": false, "vendor_class": "MSFT 5.0", "client_id": ""},
    "captive": {
      "enabled": false,
      "mode": "reply",
      "domains": ["captive.apple.com", "www.msftconnecttest.com", "connectivitycheck.gstatic.com", "detectportal.firefox.com", "www.google.com", "connect.rom.miui.com", "rom.miui.com"],
      "dns_domains": ["captive.apple.com", "www.msftconnecttest.com", "connectivitycheck.gstatic.com", "detectportal.firefox.com", "nmcheck.gnome.org"],
      "paths": ["/generate_204", "/connecttest.txt", "/hotspot-detect.html", "/success.txt", "/nmcheck"],
      "reply_ip": "",
      "ttl": 60,
      "http_code": 204,
      "http_body": ""
    }
  },
  "profiles": {
    "my-custom": {
      "description": "自定义画像",
      "headers": {
        "User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
        "Accept-Language": "zh-CN,zh;q=0.9"
      }
    }
  },
  "rules": [
    {
      "name": "default",
      "enabled": false,
      "domains": ["*"],
      "profile": "chrome-win11",
      "set_headers": {
        "Referer": "https://www.google.com/"
      },
      "remove_headers": ["X-Forwarded-For", "Via"],
      "add_headers": {}
    }
  ]
}
`
}

func ResolveConfigPath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if p := os.Getenv("HOTSPOT_PROXY_CONFIG"); p != "" {
		return p
	}
	exe, _ := os.Executable()
	dir := filepath.Dir(exe)
	for _, candidate := range []struct {
		name         string
		preferExeDir bool
	}{
		{filepath.Join(dir, "config.json"), true},
		{"/etc/hotspot-proxy/config.json", false},
		{"./config.json", false},
	} {
		if _, err := os.Stat(candidate.name); err == nil {
			return candidate.name
		}
	}
	return filepath.Join(dir, "config.json")
}
