package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"hotspot-proxy/internal/auth"
	"hotspot-proxy/internal/capture"
	"hotspot-proxy/internal/config"
	"hotspot-proxy/internal/deviceforge"
	// 认证协议插件：blank import 触发其 init() 向 auth 注册表注册 provider。
	_ "hotspot-proxy/internal/esurfing"
	"hotspot-proxy/internal/headers"
	"hotspot-proxy/internal/monitor"
	"hotspot-proxy/internal/multiline"
	"hotspot-proxy/internal/outboundguard"
	"hotspot-proxy/internal/proxy"
	"hotspot-proxy/internal/routes"
	"hotspot-proxy/internal/tun"
	"hotspot-proxy/internal/version"
)

// authStaleAfter 自动登录状态文件超过这段时间未更新即视为过期（进程可能已停）。
const authStaleAfter = 5 * time.Minute

var processStartedAt = time.Now()
var configReloads atomic.Uint64
var lastConfigReload atomic.Int64

// authGroup 自动登录线路组（单线时为传统单 Monitor 行为；多线/多账号时每线独立
// 认证+监控，聚合状态写入 auth.DefaultStatePath()）。管理页 /api/auth、/status、
// 诊断导出共用；健康检查 CLI 是独立进程，读状态文件。
var authGroup atomic.Pointer[auth.Group]

// multiDialer 多线聚合出站拨号器（按权重把新 TCP 连接绑定到各 WAN 线路）。
var multiDialer atomic.Pointer[multiline.Dialer]

// logSink 把 auth 框架事件路由到主日志（[auth:<level>] 前缀）。
type logSink struct{ logger *log.Logger }

func (s logSink) Emit(e auth.Event) {
	s.logger.Printf("[auth:%s] %s", e.Level, e.Message)
}

// hotspotGatewayIP 返回热点子网网关 IP（子网网络地址 + 1，Windows 热点默认 .1）。
func hotspotGatewayIP(subnet string) string {
	_, ipNet, err := net.ParseCIDR(subnet)
	if err != nil {
		return ""
	}
	ip := ipNet.IP.To4()
	if ip == nil || len(ipNet.Mask) != 4 {
		return ""
	}
	gw := make(net.IP, 4)
	copy(gw, ip)
	gw[3]++
	return gw.String()
}

// startCaptivePortal 监听 :80 返回 HTTP 204 No Content，让 Android 的 captive
// portal / 连通性检测通过。热点网关 IP 在 Wi-Fi Direct 虚拟适配器上 Windows
// 可能不认为是可绑定本地地址（bind 报 WSAEADDRNOTAVAIL），故回退 0.0.0.0:80。
// 主要路径是用户态栈对网关:80 本地回 204（见 tun.isCaptiveTarget）；此处是
// 兜底监听（若过滤器未捕获到网关:80 且 OS 把包投递给通配监听）。
func startCaptivePortal(gatewayIP string, logger *log.Logger) {
	addr := net.JoinHostPort("0.0.0.0", "80")
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Android captive portal 探测要求严格 204 No Content。显式设
		// Content-Length: 0 + Connection: close，避免 Go 默认响应被手机判无效。
		w.Header().Set("Content-Length", "0")
		w.Header().Set("Connection", "close")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.WriteHeader(http.StatusNoContent)
		logger.Printf("captive portal: %s %s Host=%s 回 204 (client=%s)", r.Method, r.URL.Path, r.Host, r.RemoteAddr)
	})
	srv := &http.Server{Addr: addr, Handler: mux}
	go func() {
		if err := srv.ListenAndServe(); err != nil {
			logger.Printf("captive portal 监听 %s 失败: %v", addr, err)
		}
	}()
	logger.Printf("captive portal 已监听 %s（任意请求返回 204，网关 %s 由用户态栈处理）", addr, gatewayIP)
}

