# 斐讯 N1 部署 OneNetShare proxy（redirect 透明代理 + 防检测）

> N1（aarch64，单口，无 Wi-Fi，已刷 iStoreOS）跑 **OneNetShare proxy**（`linux/arm64`），
> `mode=redirect` 透明代理：手机流量经 nft REDIRECT 到 proxy 18080，proxy 用
> SO_ORIGINAL_DST 拿原目标、代连上游、出口做防检测（UA/headers/TTL/QUIC 逼 TCP）。
> 不依赖 OpenClash（OpenClash 做不了 UA/headers 伪造；本 proxy 专为防检测设计）。

---

## 1. 前置：N1 旁路由已配好

按 `../N1-iStoreOS.md`：N1 网口接主路由 LAN，iStoreOS 网络向导「配置为旁路由」
（LAN IP=主路由同网段，网关=主路由 IP，**关 DHCP**）。手机连主路由 Wi-Fi 暂不指网关
（等 proxy 起来再指）。

---

## 2. 拷贝二进制 + 配置

```sh
# 在 N1 上（或 scp 从电脑）：
mkdir -p /opt/oneshare
# 把 hotspot-proxy-linux-arm64 传上来：
scp hotspot-proxy-linux-arm64 root@<N1-IP>:/opt/oneshare/oneshare-proxy
scp openwrt/n1/config.json root@<N1-IP>:/opt/oneshare/config.json
scp openwrt/n1/redirect.nft root@<N1-IP>:/etc/nftables.d/oneshare-redirect.nft

# 进 N1：
chmod +x /opt/oneshare/oneshare-proxy
```

## 3. 启动 proxy + 应用重定向

```sh
# 应用 nft 重定向（fw4 重载，或直接 nft -f）：
fw4 reload
# （验证）nft list ruleset | grep oneshare_redirect

# 启动 proxy（前台看日志，或 nohup 后台）：
cd /opt/oneshare
HOTSPOT_PROXY_LOG_FILE=/tmp/oneshare.log ./oneshare-proxy -config /opt/oneshare/config.json
# 后台：nohup ./oneshare-proxy -config /opt/oneshare/config.json >/tmp/oneshare.log 2>&1 &
```

## 4. 手机接入

- 手机连**主路由 Wi-Fi** → 静态 IP：网关+DNS=**N1 IP**（如 192.168.31.2），关手机 IPv6。
- 测：`curl -k https://connect.rom.miui.com/generate_204`（应 204）、`curl -I https://www.baidu.com`。

## 5. 验证（N1 上）

```sh
# 看 proxy 日志（确认监听到、无报错、有连接）：
cat /tmp/oneshare.log
# 看被重定向的流量（conntrack）：
conntrack -L | grep 18080 | head
# TTL 检查（手机→公网包 TTL 应为 65）：
tcpdump -i br-lan -n 'tcp[tcpflags] & tcp-syn != 0' -c 5   # 看 TTL
```

## 6. 开机自启（可选）

```sh
cat > /etc/init.d/oneshare <<'EOF'
#!/bin/sh /etc/rc.common
START=95
STOP=10
start() { /opt/oneshare/oneshare-proxy -config /opt/oneshare/config.json >/tmp/oneshare.log 2>&1 & }
stop()  { killall oneshare-proxy 2>/dev/null; }
restart(){ stop; sleep 1; start; }
EOF
chmod +x /etc/init.d/oneshare
/etc/init.d/oneshare enable
```

## 7. 注意

1. **接口名**：N1 单口旁路由 = `br-lan`（redirect.nft 已用）；若多口/其他，改 `iifname`。
2. **端口映射**：nft 端口（18080/18053/18123/18443/23353）必须与 config.json 一致。
3. **TTL 归一化**：另用 `../anti-detect-setup.sh br-lan`（nft TTL 规则）——防共享检测
   （本 proxy 只做应用层 UA/headers 伪造 + QUIC 逼 TCP；TTL 在防火墙层）。
4. **QUIC 逼 TCP**：deviceforge 处理 UDP 443（映射到 18443）；若仍走 QUIC 可加
   `nft drop udp dport 443`（`../anti-detect-setup.sh` 已含）。
5. **关 IPv6**：手机关 IPv6（防绕过旁路由直连）；N1 LuCI 删 WAN6。
6. **上游**：proxy 直连校园网 WAN（N1 经主路由出网）。若需远程节点，另装 OpenClash 做
   节点、proxy 出口仍做防检测（混合），或 proxy 本身支持 socks 上游（看 config/auth）。
7. **日志**：`/tmp/oneshare.log`（重启清空；要持久可改 config.json log.file）。

---

## 7.4 ✅ OpenWrt 25.12 / iStoreOS 25.x（apk 版）——装 `.apk`（首选）

