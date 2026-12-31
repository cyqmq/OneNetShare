//go:build linux

package multiline

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hotspot-proxy/internal/config"
)

// SetupMultiline 按配置创建/删除多线聚合所需的 macvlan 虚拟 WAN 接口。
//
// 实现方式（OpenWrt 通用，21.02 fw3 与 25.12 fw4 均适用）：通过 uci 在
// /etc/config/network 中管理以 osdev_* / osline_* 命名的 device + interface 段
// （device type=macvlan，interface proto=dhcp，独立 metric），然后
// `/etc/init.d/network reload` 交给 netifd 建接口并跑 DHCP。
// action: "start"（创建并重载网络）/ "stop"（删除并重载网络）。
func SetupMultiline(cfg *config.Config, logger *log.Logger, action string) error {
	if cfg == nil {
		return nil
	}
	logf := func(format string, a ...any) {
		if logger != nil {
			logger.Printf("[multiline-setup] "+format, a...)
		}
	}
	if !cfg.Multiline.Enabled || !cfg.Multiline.SetupMacvlan {
		logf("多线聚合未启用或 setup_macvlan=false，跳过虚拟 WAN 配置")
		return nil
	}
	if len(cfg.Multiline.VirtualInterfaces) == 0 {
		logf("virtual_interfaces 为空，无虚拟 WAN 需要配置")
		return nil
	}
	if _, err := exec.LookPath("uci"); err != nil {
		return fmt.Errorf("未找到 uci（非 OpenWrt 系统？请手动创建接口 %v）", cfg.Multiline.VirtualInterfaces)
	}
	if _, err := os.Stat("/etc/config/network"); err != nil {
		return fmt.Errorf("未找到 /etc/config/network: %w", err)
	}

	switch action {
	case "", "start":
		return setupStart(cfg, logf)
	case "stop":
		return setupStop(cfg, logf)
	default:
		return fmt.Errorf("未知动作 %q（应为 start|stop）", action)
	}
}