// stopWindowsICS 停止 Windows ICS（SharedAccess）服务，避免其在 WinDivert 可见层
// 之下 NAT 手机单播。pktmon 铁证：手机 SYN 被 ICS NAT 后 SYN-ACK 不 un-NAT 回
// 手机，导致 WinDivert 抓不到手机公网包、手机判无网。停止后手机单播达 WinDivert，
// 由 proxy 转发；手机 IP 由 proxy 自备 DHCP server 提供。
//
// 实测（21:07）：停服务后热点适配器会短暂重建，网关 IP 可能丢几秒——这是正常
// 过渡，不是 AP 掉线。故观察 20 秒，期间网关 IP 恢复则视为 AP 重建成功。
// 若持续 20 秒丢失（AP 真掉），只记录警告（不自动回退——回退会重启 SharedAccess
// 让 ICS NAT 回来，掩盖问题；用户可手动重开热点，或设 stop_ics=false）。
func stopWindowsICS(gatewayIP string, logger *log.Logger) {
	out, err := exec.Command("sc.exe", "stop", "SharedAccess").CombinedOutput()
	if err != nil {
		logger.Printf("[ics] 停止 SharedAccess 失败: %v (%s)", err, strings.TrimSpace(string(out)))
		return
	}
	logger.Printf("[ics] SharedAccess 已停止（手机单播将不再被 ICS NAT，由 proxy 转发）")
	if gatewayIP == "" {
		return
	}
	// 观察最多 20 秒：停服务后适配器重建，网关 IP 短暂丢失后应恢复。
	restored := false
	for i := 0; i < 20; i++ {
		time.Sleep(1 * time.Second)
		if hasLocalIPv4(gatewayIP) {
			restored = true
			break
		}
	}
	if restored {
		logger.Printf("[ics] 热点网关 %s 已恢复（AP 重建完成，手机单播达 WinDivert）", gatewayIP)
	} else {
		logger.Printf("[ics] 警告：热点网关 %s 持续 20 秒丢失（热点 AP 可能掉线），请手动重开热点或设 stop_ics=false", gatewayIP)
	}
}

// hasLocalIPv4 判断指定 IPv4 是否绑定在任一本地接口上。
func hasLocalIPv4(ip string) bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if a.String() == ip || strings.HasPrefix(a.String(), ip+"/") {
			return true
		}
	}
	return false
}

