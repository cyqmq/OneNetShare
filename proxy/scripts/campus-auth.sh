#!/bin/sh
action="${1:-status}"
target="$2"

credential_file="$(uci -q get hotspot-proxy.campus_auth.credential_file 2>/dev/null)"
[ -n "$credential_file" ] || credential_file="/etc/hotspot-proxy/campus-auth.enc"
runtime_dir="$(uci -q get hotspot-proxy.campus_auth.runtime_dir 2>/dev/null)"
[ -n "$runtime_dir" ] || runtime_dir="/var/run/onenetshare/campus-auth"
client="$(uci -q get hotspot-proxy.campus_auth.client 2>/dev/null)"
if [ -z "$client" ]; then
  if [ -x /usr/lib/onenetshare/esurfingclient/esurfingclient ]; then
    client="/usr/lib/onenetshare/esurfingclient/esurfingclient"
  else
    client="/usr/bin/esurfingclient"
  fi
fi
runtime_config="$runtime_dir/ESurfingClient.json"
pending_credentials="$runtime_dir/credentials.json"
log_dir="/var/log/hotspot-proxy/campus-auth"

json_escape() {
  awk 'BEGIN { ORS="" } { gsub(/\\/, "\\\\\\\\"); gsub(/"/, "\\\""); print (NR > 1 ? "\\n" : "") $0 }'
}

json_field() {
  printf '%s' "$1" | json_escape
}

auth_key() {
  local machine
  machine="$(cat /etc/machine-id 2>/dev/null || cat /var/lib/dbus/machine-id 2>/dev/null || printf 'onenetshare')"
  [ -n "$machine" ] || machine="onenetshare"
  printf 'onenetshare-campus-auth:%s' "$machine" | sha256sum | awk '{print $1}'
}

require_openssl() {
  command -v openssl >/dev/null 2>&1 || {
    echo "openssl-util is required for campus authentication" >&2
    return 1
  }
}

prepare_runtime() {
  mkdir -p "$runtime_dir" 2>/dev/null || return 1
  chmod 0700 "$runtime_dir" 2>/dev/null || return 1
}

cleanup_runtime() {
  rm -f "$runtime_config" "$runtime_config".*.logout "$pending_credentials" 2>/dev/null
}

account_count() {
  [ -f "$runtime_config" ] || { printf '0'; return; }
  [ -x "$client" ] || { printf '0'; return; }
  "$client" --list-accounts --config-dir "$runtime_dir" 2>/dev/null |
    sed -n 's/^\([0-9][0-9]*\).*/\1/p' |
    sort -u |
    wc -l |
    tr -d ' '
}

running_count() {
  ps 2>/dev/null | grep -c '[e]surfingclient --role auth' | tr -d ' '
}

case "$action" in
  prepare)
    prepare_runtime || exit 1
    ;;
  enable)
    uci -q set hotspot-proxy.campus_auth.enabled=1 2>/dev/null
    uci commit hotspot-proxy 2>/dev/null
    ;;
  disable)
    uci -q set hotspot-proxy.campus_auth.enabled=0 2>/dev/null
    uci commit hotspot-proxy 2>/dev/null
    ;;
  save)
    require_openssl || exit 1
    prepare_runtime || exit 1
    [ -s "$pending_credentials" ] || { echo "missing pending credential file: $pending_credentials" >&2; exit 1; }
    sh "$0" encrypt < "$pending_credentials" || exit 1
    rm -f "$pending_credentials"
    ;;
  encrypt)
    require_openssl || exit 1
    [ -n "$credential_file" ] || exit 1
    work="${credential_file}.clear.$$"
    new="${credential_file}.new.$$"
    cat > "$work"
    [ -s "$work" ] || { echo "empty credential input" >&2; rm -f "$work"; exit 1; }
    mkdir -p "${credential_file%/*}" 2>/dev/null
    if openssl enc -aes-256-cbc -pbkdf2 -iter 10000 -salt \
      -pass "pass:$(auth_key)" -in "$work" -out "$new"; then
      chmod 0600 "$new"
      mv -f "$new" "$credential_file"
      rm -f "$work"
      echo "encrypted credentials written to $credential_file"
    else
      rm -f "$work" "$new"
      echo "credential encryption failed" >&2
      exit 1
    fi
    ;;
  decrypt)
    [ -n "$target" ] || { echo "usage: campus-auth.sh decrypt <output>" >&2; exit 1; }
    require_openssl || exit 1
    [ -f "$credential_file" ] || { echo "missing credential file: $credential_file" >&2; exit 1; }
    mkdir -p "${target%/*}" 2>/dev/null
    new="${target}.new.$$"
    if openssl enc -d -aes-256-cbc -pbkdf2 -iter 10000 \
      -pass "pass:$(auth_key)" -in "$credential_file" -out "$new" 2>/dev/null; then
      chmod 0600 "$new"
      mv -f "$new" "$target"
    else
      rm -f "$new"
      echo "credential decryption failed" >&2
      exit 1
    fi
    ;;
  start|stop)
    nohup /etc/init.d/onenetshare-campus-auth "$action" >/dev/null 2>&1 &
    echo "campus auth $action requested"
    ;;
  restart)
    nohup /etc/init.d/onenetshare-campus-auth restart >/dev/null 2>&1 &
    echo "campus auth restart requested"
    ;;
  status)
    enabled="$(uci -q get hotspot-proxy.campus_auth.enabled 2>/dev/null)"
    [ -n "$enabled" ] || enabled="0"
    [ -x "$client" ] && installed="yes" || installed="no"
    [ -f "$credential_file" ] && credential="exists" || credential="missing"
    [ -f "$runtime_config" ] && runtime_config_state="exists" || runtime_config_state="missing"
    accounts="$(account_count)"
    running="$(running_count)"
    if [ "$enabled" != "1" ]; then
      auth_status="未启用"
      detail="UCI campus_auth.enabled=$enabled"
    elif [ "$installed" = "no" ]; then
      auth_status="缺少认证客户端"
      detail="未找到 $client"
    elif [ "$credential" = "missing" ]; then
      auth_status="缺少加密凭据"
      detail="未找到 $credential_file"
    elif [ "$running" -gt 0 ]; then
      auth_status="认证中"
      detail="运行中的认证进程数：$running，配置账号数：$accounts"
    else
      auth_status="未运行"
      detail="已配置账号数：$accounts，可执行 start 或重启服务"
    fi
    printf '{"enabled":"%s","client":"%s","credential":"%s","runtime_config":"%s","accounts":"%s","running":"%s","status":"%s","detail":"%s"}\n' \
      "$(json_field "$enabled")" "$(json_field "$installed")" "$(json_field "$credential")" "$(json_field "$runtime_config_state")" \
      "$(json_field "$accounts")" "$(json_field "$running")" "$(json_field "$auth_status")" "$(json_field "$detail")"
    ;;
  cleanup)
    cleanup_runtime
    ;;
  log)
    for file in "$log_dir/logs/run.log" /var/log/esurfing/logs/run.log; do
      if [ -f "$file" ]; then
        tail -n 200 "$file" 2>&1
        exit 0
      fi
    done
    echo "暂无自动认证日志"
    ;;
  *)
    echo "未知操作: $action" >&2
    exit 1
    ;;
esac
