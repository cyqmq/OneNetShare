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
	"hotspot-proxy/internal/outboundguard"
	"hotspot-proxy/internal/proxy"
	"hotspot-proxy/internal/routes"
	"hotspot-proxy/internal/tun"
	"hotspot-proxy/internal/version"
)

var processStartedAt = time.Now()
var configReloads atomic.Uint64
var lastConfigReload atomic.Int64

// authMon 自动登录监控器（管理页 /api/auth、/status、诊断导出共用；未启用时也为非 nil，
// phase=disabled）。健康检查 CLI 是独立进程，读 auth.DefaultStatePath() 的状态文件。
var authMon atomic.Pointer[auth.Monitor]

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

	// 校园网自动认证（框架 + 插件）：启用后保持宿主校园网会话在线，掉线/被踢自动重认证。
	// provider 由 cfg.Auth.Provider 选择（默认 "esurfing"）；与共享检测层
	// （DeviceForge/Portal 封堵）相互独立。
	//
	// Monitor 作为 Sink 跟踪登录状态（是否登录成功/失败原因/最近心跳/累计次数），
	// 状态落盘到 /tmp/oneshare-auth-state.json 供健康检查 CLI 与诊断包读取。
	{
		configured := cfg.Auth.Username != "" && cfg.Auth.Password != ""
		mon := auth.NewMonitor(auth.DefaultStatePath(), logSink{logger})
		mon.Configure(cfg.Auth.Enabled, configured, cfg.Auth.Provider)
		authMon.Store(mon)
		if cfg.Auth.Enabled && configured {
			authCtx, authCancel := context.WithCancel(context.Background())
			defer authCancel()
			sessionsDir := cfg.Auth.SessionsDir
			if sessionsDir == "" {
				sessionsDir = filepath.Join(filepath.Dir(path), "esurfing_sessions")
			}
			// 把 auth 配置段（含 json 标签）透传给 provider 作为插件专属选项。
			authRaw, _ := json.Marshal(cfg.Auth)
			var authOpts map[string]any
			_ = json.Unmarshal(authRaw, &authOpts)
			authWorker := auth.NewWorker(auth.Config{
				Provider:    cfg.Auth.Provider,
				SessionsDir: sessionsDir,
				Options:     authOpts,
			}, mon)
			go func() {
				werr := authWorker.Run(authCtx)
				mon.Stopped(werr)
				if werr != nil {
					logger.Printf("[auth] worker 退出: %v", werr)
				}
			}()
		}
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
		if mon := authMon.Load(); mon != nil {
			snap := mon.Snapshot()
			v := snap.Verdict(time.Now(), 0)
			fmt.Fprintf(w, "auth_state=%s login_ok=%v phase=%s user_ip=%q last_ok=%s last_attempt=%s last_err=%q attempts=%d successes=%d failures=%d heartbeat_fails=%d\n",
				v.State, snap.LoggedIn, snap.Phase, snap.UserIP, rfcOrNever(snap.LastAuthSuccess), rfcOrNever(snap.LastAuthAttempt),
				snap.LastAuthError, snap.AuthAttempts, snap.AuthSuccesses, snap.AuthFailures, snap.HeartbeatFails)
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
