#!/bin/sh
# OneNetShare 透明代理 / 防检测防火墙规则（iptables 版，OpenWrt 21.02 fw3）
#
# 适用：OpenWrt 21.02（防火墙是 fw3 + iptables，如 Redmi AX3000 ipq50xx/arm）；
# 22.03+ / iStoreOS 25.x 是 fw4 + nftables，用 /etc/nftables.d/*.nft 那套（n1 目录）。
#
# 由 /etc/config/firewall 的 firewall.oneshare include 段在每次防火墙启动/重载时调用
# （由安装脚本 postinst 写入，option reload '1'）：fw3 以 `. 脚本` 方式 source 且不带参数，
# 所以 start/reload 都会走 start 分支幂等重建规则；/etc/init.d/oneshare stop 会调用 stop 清理规则。
# 也可以手动执行：sh /etc/oneshare/oneshare-iptables.sh start|stop|status
#
# 规则结构（全部使用独立链，卸载/重载时整链清掉即可，不碰 fw3 自己的规则）：
#   nat    ONESHARE_NAT    ← PREROUTING (-i br-lan)：内网/保留网段 RETURN；
#                            TCP 全部 REDIRECT :18080（proxy 用 SO_ORIGINAL_DST 还原目标）；
#                            UDP 53/123/5353 → deviceforge 18053/18123/23353
#   mangle ONESHARE_TTL    ← POSTROUTING：非 LAN/lo/docker 出口的 IPv4 包 TTL 统一 65
#                            （依赖 iptables-mod-ipopt 的 TTL target）
#   filter ONESHARE_QUIC   ← FORWARD：经非 LAN 出口的 UDP 443 丢弃（QUIC 逼回 TCP）
#   filter ONESHARE_NOV6   ← ip6tables FORWARD：丢弃所有 IPv6 转发（防绕过代理）
#
# 可通过环境变量覆盖：ONESHARE_LAN_IF（默认 br-lan）、ONESHARE_TTL（默认 65）

LAN_IF="${ONESHARE_LAN_IF:-br-lan}"
TTL_VALUE="${ONESHARE_TTL:-65}"
PROXY_PORT=18080
DNS_PORT=18053
NTP_PORT=18123
MDNS_PORT=23353

log() { logger -t oneshare "$*" 2>/dev/null || true; }

stop_rules() {
	# 循环删除，确保多次误执行也不会留下重复跳转（-D 到失败为止）
	# nat：透明重定向
	while iptables -t nat -D PREROUTING -i "$LAN_IF" -j ONESHARE_NAT 2>/dev/null; do :; done
	iptables -t nat -F ONESHARE_NAT 2>/dev/null
	iptables -t nat -X ONESHARE_NAT 2>/dev/null
	# mangle：TTL 归一化
	while iptables -t mangle -D POSTROUTING -j ONESHARE_TTL 2>/dev/null; do :; done
	iptables -t mangle -F ONESHARE_TTL 2>/dev/null
	iptables -t mangle -X ONESHARE_TTL 2>/dev/null
	# filter：QUIC 逼 TCP
	while iptables -t filter -D FORWARD -j ONESHARE_QUIC 2>/dev/null; do :; done
	iptables -t filter -F ONESHARE_QUIC 2>/dev/null
	iptables -t filter -X ONESHARE_QUIC 2>/dev/null
	# ip6tables：丢弃 IPv6 转发
	if command -v ip6tables >/dev/null 2>&1; then
		while ip6tables -t filter -D FORWARD -j ONESHARE_NOV6 2>/dev/null; do :; done
		ip6tables -t filter -F ONESHARE_NOV6 2>/dev/null
		ip6tables -t filter -X ONESHARE_NOV6 2>/dev/null
	fi
}

