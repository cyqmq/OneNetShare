#!/bin/sh
cfg_dir="$(uci -q get hotspot-proxy.config.dir 2>/dev/null)"
[ -n "$cfg_dir" ] || cfg_dir="/etc/hotspot-proxy"
log_dir="$(uci -q get hotspot-proxy.config.log_dir 2>/dev/null)"
[ -n "$log_dir" ] || log_dir="/var/log/hotspot-proxy"

mkdir -p "$log_dir"
log_file="$log_dir/run.log"
[ -f "$log_file" ] || : > "$log_file"

if [ -s "$log_file" ]; then
  ts="$(date +%Y%m%d-%H%M%S)"
  target="$log_dir/$ts.log"
  n=1
  while [ -e "$target" ]; do
    target="$log_dir/$ts-$n.log"
    n=$((n + 1))
  done
  mv "$log_file" "$target" 2>/dev/null
fi

count=0
for file in $(ls -1t "$log_dir"/*.log 2>/dev/null); do
  count=$((count + 1))
  [ "$count" -gt 10 ] && rm -f "$file"
done

exec /usr/bin/hotspot-proxy --config "$cfg_dir/config.json" >> "$log_file" 2>&1
