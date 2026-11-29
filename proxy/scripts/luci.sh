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

json_escape() {
  awk 'BEGIN { ORS="" } { gsub(/\\/, "\\\\\\\\"); gsub(/"/, "\\\""); print (NR > 1 ? "\\n" : "") $0 }'
}

json_field() {
  printf '%s' "$1" | json_escape
}

first_flag() {
  sed -n 's/.*"enabled"[[:space:]]*:[[:space:]]*\(true\|false\).*/\1/p' "$cfg_dir/config.json" 2>/dev/null | sed -n '1p'
}

section_flag() {
  sed -n "/\"$1\"/,/^[[:space:]]*},/p" "$cfg_dir/config.json" 2>/dev/null | sed -n 's/.*"enabled"[[:space:]]*:[[:space:]]*\(true\|false\).*/\1/p' | sed -n '1p'
}

count_fixed() {
  [ -f "$probe_log" ] || { printf '0'; return; }
  grep -F -c "$1" "$probe_log" 2>/dev/null || printf '0'
}

last_fixed() {
  [ -f "$probe_log" ] || return 0
  grep -F "$1" "$probe_log" 2>/dev/null | sed -n '$p'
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
  campus-auth-status)
    sh /usr/lib/onenetshare/campus-auth.sh status 2>&1
    ;;
  campus-auth-start)
    sh /usr/lib/onenetshare/campus-auth.sh start 2>&1
    ;;
  campus-auth-stop)
    sh /usr/lib/onenetshare/campus-auth.sh stop 2>&1
    ;;
  campus-auth-restart)
    sh /usr/lib/onenetshare/campus-auth.sh restart 2>&1
    ;;
  campus-auth-enable)
    sh /usr/lib/onenetshare/campus-auth.sh enable 2>&1
    ;;
  campus-auth-disable)
    sh /usr/lib/onenetshare/campus-auth.sh disable 2>&1
    ;;
  campus-auth-log)
    sh /usr/lib/onenetshare/campus-auth.sh log 2>&1
    ;;
  campus-auth-prepare)
    sh /usr/lib/onenetshare/campus-auth.sh prepare 2>&1
    ;;
  campus-auth-save)
    sh /usr/lib/onenetshare/campus-auth.sh save 2>&1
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
  recognition)
    probe_log="$log_dir/probe.log"
    service_output="$(/etc/init.d/hotspot-proxy status 2>&1 || true)"
    if printf '%s' "$service_output" | grep -q -E 'running|运行中'; then
      service_value="运行中"
      service_level="ok"
    else
      service_value="未运行"
      service_level="warn"
    fi

    proxy_raw="$(wget -qO- -T 2 http://127.0.0.1:18089/status 2>/dev/null || true)"
    identity="$(printf '%s\n' "$proxy_raw" | sed -n 's/.*identity=\([^[:space:]]*\).*/\1/p' | sed -n '1p')"
    [ -n "$identity" ] || identity="unknown"
    if [ "$identity" = "warn" ]; then identity_level="warn"; else identity_level="ok"; fi

    monitor_count="$(count_fixed '[监控证据]')"
    dns_count="$(count_fixed '[DNS证据]')"
    ttl_count="$(count_fixed '[TTL证据]')"
    captive_count="$(count_fixed '[probe] 拦截')"
    monitor_last="$(last_fixed '[监控证据]')"
    dns_last="$(last_fixed '[DNS证据]')"
    ttl_last="$(last_fixed '[TTL证据]')"
    captive_last="$(last_fixed '[probe] 拦截')"
    strong_count=$((monitor_count + dns_count + ttl_count))

    global_enabled="$(first_flag)"
    monitor_enabled="$(section_flag monitor)"
    deviceforge_enabled="$(section_flag deviceforge)"
    captive_enabled="$(section_flag captive)"
    outbound_enabled="$(section_flag outbound_guard)"
    [ -n "$global_enabled" ] || global_enabled="?"
    [ -n "$monitor_enabled" ] || monitor_enabled="?"
    [ -n "$deviceforge_enabled" ] || deviceforge_enabled="?"
    [ -n "$captive_enabled" ] || captive_enabled="?"
    [ -n "$outbound_enabled" ] || outbound_enabled="?"
    config_detail="enabled=$global_enabled monitor=$monitor_enabled deviceforge=$deviceforge_enabled captive=$captive_enabled outbound=$outbound_enabled"

    evidence="$(
      for pattern in '[监控证据]' '[DNS证据]' '[TTL证据]' '[probe] 拦截'; do
        grep -F "$pattern" "$probe_log" 2>/dev/null || true
      done | tail -n 8 2>/dev/null
    )"

    if [ "$strong_count" -gt 0 ]; then
      recognition_status="疑似已识别"
      summary="发现 $strong_count 条强证据（UA/断连、DNS 或 TTL）。校园网可能已识别到共享/代理；建议开启对应防护并用多终端复测。"
    elif [ "$service_value" = "运行中" ]; then
      recognition_status="暂未识别"
      summary="代理正在运行，但 probe.log 暂未出现 UA/断连、DNS 或 TTL 证据。请保持热点有流量并运行 10-30 分钟后刷新；未出现证据不代表一定不会识别。"
    else
      recognition_status="证据不足"
      summary="代理未运行或缺少日志，无法判断。请先启动服务并产生终端流量后再刷新。"
    fi

    first_signal=1
    add_signal() {
      [ "$first_signal" -eq 0 ] && printf ','
      first_signal=0
      printf '{"name":"%s","value":"%s","level":"%s","detail":"%s"}' \
        "$(json_field "$1")" "$(json_field "$2")" "$(json_field "$3")" "$(json_field "$4")"
    }

    printf '{"status":"%s","summary":"%s","updated":"%s","signals":[' \
      "$(json_field "$recognition_status")" "$(json_field "$summary")" "$(date '+%Y-%m-%d %H:%M:%S')"
    add_signal "代理服务" "$service_value" "$service_level" "服务状态输出：$service_output"
    add_signal "画像一致性" "$identity" "$identity_level" "代理 /status identity=$identity"
    add_signal "配置模式" "验证模式" "info" "$config_detail"
    if [ "$monitor_count" -gt 0 ]; then add_signal "UA/TLS 证据" "$monitor_count 条" "warn" "$monitor_last"; else add_signal "UA/TLS 证据" "无" "ok" "未发现 [监控证据]"; fi
    if [ "$dns_count" -gt 0 ]; then add_signal "DNS 证据" "$dns_count 条" "warn" "$dns_last"; else add_signal "DNS 证据" "无" "ok" "未发现 [DNS证据]"; fi
    if [ "$ttl_count" -gt 0 ]; then add_signal "TTL 证据" "$ttl_count 条" "warn" "$ttl_last"; else add_signal "TTL 证据" "无" "ok" "OpenWrt 侧通常不产生此证据"; fi
    if [ "$captive_count" -gt 0 ]; then add_signal "Captive 处置" "$captive_count 条" "info" "$captive_last"; else add_signal "Captive 处置" "无" "info" "未发现 [probe] 拦截"; fi
    printf '],"evidence":"%s"}\n' "$(printf '%s' "$evidence" | json_escape)"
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