func setupStart(cfg *config.Config, logf func(string, ...any)) error {
	parent := ResolveParent(cfg)
	if parent == "" || !InterfaceExists(parent) {
		return fmt.Errorf("找不到父 WAN 接口 %q，且无法从默认路由解析（请把 multiline.parent_interface 改成 `ip route | grep default` 的 dev 名）", cfg.Multiline.ParentInterface)
	}
	if parent != cfg.Multiline.ParentInterface {
		logf("父接口 %q 不存在，使用默认路由设备 %q 作为 macvlan 父接口", cfg.Multiline.ParentInterface, parent)
	}
	parentMAC, _ := InterfaceMAC(parent)
	useDevice := openwrtUsesDeviceOption()

	changed := false
	for i, v := range cfg.Multiline.VirtualInterfaces {
		if v == "" || v == parent {
			continue
		}
		if InterfaceExists(v) && InterfaceIPv4(v) != nil {
			logf("虚拟 WAN %s 已存在且已拿到 IPv4，跳过重建", v)
			setRpFilter(v)
			continue
		}
		devSec := uciSection("osdev", v)
		ifSec := uciSection("osline", v)
		// 清理旧配置段避免残留字段
		runUCI("delete", "network."+devSec)
		runUCI("delete", "network."+ifSec)

		mac := deriveMAC(parentMAC, i)
		cmds := [][]string{
			{"set", "network." + devSec + "=device"},
			{"set", "network." + devSec + ".type=macvlan"},
			{"set", "network." + devSec + ".ifname=" + parent},
			{"set", "network." + devSec + ".name=" + v},
			{"set", "network." + devSec + ".mode=" + cfg.Multiline.MacvlanMode},
		}
		if mac != "" {
			cmds = append(cmds, []string{"set", "network." + devSec + ".macaddr=" + mac})
		}
		cmds = append(cmds,
			[]string{"set", "network." + ifSec + "=interface"},
			[]string{"set", "network." + ifSec + ".proto=dhcp"},
		)
		if useDevice {
			cmds = append(cmds, []string{"set", "network." + ifSec + ".device=" + v})
		} else {
			cmds = append(cmds, []string{"set", "network." + ifSec + ".ifname=" + v})
		}
		cmds = append(cmds,
			[]string{"set", "network." + ifSec + ".metric=" + strconv.Itoa(10*(i+2))},
			[]string{"set", "network." + ifSec + ".peerdns=0"},
			[]string{"set", "network." + ifSec + ".defaultroute=1"},
		)
		for _, c := range cmds {
			if err := runUCI(c...); err != nil {
				logf("uci %v 失败: %v", c, err)
			}
		}
		changed = true
		logf("已写入虚拟 WAN 配置: 设备 %s（macvlan %s 父口 %s MAC %s）+ 接口 %s（DHCP，metric %d）",
			v, cfg.Multiline.MacvlanMode, parent, mac, devSec, 10*(i+2))
	}
	if changed {
		if err := runUCI("commit", "network"); err != nil {
			return fmt.Errorf("uci commit network 失败: %w", err)
		}
	}
	// 降低 rp_filter（严格反向路径过滤会在多默认路由下丢弃从虚拟 WAN 回来的包）
	setRpFilter(parent)
	for _, v := range cfg.Multiline.VirtualInterfaces {
		setRpFilter(v)
	}

	// 把虚拟 WAN 加入防火墙 wan 区域（NAT/masquerade 与 lan→wan 转发才会覆盖它；
	// fw3/iptables 21.02 与 fw4/nftables 22.03+ 都读同一份 UCI firewall 配置）。
	zoneSec := findWanZone()
	fwChanged := false
	if zoneSec != "" {
		for _, v := range cfg.Multiline.VirtualInterfaces {
			if v == "" || v == parent || zoneHasNetwork(zoneSec, v) {
				continue
			}
			if err := runUCI("add_list", "firewall."+zoneSec+".network="+v); err != nil {
				logf("把 %s 加入防火墙 wan 区域(%s)失败: %v", v, zoneSec, err)
				continue
			}
			fwChanged = true
			logf("已把虚拟 WAN %s 加入防火墙 wan 区域（%s）", v, zoneSec)
		}
	} else {
		logf("未找到名为 wan 的防火墙区域：请手动把 %v 加入 wan 区域（或确认 /etc/config/firewall 有 wan zone），否则虚拟 WAN 可能没有 NAT/转发", cfg.Multiline.VirtualInterfaces)
	}

	if changed {
		logf("重载网络（/etc/init.d/network reload）以创建 macvlan 接口并启动 DHCP…")
		if err := runWithTimeout(15*time.Second, "/etc/init.d/network", "reload"); err != nil {
			logf("network reload 出错: %v", err)
		}
	}
	if fwChanged {
		_ = runUCI("commit", "firewall")
		reloadFirewall(logf)
	}
	if !changed {
		return nil
	}

	// 等待虚拟接口出现并拿到 IPv4（最多 10 秒；拿不到不算失败，DHCP 可能仍在协商）
	deadline := time.Now().Add(10 * time.Second)
	missing := []string{}
	for _, v := range cfg.Multiline.VirtualInterfaces {
		ok := false
		for time.Now().Before(deadline) {
			if InterfaceExists(v) {
				ok = true
				break
			}
			time.Sleep(300 * time.Millisecond)
		}
		if !ok {
			missing = append(missing, v)
			continue
		}
		setRpFilter(v)
		for time.Now().Before(deadline) && InterfaceIPv4(v) == nil {
			time.Sleep(300 * time.Millisecond)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("虚拟接口 %v 创建失败：内核可能缺少 macvlan 模块（执行 opkg update && opkg install kmod-macvlan 后重试；或改用 setup_macvlan=false 手动创建）", missing)
	}
	for _, v := range cfg.Multiline.VirtualInterfaces {
		if ip := InterfaceIPv4(v); ip != nil {
			logf("虚拟 WAN %s 已就绪: IP %s", v, ip.String())
		} else {
			logf("虚拟 WAN %s 已创建但暂未拿到 IPv4（DHCP 仍在协商，稍后可在管理页/健康检查查看）", v)
		}
	}
	return nil
}

func setupStop(cfg *config.Config, logf func(string, ...any)) error {
	if _, err := exec.LookPath("uci"); err != nil {
		return nil
	}
	// 从所有防火墙区域移除虚拟 WAN（先删 firewall 再删 network）
	fwChanged := false
	for _, z := range firewallZoneSections() {
		for _, v := range cfg.Multiline.VirtualInterfaces {
			if zoneHasNetwork(z, v) {
				if err := runUCI("del_list", "firewall."+z+".network="+v); err == nil {
					fwChanged = true
					logf("已从防火墙区域 %s 移除虚拟 WAN %s", z, v)
				}
			}
		}
	}
	if fwChanged {
		_ = runUCI("commit", "firewall")
		reloadFirewall(logf)
	}
	changed := false
	for _, v := range cfg.Multiline.VirtualInterfaces {
		for _, sec := range []string{uciSection("osdev", v), uciSection("osline", v)} {
			if err := runUCI("delete", "network."+sec); err == nil {
				changed = true
				logf("已删除网络配置段 network.%s", sec)
			}
		}
	}
	if changed {
		_ = runUCI("commit", "network")
		if err := runWithTimeout(15*time.Second, "/etc/init.d/network", "reload"); err != nil {
			logf("network reload 出错: %v", err)
		}
	}
	for _, v := range cfg.Multiline.VirtualInterfaces {
		if InterfaceExists(v) {
			_ = runWithTimeout(5*time.Second, "ip", "link", "del", v)
			logf("已删除虚拟接口 %s", v)
		}
	}
	return nil
}

func runUCI(args ...string) error {
	return runWithTimeout(8*time.Second, "uci", args...)
}

// firewallZoneSections 返回 /etc/config/firewall 中所有 zone 段名（如 @zone[1]）。
func firewallZoneSections() []string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "uci", "-q", "show", "firewall").Output()
	if err != nil {
		return nil
	}
	re := regexp.MustCompile(`^firewall\.([^.=\s]+)\.name=`)
	seen := map[string]bool{}
	var secs []string
	for _, ln := range strings.Split(string(out), "\n") {
		m := re.FindStringSubmatch(ln)
		if m != nil && !seen[m[1]] {
			seen[m[1]] = true
			secs = append(secs, m[1])
		}
	}
	return secs
}

