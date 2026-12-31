//go:build !linux

package multiline

// DefaultRouteInterface 非 Linux 平台不支持 /proc/net/route 解析。
func DefaultRouteInterface() string { return "" }
