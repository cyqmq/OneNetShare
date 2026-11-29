#!/bin/sh
log_dir="$(uci -q get hotspot-proxy.config.log_dir 2>/dev/null)"
[ -n "$log_dir" ] || log_dir="/var/log/hotspot-proxy"
mkdir -p "$log_dir"
log_file="$log_dir/watchdog.log"
marker="/var/run/hotspot-proxy.maintenance"

log() {
  echo "$(date '+%F %T') watchdog: $*" >> "$log_file"
}

proxy_pids() {
  local p cmd
  for p in /proc/[0-9]*; do
    [ -r "$p/cmdline" ] || continue
    cmd="$(tr '\000' ' ' 2>/dev/null < "$p/cmdline")"
    case "$cmd" in
      *"/usr/bin/hotspot-proxy"*|*"hotspot-proxy --config"*) echo "${p#/proc/}" ;;
    esac
  done
}

api_ok() {
  if command -v wget >/dev/null 2>&1; then
    wget -q -O /dev/null http://127.0.0.1:18089/status
  elif command -v curl >/dev/null 2>&1; then
    curl -fsS -o /dev/null http://127.0.0.1:18089/status
  else
    return 0
  fi
}

sleep 5
while true; do
  interval="$(uci -q get hotspot-proxy.config.watchdog_interval 2>/dev/null)"
  case "$interval" in
    ''|*[!0-9]*) interval=30 ;;
  esac
  [ "$interval" -lt 5 ] && interval=5

  enabled="$(uci -q get hotspot-proxy.config.watchdog 2>/dev/null)"
  proxy_enabled="$(uci -q get hotspot-proxy.config.enabled 2>/dev/null)"
  if [ "$enabled" = "0" ] || [ "$proxy_enabled" = "0" ] || [ -e "$marker" ]; then
    log "watchdog paused by config or maintenance marker"
    sleep "$interval"
    continue
  fi

  if [ -z "$(proxy_pids)" ]; then
    log "proxy process missing, restarting service"
    /etc/init.d/hotspot-proxy restart >/dev/null 2>&1
    sleep "$interval"
    continue
  fi

  if ! api_ok; then
    log "proxy api unavailable, restarting service"
    /etc/init.d/hotspot-proxy restart >/dev/null 2>&1
  fi

  sleep "$interval"
done
