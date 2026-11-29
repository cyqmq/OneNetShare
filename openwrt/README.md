# OpenWrt TTL / Hop Limit 归一化

## 问题背景

不同操作系统发出的 IP 包初始 TTL 不同（Linux/Android 为 64，Windows 为 128）。每经过一台路由器 TTL 减 1，因此从热点网关出口观察，会同时出现 **63** 和 **127** 两种值。这种"跳变"可被用于识别背后有多台设备/NAT。

方案在 **出口（POSTROUTING）统一重置为固定 TTL**，IPv4 用 `--ttl-set`，IPv6 用 `--hl-set` / `hoplimit set`，消除 64/63、128/127 差异。

> 当前默认策略是“先验证校园网是否可识别”：UCI `enabled='0'`，不自动加载 nftables include，也不在首次启动时应用 TTL 归一化。确认需要收敛 TTL 后再手动启用；IPK 内仅附带 `50-ttl-normalize.nft.example` 示例。

## 文件说明

| 文件 | 用途 |
|------|------|
| `ttl-normalize.sh` | 主脚本，自动检测 fw3(iptables) / fw4(nftables)，支持 start/stop/restart/status |
| `ttl-normalize.nft` | 独立 nftables 规则集（`nft -f` 直接加载，不依赖 fw4） |
| `etc/nftables.d/50-ttl-normalize.nft` | fw4 静态 include 片段（持久化，随 fw4 reload 生效） |
| `etc/uci-defaults/99-ttl-normalize` | 首次启动写入 UCI 默认配置（TTL=64，禁用为 0） |

## iStoreOS 适配

iStoreOS 是 OpenWrt 衍生系统，部署脚本沿用 UCI/procd/iptables 体系，但新版可能使用 fw4/nftables。部署前先执行：

```sh
sh setup-openwrt.sh platform
```

输出会显示系统版本、内核、架构、防火墙后端、实际使用的 `iptables` 命令、LAN 段、TUN 与 python3 状态。推荐选择：

| 设备架构 | Release 资产 |
|----------|--------------|
| x86 / i586 | `OneNetShare-openwrt-x86-v1.0.0.tar.gz` |
| x86_64 / amd64（多数 iStoreOS x86 镜像） | `OneNetShare-openwrt-x64-v1.0.0.tar.gz` |
| ARMv5 / ARM926 | `OneNetShare-openwrt-armv5-v1.0.0.tar.gz` |
| ARMv7-A | `OneNetShare-openwrt-armv7-v1.0.0.tar.gz` |
| ARM64 / AArch64 | `OneNetShare-openwrt-arm64-v1.0.0.tar.gz` |
| MT7621 / MIPSLE | `OneNetShare-openwrt-mipsle-v1.0.0.tar.gz` |

### APK 安装（OpenWrt 25.12+ / iStoreOS）

`aarch64_cortex-a53` 设备可直接使用内置 ESurfingClient 的单文件 APK：

```sh
apk add --allow-untrusted --no-cache --overwrite /tmp/onenetshare-hotspot-proxy_1.0.0-r4_aarch64_cortex-a53.apk
```

安装后只需在 LuCI `OneNetShare > 校园网自动认证` 页填写校园网账号密码并保存配置，再按需要启用/启动自动认证；无需另行安装上游 ESurfingClient 包。

### IPK 安装（24.10 及更早固件）

Release 同时提供单文件 opkg 包（已内置 LuCI 管理页面），按 `opkg print-architecture` 输出选择：

| opkg 架构 | IPK 资产 |
|-----------|----------|
| `i386_pentium4` | `onenetshare-hotspot-proxy_1.0.0-1_i386_pentium4.ipk` |
| `x86_64` | `onenetshare-hotspot-proxy_1.0.0-1_x86_64.ipk` |
| `arm_arm926ej-s` | `onenetshare-hotspot-proxy_1.0.0-1_arm_arm926ej-s.ipk` |
| `arm_cortex-a7_neon-vfpv4` | `onenetshare-hotspot-proxy_1.0.0-1_arm_cortex-a7_neon-vfpv4.ipk` |
| `aarch64_cortex-a53` | `onenetshare-hotspot-proxy_1.0.0-1_aarch64_cortex-a53.ipk` |
| `mipsel_24kc` | `onenetshare-hotspot-proxy_1.0.0-1_mipsel_24kc.ipk` |

安装后只放置文件并启用 procd 服务，不会自动改写转发规则：

```sh
opkg print-architecture
opkg install /tmp/onenetshare-hotspot-proxy_1.0.0-1_<arch>.ipk
/etc/init.d/hotspot-proxy enable
sh /usr/lib/onenetshare/setup-openwrt.sh platform
sh /usr/lib/onenetshare/setup-capture.sh tun install
```

