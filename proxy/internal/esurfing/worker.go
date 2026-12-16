package esurfing

import (
	"context"
	"fmt"
	"log"
	"os"
)

// Worker 校园网自动认证常驻工作器：驱动一个 esurfing Client，
// 检测网络 → 认证 → 心跳保活 → 会话持久化/恢复。
//
// 作为 OneNetShare 的 Windows/OpenWrt 侧可选组件运行：host 登录校园网后，
// 由它保持会话在线（心跳），掉线/被踢时自动重认证。与项目已有的
// Portal 封堵、DeviceForge 等共享检测层相互独立（见 docs/HANDOVER.md 附录 B.3）。
type Worker struct {
	cfg         Config
	logger      *log.Logger
	sessionsDir string
	client      *Client
}

// NewWorker 创建认证工作器。sessionsDir 为空时禁用会话持久化/恢复。
func NewWorker(cfg Config, logger *log.Logger, sessionsDir string) *Worker {
	if logger == nil {
		logger = log.New(os.Stderr, "", log.LstdFlags)
	}
	return &Worker{cfg: cfg, logger: logger, sessionsDir: sessionsDir}
}

// Run 阻塞运行认证主循环，直到 ctx 取消。
func (w *Worker) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	c, err := NewClient(&w.cfg, ctx, cancel)
	if err != nil {
		return fmt.Errorf("new esurfing client: %w", err)
	}
	w.client = c

	c.OnStatusChange = func(status string) {
		w.logger.Printf("[auth] status=%s", status)
	}
	c.OnAuthSuccess = func(userIP string) {
		w.logger.Printf("[auth] 认证成功 user_ip=%s", userIP)
		w.saveSession()
	}
	c.OnHeartbeat = func(interval int) {
		w.logger.Printf("[auth] 心跳 interval=%ds", interval)
	}
	c.OnBeforeAuth = func() {
		w.logger.Printf("[auth] 开始认证")
	}
	c.OnLog = func(level, msg string) {
		if level == "warn" || level == "error" || level == "ok" {
			w.logger.Printf("[auth:%s] %s", level, msg)
		}
	}

	// 尝试恢复上次会话（进程重启后免重认证）
	if w.sessionsDir != "" {
		if sd, err := LoadSession(w.sessionsDir, "main"); err == nil {
			w.logger.Printf("[auth] 发现上次会话，尝试恢复")
			if c.TryResume(sd) {
				w.logger.Printf("[auth] 会话恢复成功")
			} else {
				w.logger.Printf("[auth] 会话恢复失败，将重新认证")
			}
		}
	}

	w.logger.Printf("[auth] 启动（username_set=%v bind=%q ua=%q）",
		w.cfg.Username != "", w.cfg.BindInterface, w.cfg.UserAgent)
	c.Start() // 阻塞直到 ctx 取消
	return nil
}

// saveSession 把当前认证会话落盘（供进程重启后 TryResume 恢复心跳）。
func (w *Worker) saveSession() {
	if w.sessionsDir == "" || w.client == nil {
		return
	}
	c := w.client
	sd := &SessionData{
		ClientID:      c.ClientID.String(),
		Hostname:      c.Hostname,
		Mac:           c.MacAddress,
		UserIP:        c.UserIP,
		AcIP:          c.AcIP,
		AlgoID:        c.AlgoID,
		Ticket:        c.Ticket,
		KeepUrl:       c.KeepUrl,
		TermUrl:       c.TermUrl,
		IndexUrl:      c.IndexUrl,
		UserAgent:     c.currentUA(),
		RedirectUrl:   c.RedirectUrl,
		BindInterface: w.cfg.BindInterface,
		DnsAddress:    w.cfg.DnsAddress,
	}
	if err := SaveSession(w.sessionsDir, "main", sd); err != nil {
		w.logger.Printf("[auth] 保存会话失败: %v", err)
	}
}
