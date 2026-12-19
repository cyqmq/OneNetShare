//go:build !windows

package capture

import (
	"errors"
	"log"

	"hotspot-proxy/internal/tun"
)

// Start 在非 Windows 平台不可用。
func Start(device *tun.Device, subnet string, logger *log.Logger) (func(), error) {
	return nil, errors.New("capture: WinDivert 捕获仅支持 Windows")
}