// findWanZone 找到防火墙 wan 区域段名（name='wan'）；找不到返回空串。
func findWanZone() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "uci", "-q", "show", "firewall").Output()
	if err != nil {
		return ""
	}
	re := regexp.MustCompile(`^firewall\.([^.=\s]+)\.name=['"]?wan['"]?$`)
	for _, ln := range strings.Split(string(out), "\n") {
		if m := re.FindStringSubmatch(strings.TrimSpace(ln)); m != nil {
			return m[1]
		}
	}
	return ""
}

// zoneHasNetwork 判断防火墙区域 z 的 network 列表是否已包含 iface。
func zoneHasNetwork(z, iface string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "uci", "-q", "get", "firewall."+z+".network").Output()
	if err != nil {
		return false
	}
	for _, f := range strings.Fields(strings.ReplaceAll(string(out), "'", "")) {
		if f == iface {
			return true
		}
	}
	return false
}

func reloadFirewall(logf func(string, ...any)) {
	if err := runWithTimeout(20*time.Second, "/etc/init.d/firewall", "reload"); err != nil {
		logf("重载防火墙出错: %v", err)
	}
}

func runWithTimeout(timeout time.Duration, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func uciSection(prefix, iface string) string {
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteByte('_')
	for _, r := range iface {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// openwrtUsesDeviceOption 判断 netifd 是否使用 `option device`（22.03+ 用 device，
// 21.02 用 ifname）。读 /etc/openwrt_release 的 DISTRIB_RELEASE。
func openwrtUsesDeviceOption() bool {
	raw, err := os.ReadFile("/etc/openwrt_release")
	if err != nil {
		return false
	}
	re := regexp.MustCompile(`DISTRIB_RELEASE=['"]?(\d+)`)
	m := re.FindSubmatch(raw)
	if len(m) < 2 {
		return false
	}
	major, err := strconv.Atoi(string(m[1]))
	if err != nil {
		return false
	}
	return major >= 22
}

// deriveMAC 根据父接口 MAC 派生稳定的、本地管理的虚拟 MAC（每个索引不同）。
func deriveMAC(parent net.HardwareAddr, idx int) string {
	if len(parent) != 6 {
		return ""
	}
	m := append(net.HardwareAddr(nil), parent...)
	m[0] = (m[0] | 0x02) & 0xfe // 本地管理地址、单播
	m[5] = byte(int(parent[5]) + 1 + idx)
	// 避免与父 MAC 完全相同
	if m.String() == parent.String() {
		m[5] ^= 0x40
	}
	return m.String()
}

// InterfaceMAC 返回接口硬件地址。
func InterfaceMAC(name string) (net.HardwareAddr, bool) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return nil, false
	}
	return ifc.HardwareAddr, true
}

func setRpFilter(iface string) {
	for _, p := range []string{
		"/proc/sys/net/ipv4/conf/all/rp_filter",
		"/proc/sys/net/ipv4/conf/default/rp_filter",
		"/proc/sys/net/ipv4/conf/" + iface + "/rp_filter",
	} {
		_ = os.WriteFile(p, []byte("0\n"), 0o644)
	}
}
