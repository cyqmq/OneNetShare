// hotspot-auth-test 是校园网自动认证的独立测试入口。
//
// 用途：不启动热点/代理，直接跑认证插件（esurfing）的完整生命周期
// （网络检测 → 认证 → 心跳保活 → 会话恢复），把状态实时打到控制台。
// 在校园网 + 有效账号下运行即可观察认证结果，便于在接入整套
// hotspot-proxy 之前单独验证认证链路。
//
// 与 proxy 共用同一插件注册表（编译期注册），行为与生产一致。
//
// 用法示例：
//
//	hotspot-auth-test.exe -username 学号 -password 密码
//	hotspot-auth-test.exe -config config.json          # 读取 auth 段
//	hotspot-auth-test.exe -once -detection-url http://学校门户/generate_204
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"hotspot-proxy/internal/auth"
	"hotspot-proxy/internal/config"

	_ "hotspot-proxy/internal/esurfing" // 注册 esurfing 插件
)

// consoleSink 把 provider 事件打到 stdout，可选在认证成功后取消上下文。
type consoleSink struct {
	mu   sync.Mutex
	onOK func()
}

func (s *consoleSink) Emit(e auth.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := e.Time.Format("15:04:05")
	fmt.Printf("[%s] [auth:%s] %s\n", ts, e.Level, e.Message)
	if e.Level == auth.LevelOK && s.onOK != nil {
		go s.onOK()
	}
}

func main() {
	var (
		configPath    = flag.String("config", "", "读取 auth 段的配置文件（可选，覆盖下面未显式指定的字段）")
		username      = flag.String("username", "", "校园网用户名")
		password      = flag.String("password", "", "校园网密码")
		detectionURL  = flag.String("detection-url", "", "门户探测 URL（默认 connect.rom.miui.com/generate_204）")
		bindInterface = flag.String("bind-interface", "", "绑定物理网卡（Windows 用 IP_UNICAST_IF）")
		userAgent     = flag.String("user-agent", "", "认证 User-Agent（空=auto 回退链）")
		checkInterval = flag.Duration("check-interval", 10*time.Second, "网络检测间隔")
		retryInterval = flag.Duration("retry-interval", 10*time.Second, "认证重试间隔")
		sessionsDir   = flag.String("sessions-dir", "", "会话持久化目录（空=不持久化）")
		provider      = flag.String("provider", "esurfing", "认证协议插件")
		once          = flag.Bool("once", false, "认证成功后自动退出")
		runFor        = flag.Duration("run-for", 0, "运行时长（0=直到 Ctrl+C）")
		listProviders = flag.Bool("list", false, "列出可用认证插件并退出")
	)
	flag.Parse()

	if *listProviders {
		fmt.Println("可用认证插件:", strings.Join(auth.Names(), ", "))
		return
	}

	// 基础选项：先读配置文件 auth 段，再用显式 flag 覆盖。
	opts := map[string]any{}
	setFlags := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	if *configPath != "" {
		path := config.ResolveConfigPath(*configPath)
		cfg, err := config.LoadRaw(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取配置 %s 失败: %v\n", path, err)
			os.Exit(1)
		}
		if b, err := json.Marshal(cfg.Auth); err == nil {
			_ = json.Unmarshal(b, &opts)
		}
	}

	apply := func(name, key string, val any) {
		if setFlags[name] {
			opts[key] = val
		}
	}
	apply("username", "username", *username)
	apply("password", "password", *password)
	apply("detection-url", "detection_url", *detectionURL)
	apply("bind-interface", "bind_interface", *bindInterface)
	apply("user-agent", "user_agent", *userAgent)
	apply("check-interval", "check_interval", int(checkInterval.Milliseconds()))
	apply("retry-interval", "retry_interval", int(retryInterval.Milliseconds()))

	sessDir := *sessionsDir
	if sessDir == "" && setFlags["config"] && *configPath != "" {
		// 与 proxy 一致：未显式指定时，落在配置目录下。
		sessDir = filepath.Join(filepath.Dir(config.ResolveConfigPath(*configPath)), "esurfing_sessions")
	}

	user, _ := opts["username"].(string)
	pass, _ := opts["password"].(string)
	if user == "" || pass == "" {
		fmt.Fprintln(os.Stderr, "需要用户名和密码（-username/-password 或 -config 的 auth 段）")
		flag.Usage()
		os.Exit(1)
	}

	prov, err := auth.Resolve(auth.Config{Provider: *provider})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ostr := func(k string) string { s, _ := opts[k].(string); return s }
	fmt.Printf("插件: %s (%s)\n", prov.Name(), prov.Description())
	fmt.Printf("配置: username_set=%v bind=%q ua=%q detection_url=%q check=%v retry=%v\n",
		user != "", ostr("bind_interface"), ostr("user_agent"), ostr("detection_url"),
		*checkInterval, *retryInterval)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sink := &consoleSink{}
	if *once {
		sink.onOK = cancel
	}
	if *runFor > 0 {
		go func() {
			time.Sleep(*runFor)
			fmt.Printf("[%s] [auth:info] run-for 到期，退出\n", time.Now().Format("15:04:05"))
			cancel()
		}()
	}
	// Ctrl+C 退出。
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	worker := auth.NewWorker(auth.Config{
		Provider:    *provider,
		SessionsDir: sessDir,
		Options:     opts,
	}, sink)

	if err := worker.Run(sigCtx); err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "认证 worker 退出: %v\n", err)
		os.Exit(1)
	}
}