安装后在 LuCI 菜单进入 OneNetShare，可启动/停止/重启服务、安装 REDIRECT/TPROXY/TUN 规则、清理规则、运行连通性探测、启停看门狗、查看平台/进程/捕获状态/日志，并编辑 UCI 运行参数与 Portal 白名单。`OneNetShare > 校园网识别` 页面会汇总 UA/TLS、DNS、TTL、画像一致性与 Captive 处置证据，给出“疑似已识别/暂未识别/证据不足”；`OneNetShare > 校园网自动认证` 页面参考上游 ESurfingClient LuCI，分为常规/账号/日志，可编辑账号、加密保存凭据、启停自动认证并查看日志。单包依赖 `luci-base` 与 `openssl-util`，iStoreOS 通常已自带；无 LuCI 的精简固件会由包管理器自动安装依赖。

IPK 服务骨架：

```sh
uci show hotspot-proxy
sh /usr/lib/onenetshare/probe.sh
/etc/init.d/hotspot-proxy-watchdog status
tail -f /var/log/hotspot-proxy/run.log
```

`config global 'config'` 可设置 `dir`、`log_dir`、`enabled`、`watchdog`、`watchdog_interval` 与 `probe_hosts`。JSON 配置保持在 `/etc/hotspot-proxy/config.json`，不会放进 `/etc/config`。`run.log` 在启动和异常重启时归档为时间戳文件；看门狗只重启代理服务，不会自动安装或删除转发规则。

`config campus_auth 'campus_auth'` 是可选自动认证：`enabled` 默认 `0`，`credential_file` 默认 `/etc/hotspot-proxy/campus-auth.enc`，`client` 默认 `/usr/bin/esurfingclient`（APK 安装时自动改为内置路径），`runtime_dir` 默认 `/var/run/onenetshare/campus-auth`。`aarch64_cortex-a53` 的 OneNetShare APK 已内置 ESurfingClient v2.3.2-r1 二进制，无需另装上游包；IPK 仍需在设备上安装对应架构的上游客户端。内置二进制来自 `https://github.com/BadGhost520/ESurfingClient-CVersion/releases/tag/v2.3.2-r1`，上游 IPK 摘要为 `sha256:0e04cfe4bd635c954f8fa3763dca142f11096b669197d5a29be8252c6860dcd8`。

凭据可在 LuCI `OneNetShare > 校园网识别` 页填写并点“加密保存凭据”完成；也可按 ESurfingClient JSON 格式从 stdin 写入加密文件。明文只在运行时解密到 tmpfs 下的 `ESurfingClient.json`：

```sh
printf '{"enabled":true,"log_dir":"./","accounts":[{"username":"账号","password":"密码","channel":3}]}' |
  sh /usr/lib/onenetshare/campus-auth.sh encrypt
uci set hotspot-proxy.campus_auth.enabled=1
uci commit hotspot-proxy
/etc/init.d/onenetshare-campus-auth enable
/etc/init.d/onenetshare-campus-auth start
sh /usr/lib/onenetshare/campus-auth.sh status
```

自动认证仅对 ESurfingClient 项目兼容的广东电信校园网大概率可用；该客户端硬编码认证服务器、探测 IP 与认证 UA，启用时应关闭 UA2F/UA3F。

若设备 opkg 架构与上表不完全一致，优先改用对应 tar.gz 或自行用 `proxy/scripts/build-ipk.sh` 生成匹配架构的包；不建议盲目 `--force-architecture`。

自建 IPK：

```sh
cd proxy
bash scripts/build-ipk.sh /tmp/onenetshare-ipk
```

接管模式优先使用 TUN：

```sh
sh setup-capture.sh tun install
```

若 `platform` 显示 firewall 为 `fw4/nftables` 且 `iptables` 为 `iptables-nft`，TPROXY 目标可能不可用；优先改用 TUN，或安装 `iptables-legacy` 后用 `IPTABLES_OVERRIDE=iptables-legacy sh setup-capture.sh tproxy install`。

## 部署方式

### 方式 A：主脚本 + UCI 配置（推荐，TTL 可动态配置）

1. 上传脚本：
   ```sh
   ssh root@192.168.1.1 "mkdir -p /usr/bin"
   scp ttl-normalize.sh root@192.168.1.1:/usr/bin/ttl-normalize.sh
   ssh root@192.168.1.1 "chmod +x /usr/bin/ttl-normalize.sh"
   ```

2. 写入 UCI 配置（TTL 值、WAN 接口均可改）：
   ```sh
   uci -q batch <<EOF
   delete ttl-normalize
   add ttl-normalize settings
   set ttl-normalize.@settings[0].enabled='1'
   set ttl-normalize.@settings[0].ttl='65'
   set ttl-normalize.@settings[0].wan_iface='wwan0'
   commit ttl-normalize
   EOF
   ```
   > `wan_iface` 留空表示作用于所有出口；自动检测顺序：UCI → `network.wan.device` → 默认路由接口。

