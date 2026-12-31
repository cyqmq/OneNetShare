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
| `oneshare-proxy_1.0.0-r9_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk` | 安装包（opkg，v1.1.4） |
| `deploy.md` | 本文档 |

安装包内容：
- `/usr/bin/oneshare-proxy`（ARMv7 静态二进制，无 libc 依赖）
- `/etc/init.d/oneshare`（procd 服务：启动时关 IPv6 转发 + 调规则脚本 + 跑 proxy）
- `/etc/oneshare/config.json`（conffile：升级保留用户配置；auth 已开，账号待填）
- `/etc/oneshare/oneshare-iptables.sh`（iptables 规则脚本，start/stop/status）
- `/usr/lib/lua/luci/controller/oneshare.lua` + `view/oneshare.htm`（LuCI 21.02 Lua 页面）
- 钩子：`postinst`（注册 fw3 include + 重载防火墙 + 重启服务 + 清 LuCI 缓存）、
  `prerm`（停服务）、`postrm`（删 include 段 + 清 iptables 链 + 删配置/日志 + 重载防火墙；
  多线时还会删 `osdev_*`/`osline_*` 网络段、从防火墙 wan 区域移除虚拟 WAN 并重载网络/防火墙）

依赖：仅 `libc`（fw3 系统默认已装 iptables）。
`iptables-mod-ipopt`（提供 TTL target）改为**可选推荐**：很多 21.02/QSDK 定制固件的软件源里没有
这个内核模块包，若写成硬依赖 opkg 会直接拒装（报 `cannot find dependency iptables-mod-ipopt`
和误导性的 `incompatible with the architectures configured`）。装得上就装，装不上不影响包本体安装，
仅 TTL 归一化一项失效（健康检查 `ipt_ttl` 会 WARN）。

---

## 2. 安装

```sh
# 电脑 → 路由器
scp oneshare-proxy_1.0.0-r9_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk root@192.168.x.1:/tmp/

# 路由器上：直接装包本体（硬依赖只有 libc）
opkg install /tmp/oneshare-proxy_1.0.0-r9_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk

# 可选：若软件源可用，再补装 TTL target 模块（让 TTL 归一化生效）
opkg update && opkg install iptables-mod-ipopt
/etc/init.d/oneshare restart
```

- `iptables-mod-ipopt` 装不上（QSDK 定制内核/源里没有，常见）不影响包本体：
  TTL 一项会 WARN，UA/headers/DNS/QUIC/IPv6/透明代理仍生效。装好 ipopt 后
  `/etc/init.d/oneshare restart`（或防火墙 reload）会自动补齐 TTL 规则。
- 如确遇架构不匹配（`opkg print-architecture` 查看本机实际架构，AX3000 应为
  `arm_cortex-a7_neon-vfpv4`），可强制安装：
  `opkg install --force-architecture /tmp/oneshare-proxy_1.0.0-r9_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk`。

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

## 4.5 多线带宽叠加：一账号双终端 / 多账号多拨（r8 新增）

适用场景：校园网**一账户可同时在线两个终端**，每个终端限速 20Mbps；AX3000 的 WAN/LAN 都是千兆口。

原理：在同一个物理 WAN 上用 **macvlan** 虚拟出第二个 WAN（不同 MAC → 各自 DHCP 拿到独立 IP → 学校视为第二台终端），
每条线路各自跑一套 esurfing 自动认证 + 心跳（默认沿用同一账号 = 一账号双终端，也可配置多账号），
proxy 对每一条**新 TCP 出站连接**按权重（`weighted_rr` 平滑加权轮询）轮流用 `SO_BINDTODEVICE` 绑到不同线路，
实现**连接级**负载均衡 / 带宽叠加：多线程下载、多文件、多标签页并发可以接近 2×20M；
**单条 TCP 连接**仍只走一条线，受单终端 20M 限速，单线程下载不会叠加。

### 4.5.1 先装依赖（AX3000 21.02）

```sh
opkg update
opkg install kmod-macvlan ip-full
# 确认内核支持 macvlan（有输出即可；没有则依赖安装失败时看下面的备选）
lsmod | grep macvlan || modprobe macvlan
```

