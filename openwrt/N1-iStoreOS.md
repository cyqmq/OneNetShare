# 斐讯 N1 + iStoreOS（初始规划笔记）

> ⚠️ **实际部署以 `n1/deploy.md` 为准**：实机是 **iStoreOS 25.12.5（apk 包管理器，LuCI 为
> ucode+JS）+ 主路由形态**（br-lan 192.168.100.1/24 自带 Wi-Fi AP，eth0 是 WAN 静态 IP），
> 不装 OpenClash；直接装 `oneshare-proxy-1.0.0-r2.apk`（redirect 透明代理 + 防检测 + 自动登录监控）。
> 本文下面关于「旁路由 / opkg / OpenClash / 旧 Lua LuCI」的内容仅作早期备选记录。

> 用户已有**斐讯 N1**（Amlogic S905，aarch64，2GB RAM，8GB eMMC，**单千兆口，无 Wi-Fi**），
> 已刷 **iStoreOS**。比 Windows VM 方案更省事：真机旁路由，无需建虚拟机。
>
> 核心形态：N1 网口接主路由 LAN，手机连**主路由 Wi-Fi** 并手动把网关+DNS 指到 N1。
> 手机流量 → N1（透明代理+防检测）→ 主路由 → 上游。**WinNAT/ICS 完全不参与**。

---

## 0. 架构

```
手机 ──(主路由 Wi-Fi，静态网关+DNS=N1 IP)──► 主路由 ──► 上游(校园网 WAN)
                                                ▲
                                                │ 网线(同网段)
                                             斐讯 N1（旁路由）
                                             iStoreOS + OpenClash + zapret
                                             + nft TTL 归一化 + 关IPv6/NTP + QUIC逼TCP
```

---

## 1. 旁路由配置（iStoreOS，N1 已刷好）

```sh
# ① N1 网口用网线接主路由 LAN 口，开机
# ② 终端（N1 接显示器/键盘，或 SSH）：quickstart
#    → 网络向导【配置为旁路由】：
#        - LAN IP = 主路由同网段未占用 IP（如 192.168.31.2）
#        - 网关 = 主路由 IP（如 192.168.31.1）
#        - DNS = 主路由 IP 或公共 DNS
#        - ⚠️ 关闭 N1 的 DHCP（防与主路由抢地址）
#    → 保存，reboot
# ③ 浏览器 http://<N1-IP>，root / password（默认），改密码
```

单口旁路由要点：N1 只有 br-lan（唯一网口），无独立 WAN 口——上游与手机都经 br-lan
双向。iStoreOS 旁路由向导会自动处理。**务必关 DHCP**（否则全网时好时坏）。

---

## 2. 装透明代理（OpenClash）

```sh
# iStoreOS 商店（应用中心）搜 OpenClash 安装；或手动：
#   github.com/vernesong/OpenClash/releases 下载 aarch64 的 luci-app-openclash ipk，
#   上传到 N1 后 opkg install / 网页 System→Software 上传安装
# 导入订阅 → 核心(Clash Meta/Mihomo) → 开启【透明代理/TUN】+ fake-ip + DNS 劫持
```

> N1 是 aarch64/2GB：选 Clash Meta 内核，订阅别太大（规则集精简），否则内存吃紧。

---

## 3. 防检测（核心）

### 3.1 TTL 归一化（nftables，22.03+ 必须 nft）
```sh
# 接口名：N1 单口旁路由上行口 = br-lan（唯一口，转发到主路由）
# 用仓库脚本（已适配）：
scp openwrt/anti-detect-setup.sh root@<N1-IP>:/tmp/
ssh root@<N1-IP> sh /tmp/anti-detect-setup.sh br-lan
```
或手动 nft（见 `openwrt/ttl-normalize.nft`，把 oif 改 br-lan）。
> ⚠️ TTL 基线 65 需按校园网实测微调（直连蜂窝模块 66，普通宽带 65）。

### 3.2 zapret（DPI 绕过 / QUIC 指纹）
```sh
# aarch64 包：github.com/remittor/zapret-openwrt/releases 下载
#   zapret_XXX_aarch64.ipk + luci-app-zapret_XXX_all.ipk
# 网页 System→Software→Upload Package 先装 zapret 再装 luci-app-zapret → 登出重登
#   → Services→Zapret 配置：
#     NFQWS_PORTS_TCP=80,443 ; NFQWS_PORTS_UDP=443 (QUIC)
#     NFQWS_OPT="--dpi-desync=fake --dpi-desync-ttl=3 --dpi-desync-fooling=md5sig"
#     MODE_FILTER=autohostlist ; DISABLE_IPV6=1
# 若 25.x+ .apk 禁签名：ssh apk add --allow-untrusted zapret_...aarch64.apk
```
> zapret 的「DPI 绕过」与 TTL 归一化是两回事，可叠加不冲突。

### 3.3 关 IPv6 / 关 NTP / QUIC 逼 TCP
- 关 IPv6：LuCI 网络接口删 WAN6 / `option ipv6 0`；或 `anti-detect-setup.sh` 已处理转发。
- 关 NTP：`/etc/init.d/sysntpd stop && /etc/init.d/sysntpd disable`（脚本已做）。
- QUIC 逼 TCP：nft 丢 `udp dport 443`（脚本已做 `quic2tcp.nft`）。

---

## 4. 手机接入（关键）

- 手机连**主路由 Wi-Fi**（不是 N1，N1 无 Wi-Fi）→ 网络设置改**静态 IP**：
  - IP/掩码照抄自动获取的
  - **网关 = N1 IP**（如 192.168.31.2）
  - **DNS = N1 IP**
  - **关手机 IPv6**
- 安卓：长按 Wi-Fi → 修改网络 → 高级 → IP 静态。iOS：Wi-Fi → ⓘ → 配置 IP 手动 + DNS 手动。
- ⚠️ 只改网关不改 DNS 会「能上国内、国外超时」（fake-ip 要求 DNS 全走 N1）。

---

## 5. N1 特有坑

1. **aarch64 包**：zapret/OpenClash 都下载 aarch64 版（不是 x86_64）。
2. **单口旁路由**：无独立 WAN，接口名 `br-lan`；TTL/防火墙规则 oif=br-lan。
3. **N1 无 Wi-Fi**：手机连主路由 Wi-Fi，网关/DNS 指 N1（N1 不发射信号）。
4. **关 N1 DHCP**（旁路由向导记得关，防全网抢地址）。
5. **25.x+ 包为 .apk** 且禁未签名：SSH `apk add --allow-untrusted`。
6. **性能**：2GB 内存，OpenClash 订阅/规则集精简，zapret 走 nfqws 轻量。
7. **TTL 基线实测**：65（普通宽带/热点上游）；设错会被共享检测识别。
8. **快照/备份**：iStoreOS 有备份还原（System→Backup），配坏可还原。

---

## 6. 验证（手机）

```bash
curl -k https://connect.rom.miui.com/generate_204   # 应 204
curl -I https://www.baidu.com                        # 应 200
# 检查 TTL：手机 tcpdump/抓包看 WAN 侧 TTL=65，或 ping 公网看 TTL
```
