#!/bin/sh

PORTAL_FILTER_CHAIN="HOTSPOT_PORTAL"
IPTABLES="${IPTABLES:-iptables}"
FIREWALL_BACKEND="${FIREWALL_BACKEND:-}"

detect_firewall_backend() {
    if command -v fw4 >/dev/null 2>&1; then
        FIREWALL_BACKEND="fw4/nftables"
    elif command -v fw3 >/dev/null 2>&1; then
        FIREWALL_BACKEND="fw3/iptables"
    elif command -v nft >/dev/null 2>&1; then
        FIREWALL_BACKEND="nftables"
    else
        FIREWALL_BACKEND="unknown"
    fi
}

detect_iptables() {
    if [ -n "${IPTABLES_OVERRIDE:-}" ]; then
        IPTABLES="$IPTABLES_OVERRIDE"
        return
    fi
    detect_firewall_backend
    if command -v iptables >/dev/null 2>&1 && iptables -t nat -S >/dev/null 2>&1; then
        IPTABLES="iptables"
    elif command -v iptables-nft >/dev/null 2>&1 && iptables-nft -t nat -S >/dev/null 2>&1; then
        IPTABLES="iptables-nft"
    elif command -v iptables-legacy >/dev/null 2>&1 && iptables-legacy -t nat -S >/dev/null 2>&1; then
        IPTABLES="iptables-legacy"
    else
        IPTABLES="iptables"
    fi
}

platform_report() {
    detect_firewall_backend
    detect_iptables
    os_name="$(. /etc/os-release 2>/dev/null && printf '%s %s' "${NAME:-unknown}" "${VERSION_ID:-}")"
    [ -n "$os_name" ] || os_name="$(cat /etc/istoreos_version 2>/dev/null || cat /etc/openwrt_release 2>/dev/null || echo unknown)"
    lan_ip="$(uci -q get network.lan.ipaddr 2>/dev/null)"
    echo "系统: $os_name"
    echo "内核: $(uname -sr)"
    echo "架构: $(uname -m)"
    echo "防火墙: $FIREWALL_BACKEND"
    echo "iptables: $IPTABLES"
    echo "LAN: ${lan_ip:-未获取}"
    echo "TUN: $([ -e /dev/net/tun ] && echo 可用 || echo 不可用)"
    echo "python3: $(command -v python3 2>/dev/null || echo 未安装)"
    echo "代理程序: $([ -x /usr/bin/hotspot-proxy ] && echo 已安装 || echo 未安装)"
}

iptables_insert_unique() {
    table="$1"; chain="$2"; shift 2
    "$IPTABLES" -t "$table" -C "$chain" "$@" 2>/dev/null || "$IPTABLES" -t "$table" -I "$chain" 1 "$@"
}

iptables_append_unique() {
    table="$1"; chain="$2"; shift 2
    "$IPTABLES" -t "$table" -C "$chain" "$@" 2>/dev/null || "$IPTABLES" -t "$table" -A "$chain" "$@"
}

hnat_status() {
    found=""
    [ -d /sys/module/mtk_hnat ] && found="mtk_hnat"
    [ -e /proc/net/hnat ] && found="${found:+$found }/proc/net/hnat"
    if "$IPTABLES" -t nat -S 2>/dev/null | grep -qi hnat; then
        found="${found:+$found }nat-hnat-target"
    fi
    if [ -n "$found" ]; then
        echo "HNAT/PPE 检测: 疑似启用 ($found)，规则计数为 0 时请检查硬件转发绕过"
    else
        echo "HNAT/PPE 检测: 未发现明显迹象"
    fi
}

capture_counter_status() {
    for spec in "nat HOTSPOT_PROXY" "mangle HOTSPOT_TPROXY" "filter HOTSPOT_PORTAL"; do
        set -- $spec
        echo "$IPTABLES $1 $2 计数器:"
        "$IPTABLES" -t "$1" -L "$2" -n -v -x 2>/dev/null || echo "未安装"
    done
    hnat_status
}

reset_capture_counters() {
    "$IPTABLES" -t nat -Z HOTSPOT_PROXY 2>/dev/null
    "$IPTABLES" -t mangle -Z HOTSPOT_TPROXY 2>/dev/null
    "$IPTABLES" -t filter -Z HOTSPOT_PORTAL 2>/dev/null
    echo "捕获计数器已清零"
}

portal_ips() {
    primary="${PORTAL_PRIMARY_IP:-$(uci -q get hotspot-proxy.portal.primary_ip 2>/dev/null)}"
    secondary="${PORTAL_SECONDARY_IP:-$(uci -q get hotspot-proxy.portal.secondary_ip 2>/dev/null)}"
    extra="${PORTAL_IPS:-$(uci -q get hotspot-proxy.portal.ips 2>/dev/null)}"

    result=""
    for ip in $primary $secondary $extra; do
        ip="$(echo "$ip" | tr ',' ' ')"
        for part in $ip; do
            case "$part" in
                ''|*[!0-9.]*) continue ;;
            esac
            case " $result " in
                *" $part "*) continue ;;
            esac
            result="${result:+$result }$part"
        done
    done
    echo "$result"
}


portal_nat_returns() {
    for ip in $(portal_ips); do
        iptables_append_unique nat HOTSPOT_PROXY -d "$ip" -j RETURN
    done
}

portal_mangle_returns() {
    for ip in $(portal_ips); do
        iptables_append_unique mangle HOTSPOT_TPROXY -d "$ip" -j RETURN
    done
}

install_portal_rules() {
    ips="$(portal_ips)"
    "$IPTABLES" -t filter -N "$PORTAL_FILTER_CHAIN" 2>/dev/null
    "$IPTABLES" -t filter -F "$PORTAL_FILTER_CHAIN"
    for ip in $ips; do
        iptables_append_unique filter "$PORTAL_FILTER_CHAIN" -d "$ip" -j DROP
        iptables_append_unique filter "$PORTAL_FILTER_CHAIN" -s "$ip" -j DROP
    done
    iptables_insert_unique filter FORWARD -j "$PORTAL_FILTER_CHAIN"
    echo "portal 封堵已安装 (IP=${ips:-未解析})"
}

remove_portal_rules() {
    "$IPTABLES" -t filter -D FORWARD -j "$PORTAL_FILTER_CHAIN" 2>/dev/null
    "$IPTABLES" -t filter -F "$PORTAL_FILTER_CHAIN" 2>/dev/null
    "$IPTABLES" -t filter -X "$PORTAL_FILTER_CHAIN" 2>/dev/null
    echo "portal 封堵已移除"
}

portal_block_status() {
    echo "portal IP: $(portal_ips)"
    "$IPTABLES" -t filter -L "$PORTAL_FILTER_CHAIN" -n -v 2>/dev/null || echo "portal 封堵规则未安装"
}

if [ -z "$PORTAL_BLOCK_NO_AUTORUN" ]; then
    detect_iptables
    case "$1" in
        install) install_portal_rules ;;
        uninstall) remove_portal_rules ;;
        status) portal_block_status; capture_counter_status ;;
        reset-counters) reset_capture_counters ;;
        platform) platform_report ;;
        *) echo "用法: $0 {install|uninstall|status|reset-counters|platform}" ;;
    esac
fi
