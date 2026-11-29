#!/bin/sh
cfg_dir="$(uci -q get hotspot-proxy.config.dir 2>/dev/null)"
[ -n "$cfg_dir" ] || cfg_dir="/etc/hotspot-proxy"
log_dir="$(uci -q get hotspot-proxy.config.log_dir 2>/dev/null)"
[ -n "$log_dir" ] || log_dir="/var/log/hotspot-proxy"
probe_hosts="$(uci -q get hotspot-proxy.config.probe_hosts 2>/dev/null)"
if [ -z "$probe_hosts" ]; then
  probe_hosts="connectivitycheck.platform.hicloud.com|183.61.185.93,125.88.255.53 connect.rom.miui.com|202.69.4.32,220.181.104.183"
fi

mkdir -p "$log_dir"
log_file="$log_dir/probe.log"
total=0
success=0
route=0

emit() {
  echo "$1"
  echo "$1" >> "$log_file"
}

probe_one() {
  total=$((total + 1))
  if ping -c 1 -W 2 "$1" >/dev/null 2>&1; then
    success=$((success + 1))
    emit "probe ok: $1"
  else
    emit "probe fail: $1"
  fi
}

emit "probe start: $(date '+%F %T')"
if ip route show default 2>/dev/null | grep -q default; then
  route=1
  emit "default route: ok"
else
  emit "default route: missing"
fi

for entry in $probe_hosts; do
  host="${entry%%|*}"
  ips=""
  case "$entry" in
    *'|'*) ips="${entry#*|}" ;;
  esac
  if [ -n "$ips" ]; then
    old_ifs="$IFS"
    IFS=","
    for ip in $ips; do
      probe_one "$ip"
    done
    IFS="$old_ifs"
  else
    probe_one "$host"
  fi
done

if command -v wget >/dev/null 2>&1; then
  if wget -q -O /dev/null http://127.0.0.1:18089/status; then
    emit "proxy api: ok"
  else
    emit "proxy api: unavailable"
  fi
elif command -v curl >/dev/null 2>&1; then
  if curl -fsS -o /dev/null http://127.0.0.1:18089/status; then
    emit "proxy api: ok"
  else
    emit "proxy api: unavailable"
  fi
else
  emit "proxy api: check skipped"
fi

if [ "$route" = "1" ] && { [ "$success" -gt 0 ] || [ "$total" -eq 0 ]; }; then
  emit "probe result: ok ($success/$total)"
  exit 0
fi

emit "probe result: failed ($success/$total)"
exit 1
