#!/bin/sh
# OpenWrt 透明代理部署脚本 (REDIRECT 模式)
# 用法: sh setup-openwrt.sh [install|uninstall|status]

CONF_DIR="/etc/hotspot-proxy"
BIN="/usr/bin/hotspot-proxy"
HTTP_PORT="18080"
HTTPS_PORT="18443"
LAN_NET="$(uci -q get network.lan.ipaddr 2>/dev/null | cut -d. -f1-3).0/24"
[ -z "$LAN_NET" ] && LAN_NET="192.168.1.0/24"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PORTAL_BLOCK_NO_AUTORUN=1
. "$SCRIPT_DIR/portal-block.sh"
unset PORTAL_BLOCK_NO_AUTORUN
detect_iptables

install_rules() {
    "$IPTABLES" -t nat -N HOTSPOT_PROXY 2>/dev/null
    "$IPTABLES" -t nat -F HOTSPOT_PROXY

    portal_nat_returns
    iptables_append_unique nat HOTSPOT_PROXY -d 127.0.0.0/8 -j RETURN
    iptables_append_unique nat HOTSPOT_PROXY -p tcp --dport 80 -j REDIRECT --to-ports "$HTTP_PORT"
    iptables_append_unique nat HOTSPOT_PROXY -p tcp --dport 443 -j REDIRECT --to-ports "$HTTPS_PORT"
    iptables_insert_unique nat PREROUTING -s "$LAN_NET" -p tcp -j HOTSPOT_PROXY
    install_portal_rules

    echo "$IPTABLES REDIRECT 规则已安装 (LAN=$LAN_NET)"
}

remove_rules() {
    "$IPTABLES" -t nat -D PREROUTING -s "$LAN_NET" -p tcp -j HOTSPOT_PROXY 2>/dev/null
    "$IPTABLES" -t nat -F HOTSPOT_PROXY 2>/dev/null
    "$IPTABLES" -t nat -X HOTSPOT_PROXY 2>/dev/null
    remove_portal_rules
    echo "$IPTABLES REDIRECT 规则已移除"
}

install_helpers() {
    mkdir -p /usr/lib/onenetshare
    for helper in run-proxy.sh probe.sh watchdog.sh luci.sh; do
        [ -f "$SCRIPT_DIR/$helper" ] || continue
        cp "$SCRIPT_DIR/$helper" "/usr/lib/onenetshare/$helper"
    done
    chmod 0755 /usr/lib/onenetshare/*.sh 2>/dev/null
}

install_service() {
    mkdir -p "$CONF_DIR" /var/log/hotspot-proxy
    install_helpers
    if [ ! -f /etc/config/hotspot-proxy ]; then
        printf "config global 'config'\n\toption dir '/etc/hotspot-proxy'\n\toption log_dir '/var/log/hotspot-proxy'\n\toption enabled '1'\n\toption watchdog '1'\n\toption watchdog_interval '30'\n\toption probe_hosts 'connectivitycheck.platform.hicloud.com|183.61.185.93,125.88.255.53 connect.rom.miui.com|202.69.4.32,220.181.104.183'\n\nconfig hotspot-proxy 'portal'\n\toption primary_ip ''\n\toption secondary_ip ''\n\toption ips ''\n" > /etc/config/hotspot-proxy
    fi
    if [ -f "$CONF_DIR/config.json" ]; then
        echo "配置已存在，保留 $CONF_DIR/config.json"
    else
        cp ./config.json "$CONF_DIR/config.json" || return 1
    fi
    if [ -x "$BIN" ]; then
        echo "程序已存在，保留 $BIN"
    else
        cp ./hotspot-proxy "$BIN" || return 1
        chmod +x "$BIN"
    fi
    if [ -x /etc/init.d/hotspot-proxy ]; then
        echo "服务已存在，保留 /etc/init.d/hotspot-proxy"
    else
    cat > /etc/init.d/hotspot-proxy <<'EOF'
#!/bin/sh /etc/rc.common
START=96
STOP=10
USE_PROCD=1

start_service() {
    procd_open_instance
    if [ -x /usr/lib/onenetshare/run-proxy.sh ]; then
        procd_set_param command /usr/lib/onenetshare/run-proxy.sh
    else
        procd_set_param command /usr/bin/hotspot-proxy --config /etc/hotspot-proxy/config.json
    fi
    procd_set_param respawn 60 5 5
    procd_set_param term_timeout 15
    procd_set_param stdout 0
    procd_set_param stderr 0
    procd_close_instance
}
EOF
    chmod +x /etc/init.d/hotspot-proxy
    fi
    if [ -x /usr/lib/onenetshare/watchdog.sh ] && [ ! -x /etc/init.d/hotspot-proxy-watchdog ]; then
    cat > /etc/init.d/hotspot-proxy-watchdog <<'EOF'
#!/bin/sh /etc/rc.common
START=97
STOP=9
USE_PROCD=1

start_service() {
    [ "$(uci -q get hotspot-proxy.config.watchdog 2>/dev/null)" = "0" ] && return 0
    procd_open_instance
    procd_set_param command /usr/lib/onenetshare/watchdog.sh
    procd_set_param respawn 60 5 5
    procd_set_param term_timeout 15
    procd_set_param stdout 1
    procd_set_param stderr 1
    procd_close_instance
}
EOF
    chmod +x /etc/init.d/hotspot-proxy-watchdog
    fi
    /etc/init.d/hotspot-proxy enable
    /etc/init.d/hotspot-proxy-watchdog enable
    echo "服务已安装并启用"
}

case "$1" in
    install)
        platform_report
        install_service
        install_rules
        /etc/init.d/hotspot-proxy start
        ;;
    uninstall)
        /etc/init.d/hotspot-proxy-watchdog stop 2>/dev/null
        /etc/init.d/hotspot-proxy-watchdog disable 2>/dev/null
        /etc/init.d/hotspot-proxy stop 2>/dev/null
        /etc/init.d/hotspot-proxy disable 2>/dev/null
        if [ "${PACKAGE_MANAGED:-0}" != "1" ]; then
            rm -f /etc/init.d/hotspot-proxy /etc/init.d/hotspot-proxy-watchdog "$BIN"
            rm -rf "$CONF_DIR" /var/log/hotspot-proxy
        fi
        remove_rules
        ;;
    rules-only)
        install_rules
        ;;
    status)
        ps | grep '[h]otspot-proxy' || echo "进程未运行"
        /etc/init.d/hotspot-proxy status 2>/dev/null || echo "procd 状态不可用"
        capture_counter_status
        portal_block_status
        ;;
    reset-counters)
        reset_capture_counters
        ;;
    platform)
        platform_report
        ;;
    *)
        echo "用法: $0 {install|uninstall|rules-only|status|reset-counters|platform}"
        ;;
esac
