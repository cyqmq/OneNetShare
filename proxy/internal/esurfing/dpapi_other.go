//go:build !windows

package esurfing

import "fmt"

// decryptDPAPI 在非 Windows 平台不可用（DPAPI 为 Windows 专属）。
// 配置中若含 password_dpapi（如从 Windows GUI 保存后同步到 OpenWrt），
// 无法解密 → 报错提示改用明文 password 字段（Linux/OpenWrt 手工配置）。
func decryptDPAPI(string) (string, error) {
	return "", fmt.Errorf("dpapi is windows-only; use plaintext password field on this platform")
}
