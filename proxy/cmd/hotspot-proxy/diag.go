package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"hotspot-proxy/internal/auth"
	"hotspot-proxy/internal/config"
	"hotspot-proxy/internal/multiline"
)

// healthItem 是健康检查的一项结果。
type healthItem struct {
	Name   string
	Status string // PASS / WARN / FAIL / INFO
	Detail string
}

// runHealthCheck 检查当前设置有没有问题（N1/OpenWrt + Windows 通用），返回文本报告。
func runHealthCheck(configPath string) string {
	var items []healthItem
	add := func(name, status, detail string) {
		items = append(items, healthItem{name, status, detail})
	}

	cfg, err := loadCfgForDiag(configPath)
	if err != nil {
		add("config", "FAIL", fmt.Sprintf("配置加载失败: %v", err))
		return formatHealth(items)
	}

	// --- 1. 配置检查 ---
	switch cfg.Mode {
	case "redirect", "tproxy", "forward", "tun":
		add("mode", "PASS", cfg.Mode)
	default:
		add("mode", "FAIL", fmt.Sprintf("未知 mode=%q（应 redirect/tproxy/forward/tun）", cfg.Mode))
	}
	if cfg.Enabled {
		add("enabled", "PASS", "true")
	} else {
		add("enabled", "WARN", "false（代理未启用）")
	}
	if cfg.ListenHTTP != "" {
		add("listen_http", "PASS", cfg.ListenHTTP)
	} else {
		add("listen_http", "FAIL", "未配置监听地址")
	}

	// --- 2. 端口监听（proxy 是否在跑）---
	if host, port, err := net.SplitHostPort(cfg.ListenHTTP); err == nil && port != "" {
		target := net.JoinHostPort("127.0.0.1", port)
		if host == "" || host == "0.0.0.0" || host == "::" {
			// 保持 target
		} else {
			target = cfg.ListenHTTP
		}
		c, derr := net.DialTimeout("tcp", target, 800*time.Millisecond)
		if derr == nil {
			c.Close()
			add("proxy_listen", "PASS", target+" 在监听（proxy 已运行）")
		} else {
			add("proxy_listen", "WARN", target+" 未监听（proxy 未运行？）")
		}
	}

	// --- 3. DNS 上游 ---
	up := cfg.DeviceForge.DNS.UpstreamServers
	if len(up) == 0 {
		add("dns_upstream", "WARN", "未配（回落 223.5.5.5/114.114.114.114）")
	} else {
		bad := false
		for _, s := range up {
			if strings.HasPrefix(s, "1.1.1.1") || strings.HasPrefix(s, "8.8.8.8") {
				bad = true
			}
		}
		if bad {
			add("dns_upstream", "WARN", fmt.Sprintf("%v 含国外 DNS（国内校园网常不可达，建议 223.5.5.5/114.114.114.114）", up))
		} else {
			add("dns_upstream", "PASS", strings.Join(up, ","))
		}
	}

	// --- 4. DNS 实际解析 + 上游连通 ---
	dnsServer := "223.5.5.5"
	if len(up) > 0 {
		dnsServer = strings.Split(up[0], ":")[0]
	}
	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			d := net.Dialer{Timeout: 2 * time.Second}
			return d.DialContext(ctx, "udp", net.JoinHostPort(dnsServer, "53"))
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, rerr := resolver.LookupHost(ctx, "www.baidu.com")
	cancel()
	if rerr == nil {
		add("dns_resolve", "PASS", fmt.Sprintf("经 %s 解析 www.baidu.com 成功", dnsServer))
	} else {
		add("dns_resolve", "FAIL", fmt.Sprintf("经 %s 解析失败: %v", dnsServer, rerr))
	}
	if c, derr := net.DialTimeout("udp", net.JoinHostPort(dnsServer, "53"), 2*time.Second); derr == nil {
		c.Close()
		add("upstream_reach", "PASS", dnsServer+":53 可达")
	} else {
		add("upstream_reach", "FAIL", dnsServer+":53 不可达: "+derr.Error())
	}

	// --- 5. 自动登录（auth）---
	authLines := cfg.EffectiveAuthLines()
	authConfigured := 0
	for _, l := range authLines {
		if strings.TrimSpace(l.Username) != "" && strings.TrimSpace(l.Password) != "" {
			authConfigured++
		}
	}
	snap, snapErr := currentAuthSnapshot()
	if cfg.Auth.Enabled {
		if authConfigured > 0 {
			if len(authLines) > 1 {
				add("auth", "PASS", fmt.Sprintf("provider=%s 已配置 %d 条线路（%d 条有账号密码）", cfg.Auth.Provider, len(authLines), authConfigured))
			} else {
				add("auth", "PASS", fmt.Sprintf("provider=%s 已配置用户名/密码", cfg.Auth.Provider))
			}
			// 5b. 登录结果判定：proxy 进程把自动登录状态写到 /tmp/oneshare-auth-state.json
			if snapErr != nil || snap == nil {
				add("auth_login", "WARN", "未找到自动登录运行状态（proxy 未运行或尚未写入状态文件）")
			} else if !snap.Enabled || !snap.Configured {
				add("auth_login", "WARN", "状态文件显示自动登录未启用/未配置（改完配置需重启服务）")
			} else {
				v := snap.Verdict(time.Now(), authStaleAfter)
				add("auth_login", authVerdictStatus(v.State), v.Label+"："+v.Detail)
				// 多线/多账号：逐线状态
				for _, ls := range snap.Lines {
					lv := ls.Verdict
					if lv.State == "" {
						lv = snapLineVerdict(ls)
					}
					name := ls.Name
					if ls.Interface != "" && ls.Interface != ls.Name {
						name += "(" + ls.Interface + ")"
					}
					detail := lv.Label
					if lv.Detail != "" {
						detail += "：" + lv.Detail
					}
					add("auth_line_"+ls.Name, authVerdictStatus(lv.State), name+" "+detail)
				}
			}
		} else {
			add("auth", "WARN", "enabled=true 但 username/password 为空（填了才会自动登录）")
		}
	} else {
		add("auth", "INFO", "未启用（config.auth.enabled=false）")
	}

	// --- 5c. 多线聚合（macvlan 虚拟 WAN + 连接级负载均衡）---
	if cfg.Multiline.Enabled {
		mlines := cfg.EffectiveAuthLines()
		if len(mlines) < 2 {
			add("multiline", "WARN", "multiline.enabled=true 但生效线路不足 2 条（检查 multiline.virtual_interfaces 或 auth.lines）")
		} else {
			needAuth := cfg.Multiline.IsRequireAuth() && cfg.Auth.Enabled
			ready := 0
			var parts []string
			for _, l := range mlines {
				iface := l.BindInterface
				if iface == "" || iface == "sys_default" || iface == cfg.Multiline.ParentInterface {
					if d := multiline.DefaultRouteInterface(); d != "" {
						iface = d
					}
				}
				ip := multiline.InterfaceIPv4(iface)
				hasRoute := false
				if ip != nil {
					if out, e := exec.Command("ip", "-4", "route", "show", "default", "dev", iface).CombinedOutput(); e == nil && strings.TrimSpace(string(out)) != "" {
						hasRoute = true
					}
				}
				authOK := true
				if needAuth {
					authOK = false
					// 与拨号器 LineUsable 判定保持一致：已登录、或在线免认证
					// （online_unmanaged，verdict.OK=true）都算该线可用；
					// 状态过期/登录失败/停止则不可用。
					if snap != nil && !snap.UpdatedAt.IsZero() && time.Since(snap.UpdatedAt) <= authStaleAfter {
						for _, ls := range snap.Lines {
							if ls.Name == l.Name || ls.Interface == iface {
								if ls.Verdict.State == "" {
									ls.Verdict = snapLineVerdict(ls)
								}
								authOK = ls.Verdict.OK
								break
							}
						}
					}
				}
				state := "不可用"
				if ip != nil && hasRoute {
					state = "就绪"
					if authOK {
						ready++
					}
				} else if ip != nil {
					state = "无默认路由"
				} else {
					state = "无 IPv4（接口未创建/DHCP 失败）"
				}
				ipStr := "-"
				if ip != nil {
					ipStr = ip.String()
				}
				parts = append(parts, fmt.Sprintf("%s(%s, %s, w=%d, auth=%v, %s)", l.Name, iface, ipStr, l.Weight, authOK, state))
			}
			detail := fmt.Sprintf("策略=%s 可用线路 %d/%d：", cfg.Multiline.Strategy, ready, len(mlines)) + strings.Join(parts, "；")
			switch {
			case ready == len(mlines):
				add("multiline", "PASS", detail)
			case ready > 0:
				add("multiline", "WARN", detail)
			default:
				add("multiline", "FAIL", detail)
			}
			if cfg.Multiline.SetupMacvlan {
				for _, v := range cfg.Multiline.VirtualInterfaces {
					if multiline.InterfaceExists(v) {
						add("multiline_"+v, "PASS", "虚拟 WAN 接口 "+v+" 已存在")
					} else {
						add("multiline_"+v, "FAIL", "虚拟 WAN 接口 "+v+" 不存在（缺 kmod-macvlan？看日志 logread | grep multiline-setup；或在管理页保存配置后重启服务）")
					}
				}
			}
		}
	} else {
		add("multiline", "INFO", "未启用（config.multiline.enabled=false）")
	}

	// --- 6. 防检测开关 ---
	if cfg.DeviceForge.Enabled {
		add("deviceforge", "PASS", fmt.Sprintf("target=%s headers=%v dns=%v ntp=%v captive=%v",
			cfg.DeviceForge.TargetOS, cfg.DeviceForge.Headers, cfg.DeviceForge.DNS.Enabled,
			cfg.DeviceForge.NTP.Enabled, cfg.DeviceForge.Captive.Enabled))
	} else {
		add("deviceforge", "WARN", "未启用（防检测 UA/headers/DNS 伪造不生效）")
	}
	if cfg.OutboundGuard.Enabled {
		add("outbound_guard", "PASS", "已启用")
	} else {
		add("outbound_guard", "INFO", "未启用")
	}

	// --- 7. 系统级检查（仅 Linux/OpenWrt）---
	if runtime.GOOS == "linux" {
		// WAN 默认路由 / 出口 IPv4（无 WAN 时 DNS、代理、自动登录全部不可用）
		if out, derr := exec.Command("ip", "-4", "route", "show", "default").CombinedOutput(); derr == nil {
			first := ""
			for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if strings.TrimSpace(ln) != "" {
					first = strings.TrimSpace(ln)
					break
				}
			}
			if first == "" {
				add("default_route", "FAIL", "无 IPv4 默认路由（WAN 未获取地址/网关）→ 代理、DNS 与自动登录均无法联网")
			} else {
				dev := ""
				fields := strings.Fields(first)
				for i := 0; i+1 < len(fields); i++ {
					if fields[i] == "dev" {
						dev = fields[i+1]
					}
				}
				v4 := ""
				if dev != "" {
					if ifc, ierr := net.InterfaceByName(dev); ierr == nil {
						if addrs, aerr := ifc.Addrs(); aerr == nil {
							for _, a := range addrs {
								if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
									v4 = ipn.String()
									break
								}
							}
						}
					}
				}
				switch {
				case dev != "" && v4 == "":
					add("default_route", "FAIL", fmt.Sprintf("默认路由 %s 但出口 %s 无 IPv4 地址 → 无法联网（检查 WAN 配置/网线/上游）", first, dev))
				case v4 != "":
					add("default_route", "PASS", fmt.Sprintf("%s（%s %s）", first, dev, v4))
				default:
					add("default_route", "PASS", first)
				}
			}
		}
		// 防火墙规则：fw4/nftables（22.03+，oneshare_* 链）或 fw3/iptables（21.02，ONESHARE_* 链）二选一
		rsAll := ""
		if out, err := exec.Command("nft", "list", "ruleset").CombinedOutput(); err == nil {
			rsAll = string(out)
		}
		natChain, _ := iptablesChain("nat", "ONESHARE_NAT")
		// IPv6 转发是否被规则丢弃（nft oneshare_nov6 或 ip6tables ONESHARE_NOV6）
		v6Drop := strings.Contains(rsAll, "meta nfproto ipv6 drop") || strings.Contains(rsAll, "oneshare_nov6")
		if !v6Drop {
			if out6, err6 := exec.Command("ip6tables", "-S", "ONESHARE_NOV6").CombinedOutput(); err6 == nil && strings.Contains(string(out6), "DROP") {
				v6Drop = true
			}
		}
		switch {
		case strings.Contains(rsAll, "oneshare"):
			// ---- fw4 / nftables（N1 / iStoreOS 25.x）----
			rs := rsAll
			if strings.Contains(rs, "oneshare_redirect") {
				add("nft_redirect", "PASS", "oneshare_redirect 规则存在")
			} else {
				add("nft_redirect", "WARN", "未找到 oneshare_redirect（未加载 redirect.nft 或 fw4 include 失败）")
			}
			if strings.Contains(rs, "oneshare_ttl") || strings.Contains(rs, "ttl_norm") || strings.Contains(rs, "ip ttl set") {
				add("nft_ttl", "PASS", "TTL 归一化规则存在")
			} else {
				add("nft_ttl", "WARN", "未见 TTL 归一化规则（防共享检测缺 TTL）")
			}
			if strings.Contains(rs, "oneshare_quic") || strings.Contains(rs, "quic2tcp") || strings.Contains(rs, "udp dport 443") {
				add("nft_quic", "PASS", "QUIC 逼 TCP 规则存在")
			} else {
				add("nft_quic", "WARN", "未见 QUIC 逼 TCP 规则")
			}
			// fw4 include 失败排查：/etc/nftables.d/*.nft 里不能出现 table 定义
			if out2, err2 := exec.Command("sh", "-c", "grep -lE '^[[:space:]]*table[[:space:]]' /etc/nftables.d/*.nft 2>/dev/null").CombinedOutput(); err2 == nil && len(strings.TrimSpace(string(out2))) > 0 {
				add("nft_include", "WARN", "这些 include 文件含 table 定义会导致 fw4 失败: "+strings.ReplaceAll(strings.TrimSpace(string(out2)), "\n", " "))
			} else {
				add("nft_include", "PASS", "nftables.d include 语法检查通过")
			}

		case natChain != "":
			// ---- fw3 / iptables（OpenWrt 21.02，如 Redmi AX3000 ipq50xx/arm）----
			if _, ok := iptablesChainHas("nat", "ONESHARE_NAT", "REDIRECT", "18080"); ok && iptablesJumpExists("nat", "PREROUTING", "ONESHARE_NAT") {
				add("ipt_redirect", "PASS", "ONESHARE_NAT 规则存在（iptables REDIRECT → 18080，已挂 PREROUTING）")
			} else if iptablesJumpExists("nat", "PREROUTING", "ONESHARE_NAT") {
				add("ipt_redirect", "WARN", "ONESHARE_NAT 链缺少 TCP REDIRECT → 18080 规则")
			} else {
				add("ipt_redirect", "WARN", "ONESHARE_NAT 链存在但 PREROUTING 未挂跳转（fw3 include 未生效/规则被清，重载防火墙）")
			}
			if _, ok := iptablesChainHas("mangle", "ONESHARE_TTL", "TTL"); ok && iptablesJumpExists("mangle", "POSTROUTING", "ONESHARE_TTL") {
				add("ipt_ttl", "PASS", "TTL 归一化规则存在（iptables TTL target）")
			} else {
				add("ipt_ttl", "WARN", "未见 TTL 归一化规则（先 opkg install iptables-mod-ipopt，再重启服务/重载防火墙）")
			}
			if _, ok := iptablesChainHas("filter", "ONESHARE_QUIC", "--dport 443", "DROP"); ok && iptablesJumpExists("filter", "FORWARD", "ONESHARE_QUIC") {
				add("ipt_quic", "PASS", "QUIC 逼 TCP 规则存在（iptables drop udp 443）")
			} else {
				add("ipt_quic", "WARN", "未见 QUIC 逼 TCP 规则")
			}

		case rsAll != "":
			// nft 可用（fw4 基线规则存在）但没有任何 oneshare_* 链
			add("nft_redirect", "WARN", "未找到 oneshare_redirect（未加载 redirect.nft 或 fw4 include 失败）")
			add("nft_ttl", "WARN", "未见 TTL 归一化规则（防共享检测缺 TTL）")
			add("nft_quic", "WARN", "未见 QUIC 逼 TCP 规则")

		default:
			add("firewall_rules", "WARN", "未检测到 OneNetShare 防火墙规则（无 nft 链/无 iptables 链）：22.03+ 装 nft 版；21.02 装 iptables 版并重载防火墙")
		}
		// IPv6 转发（被 nft / ip6tables 丢弃也算通过）
		if b, err := os.ReadFile("/proc/sys/net/ipv6/conf/all/forwarding"); err == nil {
			v := strings.TrimSpace(string(b))
			switch {
			case v == "0":
				add("ipv6_forward", "PASS", "已关（防绕过旁路由直连）")
			case v6Drop:
				add("ipv6_forward", "PASS", "IPv6 转发=1 但已被 nft/ip6tables 丢弃")
			default:
				add("ipv6_forward", "WARN", "IPv6 转发=1 且未被丢弃（可能绕过代理直连）")
			}
		}
	} else {
		add("system", "INFO", runtime.GOOS+"/"+runtime.GOARCH+"（系统级 nft/TTL 检查仅 Linux/OpenWrt）")
	}

	return formatHealth(items)
}

