# Redmi AX3000（OpenWrt 21.02.7 / ipq50xx-arm）部署 OneNetShare proxy

> 平台：Redmi AX3000（IPQ5018，**ARMv7 32 位**），固件 OpenWrt 21.02.7 r16847-f8282da11e
> （hzyitc QSDK 5.4 分支），包架构 `arm_cortex-a7_neon-vfpv4`，包管理器 **opkg**，
> 防火墙 **fw3 + iptables**（不是 22.03+ 的 fw4/nftables）。
>
> 本目录是这套平台的专用包：二进制 `GOARCH=arm GOARM=7`，透明重定向 / TTL 归一化 /
> QUIC 逼 TCP / 禁 IPv6 用 **iptables 独立链**实现（`oneshare-iptables.sh`），由 fw3
> include 在每次防火墙重载时自动重建；其余（proxy、deviceforge 防检测、esurfing 自动登录
> + 登录监控、健康检查、诊断导出、管理页 :18090）与 N1 版完全一致。

---

## 1. 交付文件

| 文件 | 说明 |
|---|---|
| `oneshare-proxy_1.0.0-r7_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk` | 安装包（opkg，v1.1.4） |
| `deploy.md` | 本文档 |

安装包内容：
- `/usr/bin/oneshare-proxy`（ARMv7 静态二进制，无 libc 依赖）
- `/etc/init.d/oneshare`（procd 服务：启动时关 IPv6 转发 + 调规则脚本 + 跑 proxy）
- `/etc/oneshare/config.json`（conffile：升级保留用户配置；auth 已开，账号待填）
- `/etc/oneshare/oneshare-iptables.sh`（iptables 规则脚本，start/stop/status）
- `/usr/lib/lua/luci/controller/oneshare.lua` + `view/oneshare.htm`（LuCI 21.02 Lua 页面）
- 钩子：`postinst`（注册 fw3 include + 重载防火墙 + 重启服务 + 清 LuCI 缓存）、
  `prerm`（停服务）、`postrm`（删 include 段 + 清 iptables 链 + 删配置/日志 + 重载防火墙）

依赖：仅 `libc`（fw3 系统默认已装 iptables）。
`iptables-mod-ipopt`（提供 TTL target）改为**可选推荐**：很多 21.02/QSDK 定制固件的软件源里没有
这个内核模块包，若写成硬依赖 opkg 会直接拒装（报 `cannot find dependency iptables-mod-ipopt`
和误导性的 `incompatible with the architectures configured`）。装得上就装，装不上不影响包本体安装，
仅 TTL 归一化一项失效（健康检查 `ipt_ttl` 会 WARN）。

---

## 2. 安装

```sh
# 电脑 → 路由器
scp oneshare-proxy_1.0.0-r7_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk root@192.168.x.1:/tmp/

# 路由器上：直接装包本体（硬依赖只有 libc）
opkg install /tmp/oneshare-proxy_1.0.0-r7_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk

# 可选：若软件源可用，再补装 TTL target 模块（让 TTL 归一化生效）
opkg update && opkg install iptables-mod-ipopt
/etc/init.d/oneshare restart
```

- `iptables-mod-ipopt` 装不上（QSDK 定制内核/源里没有，常见）不影响包本体：
  TTL 一项会 WARN，UA/headers/DNS/QUIC/IPv6/透明代理仍生效。装好 ipopt 后
  `/etc/init.d/oneshare restart`（或防火墙 reload）会自动补齐 TTL 规则。
- 如确遇架构不匹配（`opkg print-architecture` 查看本机实际架构，AX3000 应为
  `arm_cortex-a7_neon-vfpv4`），可强制安装：
  `opkg install --force-architecture /tmp/oneshare-proxy_1.0.0-r7_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk`。

安装后 `postinst` 会自动：写 `/etc/config/firewall` 的 `firewall.oneshare` include 段
→ 重载防火墙 → 启动服务 → 清 LuCI 缓存。

---

## 3. 填校园网账号（自动登录）

```sh
vi /etc/oneshare/config.json     # 填 auth.username / auth.password（auth.enabled 已为 true）
/etc/init.d/oneshare restart
```

或直接打开管理页 `http://<路由器IP>:18090/` → 配置 → 填账号密码 → 保存 → 重启服务。

---

## 4. 验证

```sh
# 健康检查（预期：ipt_redirect / ipt_ttl / ipt_quic / ipv6_forward / auth_login 等 PASS）
/usr/bin/oneshare-proxy -config /etc/oneshare/config.json -health

# 看规则链
/etc/oneshare/oneshare-iptables.sh status

# 服务/日志/状态
/etc/init.d/oneshare status
tail -f /tmp/oneshare.log
curl http://127.0.0.1:18089/status       # auth_state=logged_in login_ok=true ...

# 导出诊断包（healthcheck.txt / config.json / auth-status.json / proxy.log / system.txt）
/usr/bin/oneshare-proxy -config /etc/oneshare/config.json -export-diag /tmp/oneshare-diag.zip
```

管理页：`http://<路由器IP>:18090/`（顶部有「自动登录状态」卡片，5 秒刷新；含自动登录/DNS 配置表单、
「导出诊断包 (zip)」按钮、重启服务按钮）。
LuCI 侧边栏：**服务 → OneNetShare**（r7 起页面内嵌 `:18090` 管理页，自动登录状态/配置、导出诊断包、
重启服务都在里面；下方「纯文本备选视图」可展开看运行状态/健康检查/日志/配置；内嵌被拦截时页面顶部有
「新窗口打开管理页」链接）。

