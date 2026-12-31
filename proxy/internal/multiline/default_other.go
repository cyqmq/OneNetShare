//go:build !linux

package multiline

import "time"

// DefaultRouteInterface 非 Linux 平台不支持 /proc/net/route 解析。
func DefaultRouteInterface() string { return "" }

// WaitForDefaultRoute 非 Linux 平台无需等待网络就绪。
func WaitForDefaultRoute(timeout time.Duration) bool { return true }

// WaitForInterfaceIPv4 非 Linux 平台没有 macvlan 虚拟 WAN，无需等待。
func WaitForInterfaceIPv4(names []string, timeout time.Duration) bool { return true }
