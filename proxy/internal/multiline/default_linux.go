//go:build linux

package multiline

import (
	"bufio"
	"os"
	"strconv"
	"strings"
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