> 若软件源里没有 `kmod-macvlan` / `ip-full`：本包依然能装；自动建接口会失败并写日志
> （`logread | grep multiline-setup`），此时可按 4.5.4 手动建 `wan2` 并把 `"setup_macvlan": false`。
> 也可退用「方案 A」：AX3000 改双 WAN 口（WAN + 一个 LAN 改 WAN）或用两台路由器 + mwan3。

### 4.5.2 最简配置（同一账号双终端）

1. 先确认物理 WAN 设备名：`ip route | grep default`（AX3000 常见 `eth0.2` 或 `wan`；配置写 `wan` 时程序会自动解析成默认路由设备）。
2. 编辑 `/etc/oneshare/config.json`（已填好 `auth.username` / `auth.password`），把 `multiline` 改成：

```json
"multiline": {
  "enabled": true,
  "setup_macvlan": true,
  "parent_interface": "wan",
  "virtual_interfaces": ["wan2"],
  "macvlan_mode": "bridge",
  "strategy": "weighted_rr",
  "require_auth": true,
  "weights": {}
}
```

3. 重启服务：`/etc/init.d/oneshare restart`
   - 程序自动用 `uci` 写入 `osdev_wan2`（macvlan 设备，MAC 由父口派生、本地管理地址）与 `osline_wan2`
     （DHCP、metric 20、peerdns=0），把 `wan2` 加入防火墙 `wan` 区域（NAT/masquerade 与转发才会覆盖它），
     然后 `/etc/init.d/network reload` 拉起接口并取 IP；
   - 认证线路自动派生为两条：物理 WAN（`wan`，自动解析为实际设备）+ `wan2`，都继承顶层 `auth.username/password`，
     各自独立会话/心跳/状态文件；
   - 已存在且已有 IPv4 的虚拟接口会跳过重建（重复重启服务不会反复重载网络）。
   - 开机/重启时服务可能早于网络就绪：r9 起启动会先等默认路由出现（最多 60s），再建虚拟 WAN 并等其拿到 IPv4（最多 45s）；
     逻辑接口名 `wan` 会通过 UCI（`network.wan.device/ifname`）解析成真实设备名；某条线的认证 worker 若因接口暂未就绪而退出，
     会每 3s 自动重试，网络恢复后多线自动恢复，不需要手动重启服务。

也可以直接打开管理页 `http://<路由器IP>:18090/` →「配置」区：把「多线聚合开关」设为启用、虚拟 WAN 填 `wan2`，保存后点「重启服务」。

### 4.5.3 多账号 / 自定义线路与权重

`auth.lines` 可显式列出每条线（每行可单独账号密码；不填账号/密码则继承顶层 `auth.*`）：

```json
"auth": {
  "enabled": true,
  "provider": "esurfing",
  "username": "默认账号",
  "password": "默认密码",
  "lines": [
    { "name": "line1", "bind_interface": "eth0.2", "weight": 1 },
    { "name": "line2", "bind_interface": "wan2",   "weight": 1 }
  ]
}
```

- `bind_interface` 用真实接口名；多账号就把各自的 `username` / `password` 写进对应行（`weight` 按带宽比例，如 2 比 1）。
- 只写一条重点：**同一账号双终端不需要写 `auth.lines`**——`multiline.enabled=true` 且 `auth.lines` 为空时，
  自动按 `parent_interface`（实际解析为默认路由设备）+ `virtual_interfaces` 派生两条线并继承顶层账号密码。
- 管理页的「认证线路」文本框格式：`名称|接口|账号|密码|权重`（每行一条；密码填 `***` 或留空表示不修改/继承）。

### 4.5.4 手动创建虚拟 WAN（`setup_macvlan: false` 或自动创建失败时）

```sh
# 把下面的 eth0.2 换成 `ip route | grep default` 看到的物理 WAN 设备名；MAC 用本地管理地址即可
uci set network.osdev_wan2=device
uci set network.osdev_wan2.type=macvlan
uci set network.osdev_wan2.ifname=eth0.2
uci set network.osdev_wan2.name=wan2
uci set network.osdev_wan2.mode=bridge
uci set network.osdev_wan2.macaddr=02:11:22:33:44:55
uci set network.osline_wan2=interface
uci set network.osline_wan2.proto=dhcp
uci set network.osline_wan2.ifname=wan2
uci set network.osline_wan2.metric=20
uci set network.osline_wan2.peerdns=0
uci set network.osline_wan2.defaultroute=1
uci commit network
# 先 `uci show firewall | grep "name='wan'"` 确认 wan 区域的 @zone[N] 编号
uci add_list firewall.@zone[1].network=wan2
uci commit firewall
/etc/init.d/network reload
/etc/init.d/firewall reload
```

