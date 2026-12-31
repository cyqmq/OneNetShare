//go:build !linux

package multiline

import (
	"log"

	"hotspot-proxy/internal/config"
)

// SetupMultiline 非 Linux 平台（如 Windows 热点）不支持 macvlan 虚拟 WAN。
func SetupMultiline(cfg *config.Config, logger *log.Logger, action string) error {
	if logger != nil {
		logger.Printf("[multiline-setup] 非 Linux 平台不支持 macvlan 虚拟 WAN，跳过（action=%s）", action)
	}
	return nil
}
