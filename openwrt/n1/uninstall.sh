#!/bin/sh
# OneNetShare 手动卸载：停止服务 + 删所有安装文件 + 重载防火墙，恢复原状。
# 用法（N1 上）：sh uninstall.sh

echo "== OneNetShare 卸载 =="

if [ -x /etc/init.d/oneshare ]; then
	/etc/init.d/oneshare stop 2>/dev/null || true
	/etc/init.d/oneshare disable 2>/dev/null || true
fi

rm -f /usr/bin/oneshare-proxy
rm -f /etc/init.d/oneshare
rm -f /etc/nftables.d/oneshare-redirect.nft /etc/nftables.d/oneshare-ttl.nft /etc/nftables.d/oneshare-quic2tcp.nft
rm -f /www/luci-static/resources/view/oneshare.js
rm -f /usr/share/luci/menu.d/luci-app-oneshare.json
rm -f /usr/share/rpcd/acl.d/luci-app-oneshare.json
rm -f /etc/rc.d/*oneshare*
rm -rf /etc/oneshare /tmp/oneshare.log /tmp/oneshare-config.bak

fw4 reload 2>/dev/null || true
rm -rf /tmp/luci-indexcache /tmp/luci-modulecache 2>/dev/null || true
[ -x /etc/init.d/rpcd ] && /etc/init.d/rpcd restart 2>/dev/null || true
[ -x /etc/init.d/uhttpd ] && /etc/init.d/uhttpd restart 2>/dev/null || true

echo "已卸载。手机端记得把 Wi-Fi 改回自动获取（网关/DNS）。"