func formatHealth(items []healthItem) string {
	pass, warn, fail := 0, 0, 0
	var b strings.Builder
	b.WriteString("================ OneNetShare 健康检查 ================\n")
	for _, it := range items {
		b.WriteString(fmt.Sprintf("[%-4s] %-16s %s\n", it.Status, it.Name, it.Detail))
		switch it.Status {
		case "PASS":
			pass++
		case "WARN":
			warn++
		case "FAIL":
			fail++
		}
	}
	b.WriteString("-----------------------------------------------------\n")
	b.WriteString(fmt.Sprintf("汇总: PASS=%d WARN=%d FAIL=%d\n", pass, warn, fail))
	if fail > 0 {
		b.WriteString("结论: 有 FAIL 项——请按上面 [FAIL] 修复\n")
	} else if warn > 0 {
		b.WriteString("结论: 基本可用，有 WARN 项建议修复\n")
	} else {
		b.WriteString("结论: 健康 ✅\n")
	}
	return b.String()
}

// exportDiag 导出诊断包（zip）：健康检查 + 脱敏配置 + 日志 + 系统信息。
func exportDiag(configPath, outPath string) (string, error) {
	if outPath == "" {
		outPath = "oneshare-diag-" + time.Now().Format("20060102-150405") + ".zip"
	}
	f, err := os.Create(outPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	defer zw.Close()

	add := func(name string, data []byte) {
		w, werr := zw.Create(name)
		if werr != nil {
			return
		}
		_, _ = w.Write(data)
	}

	// 健康检查报告
	add("healthcheck.txt", []byte(runHealthCheck(configPath)))

	// 脱敏配置
	if raw, rerr := os.ReadFile(configPath); rerr == nil {
		add("config.json", sanitizeConfig(raw))
	}

	// 自动登录运行状态（判断是否登录成功；多线时含逐线 Lines 摘要；优先内存快照）
	if g := authGroup.Load(); g != nil {
		if b, merr := json.MarshalIndent(g.Snapshot(), "", "  "); merr == nil {
			add("auth-status.json", append(b, '\n'))
		}
		add("auth-lines.json", []byte(formatAuthLinesJSON(g.Lines())))
	} else if raw, rerr := os.ReadFile(auth.DefaultStatePath()); rerr == nil {
		add("auth-status.json", raw)
	}
	// 多线逐线状态文件（oneshare-auth-state-<line>.json）
	if dir := filepath.Dir(auth.DefaultStatePath()); dir != "" {
		if entries, e := os.ReadDir(dir); e == nil {
			for _, ent := range entries {
				name := ent.Name()
				if strings.HasPrefix(name, "oneshare-auth-state-") && strings.HasSuffix(name, ".json") {
					if raw, rerr := os.ReadFile(filepath.Join(dir, name)); rerr == nil {
						add("lines/"+name, raw)
					}
				}
			}
		}
	}
	if d := multiDialer.Load(); d != nil {
		if b, merr := json.MarshalIndent(d.Stats(), "", "  "); merr == nil {
			add("multiline.json", append(b, '\n'))
		}
	}

	// 日志文件
	var logPath string
	if cfg, cerr := loadCfgForDiag(configPath); cerr == nil && cfg.Log.File != "" {
		logPath = cfg.Log.File
	}
	if logPath == "" {
		// 常见默认（N1）
		for _, p := range []string{"/tmp/oneshare.log", "proxy.log"} {
			if _, serr := os.Stat(p); serr == nil {
				logPath = p
				break
			}
		}
	}
	if logPath != "" {
		if data, rerr := os.ReadFile(logPath); rerr == nil {
			add("proxy.log", data)
		}
	}

	// 系统信息
	var sys strings.Builder
	sys.WriteString("runtime=" + runtime.GOOS + "/" + runtime.GOARCH + "\n")
	sys.WriteString("time=" + time.Now().Format(time.RFC3339) + "\n")
	if out, e := exec.Command("uname", "-a").CombinedOutput(); e == nil {
		sys.WriteString("uname=" + strings.TrimSpace(string(out)) + "\n")
	}
	cmds := [][]string{
		{"ip", "addr"},
		{"ip", "route"},
		{"ip", "-d", "link", "show"},
		{"ip", "route", "show", "table", "all"},
		{"ip", "rule"},
		{"cat", "/etc/openwrt_release"},
		{"cat", "/etc/config/network"},
		{"nft", "list", "ruleset"},
		{"iptables-save"},
		{"ip6tables-save"},
		{"cat", "/proc/sys/net/ipv6/conf/all/forwarding"},
	}
	for _, c := range cmds {
		if out, e := exec.Command(c[0], c[1:]...).CombinedOutput(); e == nil {
			sys.WriteString("\n== " + strings.Join(c, " ") + " ==\n" + string(out))
		}
	}
	add("system.txt", []byte(sys.String()))

	return outPath, nil
}

// iptablesChain 返回 `iptables -t <table> -S <chain>` 的输出；链不存在/iptables 未装时返回 false。
func iptablesChain(table, chain string) (string, bool) {
	out, err := exec.Command("iptables", "-t", table, "-S", chain).CombinedOutput()
	if err != nil {
		return "", false
	}
	return string(out), true
}

// iptablesChainHas 检查链存在且规则包含所有关键词（容忍 -S 的字段顺序差异）。
func iptablesChainHas(table, chain string, keywords ...string) (string, bool) {
	s, ok := iptablesChain(table, chain)
	if !ok {
		return "", false
	}
	for _, k := range keywords {
		if !strings.Contains(s, k) {
			return s, false
		}
	}
	return s, true
}

// iptablesJumpExists 检查父链里是否有 `-j <chain>` 跳转。
func iptablesJumpExists(table, parent, chain string) bool {
	out, err := exec.Command("iptables", "-t", table, "-S", parent).CombinedOutput()
	return err == nil && strings.Contains(string(out), "-j "+chain)
}

// loadCfgForDiag 用 config.NewLoader 加载配置（含默认值填充，与运行时一致）。
func loadCfgForDiag(path string) (*config.Config, error) {
	l, err := config.NewLoader(path, func(*config.Config) {})
	if err != nil {
		return nil, err
	}
	return l.Get(), nil
}

// flagPassed 返回命令行是否显式传了某个 flag（用于 -export-diag 空路径自动命名）。
func flagPassed(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

// sanitizeConfig 把配置里的密码/敏感值打码。
func sanitizeConfig(raw []byte) []byte {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		// 非合法 JSON：退回逐字段文本替换
		s := string(raw)
		for _, key := range []string{"password", "password_dpapi", "secret", "token"} {
			re := regexp.MustCompile(`("` + key + `"\s*:\s*)"(?:[^"\\]|\\.)*"`)
			s = re.ReplaceAllString(s, `${1}"***"`)
		}
		return []byte(s)
	}
	maskSecrets(v)
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return raw
	}
	return append(out, '\n')
}

