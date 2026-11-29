#!/bin/sh
action="${1:-status}"
cfg_dir="$(uci -q get hotspot-proxy.config.dir 2>/dev/null)"
[ -n "$cfg_dir" ] || cfg_dir="/etc/hotspot-proxy"
log_dir="$(uci -q get hotspot-proxy.config.log_dir 2>/dev/null)"
[ -n "$log_dir" ] || log_dir="/var/log/hotspot-proxy"
log_file="$log_dir/run.log"
marker="/var/run/hotspot-proxy.maintenance"

section() {
  printf '\n[%s]\n' "$1"
}

case "$action" in
  start)
    rm -f "$marker"
    ( /etc/init.d/hotspot-proxy start >/dev/null 2>&1 ) &
    echo "start requested"
    ;;
  stop)
    mkdir -p /var/run
    : > "$marker"
    /etc/init.d/hotspot-proxy stop 2>&1
    ;;
  restart)
    rm -f "$marker"
    ( /etc/init.d/hotspot-proxy restart >/dev/null 2>&1 ) &
    echo "restart requested"
    ;;
  watchdog-start)
    uci set hotspot-proxy.config.watchdog=1 >/dev/null 2>&1
    uci commit hotspot-proxy >/dev/null 2>&1
    rm -f "$marker"
    /etc/init.d/hotspot-proxy-watchdog enable 2>&1
    /etc/init.d/hotspot-proxy-watchdog start 2>&1
    ;;
  watchdog-stop)
    uci set hotspot-proxy.config.watchdog=0 >/dev/null 2>&1
    uci commit hotspot-proxy >/dev/null 2>&1
    mkdir -p /var/run
    : > "$marker"
    /etc/init.d/hotspot-proxy-watchdog stop 2>&1
    /etc/init.d/hotspot-proxy-watchdog disable 2>&1
    ;;
  probe)
    sh /usr/lib/onenetshare/probe.sh 2>&1
    ;;
  rules)
    sh /usr/lib/onenetshare/setup-openwrt.sh rules-only 2>&1
    ;;
  tun)
    sh /usr/lib/onenetshare/setup-capture.sh tun install 2>&1
    ;;
  tproxy)
    sh /usr/lib/onenetshare/setup-capture.sh tproxy install 2>&1
    ;;
  redirect)
    sh /usr/lib/onenetshare/setup-capture.sh redirect install 2>&1
    ;;
  clear)
    PACKAGE_MANAGED=1 sh /usr/lib/onenetshare/setup-openwrt.sh uninstall 2>&1
    PACKAGE_MANAGED=1 sh /usr/lib/onenetshare/setup-capture.sh tun uninstall 2>&1
    ;;
  counters)
    sh /usr/lib/onenetshare/setup-openwrt.sh reset-counters 2>&1
    ;;
  config)
    uci show hotspot-proxy 2>&1
    section "JSON 配置"
    cat "$cfg_dir/config.json" 2>&1
    ;;
  log)
    [ -f "$log_file" ] && tail -n 200 "$log_file" 2>&1 || echo "暂无日志文件"
    ;;
  status)
    echo "[服务状态]"
    /etc/init.d/hotspot-proxy status 2>&1 || true
    section "看门狗状态"
    /etc/init.d/hotspot-proxy-watchdog status 2>&1 || true
    section "进程"
    ps | grep '[h]otspot-proxy' 2>/dev/null || echo "进程未运行"
    section "平台检测"
    sh /usr/lib/onenetshare/setup-openwrt.sh platform 2>&1 || true
    section "捕获状态"
    sh /usr/lib/onenetshare/setup-openwrt.sh status 2>&1 || true
    section "UCI 配置"
    uci show hotspot-proxy 2>&1 || true
    section "最近日志"
    [ -f "$log_file" ] && tail -n 80 "$log_file" 2>&1 || echo "暂无日志文件"
    ;;
  *)
    echo "未知操作: $action" >&2
    exit 1
    ;;
esac
