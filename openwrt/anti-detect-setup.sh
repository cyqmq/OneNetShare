#!/bin/sh
# 一键防检测配置（OpenWrt 22.03+，nftables）
# 用法：sh anti-detect-setup.sh [WAN_IF]
#   WAN_IF 默认 "wan"（OpenWrt 逻辑接口名），可传 "eth0"/"pppoe-wan"/"usb0"/"wwan0"
#
# 做四件事：
#   1. TTL 归一化（nftables，22.03+ 必须 nft，iptables 不生效）
#   2. 关 IPv6 转发（防绕过旁路由直连）
#   3. 关 NTP 客户端（防共享检测经 NTP 识别）
#   4. QUIC 逼 TCP（nft 丢 udp dport 443，迫使客户端退到 TCP 443）
#
# ⚠️ 前提：OpenWrt 22.03+（nftables/fw4）。旧版 21.x 用 iptables（见 ttl-normalize.nft 注释）。
# ⚠️ TTL 基线 65 需按运营商实测微调（直连蜂窝模块可能 66）。

WAN_IF="${1:-wan}"
TTL_BASE=65

echo "== 防检测配置（OpenWrt nftables）=="
echo "WAN 接口: $WAN_IF  TTL 基线: $TTL_BASE"

# --- 1. TTL 归一化（nft） ---
cat > /etc/nftables.d/ttl64.nft <<EOF
table inet ttl_norm {
    chain raw_output {
        type filter hook output priority raw; policy accept;
        oif "$WAN_IF" ip ttl { 2-64, 66-255 } ip ttl set $TTL_BASE
        oif "$WAN_IF" ip6 hoplimit { 2-64, 66-255 } ip6 hoplimit set $TTL_BASE
    }
    chain mangle_forward {
        type filter hook forward priority mangle; policy accept;
        iif "$WAN_IF" ip ttl { 1-64, 66-255 } ip ttl set $TTL_BASE
        iif "$WAN_IF" ip6 hoplimit { 1-64, 66-255 } ip6 hoplimit set $TTL_BASE
    }
    chain mangle_prerouting {
        type filter hook prerouting priority mangle; policy accept;
        iif "$WAN_IF" ip ttl { 1-64, 66-255 } ip ttl set $TTL_BASE
        iif "$WAN_IF" ip6 hoplimit { 1-64, 66-255 } ip6 hoplimit set $TTL_BASE
    }
}
EOF
echo "[1/4] TTL 归一化规则已写入 /etc/nftables.d/ttl64.nft"

# --- 4. QUIC 逼 TCP（nft，加入同一表避免重复建表） ---
cat > /etc/nftables.d/quic2tcp.nft <<EOF
table inet quic2tcp {
    chain forward {
        type filter hook forward priority filter; policy accept;
        oif "$WAN_IF" udp dport 443 drop
    }
    chain output {
        type filter hook output priority filter; policy accept;
        oif "$WAN_IF" udp dport 443 drop
    }
}
EOF
echo "[2/4] QUIC 逼 TCP 规则已写入 /etc/nftables.d/quic2tcp.nft"

# 应用 nft 规则（fw4 重载）
if command -v fw4 >/dev/null 2>&1; then
    fw4 reload 2>/dev/null && echo "      fw4 已重载" || echo "      fw4 重载失败（手动: fw4 reload）"
else
    nft -f /etc/nftables.d/ttl64.nft 2>/dev/null
    nft -f /etc/nftables.d/quic2tcp.nft 2>/dev/null
    echo "      已直接 nft -f 应用"
fi

# --- 2. 关 IPv6（防绕过旁路由直连） ---
# 停 WAN6 接口转发 + 禁 IPv6 转发
if uci get network.wan6 >/dev/null 2>&1; then
    uci set network.wan6.ipv6=0 2>/dev/null
fi
if command -v sysctl >/dev/null 2>&1; then
    sysctl -w net.ipv6.conf.all.forwarding=0 2>/dev/null
    sysctl -w net.ipv6.conf.default.forwarding=0 2>/dev/null
    for i in /proc/sys/net/ipv6/conf/*/accept_ra; do echo 0 > "$i" 2>/dev/null; done
fi
echo "[3/4] 已尝试关 IPv6 转发（若需彻底关，LuCI 接口删 WAN6 / option ipv6 0）"

# --- 3. 关 NTP 客户端 ---
if [ -e /etc/init.d/sysntpd ]; then
    /etc/init.d/sysntpd stop 2>/dev/null
    /etc/init.d/sysntpd disable 2>/dev/null
    echo "[4/4] 已停并禁用 sysntpd（NTP 客户端）"
else
    echo "[4/4] 未找到 sysntpd，跳过（NTP 客户端已可能未启用）"
fi

echo ""
echo "== 完成 =="
echo "接下来手动做："
echo "  - 装 zapret（DPI 绕过）：remittor/zapret-openwrt 的 zapret + luci-app-zapret"
echo "  - 装 OpenClash/PassWall（透明代理）并导入订阅"
echo "  - 手机连主路由 Wi-Fi → 静态网关+DNS=旁路由 IP → 关手机 IPv6"