func main() {
	showVersion := flag.Bool("version", false, "显示版本")
	configPath := flag.String("config", "", "配置文件路径")
	managedRoutesPath := flag.String("managed-routes", "", "管理路由配置文件路径")
	dumpConfig := flag.Bool("dump-config", false, "输出默认配置模板到 stdout")
	health := flag.Bool("health", false, "运行健康检查并输出报告")
	exportDiagPath := flag.String("export-diag", "", "导出诊断包(zip)到指定路径（传空自动命名）")
	multilineSetup := flag.String("multiline-setup", "", "按配置创建/删除多线聚合虚拟 WAN：start|stop（执行后退出，init 脚本调用）")
	flag.Parse()

	if *showVersion {
		fmt.Println(version.String())
		return
	}
	if *dumpConfig {
		fmt.Print(config.DefaultJSON())
		return
	}
	if *health {
		fmt.Print(runHealthCheck(config.ResolveConfigPath(*configPath)))
		return
	}
	if *exportDiagPath != "" || flagPassed("export-diag") {
		p, derr := exportDiag(config.ResolveConfigPath(*configPath), *exportDiagPath)
		if derr != nil {
			fmt.Fprintln(os.Stderr, "导出诊断包失败:", derr)
			os.Exit(1)
		}
		fmt.Println("已导出诊断包:", p)
		return
	}

	path := config.ResolveConfigPath(*configPath)
	if *multilineSetup != "" {
		setupLogger := log.New(os.Stdout, "", log.LstdFlags)
		l, lerr := config.NewLoader(path, nil)
		if lerr != nil {
			fmt.Fprintln(os.Stderr, "加载配置失败:", lerr)
			os.Exit(1)
		}
		if serr := multiline.SetupMultiline(l.Get(), setupLogger, *multilineSetup); serr != nil {
			fmt.Fprintln(os.Stderr, "多线虚拟 WAN 配置失败:", serr)
			os.Exit(1)
		}
		return
	}
	var logger *log.Logger
	cfg0, err := config.LoadRaw(path)
	if err == nil {
		if p := os.Getenv("HOTSPOT_PROXY_LOG_FILE"); p != "" {
			cfg0.Log.File = p
		}
	}
	if err == nil && cfg0.Log.File != "" {
		f, ferr := os.OpenFile(cfg0.Log.File, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
		if ferr == nil {
			defer f.Close()
			logger = log.New(f, "", log.LstdFlags)
		}
	}
	if logger == nil {
		logger = log.New(os.Stderr, "", log.LstdFlags)
	}

	routesPath := *managedRoutesPath
	if routesPath == "" {
		routesPath = routes.DefaultPath(path)
	}
	routeManager := routes.New(routesPath, logger)

	// 内置管理页（:18090）——不依赖 LuCI 版本（OpenWrt 25.12 ucode/JS 也能用）
	startWebUI(path, logger)

	var forge *deviceforge.Manager
	var outbound *outboundguard.Guard
	var headerEngine *headers.Engine
	loader, err := config.NewLoader(path, func(c *config.Config) {
		configReloads.Add(1)
		lastConfigReload.Store(time.Now().UnixNano())
		logger.Printf("配置已加载: mode=%s enabled=%v rules=%d", c.Mode, c.Enabled, len(c.Rules))
		if forge != nil {
			forge.Reload(c)
		}
		if outbound != nil {
			outbound.Reload(c.OutboundGuard)
			logger.Printf("出站封堵: %s", outbound.Stats().Format())
		}
		if d := multiDialer.Load(); d != nil {
			d.SetConfig(c, multiline.ResolveLines(c))
		}
		identity := config.CheckIdentity(c)
		for i := range identity.Issues {
			logger.Printf("[probe][画像一致性] %s", identity.IssueLine(i))
		}
	})
	if err != nil {
		logger.Fatalf("配置错误: %v", err)
	}
	forge = deviceforge.NewManager(loader, logger)
	outbound = outboundguard.New(loader.Get().OutboundGuard, logger)
	tracker := monitor.New(logger, func() bool { return loader.Get().Monitor.IsEnabled() })
	headerEngine = headers.NewEngine(loader, tracker)

	cfg := loader.Get()

	// 校园网自动认证（框架 + 插件），支持多线/多账号：每条生效线路一个独立
	// provider worker + Monitor（独立会话/状态文件），同账号多线即“一账号双终端”。
	// provider 由 cfg.Auth.Provider 选择（默认 "esurfing"）；与共享检测层
	// （DeviceForge/Portal 封堵）相互独立。
	//
	// Monitor 作为 Sink 跟踪登录状态（是否登录成功/失败原因/最近心跳/累计次数），
	// 单线状态落盘到 /tmp/oneshare-auth-state.json；多线时聚合快照（含 Lines 摘要）
	// 写到同一路径，逐线明细写 /tmp/oneshare-auth-state-<name>.json，供健康检查 CLI
	// 与诊断包读取。
	// 多线聚合：按配置创建/修正 macvlan 虚拟 WAN（需要 kmod-macvlan；
	// 已存在且有 IPv4 的虚拟接口会跳过，不会因服务重启反复重载网络）。
	//
	// 开机时 oneshare 服务可能早于网络就绪启动（默认路由/DHCP 还没好），
	// 若此时解析线路，会把逻辑名 "wan" 当成接口名、worker 也会因无 IP 退出。
	// 因此先等默认路由出现，再建虚拟 WAN，再等虚拟接口拿到 IPv4。
	if cfg.Multiline.Enabled {
		if !multiline.WaitForDefaultRoute(60 * time.Second) {
			logger.Printf("[multiline] 等待默认路由超时（60s），继续启动；网络就绪后线路会自动重新解析")
		}
		if cfg.Multiline.SetupMacvlan {
			if serr := multiline.SetupMultiline(cfg, logger, "start"); serr != nil {
				logger.Printf("[multiline-setup] %v", serr)
			}
			if !multiline.WaitForInterfaceIPv4(cfg.Multiline.VirtualInterfaces, 45*time.Second) {
				logger.Printf("[multiline] 等待虚拟 WAN %v 获取 IPv4 超时（45s），稍后由运行期重解析与 worker 重试接管", cfg.Multiline.VirtualInterfaces)
			}
		}
	}
	startAuthGroup(cfg, path, logger)

	// 多线聚合出站拨号器：把透明代理的新 TCP 连接按权重绑定到各 WAN 线路。
	{
		lines := multiline.ResolveLines(cfg)
		authEnabled := cfg.Auth.Enabled
		authOK := func(iface string) bool {
			if !authEnabled {
				return true
			}
			g := authGroup.Load()
			if g == nil {
				return false
			}
			return g.LineUsable(iface)
		}
		multiDialer.Store(multiline.NewDialer(cfg, lines, authOK, logger))
	}

	if cfg.TUN.Enabled {
		tunDev, err := tun.New(cfg.TUN.Name, cfg.TUN.IP, logger)
		if err != nil {
			logger.Printf("TUN 初始化失败，降级为代理模式（手机需配代理）: %v", err)
			runForward(cfg, loader, logger, tracker, forge, outbound, headerEngine, routeManager)
			return
		}
		tunDev.SetTTL(cfg.TUN.TTL)
		tunDev.SetHTTPEngine(headerEngine)
		tunDev.SetMonitor(tracker)
		tunDev.SetOutboundGuard(outbound)
		// captive 域名（含小米 connect.rom.miui.com）Host 命中 → TUN 本地回 204，
		// 让 Android 连通性检测通过（否则判「无法访问互联网」拦 App）。
		tunDev.SetCaptiveMatch(func(host string) bool {
			h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
			// 小米/HyperOS captive 探测：无论配置文件是否显式列出都匹配（用户
			// 配置可能沿用旧模板缺 connect.rom.miui.com）。
			if h == "connect.rom.miui.com" || h == "rom.miui.com" || strings.HasSuffix(h, ".rom.miui.com") {
				return true
			}
			return config.CaptiveDomainMatch(loader.Get().DeviceForge.Captive, h)
		})
		if cfg.Network.MtuClamp {
			tunDev.SetMSS(cfg.Network.MssClamp)
		}
		route := true
		if cfg.TUN.Route != nil {
			route = *cfg.TUN.Route
		}
		cleanup, err := tun.SetupTUN(tun.Options{
			Name: cfg.TUN.Name, IP: cfg.TUN.IP, GatewayIP: cfg.TUN.GatewayIP,
			UpstreamInterface: cfg.TUN.UpstreamInterface, PrefixLen: cfg.TUN.PrefixLen, Route: route,
			DNSServers: cfg.DeviceForge.DNS.UpstreamServers,
		}, logger)
		if err != nil {
			tunDev.Close()
			logger.Printf("TUN 路由配置失败，降级为代理模式（手机需配代理）: %v", err)
			runForward(cfg, loader, logger, tracker, forge, outbound, headerEngine, routeManager)
			return
		}
		if err := routeManager.Start(); err != nil {
			cleanup()
			tunDev.Close()
			logger.Printf("管理路由配置失败，降级为代理模式（手机需配代理）: %v", err)
			runForward(cfg, loader, logger, tracker, forge, outbound, headerEngine, routeManager)
			return
		}
		tunDev.StartCleanup()
		if cfg.DeviceForge.Enabled {
			tunDev.SetUDPHandler(func(srcIP net.IP, srcPort uint16, dstIP net.IP, dstPort uint16, payload []byte) {
				forge.HandleUDP(srcIP, srcPort, dstIP, dstPort, payload, tunDev)
			})
			forge.Reload(cfg)
		}

		// WinDivert 在热点口捕获手机流量，喂给用户态栈（绕开 TUN 默认路由自环）。
		captureStop, capErr := capture.Start(tunDev, cfg.TUN.HotspotSubnet, logger)
		if capErr != nil {
			logger.Printf("capture: WinDivert 捕获启动失败（手机 TUN 捕获不可用，需用纯代理）: %v", capErr)
		} else {
			defer captureStop()
			logger.Printf("capture: 手机流量捕获已启动（热点口 %s，喂给用户态栈）", cfg.TUN.HotspotSubnet)
		}

		// EasyHotspot 铁证（OnePlus 13 实测）：**禁用热点口 IPv4 转发**（不是启用！），
		// 让 ICS 完全不参与手机流量（proxy 全权处理），防止 ICS 反向 NAT 丢回包。
		// ICS 保留提供 DHCP。只禁用热点口（接口含子网网关 IP），不禁用其他接口。
		// 注意：不能停 SharedAccess（会拆热点 AP，21:20 已证）；v4 实测**启用**
		// 转发后 TUN/注入回包仍被 ICS 丢（方向反了）。
		gw := hotspotGatewayIP(cfg.TUN.HotspotSubnet)
		ps := fmt.Sprintf("$ip='%s';$if=Get-NetIPAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue|Where-Object {$_.IPAddress -eq $ip}|Select-Object -First 1;if($if){Set-NetIPInterface -InterfaceIndex $if.InterfaceIndex -AddressFamily IPv4 -PolicyStore ActiveStore -Forwarding Disabled;'disabled ifIdx='+$if.InterfaceIndex}else{'hotspot gateway if not found'}", gw)
		if out, err := exec.Command("powershell", "-NoProfile", "-Command", ps).CombinedOutput(); err != nil {
			logger.Printf("禁用热点口转发失败: %v (%s)", err, strings.TrimSpace(string(out)))
		} else {
			logger.Printf("已禁用热点口 IPv4 转发（EasyHotspot 方式，ICS 不再丢回包）: %s", strings.TrimSpace(string(out)))
		}
		// 退出时恢复热点口转发（ActiveStore 易失，进程结束后若不恢复手机断网）。
		// defer 只在下面的阻塞循环退出（stopCh/信号）时触发，TUN 初始化失败提前
		// return 时尚未注册，不会误恢复。
		defer func() {
			ps := fmt.Sprintf("$ip='%s';$if=Get-NetIPAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue|Where-Object {$_.IPAddress -eq $ip}|Select-Object -First 1;if($if){Set-NetIPInterface -InterfaceIndex $if.InterfaceIndex -AddressFamily IPv4 -PolicyStore ActiveStore -Forwarding Enabled;'restored ifIdx='+$if.InterfaceIndex}else{'hotspot gateway not found, skip restore'}", gw)
			if out, err := exec.Command("powershell", "-NoProfile", "-Command", ps).CombinedOutput(); err != nil {
				logger.Printf("恢复热点口转发失败: %v (%s)", err, strings.TrimSpace(string(out)))
			} else {
				logger.Printf("已恢复热点口 IPv4 转发: %s", strings.TrimSpace(string(out)))
			}
		}()

		// Windows 栈 DNS 监听 0.0.0.0:53：手机查网关:53 走本机应答（经 Windows 栈，
		// 一定达手机），绕开 WinDivert 注入不达（src=192.168.137.1 被源校验丢弃）。
		if err := forge.StartWindowsDNSServer(); err != nil {
			logger.Printf("Windows 栈 DNS 监听失败: %v（手机 DNS 将无应答）", err)
		}

		// 不停 Windows ICS（SharedAccess）：方案 A 判死（停服务会永久拆热点 AP）。
		// ICS 保留，照常提供 DHCP（手机拿 192.168.137.x）与 DNS 转发；手机公网
		// 单播被 NETWORK-INBOUND 层 drop（不 reinject），ICS NAT 收不到 → 不会
		// NAT 出 WAN。手机原始包由 proxy 用户态栈转发，无需自备 DHCP（避免与
		// ICS DHCP 冲突）。gw 已在上面禁用转发处定义（热点网关 IP）。
		if cfg.TUN.ShouldStopICS() {
			logger.Printf("[ics] stop_ics=true 但不停服务：停 SharedAccess 会拆热点 AP（方案 A 判死）；ICS 保留提供 DHCP")
		} else {
			logger.Printf("[ics] ICS 保留（提供 DHCP + DNS 转发）；手机公网包由 NETWORK-INBOUND 层 drop 后 proxy 转发")
		}

		// 热点网关 :80 返回 204，让 Android 连通性检测通过（否则手机连网关:80 收 RST → 判无网）。
		if gw != "" {
			startCaptivePortal(gw, logger)
		}

		proxyServer := proxy.NewServer(loader, logger, tracker)
		proxyServer.SetHeaderEngine(headerEngine)
		if d := multiDialer.Load(); d != nil {
			proxyServer.SetDialer(d)
		}
		go func() {
			if err := proxyServer.Run(cfg.ListenHTTP); err != nil {
				logger.Printf("HTTP 代理启动失败: %v", err)
			}
		}()

		stopCh := make(chan struct{})
		var stopOnce sync.Once
		stop := func() { stopOnce.Do(func() { close(stopCh) }) }
		go startStatusServer(loader, logger, stop, tracker, forge, routeManager, outbound, headerEngine)
		go func() {
			if err := tunDev.Run(); err != nil {
				logger.Printf("TUN 运行错误: %v", err)
				stop()
			}
		}()
		logger.Printf("全局 TUN 模式运行: %s (%s)", tunDev.Name(), cfg.TUN.IP)

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		for {
			select {
			case <-stopCh:
				proxyServer.Close()
				if err := routeManager.Cleanup(); err != nil {
					logger.Printf("管理路由清理失败: %v", err)
				}
				cleanup()
				tunDev.Close()
				logger.Printf("全局 TUN 模式已退出，路由已恢复")
				return
			case sig := <-sigCh:
				if sig == syscall.SIGHUP {
					if err := loader.Reload(); err != nil {
						logger.Printf("reload 失败: %v", err)
					}
					if err := reloadManagedRoutes(routeManager); err != nil {
						logger.Printf("managed routes reload 失败: %v", err)
					}
					continue
				}
				logger.Printf("收到 %v，退出", sig)
				stop()
			}
		}
	}

	runForward(cfg, loader, logger, tracker, forge, outbound, headerEngine, routeManager)
}

// runForward 启动正向 HTTP/HTTPS 代理（非 TUN 模式，或 TUN 初始化失败时降级调用）。
func runForward(cfg *config.Config, loader *config.Loader, logger *log.Logger, tracker *monitor.Tracker, forge *deviceforge.Manager, outbound *outboundguard.Guard, headerEngine *headers.Engine, routeManager *routes.Manager) {
	if cfg.DeviceForge.Enabled && cfg.DeviceForge.UDP.Enabled {
		if err := forge.StartUDP(cfg.Mode); err != nil {
			logger.Printf("DeviceForge UDP 启动失败: %v", err)
		}
	}

	srv := proxy.NewServer(loader, logger, tracker)
	srv.SetHeaderEngine(headerEngine)
	if d := multiDialer.Load(); d != nil {
		srv.SetDialer(d)
	}

	if cfg.Mode == "forward" && cfg.ListenHTTPS == "" {
		cfg.ListenHTTPS = "127.0.0.1:18443"
	}

	if cfg.Mode != "forward" {
		if err := srv.ListenHTTPS(cfg.ListenHTTPS); err != nil {
			logger.Fatal(err)
		}
	}
	if err := routeManager.Start(); err != nil {
		logger.Fatalf("管理路由配置失败: %v", err)
	}
	go func() {
		if err := srv.Run(cfg.ListenHTTP); err != nil {
			logger.Fatal(err)
		}
	}()

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(stopCh) }) }
	go startReloadWatcher(loader, logger, routeManager, stopCh)
	go startStatusServer(loader, logger, stop, tracker, forge, routeManager, outbound, headerEngine)

	logger.Printf("%s 启动完成 (http=%s https=%s mode=%s)",
		version.String(), cfg.ListenHTTP, cfg.ListenHTTPS, cfg.Mode)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	for {
		select {
		case <-stopCh:
			srv.Close()
			if err := routeManager.Cleanup(); err != nil {
				logger.Printf("管理路由清理失败: %v", err)
			}
			return
		case sig := <-sigCh:
			if sig == syscall.SIGHUP {
				if err := loader.Reload(); err != nil {
					logger.Printf("reload 失败: %v", err)
				}
				if err := reloadManagedRoutes(routeManager); err != nil {
					logger.Printf("managed routes reload 失败: %v", err)
				}
				continue
			}
			logger.Printf("收到 %v，退出", sig)
			stop()
		}
	}
}

