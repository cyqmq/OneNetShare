package multiline

import (
	"context"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"hotspot-proxy/internal/config"
)

// InterfaceIPv4 返回接口上的第一个 IPv4 地址（缓存 2 秒，避免每条连接都 syscall）。
func InterfaceIPv4(name string) net.IP {
	if name == "" || name == "sys_default" {
		return nil
	}
	ifaceCache.mu.Lock()
	defer ifaceCache.mu.Unlock()
	now := time.Now()
	if ifaceCache.ips == nil || now.Sub(ifaceCache.at) > 2*time.Second {
		ifaceCache.ips = map[string]net.IP{}
		ifaceCache.at = now
	}
	if ip, ok := ifaceCache.ips[name]; ok {
		return ip
	}
	var result net.IP
	if ifc, err := net.InterfaceByName(name); err == nil {
		if addrs, err := ifc.Addrs(); err == nil {
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok {
					if v4 := ipn.IP.To4(); v4 != nil {
						result = append(net.IP(nil), v4...)
						break
					}
				}
			}
		}
	}
	ifaceCache.ips[name] = result
	return result
}

var ifaceCache struct {
	mu  sync.Mutex
	at  time.Time
	ips map[string]net.IP
}

// ResolveParent 返回 macvlan 的父接口（真实 netdev 名）：优先 multline.parent_interface，
// 不存在（例如配置写的是逻辑名 wan 但实际是 eth0.2）时解析为默认路由所在设备。
func ResolveParent(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	parent := cfg.Multiline.ParentInterface
	if parent != "" && InterfaceExists(parent) {
		return parent
	}
	// 配置写的是 UCI 逻辑接口名（如 wan），而真实 netdev 是 eth0 / eth0.2：
	// 直接查 /etc/config/network 里的 device/ifname，比等默认路由就绪更可靠。
	if dev := uciDevice(parent); dev != "" {
		return dev
	}
	if dev := DefaultRouteInterface(); dev != "" {
		return dev
	}
	return parent
}

// uciDevice 把 UCI 逻辑接口名（如 wan）解析为真实 netdev 名：
// 读取 network.<name>.device（22.03+）或 network.<name>.ifname（21.02），
// 且该设备必须真实存在；非 Linux 或 uci 不可用时返回空。
func uciDevice(name string) string {
	if name == "" || name == "sys_default" || runtime.GOOS != "linux" {
		return ""
	}
	for _, key := range []string{"device", "ifname"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		out, err := exec.CommandContext(ctx, "uci", "-q", "get", "network."+name+"."+key).Output()
		cancel()
		if err != nil {
			continue
		}
		if d := strings.TrimSpace(string(out)); d != "" && InterfaceExists(d) {
			return d
		}
	}
	return ""
}

// InterfaceExists 判断网络设备是否存在。
func InterfaceExists(name string) bool {
	if name == "" || name == "sys_default" {
		return false
	}
	_, err := net.InterfaceByName(name)
	return err == nil
}

// resolveDevices 把每条生效线路的 bind_interface 解析为真实 netdev 名：
// 空 / sys_default / 不存在的逻辑名（如 wan）且属于首条或父接口时，解析为默认路由设备。
// 返回顺序与 cfg.EffectiveAuthLines() 一一对应。
func resolveDevices(cfg *config.Config) ([]config.AuthLine, []string) {
	lines := cfg.EffectiveAuthLines()
	devs := make([]string, len(lines))
	if !cfg.Multiline.Enabled {
		// 单线（传统模式）保持原语义：bind_interface 原样使用，空=默认路由不绑定。
		for i, l := range lines {
			devs[i] = l.BindInterface
		}
		return lines, devs
	}
	defaultDev := ""
	getDefault := func() string {
		if defaultDev == "" {
			defaultDev = DefaultRouteInterface()
		}
		return defaultDev
	}
	parent := cfg.Multiline.ParentInterface
	for i, l := range lines {
		dev := l.BindInterface
		switch {
		case dev == "" || dev == "sys_default":
			if d := getDefault(); d != "" {
				dev = d
			} else if u := uciDevice(parent); u != "" {
				dev = u
			}
		case !InterfaceExists(dev) && (i == 0 || dev == parent):
			if d := getDefault(); d != "" {
				dev = d
			} else if u := uciDevice(dev); u != "" {
				dev = u
			}
		}
		devs[i] = dev
	}
	return lines, devs
}

// ResolveLines 把配置里的生效线路解析成真实 netdev 名的拨号线路（与生效线路同序）。
func ResolveLines(cfg *config.Config) []LineSpec {
	if cfg == nil {
		return nil
	}
	lines, devs := resolveDevices(cfg)
	specs := make([]LineSpec, 0, len(lines))
	for i, l := range lines {
		dev := devs[i]
		if dev == "" {
			continue
		}
		name := l.Name
		if name == "" {
			name = dev
		}
		specs = append(specs, LineSpec{Name: name, Interface: dev, Weight: l.Weight})
	}
	return specs
}

// ResolveAuthLines 返回 bind_interface 已解析为真实 netdev 的生效认证线路（同序）。
func ResolveAuthLines(cfg *config.Config) []config.AuthLine {
	if cfg == nil {
		return nil
	}
	lines, devs := resolveDevices(cfg)
	out := make([]config.AuthLine, len(lines))
	copy(out, lines)
	for i := range out {
		if devs[i] != "" {
			out[i].BindInterface = devs[i]
		}
	}
	return out
}
