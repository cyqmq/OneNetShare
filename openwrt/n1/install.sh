#!/bin/sh
# OneNetShare 手动安装（适用于 OpenWrt 25.12 / iStoreOS 25.x apk 版，也兼容 opkg 版）
# 用法：把 oneshare-files.tar.gz 和本脚本放同一目录，N1 上执行：
#   sh install.sh
# 可选：sh install.sh --force-config   （强制覆盖已有 config.json）

set -e

DIR="$(cd "$(dirname "$0")" && pwd)"
BUNDLE="$DIR/oneshare-files.tar.gz"
FORCE_CONFIG=0
[ "$1" = "--force-config" ] && FORCE_CONFIG=1

if [ ! -f "$BUNDLE" ]; then
	echo "错误：同目录下找不到 oneshare-files.tar.gz"
	exit 1
fi

echo "== OneNetShare 安装 =="

# 1. 停旧服务
if [ -x /etc/init.d/oneshare ]; then
	echo "[1/6] 停止旧服务..."
	/etc/init.d/oneshare stop 2>/dev/null || true
	/etc/init.d/oneshare disable 2>/dev/null || true
else
	echo "[1/6] 首次安装"
fi

# 2. 保留已有配置
if [ -f /etc/oneshare/config.json ] && [ "$FORCE_CONFIG" = "0" ]; then
	echo "[2/6] 备份已有配置（升级不覆盖）..."
	cp /etc/oneshare/config.json /tmp/oneshare-config.bak
else
	echo "[2/6] 使用默认配置（DNS=223.5.5.5,114.114.114.114；auth 占位待填）"
	rm -f /tmp/oneshare-config.bak
fi

# 3. 解包（覆盖到 /）
echo "[3/6] 解包文件到 / ..."
tar -xzf "$BUNDLE" -C /
chmod +x /usr/bin/oneshare-proxy /etc/init.d/oneshare

if [ -f /tmp/oneshare-config.bak ]; then
	cp /tmp/oneshare-config.bak /etc/oneshare/config.json
	rm -f /tmp/oneshare-config.bak
fi

# 4. 启用自启
echo "[4/6] 启用开机自启..."
/etc/init.d/oneshare enable

# 5. 应用 nft（fw4 自动 include /etc/nftables.d/*.nft）
echo "[5/6] 重载防火墙（nft：redirect + TTL 归一化 + QUIC 逼 TCP）..."
fw4 reload 2>/dev/null || true

# 6. 启动服务 + 清 LuCI 缓存
echo "[6/6] 启动服务 + 刷新 LuCI 菜单..."
/etc/init.d/oneshare restart
rm -rf /tmp/luci-indexcache /tmp/luci-modulecache 2>/dev/null || true
[ -x /etc/init.d/rpcd ] && /etc/init.d/rpcd restart 2>/dev/null || true
[ -x /etc/init.d/uhttpd ] && /etc/init.d/uhttpd restart 2>/dev/null || true

echo ""
echo "== 安装完成 =="
echo "管理页：http://<N1-IP>:18090/"
echo "LuCI 侧边栏：服务 → OneNetShare（如未出现请刷新/重新登录，或 Ctrl+F5）"
echo "健康检查：/usr/bin/oneshare-proxy -config /etc/oneshare/config.json -health"
echo "填自动登录：打开管理页 → 配置 → 填账号密码 → 保存 → 重启服务"