// maskSecrets 递归把配置 JSON 中所有 password/secret/token 字符串字段替换为 ***
// （多线 auth.lines[].password 也会被逐条打码）。
func maskSecrets(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "password") || strings.Contains(lk, "secret") || lk == "token" {
				if _, isStr := val.(string); isStr {
					t[k] = "***"
					continue
				}
			}
			maskSecrets(val)
		}
	case []any:
		for _, it := range t {
			maskSecrets(it)
		}
	}
}

// currentAuthSnapshot 返回当前自动登录状态：优先进程内线路组快照，其次状态文件。
func currentAuthSnapshot() (*auth.Snapshot, error) {
	if g := authGroup.Load(); g != nil {
		s := g.Snapshot()
		return &s, nil
	}
	return auth.LoadSnapshot(auth.DefaultStatePath())
}

func authVerdictStatus(state string) string {
	switch state {
	case auth.StateLoggedIn, auth.StateOnlineUnmanaged:
		return "PASS"
	case auth.StateInProgress, auth.StateStarting:
		return "INFO"
	case auth.StateAuthFailed, auth.StateOffline:
		return "FAIL"
	default:
		return "WARN"
	}
}

// snapLineVerdict 对状态文件里缺少 Verdict 的逐线条目按快照字段重新判定。
func snapLineVerdict(ls auth.LineStatus) auth.Verdict {
	ps := auth.Snapshot{
		Enabled:         true,
		Configured:      true,
		UpdatedAt:       time.Now(),
		Phase:           ls.Phase,
		LoggedIn:        ls.LoggedIn,
		UserIP:          ls.UserIP,
		LastAuthSuccess: ls.LastAuthSuccess,
		LastAuthError:   ls.LastAuthError,
		LastHeartbeat:   ls.LastHeartbeat,
		HeartbeatFails:  ls.HeartbeatFails,
		AuthAttempts:    ls.AuthAttempts,
		AuthSuccesses:   ls.AuthSuccesses,
		AuthFailures:    ls.AuthFailures,
	}
	return ps.Verdict(time.Now(), authStaleAfter)
}

func formatAuthLinesJSON(lines []auth.LineState) string {
	b, err := json.MarshalIndent(lines, "", "  ")
	if err != nil {
		return "[]\n"
	}
	return string(append(b, '\n'))
}