> 若 LuCI 页内嵌区域空白：确认 proxy 在运行（`/etc/init.d/oneshare status`）且 `:18090` 在监听
> （`netstat -lntp | grep 18090`）；也可直接浏览器打开 `http://<路由器IP>:18090/`。

手机连上路由器的 Wi-Fi（或 LAN 口）即可：全部 TCP 被重定向到 proxy 18080
（明文 HTTP 改写 UA/headers；TLS 原样隧道透传），UDP 53/123/5353 交给 deviceforge，
UDP 443 丢弃逼回 TCP，IPv6 转发被丢弃。

---

## 5. 健康检查项（Linux 通用 + iptables 版）

| 项 | 含义 |
|---|---|
| `mode/enabled/listen_http/proxy_listen` | proxy 配置与监听 |
| `dns_upstream/dns_resolve/upstream_reach` | DNS 上游（非 1.1.1.1）与实际解析/连通 |
| `default_route` | WAN 默认路由与出口 IPv4（无 WAN 直接 FAIL） |
| `auth` / `auth_login` | 自动登录配置 / 登录结果判定（已登录成功 / 登录失败原因 / 离线…） |
| `deviceforge` | 防检测开关（headers/DNS/NTP/captive） |
| `ipt_redirect` | `ONESHARE_NAT`（nat PREROUTING）REDIRECT → 18080 且已挂跳转 |
| `ipt_ttl` | `ONESHARE_TTL`（mangle POSTROUTING）TTL target 且已挂跳转 |
| `ipt_quic` | `ONESHARE_QUIC`（filter FORWARD）drop udp 443 且已挂跳转 |
| `ipv6_forward` | IPv6 转发已关，或被 `ONESHARE_NOV6` 丢弃 |
| `system` | 非 Linux 时提示 |

> 22.03+ / fw4 设备（N1）仍显示 `nft_redirect` / `nft_ttl` / `nft_quic` / `nft_include`，
> 健康检查会按实际使用的防火墙后端自动选择对应检查。

---

## 6. 升级 / 卸载

```sh
# 升级：配置是 conffile，opkg 会保留 /etc/oneshare/config.json
opkg install /tmp/oneshare-proxy_<新版本>_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk

# 卸载（恢复原状：删 include 段 + 清 iptables 链 + 重载防火墙 + 删配置/日志/LuCI 缓存）
opkg remove oneshare-proxy
```

卸载后路由器即恢复为未装前的状态（手机直连校园网，原始 NAT/防火墙行为）。

---

## 7. 注意 / 排错

1. **WAN 接口不硬编码**：TTL/QUIC 规则对「非 br-lan / 非 lo / 非 docker0 的出口」生效，
   无论 WAN 叫 `eth0`、`wan` 还是 `pppoe-wan` 都适配；LAN 侧固定 `br-lan`
   （若你的 LAN 网桥不叫 br-lan，可在 `oneshare-iptables.sh` 顶部改 `ONESHARE_LAN_IF`）。
2. **TTL 基线 65**：与 N1 一致（按你校园网实测，普通宽带/热点上游 65）。要改：
   `ONESHARE_TTL=66` 写进脚本顶部。
3. **规则被清**：若手动执行过 `iptables -F` 或防火墙重载异常，执行
   `/etc/init.d/firewall reload` 或 `/etc/init.d/oneshare restart` 即可重建。
4. **防火墙重载后**：fw3 会调用 `/etc/config/firewall` 里的 `firewall.oneshare` include 段
   → 自动执行 `oneshare-iptables.sh start` 重建三条链；`uci show firewall.oneshare` 可确认。
5. **dnsmasq 冲突**：proxy 的 deviceforge 监听 18053/18123/23353，不占用 53/123；
   路由器自带 dnsmasq 照常工作。
6. **关闭 Flow Offloading**：OpenWrt 21.02 的「网络 → 防火墙 → 常规设置」里若有
   **软件/硬件流量分载（Software/Hardware flow offloading）**请取消勾选并保存应用。
   分载启用后，已建立连接的转发包会绕过 iptables `FORWARD` / `POSTROUTING`，
   导致 TTL 归一化与 QUIC 丢包对分载流量不生效（透明代理重定向在 nat 表首包仍生效，
   但 TTL/QUIC 是防共享检测的关键）。保存防火墙设置会触发 reload → fw3 include 自动重建本插件链。
7. **N1 与 AX3000 装混**：N1 是 `oneshare-proxy_1.0.0-rN_istoreos25.12_fw4-nftables.apk`（apk / aarch64 / nftables），
   AX3000 是 `oneshare-proxy_1.0.0-rN_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk`（opkg / ARMv7 / iptables），
   不要互装。
8. **LuCI 后台全部 500 / `attempt to index upvalue 'fs' (a nil value)` 或
   `attempt to call upvalue 'file_exists' (a nil value)`**（r5 及更早版本）：
   根因是 OpenWrt 21.02 LuCI 的 `dispatcher.createindex()` 会把各控制器 `index()` 函数用
   `string.dump()` 序列化成字节码缓存到 `/tmp/luci-indexcache.*.lua`，下次请求
   `loadfile` 还原后 **upvalue（控制器文件顶部的 local，如 `fs`、`file_exists`、`BIN`）全部变成 nil**，
   于是 `createtree` 构建菜单时对所有 LuCI 页面报错。
   r6 起 `index()` 只访问全局（`entry` / `call` / `_` / `io`），不引用任何模块 local（控制器也不再用
   `nixio.fs`），已验证 `index` 原型 upvalue 数为 0。升级到 r6 即可恢复：`opkg install` 新 ipk
   （postinst 会自动清 `/tmp/luci-indexcache*`；若还报错，手动 `rm -f /tmp/luci-indexcache*` 再刷新）。