25.12 起包管理器是 **apk v3（ADB 二进制格式）**，ipk 装不上。已提供 **apk 包**：
`oneshare-proxy_1.0.0-r4_istoreos25.12_fw4-nftables.apk`（aarch64_cortex-a53，含二进制 + init + 配置 + 3 条 nft +
25.x LuCI 页面 + 维护脚本）。

```sh
scp oneshare-proxy_1.0.0-r4_istoreos25.12_fw4-nftables.apk root@<N1-IP>:/tmp/
# N1 上（未签名包必须 --allow-untrusted；--no-network 避免离线时卡在拉索引）：
apk add --allow-untrusted --no-network /tmp/oneshare-proxy_1.0.0-r4_istoreos25.12_fw4-nftables.apk
# 若提示依赖 libc 无法解析（极少见）：apk add --allow-untrusted /tmp/oneshare-proxy_1.0.0-r4_istoreos25.12_fw4-nftables.apk
```

装完自动：启用自启 → 重载 fw4 → 启动服务 → 刷新 LuCI。管理页 `http://<N1-IP>:18090/`，
侧边栏「服务 → OneNetShare」。

- 升级：装新 apk 即可（`pre-upgrade` 备份配置、`post-upgrade` 恢复配置并重启）。
- 卸载：`apk del oneshare-proxy`（`pre-deinstall` 停服务、`post-deinstall` 重载 fw4 + 清残留）。
- 校验架构：`cat /etc/apk/arch`（N1 应为 `aarch64_cortex-a53`；不符可重打包：
  `go -C tools/apkbuild run . -bin ../../proxy/build/hotspot-proxy-linux-arm64 -n1 ../../openwrt/n1 -arch <arch>`）。
- 打包器：`tools/apkbuild`（Go 独立模块，用 `github.com/M0Rf30/pkgformat/apk/adb` 写
  APKv3 ADB，无需 Linux/Docker/SDK）。
- 代理数据面（redirect 模式）：nft 把 br-lan 全部 TCP 重定向到 18080；首字节为 HTTP 方法
  大写字母才按明文 HTTP 解析改写（UA/headers 伪造），TLS（0x16）/其它二进制 TCP 按原始
  隧道透传到 SO_ORIGINAL_DST 原目标（不再把 TLS 当 HTTP 解析报 `无效请求行` 断流）。

## 7.5 备选：手动安装包（不想用 apk / apk 不兼容时）

25.12 起包管理器从 opkg 切到 **apk v3**（ADB 格式），**ipk 装不上**（报 `file format is
invalid or inconsistent`）；且 LuCI 改为 **ucode + JS**，旧 Lua 页面也不加载。
适配方案（随 `rpc` 版本提供）：

```sh
# 在电脑上把 3 个文件传到 N1 /tmp/：
#   oneshare-files.tar.gz、install.sh、uninstall.sh
cd /tmp && chmod +x install.sh uninstall.sh && sh install.sh
```

- 包内容（USTAR tar.gz，busybox tar 可解）：`/usr/bin/oneshare-proxy`、`/etc/init.d/oneshare`、
  `/etc/oneshare/config.json`、`/etc/nftables.d/oneshare-{redirect,ttl,quic2tcp}.nft`、
  25.12 LuCI 文件（`www/luci-static/resources/view/oneshare.js`、`usr/share/luci/menu.d/luci-app-oneshare.json`、
  `usr/share/rpcd/acl.d/luci-app-oneshare.json`）。
- **管理 UI 双入口**：
  1. **内置管理页** `http://<N1-IP>:18090/`（Go 服务自带，不依赖 LuCI 版本）：健康检查 / 日志 /
     配置表单（自动登录账号密码、DNS 上游）/ 重启服务 / 导出诊断包 zip。
  2. **iStoreOS 侧边栏「服务 → OneNetShare」**（25.x JS 页面）→ 内嵌上述管理页。
- 升级默认保留已有 `/etc/oneshare/config.json`；`sh install.sh --force-config` 强制用默认配置。
- 卸载：`sh uninstall.sh`（停服务、删全部文件、fw4 reload、清 LuCI 缓存）。

## 8. ipk 安装（仅 OpenWrt 22.03–24.10 opkg 版）

```sh
# 拷贝 ipk 到 N1：
scp oneshare-proxy_1.0.0_aarch64_cortex-a53.ipk root@<N1-IP>:/tmp/
# N1 上：
opkg install /tmp/oneshare-proxy_1.0.0_aarch64_cortex-a53.ipk
```
ipk 自动装：`/usr/bin/oneshare-proxy` + `/etc/init.d/oneshare`（procd 自启）+
`/etc/oneshare/config.json` + `/etc/nftables.d/oneshare-{redirect,ttl,quic2tcp}.nft`；
postinst 自动 `enable` + `restart`。`fw4 reload` 使 nft 生效。

