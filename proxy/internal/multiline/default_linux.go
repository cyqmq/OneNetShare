//go:build linux

package multiline

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultRouteInterface 从 /proc/net/route 解析 IPv4 默认路由所在设备
// （多条默认路由时取 metric 最小者；无需依赖 ip 命令）。
func DefaultRouteInterface() string {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return ""
	}
	defer f.Close()
	bestDev := ""
	bestMetric := 1 << 30
	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		if first { // 表头
			first = false
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 8 {
			continue
		}
		if fields[1] != "00000000" || fields[7] != "00000000" {
			continue
		}
		metric, err := strconv.Atoi(fields[6])
		if err != nil {
			metric = 0
		}
		if metric < bestMetric {
			bestMetric = metric
			bestDev = fields[0]
		}
	}
	return bestDev
}

// WaitForDefaultRoute 等待 IPv4 默认路由出现（开机时 oneshare 服务可能早于网络就绪启动）。
// 超时返回 false；非 Linux 平台直接返回 true。
func WaitForDefaultRoute(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if DefaultRouteInterface() != "" {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// WaitForInterfaceIPv4 等待指定接口出现并拿到 IPv4（DHCP 完成）。全部就绪返回 true。
func WaitForInterfaceIPv4(names []string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		all := true
		for _, n := range names {
			if n == "" {
				continue
			}
			if !InterfaceExists(n) || InterfaceIPv4(n) == nil {
				all = false
				break
			}
		}
		if all {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}
