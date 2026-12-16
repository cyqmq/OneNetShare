package esurfing

import (
	"strings"
	"unicode"
)

// Config 客户端认证配置
type Config struct {
	Username string `json:"username"`
	Password string `json:"password"`

	// PasswordDPAPI 是 Windows DPAPI（当前用户）加密后的 Base64 密文，来自 GUI
	// 保存的 config.json；非空时优先于 Password（解密后使用）。明文 Password 仅
	// 用于无 DPAPI 环境（Linux/OpenWrt 或手工配置）的向后兼容。
	PasswordDPAPI string `json:"password_dpapi"`

	CheckInterval int    `json:"check_interval"`
	RetryInterval int    `json:"retry_interval"`
	BindInterface string `json:"bind_interface"`
	DnsAddress    string `json:"dns_address"`

	// DetectionURL 覆盖门户探测 URL（默认 connect.rom.miui.com/generate_204）。
	// 不同学校/运营商的 captive 重定向入口不同；真实校园网测试或特殊环境可在此指定。
	DetectionURL string `json:"detection_url"`

	// UserAgent 认证 UA（docs/08 §3）：空或 "auto" → 自动回退链 [2104→2089→2093]；
	// 任意其他值（预设或手输）→ 单元素链不做回退。旧配置文件无此字段 → 零值 → auto，向后兼容
	UserAgent string `json:"user_agent"`
}

// validUserAgent 校验 UA 配置：空/"auto" 合法（自动链）；其他值须 ≤64 字符且不含
// 控制字符与空白——UA 会进入 HTTP 头与 XML 报文体，控制字符可造成头注入/报文损坏，
// 超长值可能被门户准入闸拒绝。
func validUserAgent(ua string) bool {
	if ua == "" || strings.EqualFold(ua, UserAgentAuto) {
		return true
	}
	if len(ua) > 64 {
		return false
	}
	for _, r := range ua {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}