start_rules() {
	# 先清旧规则，保证幂等（fw3 reload 后旧链可能已随表刷新消失，忽略报错）
	stop_rules

	if ! command -v iptables >/dev/null 2>&1; then
		log "iptables 未安装，无法应用透明代理规则"
		return 1
	fi

	# ---- 1. 透明重定向（nat PREROUTING，只处理从 LAN 口进来的 IPv4）----
	if iptables -t nat -N ONESHARE_NAT 2>/dev/null; then
		# 内网/保留地址直连，不进代理（防打环、保留路由器管理面）
		iptables -t nat -A ONESHARE_NAT -d 10.0.0.0/8 -j RETURN
		iptables -t nat -A ONESHARE_NAT -d 127.0.0.0/8 -j RETURN
		iptables -t nat -A ONESHARE_NAT -d 169.254.0.0/16 -j RETURN
		iptables -t nat -A ONESHARE_NAT -d 172.16.0.0/12 -j RETURN
		iptables -t nat -A ONESHARE_NAT -d 192.168.0.0/16 -j RETURN
		iptables -t nat -A ONESHARE_NAT -d 224.0.0.0/4 -j RETURN
		# 其余 TCP 全部到 proxy 18080（HTTP 改写 / TLS 隧道由 proxy 自己分）
		iptables -t nat -A ONESHARE_NAT -p tcp -j REDIRECT --to-ports "$PROXY_PORT"
		# UDP：DNS / NTP / mDNS → deviceforge（与 config.json listen_ports 对应）
		iptables -t nat -A ONESHARE_NAT -p udp --dport 53 -j REDIRECT --to-ports "$DNS_PORT"
		iptables -t nat -A ONESHARE_NAT -p udp --dport 123 -j REDIRECT --to-ports "$NTP_PORT"
		iptables -t nat -A ONESHARE_NAT -p udp --dport 5353 -j REDIRECT --to-ports "$MDNS_PORT"
		iptables -t nat -I PREROUTING 1 -i "$LAN_IF" -j ONESHARE_NAT
	fi

	# ---- 2. TTL 归一化（mangle POSTROUTING）----
	# 发包设备 TTL 各不相同（手机 63/64、电脑 127/128），统一改写为基线 65，防共享检测。
	# 覆盖转发流量与路由器本机（proxy）发起的流量；LAN/lo/docker 出口不改。
	# TTL target 来自 iptables-mod-ipopt（内核 xt_HL）；缺失时跳过并在日志里提示。
	if iptables -t mangle -N ONESHARE_TTL 2>/dev/null; then
		iptables -t mangle -A ONESHARE_TTL -o "$LAN_IF" -j RETURN
		iptables -t mangle -A ONESHARE_TTL -o lo -j RETURN
		iptables -t mangle -A ONESHARE_TTL -o docker0 -j RETURN 2>/dev/null
		if ! iptables -t mangle -A ONESHARE_TTL -j TTL --ttl-set "$TTL_VALUE" 2>/dev/null; then
			log "TTL target 不可用：请执行 opkg update && opkg install iptables-mod-ipopt（TTL 归一化未生效）"
		fi
		iptables -t mangle -I POSTROUTING 1 -j ONESHARE_TTL
	fi

	# ---- 3. QUIC 逼 TCP（filter FORWARD：经非 LAN 出口的 UDP 443 丢弃）----
	# 若走 fw3 的 FORWARD 默认策略/offload，丢弃规则在 FORWARD 第一跳，先于状态放行判断。
	if iptables -t filter -N ONESHARE_QUIC 2>/dev/null; then
		iptables -t filter -A ONESHARE_QUIC -o "$LAN_IF" -j RETURN
		iptables -t filter -A ONESHARE_QUIC -p udp --dport 443 -j DROP
		iptables -t filter -I FORWARD 1 -j ONESHARE_QUIC
	fi

	# ---- 4. 丢弃 IPv6 转发（防手机用 IPv6 绕过代理直连）----
	if command -v ip6tables >/dev/null 2>&1 && ip6tables -t filter -N ONESHARE_NOV6 2>/dev/null; then
		ip6tables -t filter -A ONESHARE_NOV6 -j DROP
		ip6tables -t filter -I FORWARD 1 -j ONESHARE_NOV6
	fi
	sysctl -w net.ipv6.conf.all.forwarding=0 >/dev/null 2>&1 || true
	echo 0 > /proc/sys/net/ipv6/conf/all/forwarding 2>/dev/null || true
}

status_rules() {
	echo "== ONESHARE_NAT (nat) =="
	iptables -t nat -S ONESHARE_NAT 2>/dev/null || echo "(未加载)"
	echo "== ONESHARE_TTL (mangle) =="
	iptables -t mangle -S ONESHARE_TTL 2>/dev/null || echo "(未加载)"
	echo "== ONESHARE_QUIC (filter) =="
	iptables -t filter -S ONESHARE_QUIC 2>/dev/null || echo "(未加载)"
	echo "== ONESHARE_NOV6 (ip6tables) =="
	ip6tables -S ONESHARE_NOV6 2>/dev/null || echo "(未加载)"
}

case "$1" in
	stop) stop_rules ;;
	status) status_rules ;;
	start|restart|reload|"") start_rules ;;
	*) start_rules ;;
esac
exit 0