// startAuthGroup 构建认证线路组并为每条生效线路启动独立 provider worker。
//   - 单线（未启用多线且无 auth.lines）：行为与旧版完全一致（状态写默认文件）。
//   - 多线/多账号：每线独立会话目录（<sessions>/<line>/）+ 独立状态文件，聚合状态写默认文件。
func startAuthGroup(cfg *config.Config, configPath string, logger *log.Logger) {
	group := auth.NewGroup(auth.DefaultStatePath(), logSink{logger})
	group.Configure(cfg.Auth.Enabled, cfg.Auth.Provider)
	authGroup.Store(group)

	lines := multiline.ResolveAuthLines(cfg)
	authEnabled := cfg.Auth.Enabled
	for _, line := range lines {
		primary := len(lines) == 1
		opts := map[string]any{}
		if raw, err := json.Marshal(cfg.Auth); err == nil {
			_ = json.Unmarshal(raw, &opts)
		}
		delete(opts, "lines")
		if line.Username != "" {
			opts["username"] = line.Username
		}
		if line.Password != "" {
			opts["password"] = line.Password
		}
		if line.UserAgent != "" {
			opts["user_agent"] = line.UserAgent
		}
		if line.DnsAddress != "" {
			opts["dns_address"] = line.DnsAddress
		}
		if line.DetectionURL != "" {
			opts["detection_url"] = line.DetectionURL
		}
		if line.BindInterface != "" && line.BindInterface != "sys_default" {
			opts["bind_interface"] = line.BindInterface
		} else {
			delete(opts, "bind_interface")
		}
		weight := line.Weight
		if weight <= 0 {
			weight = 1
		}
		mon := group.AddLine(auth.LineConfig{
			Name:      line.Name,
			Interface: line.BindInterface,
			Weight:    weight,
			Provider:  cfg.Auth.Provider,
			Options:   opts,
			Primary:   primary,
		})
		if !authEnabled || strings.TrimSpace(line.Username) == "" || strings.TrimSpace(line.Password) == "" {
			continue
		}
		sessionsDir := cfg.Auth.SessionsDir
		if sessionsDir == "" {
			sessionsDir = filepath.Join(filepath.Dir(configPath), "esurfing_sessions")
		}
		if !primary {
			sessionsDir = filepath.Join(sessionsDir, line.Name)
		}
		worker := auth.NewWorker(auth.Config{Provider: cfg.Auth.Provider, SessionsDir: sessionsDir, Options: opts}, mon)
		go func(name string, m *auth.Monitor, w *auth.Worker) {
			// 线路接口尚未就绪（如开机时 wan2 还没拿到 IPv4、接口暂不存在）时
			// worker 会启动失败退出；不要永久放弃，定时重试直到接口就绪/进程退出。
			const retryDelay = 3 * time.Second
			fails := 0
			for {
				werr := w.Run(context.Background())
				if werr == nil {
					return
				}
				m.Stopped(werr)
				group.Persist()
				fails++
				if fails == 1 || fails%20 == 0 {
					logger.Printf("[auth] 线路 %s worker 退出: %v（%s 后重试）", name, werr, retryDelay)
				}
				time.Sleep(retryDelay)
			}
		}(line.Name, mon, worker)
	}
	if len(lines) > 1 {
		logger.Printf("[auth] 多线认证已启动: %d 条线路（%s），每线独立会话/心跳；仅已登录线路参与流量分配", len(lines), group.Summary())
	}
}