3. 启动并验证：
   ```sh
   /usr/bin/ttl-normalize.sh start
   /usr/bin/ttl-normalize.sh status
   /usr/bin/ttl-normalize.sh restart 65 wwan0
   ```

4. 持久化（放入热插拔或开机脚本）：
   ```sh
   # 方法1: 加入 /etc/rc.local（exit 0 之前）
   echo '/usr/bin/ttl-normalize.sh start' >> /etc/rc.local
   # 方法2: WAN 口 up 时自动执行
   mkdir -p /etc/hotplug.d/iface
   cat > /etc/hotplug.d/iface/95-ttl-normalize <<'EOF'
   [ "$ACTION" = "ifup" ] && /usr/bin/ttl-normalize.sh start
   EOF
   ```

### 方式 B：fw4 静态片段（OpenWrt 22.03+）

1. 修改 `etc/nftables.d/50-ttl-normalize.nft` 中的 TTL（默认 64）与 WAN 接口。
2. 上传：
   ```sh
   scp etc/nftables.d/50-ttl-normalize.nft root@192.168.1.1:/etc/nftables.d/
   ```
3. 加载：
   ```sh
   fw4 check && fw4 reload
   ```
4. 验证：
   ```sh
   nft list table inet fw4 | grep -i ttl
   ```

### 方式 C：独立 nftables（不经 fw4）

```sh
scp ttl-normalize.nft root@192.168.1.1:/etc/ttl-normalize.nft
ssh root@192.168.1.1 "nft -f /etc/ttl-normalize.nft"
```

### 方式 D：fw3（旧版 OpenWrt，iptables）

主脚本会自动处理。等价的手动规则：

```sh
# IPv4
iptables -t mangle -A POSTROUTING -o wwan0 -j TTL --ttl-set 65
# IPv6
ip6tables -t mangle -A POSTROUTING -o wwan0 -j HL --hl-set 65
```

持久化可写入 `/etc/firewall.user`，并在 `/etc/config/firewall` 添加：
```
config include
    option enabled '1'
    option type 'script'
    option path '/etc/firewall.user'
    option fw4_compatible '1'
```

## 验证

在网关出口抓包，确认所有包 TTL 一致：

```sh
tcpdump -ni wwan0 'icmp or ip' -vv | grep -i ttl
```

客户端连续 ping，观察出口 TTL 是否恒定为设定值（如 65）：

```sh
ping -c 3 1.1.1.1
```

## TTL 取值建议

| 场景 | 建议值 | 说明 |
|------|--------|------|
| 通用归一化 | 64 | Linux/现代设备常见值 |
| 移动网络共享（规避检测） | 65 | 经一跳后对端看到 64；运营商常见套路 |
| 保持 Windows 特征 | 128 | 经一跳后对端看到 127 |

> 注意：修改报文头部可能违反部分网络/运营商条款，请仅在你有管理权限的网络中使用。

## 排错

- `fw4 check` 报错：检查 `.nft` 片段语法，确认分号与空格。
- 脚本提示"未检测到 nftables 或 iptables"：确认已安装 `nft` 或 `iptables` 且内核模块加载。
- 规则生效但客户端仍异常：确认 WAN 接口名正确（`ip link` 查看），或尝试留空作用于全部出口。

## 认证网关 portal 封堵

手机连接后后台弹出认证门户时，必须同时拦网关主 IP 和第二个 IP。配合 `proxy/scripts/portal-block.sh` 使用：

```sh
PORTAL_PRIMARY_IP=10.0.0.1 PORTAL_SECONDARY_IP=10.0.0.2 sh /root/portal-block.sh install
```

顺序陷阱：REDIRECT/TPROXY 在 nat/mangle 表，先于 filter FORWARD。只在 FORWARD DROP，重定向后的流量不会走 FORWARD，计数器永远是 0。脚本会先在 nat/mangle 中对 portal IP `RETURN`，再安装 `HOTSPOT_PORTAL` DROP 链；`setup-openwrt.sh` / `setup-capture.sh` 已默认调用该顺序。

重复执行 `install` 时，所有 PREROUTING jump 与 UDP REDIRECT 都先 `iptables -C` 检查再插入/追加，不会叠加规则。init 脚本使用 `USE_PROCD=1` 与 `respawn 60 5 5` 由 procd 和独立看门狗拉起异常退出的代理进程。

验证前先清零计数器，再让一台客户端实际访问 HTTP/HTTPS：

```sh
sh /root/setup-openwrt.sh reset-counters
sh /root/setup-openwrt.sh status
curl http://127.0.0.1:18089/status
```

`status` 会输出 nat/mangle/filter 链计数和 `HNAT/PPE` 检测。若检测到 MTK HNAT/PPE 而规则计数长期为 0，优先检查硬件 NAT 是否绕过 iptables，不要继续叠加 DROP/REDIRECT 规则。