> 架构：ipk 默认 `aarch64_cortex-a53`（N1/S905）。若 opkg 报架构不匹配，改 `-arch aarch64_generic` 重新打包
> （`go run ./proxy/cmd/ipk-build -arch ...`）。

---

## 9. 健康检查（新增）

```sh
/usr/bin/oneshare-proxy -config /etc/oneshare/config.json -health
```
检查项：mode/enabled/listen、proxy 端口是否在听、DNS 上游（非 1.1.1.1）、DNS 实际解析、
上游连通、**default_route（WAN 出口 IPv4/默认路由，缺失会明确 FAIL）**、auth 配置、
**auth_login（自动登录结果判定）**、deviceforge 防检测开关、nft 重定向/TTL/QUIC 规则、IPv6 转发。
输出 `[PASS]/[WARN]/[FAIL]` + 汇总（FAIL>0 提示修复）。

`auth_login` 判读：
- `[PASS] 已登录成功`：最近认证/会话恢复成功，且心跳正常（显示 user_ip、认证时间、最近心跳）。
- `[PASS] 网络在线（未由本机登录）`：探测 204 网络已通但未触发本机认证（可能其他设备认证/无需认证）。
- `[FAIL] 登录失败`：显示具体错误（密码错/缺少 redirect/network unreachable…）+ 失败次数。
- `[FAIL] 未登录（离线）`：网络检查连续失败或心跳连续 3 次失败（会话失效）。
- `[WARN] 已登录但心跳异常` / `状态过期（proxy 可能已停）` / `启动中`。
健康检查 CLI 是独立进程，读 `/tmp/oneshare-auth-state.json`（proxy 运行时写入）。

## 10. 导出诊断包（新增）

```sh
/usr/bin/oneshare-proxy -config /etc/oneshare/config.json -export-diag
# 或指定路径：-export-diag /tmp/oneshare-diag.zip
```
生成 zip：`healthcheck.txt`（健康检查）+ `config.json`（密码已打码）+ `auth-status.json`
（自动登录监控状态/最近事件）+ `proxy.log` + `system.txt`（uname/ip addr/ip route/nft ruleset/IPv6 转发）。
发回即可判读。

## 11. 自动登录（auth）与登录监控

`config.json` 的 `auth.enabled=true`（N1 默认配置已开）、`provider="esurfing"`；
**填入 `auth.username` / `auth.password` 即生效**（填了才跑，空则跳过）。

**登录判定（Monitor）**：esurfing 客户端把生命周期事件结构化上报给 `internal/auth.Monitor`：
- `login_ok=true`：认证成功（新登录或会话恢复成功，服务端返回 keep-url）→ 进入心跳保活；
  每次心跳成功刷新「最近心跳」，连续 3 次心跳失败判定会话失效（离线）并触发重认证。
- 认证失败记录 `last_auth_error`（如密码错误/缺少 redirect/network unreachable）与累计次数，
  进入指数退避重试；网络恢复（204/302）后自动重新认证。
- 阶段 `phase`：`disabled` / `not_configured` / `starting` / `online`（已登录）/
  `online_unmanaged`（网络在线但非本机登录）/ `auth_in_progress` / `auth_failed` / `offline` / `stopped`。

**在哪看**：
- 内置管理页 `http://<N1-IP>:18090/` 顶部「自动登录状态」卡片（徽章：已登录成功/登录失败/…，
  每 5 秒自动刷新；显示 user_ip、最近成功/尝试时间、心跳、错误原因、最近事件）。
- 接口：`GET /api/auth`（JSON：`snapshot` + `verdict`）、`/api/health` 的 `auth_login` 项。
- `GET http://127.0.0.1:18089/status`：`auth_state=… login_ok=… phase=… last_err=…`。
- 状态文件：`/tmp/oneshare-auth-state.json`（tmpfs，重启清空；供 `-health`/诊断包读取）。
- 日志：`[auth:<level>]`（`[auth:ok] 认证成功 user_ip=…`、`[auth:error] auth failed: …`、
  `[auth:warn] send heartbeat error: …`）。

## 12. 默认配置（开箱即用）

- DNS 上游默认 **223.5.5.5 / 114.114.114.114**（不再回落 1.1.1.1）
- `mode=redirect`、`listen_http=0.0.0.0:18080`、`tun.enabled=false`
- 防检测：`deviceforge.enabled=true`（headers/DNS/NTP/captive）、`monitor.enabled=true`
- `auth.enabled=true`（provider=esurfing，填账号密码即启用）