func rfcOrNever(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Format(time.RFC3339)
}

func reloadManagedRoutes(routeManager *routes.Manager) error {
	_, err := routeManager.ReloadIfChanged()
	return err
}

func startReloadWatcher(loader *config.Loader, logger *log.Logger, routeManager *routes.Manager, stopCh <-chan struct{}) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			changed, err := loader.ReloadIfChanged()
			if err != nil {
				continue
			}
			if changed {
				logger.Println("检测到配置文件变更，已热重载")
			}
			if _, err := routeManager.ReloadIfChanged(); err != nil {
				logger.Printf("managed routes 热重载失败: %v", err)
			}
			// 运行期重新解析多线线路：接口/DHCP/默认路由可能在服务启动后才就绪，
			// 或网口状态变化后需要重新绑定；SetConfig 会保留同接口线路的统计。
			if d := multiDialer.Load(); d != nil {
				c := loader.Get()
				if c.Multiline.Enabled {
					d.SetConfig(c, multiline.ResolveLines(c))
				}
			}
		}
	}
}

func startStatusServer(loader *config.Loader, logger *log.Logger, stop func(), tracker *monitor.Tracker, forge *deviceforge.Manager, routeManager *routes.Manager, outbound *outboundguard.Guard, headerEngine *headers.Engine) {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		cfg := loader.Get()
		exe, _ := os.Executable()
		fmt.Fprintf(w, "version=%s revision=%s pid=%d exe=%s\n", version.String(), version.Revision, os.Getpid(), exe)
		lastReloadAge := int64(-1)
		if last := lastConfigReload.Load(); last > 0 {
			lastReloadAge = int64(time.Since(time.Unix(0, last)).Seconds())
		}
		fmt.Fprintf(w, "runtime=uptime_seconds=%d start_time=%s config_reloads=%d last_reload_age_seconds=%d\n",
			int64(time.Since(processStartedAt).Seconds()), processStartedAt.Format(time.RFC3339), configReloads.Load(), lastReloadAge)
		fmt.Fprintf(w, "generation=%s\n", cfg.GUIGeneration)
		identity := config.CheckIdentity(cfg)
		fmt.Fprintf(w, "identity=%s ua_browser=%s ua_platform=%s ua_target=%s tun_ttl=%d identity_issues=%d\n",
			identity.Status, identity.Browser, identity.Platform, identity.TargetOS, identity.TTL, len(identity.Issues))
		for i := range identity.Issues {
			fmt.Fprintf(w, "identity_issue=%s\n", identity.IssueLine(i))
		}
		fmt.Fprintf(w, "mode=%s enabled=%v profile=%s ua_preset=%s user_agent_override=%s rules=%d tun=%v\n",
			cfg.Mode, cfg.Enabled, cfg.DefaultProfile, cfg.UAPreset, cfg.UserAgentOverride, len(cfg.Rules), cfg.TUN.Enabled)
		fmt.Fprintf(w, "auth_enabled=%v provider=%q providers=%v username_set=%v bind=%q ua=%q check_ms=%d retry_ms=%d sessions=%q detect_url=%q\n",
			cfg.Auth.Enabled, cfg.Auth.Provider, auth.Names(), cfg.Auth.Username != "", cfg.Auth.BindInterface, cfg.Auth.UserAgent,
			cfg.Auth.CheckInterval, cfg.Auth.RetryInterval, cfg.Auth.SessionsDir, cfg.Auth.DetectionURL)
		if g := authGroup.Load(); g != nil {
			snap := g.Snapshot()
			v := snap.Verdict(time.Now(), authStaleAfter)
			fmt.Fprintf(w, "auth_state=%s login_ok=%v phase=%s user_ip=%q last_ok=%s last_attempt=%s last_err=%q attempts=%d successes=%d failures=%d heartbeat_fails=%d\n",
				v.State, snap.LoggedIn, snap.Phase, snap.UserIP, rfcOrNever(snap.LastAuthSuccess), rfcOrNever(snap.LastAuthAttempt),
				snap.LastAuthError, snap.AuthAttempts, snap.AuthSuccesses, snap.AuthFailures, snap.HeartbeatFails)
			for _, ls := range g.Lines() {
				lsnap, lv := ls.Snapshot, ls.Verdict
				fmt.Fprintf(w, "auth_line=%s iface=%q weight=%d state=%s phase=%s logged_in=%v user_ip=%q last_ok=%s last_attempt=%s last_err=%q attempts=%d successes=%d failures=%d heartbeat_fails=%d\n",
					ls.Name, ls.Interface, ls.Weight, lv.State, lsnap.Phase, lsnap.LoggedIn, lsnap.UserIP,
					rfcOrNever(lsnap.LastAuthSuccess), rfcOrNever(lsnap.LastAuthAttempt), lsnap.LastAuthError,
					lsnap.AuthAttempts, lsnap.AuthSuccesses, lsnap.AuthFailures, lsnap.HeartbeatFails)
			}
		}
		if d := multiDialer.Load(); d != nil {
			ms := d.Stats()
			fmt.Fprintf(w, "multiline=%v strategy=%s require_auth=%v\n", ms.Enabled, ms.Strategy, ms.RequireAuth)
			for _, l := range ms.Lines {
				logged := "-"
				if l.LoggedIn != nil {
					logged = strconv.FormatBool(*l.LoggedIn)
				}
				fmt.Fprintf(w, "multiline_line=%s iface=%s weight=%d ipv4=%s online=%v logged_in=%s conns=%d fails=%d active=%d bytes_up=%d bytes_down=%d last_error=%q\n",
					l.Name, l.Interface, l.Weight, l.IPv4, l.Online, logged, l.Conns, l.DialFails, l.Active, l.BytesUp, l.BytesDown, l.LastError)
			}
		}
		fmt.Fprintf(w, "deviceforge=%v target=%s udp=%v dns=%v ntp=%v mdns=%v dhcp=%v captive=%v/%s headers=%v\n",
			cfg.DeviceForge.Enabled, cfg.DeviceForge.TargetOS, cfg.DeviceForge.UDP.Enabled,
			cfg.DeviceForge.DNS.Enabled, cfg.DeviceForge.NTP.Enabled,
			cfg.DeviceForge.MDNS.Enabled, cfg.DeviceForge.DHCP.Enabled,
			cfg.DeviceForge.Captive.Enabled, cfg.DeviceForge.Captive.Mode, cfg.DeviceForge.Headers)
		if headerEngine != nil {
			fmt.Fprintf(w, "header_plane=%s\n", headerEngine.Stats().Format())
		}
		stats := tracker.Stats()
		fmt.Fprintf(w, "monitor=%v/%v/%v/%v ua_phone=%d ua_desktop=%d tls=%d alerts=%d\n",
			cfg.Monitor.IsEnabled(), cfg.Monitor.IsTTL(), cfg.Monitor.IsUA(), cfg.Monitor.IsTLS(),
			stats.Phone, stats.Desktop, stats.TLS, stats.Alerts)
		if outbound != nil {
			fmt.Fprintf(w, "outbound_guard=%s\n", outbound.Stats().Format())
		}
		dnsStats := forge.DNSStats()
		fmt.Fprintf(w, "dns_embedded=%v dns_cache=%d dns_queries=%d dns_hits=%d dns_misses=%d dns_upstream_ok=%d dns_upstream_err=%d\n",
			cfg.DeviceForge.DNS.IsEmbedded(), cfg.DeviceForge.DNS.CacheSize,
			dnsStats.Queries, dnsStats.Hits, dnsStats.Misses, dnsStats.UpstreamOK, dnsStats.UpstreamErr)
		fmt.Fprintln(w, routeManager.Status())
	})
	mux.HandleFunc("/reload", func(w http.ResponseWriter, r *http.Request) {
		if err := loader.Reload(); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if _, err := routeManager.ReloadIfChanged(); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("/shutdown", func(w http.ResponseWriter, r *http.Request) {
		stop()
		io.WriteString(w, "ok\n")
	})
	srv := &http.Server{Addr: "127.0.0.1:18089", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Printf("状态服务: %v", err)
	}
}