（AX3000 21.02 用 `option ifname`；22.03+ 的 netifd 改为 `option device`。）
自动创建流程也可单独触发（要求 `setup_macvlan: true`，不会启动/重启服务）：
`/usr/bin/oneshare-proxy -config /etc/oneshare/config.json -multiline-setup start`
（清理：同一命令把 `start` 换成 `stop`）。

### 4.5.5 验证

```sh
# 1) 虚拟接口存在、有独立 MAC/IP，且默认路由有两条（metric 10 与 20）
ip -d link show wan2
ip addr show wan2
ip -4 route show default
# 2) uci 与防火墙区域
uci show network | grep -E 'osdev_|osline_'
uci show firewall | grep -E 'network=.*wan2'
# 3) 每条线路认证状态（应看到两条 auth_line=... 且 logged_in=true）
/usr/bin/oneshare-proxy -config /etc/oneshare/config.json -health | grep -E 'multiline|auth_line|auth_login'
curl -s http://127.0.0.1:18090/api/auth
curl -s http://127.0.0.1:18090/api/multiline
curl -s http://127.0.0.1:18089/status | grep -E 'auth_line=|multiline'
# 4) 日志
logread | grep -E 'multiline|line:' | tail
# 5) 叠加效果（在连路由器的电脑上对比单连接/多连接下载）
curl -L -o /dev/null https://<大文件URL>                # 单线程：约 20M（受单终端限速）
aria2c -x16 -s16 -k1M https://<大文件URL>              # 多连接：明显高于 20M（接近 40M）
# 管理页「多线聚合」卡片可看每条线 conns / active / ↑↓ 字节数；均衡时两条线都有流量
```

### 4.5.6 注意 / 风险

- **单连接不叠加**：一条 TCP 连接只绑一条线，单线程下载仍约 20M；叠加需要多连接（多线程下载、多标签、多应用并发）。
- 学校若限制「同一账号同时在线终端数 = 1」或按 MAC 绑定：第二条线会认证失败，
  `require_auth=true`（默认）下不会把流量分给失败线路，原单线照常工作，不会比原来更差。
- 学校按 IP / MAC 计终端时，macvlan 子接口有独立 MAC 与独立 DHCP IP，通常会被算作第二台终端。
- 下线/卸载：`postrm` 会自动删除 `osdev_*` / `osline_*` 配置段、从防火墙区域移除 `wan2`、重载网络与防火墙；
  也可在卸载前手动执行 `/usr/bin/oneshare-proxy -config /etc/oneshare/config.json -multiline-setup stop`。
- 健康检查新增 `multiline`（逐线 IPv4 / 默认路由 / 登录是否就绪）与 `auth_line_<名称>`（逐线登录判定）；
  诊断包新增 `auth-lines.json`、`multiline.json`、`lines/oneshare-auth-state-*.json`，`system.txt` 含 `ip -d link`、`ip rule`、`/etc/config/network`。

---

## 5. 健康检查项（Linux 通用 + iptables 版）

| 项 | 含义 |
|---|---|
| `mode/enabled/listen_http/proxy_listen` | proxy 配置与监听 |
| `dns_upstream/dns_resolve/upstream_reach` | DNS 上游（非 1.1.1.1）与实际解析/连通 |
| `default_route` | WAN 默认路由与出口 IPv4（无 WAN 直接 FAIL） |
| `auth` / `auth_login` | 自动登录配置 / 登录结果判定（已登录成功 / 登录失败原因 / 离线…） |
| `auth_line_<名称>` | 多线/多账号时每条线路的登录判定（`[PASS]` 已登录 / `[FAIL]` 登录失败 / `[WARN]` …） |
| `multiline` / `multiline_<接口>` | 多线聚合：各线 IPv4 / 默认路由 / 登录是否就绪；虚拟接口是否已创建；未启用时显示 INFO |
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
