package esurfing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"hotspot-proxy/internal/auth"
)

// Provider is the auth framework plugin for the Guangdong Telecom Tianyi
// campus CCTP client protocol. It wraps the ported protocol core (Client) and
// drives detect→auth→keepalive→session-resume, emitting lifecycle events via
// the framework Sink. It is registered into the framework from init().
type Provider struct{}

// Name implements auth.Provider.
func (Provider) Name() string { return "esurfing" }

// Description implements auth.Provider.
func (Provider) Description() string { return "广东天翼 CCTP 客户端协议" }

// Run implements auth.Provider: it blocks until ctx is canceled.
func (Provider) Run(ctx context.Context, cfg auth.Config, sink auth.Sink) error {
	ec, err := configFromOptions(cfg.Options)
	if err != nil {
		return fmt.Errorf("esurfing config: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	c, err := NewClient(&ec, ctx, cancel)
	if err != nil {
		return fmt.Errorf("new esurfing client: %w", err)
	}

	c.OnStatusChange = func(status string) {
		sink.Emit(auth.Event{Level: auth.LevelInfo, Time: time.Now(), Kind: auth.KindStatus, Status: status,
			Message: "status=" + status})
	}
	c.OnAuthSuccess = func(userIP string) {
		sink.Emit(auth.Event{Level: auth.LevelOK, Time: time.Now(), Kind: auth.KindAuthOK, UserIP: userIP,
			Message: fmt.Sprintf("认证成功 user_ip=%s", userIP)})
		if cfg.SessionsDir != "" {
			if err := SaveSession(cfg.SessionsDir, "main", sessionData(c, ec)); err != nil {
				sink.Emit(auth.Event{Level: auth.LevelWarn, Time: time.Now(), Message: "保存会话失败: " + err.Error()})
			}
		}
	}
	c.OnAuthFail = func(err error) {
		sink.Emit(auth.Event{Level: auth.LevelError, Time: time.Now(), Kind: auth.KindAuthFail, Err: err.Error(),
			Message: fmt.Sprintf("auth failed: %v", err)})
	}
	c.OnHeartbeat = func(interval int) {
		sink.Emit(auth.Event{Level: auth.LevelInfo, Time: time.Now(), Kind: auth.KindHeartbeat, Interval: interval,
			Message: fmt.Sprintf("心跳 interval=%ds", interval)})
	}
	c.OnHeartbeatFail = func(err error, consecutive int) {
		sink.Emit(auth.Event{Level: auth.LevelWarn, Time: time.Now(), Kind: auth.KindHeartbeatFail,
			Err: err.Error(), Consecutive: consecutive,
			Message: fmt.Sprintf("send heartbeat error: %v（连续 %d 次）", err, consecutive)})
	}
	c.OnBeforeAuth = func() {
		sink.Emit(auth.Event{Level: auth.LevelInfo, Time: time.Now(), Kind: auth.KindAuthStart, Message: "开始认证"})
	}
	c.OnLog = func(level, msg string) {
		// 这三类已由 OnAuthFail / OnHeartbeatFail 以结构化事件上报，跳过避免重复。
		if strings.HasPrefix(msg, "auth failed:") || strings.HasPrefix(msg, "send heartbeat error:") ||
			strings.HasPrefix(msg, "heartbeat failed (") {
			return
		}
		switch level {
		case "warn", "error", "ok":
			sink.Emit(auth.Event{Level: level, Time: time.Now(), Message: msg})
		}
	}

	// 注意事件顺序：必须先发 KindStart，再尝试恢复会话。
	// 恢复成功会触发 OnAuthSuccess（KindAuthOK → 登录监控 logged_in=true）；若 Start
	// 在之后到达会把 logged_in 复位为 false，导致恢复成功却被判为「未由本机登录」。
	sink.Emit(auth.Event{Level: auth.LevelInfo, Time: time.Now(), Kind: auth.KindStart,
		Message: fmt.Sprintf("启动（username_set=%v bind=%q ua=%q）", ec.Username != "", ec.BindInterface, ec.UserAgent)})

	// 尝试恢复上次会话（进程重启后免重认证）。
	if cfg.SessionsDir != "" {
		if sd, err := LoadSession(cfg.SessionsDir, "main"); err == nil {
			sink.Emit(auth.Event{Level: auth.LevelInfo, Time: time.Now(), Kind: auth.KindSessionResume,
				Message: "发现上次会话，尝试恢复"})
			if c.TryResume(sd) {
				sink.Emit(auth.Event{Level: auth.LevelInfo, Time: time.Now(), Kind: auth.KindSessionResume,
					Message: "会话恢复成功"})
			} else {
				sink.Emit(auth.Event{Level: auth.LevelInfo, Time: time.Now(), Kind: auth.KindSessionResumeFail,
					Message: "会话恢复失败，将重新认证"})
			}
		}
	}

	c.Start() // 阻塞直到 ctx 取消
	return nil
}

// sessionData builds the persistable session snapshot from a client.
func sessionData(c *Client, cfg Config) *SessionData {
	return &SessionData{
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
		BindInterface: cfg.BindInterface,
		DnsAddress:    cfg.DnsAddress,
	}
}

// configFromOptions converts framework options (from the `auth` config section)
// into an esurfing.Config, validating the user agent.
func configFromOptions(opts map[string]any) (Config, error) {
	var c Config
	c.Username = optString(opts, "username")
	c.Password = optString(opts, "password")
	c.PasswordDPAPI = optString(opts, "password_dpapi")
	// GUI 保存时密码走 DPAPI（password_dpapi），明文 password 已置空。
	// 非 Windows 环境（Linux/OpenWrt）无 DPAPI，回退明文；解密失败报错提示重存。
	if c.PasswordDPAPI != "" {
		pw, err := decryptDPAPI(c.PasswordDPAPI)
		if err != nil {
			return Config{}, fmt.Errorf("decrypt password_dpapi: %w", err)
		}
		c.Password = pw
	}
	c.BindInterface = optString(opts, "bind_interface")
	c.DnsAddress = optString(opts, "dns_address")
	c.DetectionURL = optString(opts, "detection_url")
	c.UserAgent = optString(opts, "user_agent")
	c.CheckInterval = optInt(opts, "check_interval")
	c.RetryInterval = optInt(opts, "retry_interval")
	if !validUserAgent(c.UserAgent) {
		return Config{}, fmt.Errorf("invalid user_agent %q", c.UserAgent)
	}
	return c, nil
}

func optString(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[k]; ok && v != nil {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func optInt(m map[string]any, k string) int {
	if m == nil {
		return 0
	}
	if v, ok := m[k]; ok && v != nil {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		case int64:
			return int(n)
		}
	}
	return 0
}

func init() {
	auth.Register(Provider{})
}
