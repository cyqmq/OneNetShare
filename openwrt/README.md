# OpenWrt 路线（转战，绕开 Windows WinNAT 坏点）

> **当前实际支持的平台（以此为准）**
>
> | 平台 | 固件/防火墙 | 包 | 目录 |
> |---|---|---|---|
> | 斐讯 N1（iStoreOS 25.12.5，aarch64，主路由 + 自带 Wi-Fi） | apk + fw4/nftables | `oneshare-proxy_1.0.0-r6_istoreos25.12_fw4-nftables.apk` | `n1/deploy.md` |
> | Redmi AX3000（IPQ5018 ARMv7，OpenWrt 21.02.7，主路由） | opkg + fw3/iptables | `oneshare-proxy_1.0.0-r9_owrt21.02.7_fw3-iptables_arm_cortex-a7_neon-vfpv4.ipk` | `ax3000/deploy.md` |
>
> 两者共用同一个 proxy 内核（透明代理/防检测/esurfing 自动登录+监控/健康检查/诊断导出/管理页
> :18090/LuCI 页面），区别只在打包与防火墙规则实现（nft 链 vs iptables 链）与二进制架构
> （linux/arm64 vs linux/armv7；Windows 交叉编译，静态无 libc 依赖）。
>
> **多线叠加（一账号双终端 / 多账号多拨）**：r5 apk（N1）与 r8 ipk（AX3000）起内置，
> 通过 macvlan 虚拟第二个 WAN（不同 MAC/独立 DHCP IP）+ 每条线独立自动认证/心跳 + 透明代理
> 出站连接按权重轮流绑定线路，实现连接级带宽叠加。配置与验证见 `n1/deploy.md` 11.5 节、
> `ax3000/deploy.md` 4.5 节。单条 TCP 仍受每终端 20M 限速，需多连接下载才能叠加。

> 背景：Windows 移动热点方案卡在 WinNAT（winnat.sys）反向 un-NAT 坏——v6.3 实锤
> WinDivert 抓不到手机包（WinNAT 在 WFP FORWARD 层之前 SNAT）。防检测必须在代理层
> 做（TTL/UA）。转 OpenWrt 把 TTL 归一化/DPI 绕过/透明代理/关 IPv6/NTP/QUIC 逼 TCP
> 全换成 OpenWrt 现成组件，彻底绕开 Windows WinNAT。
>
> 依据：子代理报告 `openwrt-quicktest.md`（OpenWrt 官方 Wiki / zapret / OpenClash 源码级证据）。

---

## 0. 最快测试路径（方案 A，推荐）

**Windows 宿主跑 iStoreOS x86_64 虚拟机（旁路由）**，全程约 40–60 分钟，不刷机、不改主路由。

```
手机 ──(连主路由 Wi-Fi，手动网关+DNS=旁路由 IP)──► OpenWrt VM（旁路由）
                                                        │ nft TTL 归一化 + zapret DPI 绕过
                                                        │ OpenClash/redsocks 透明代理
                                                        ▼
                                                    上游（校园网 WAN）
```

关键：手机**不连 Windows 热点**，连主路由 Wi-Fi，把网关/DNS 手动指到 VM——这样
WinNAT 根本不参与，坏点消失。手机改回「自动」即恢复原状，零风险。

---

## 1. 镜像与虚拟机（VMware）

```sh
# ① 下载镜像（iStoreOS x86_64）
#    https://fw.koolcenter.com/iStoreOS/x86_64/  → squashfs-combined-efi.img.gz
#    用 7-Zip 解压出 .img（或 balenaEtcher 直接吃 .gz）

# ② .img → .vmdk（二选一）
#    StarWind V2V Converter（Windows 图形化，推荐）
#    qemu-img convert -f raw -O vmdk xxx.img xxx.vmdk

# ③ VMware 新建虚拟机：Other Linux 5.x 64-bit，2 核 / 1-2GB 内存，
#    磁盘选转换好的 .vmdk，网络选【桥接】（VMnet0 桥接到有网实体网卡），
#    固件按镜像选 EFI/BIOS。
```

备选：OpenWrt 官方 x86-64 generic（`firmware-selector.openwrt.org` → `ext4-combined-efi.img.gz`，
更纯更小但无向导）；Hyper-V（Windows 自带，免装第三方，需关安全启动+MAC 地址欺骗）。

---

## 2. 开机配置（iStoreOS 有 quickstart + 网络向导，最省事）

```sh
# ① 进终端：quickstart → Change Lan IP → 改成主路由同网段未占用 IP（如 192.168.31.2）
#    → reboot
# ② 浏览器开 http://<旁路由IP>，root / password（默认），改密码
# ③ 网络向导 →【配置为旁路由】：IP=旁路由 IP，网关=主路由 IP，DNS=主路由/公共 DNS
#    ⚠️ 务必关掉旁路由 DHCP（防抢地址）→ 保存后用新 IP 重登
```

OpenWrt 官方镜像手动配置：改 `/etc/config/network` 的 `lan`（静态 IP + 网关主路由、
删 WAN/WAN6、关 DHCP）→ `reboot` → 设 root 密码。

---

## 3. 装透明代理 + 防检测

```sh
# 透明代理：iStoreOS 商店装 OpenClash（或 PassWall）→ 导入订阅 → 开透明代理/TUN + fake-ip
# 备选轻量：opkg install redsocks + /etc/redsocks.conf + 防火墙重定向（REDIRECT/TPROXY）

# 防检测（见 anti-detect-setup.sh 一键脚本）：
# ① TTL 归一化（nftables，22.03+ 必须用 nft，iptables 不生效）
# ② zapret DPI 绕过（remittor/zapret-openwrt 的 zapret + luci-app-zapret）
# ③ 关 IPv6 / 关 NTP / QUIC 逼 TCP（nft 丢 udp dport 443）
```

zapret 安装（二选一）：
- Web：`System → Software → Update Lists` → 从 `github.com/remittor/zapret-openwrt/releases`
  下载架构 zip → `Upload Package` 先装 `zapret_<arch>.ipk` 再装 `luci-app-zapret_all.ipk`。
  ⚠️ OpenWrt 25.x+ 是 `.apk` 且禁未签名：SSH `apk add --allow-untrusted zapret_...`。
- 源码：`github.com/bol-van/zapret` → `zapret-vXX.X-openwrt-embedded.tar.gz` →
  `./install_bin.sh && ./install_prereq.sh` → `./blockcheck.sh`（自动找本运营商策略）→
  `./install_easy.sh`（选 nfqws/tpws + 策略）。

---

## 4. 手机接入（关键）

- 手机连**主路由 Wi-Fi** → 网络设置改**静态 IP**（IP/掩码照抄自动获取的，
  **网关=旁路由 IP，DNS=旁路由 IP**）→ **关手机 IPv6** → 测试。
  - 安卓：长按 Wi-Fi → 修改网络 → 高级 → IP 静态。
  - iOS：Wi-Fi → ⓘ → 配置 IP 手动 + 配置 DNS 手动。
- 只改网关不改 DNS 会「能上国内、国外超时」（fake-ip 要求 DNS 全走 OpenWrt）。

---

## 5. 产品真实形态备注（手机连本机 Windows 热点）

若必须手机连本机 Windows 热点：热点只做**二层 AP**（不依赖 ICS/WinNAT NAT），
手机静态网关/DNS = OpenWrt VM 的 IP（VM 桥接到热点所在网卡），NAT 全在 OpenWrt。
建议先用方案 A（连主路由 Wi-Fi）验证防检测逻辑，再决定是否做热点形态。

---

## 6. 坑清单（务必看）

1. **OpenWrt 22.03+ 默认 nftables**，旧 iptables TTL 规则**默认不生效**——用 nft。
2. **TTL 值需按运营商实测**：热点上游=65、直连模块=66；设错会被识别。
3. **zapret TTL 欺骗需逐运营商调**（`--dpi-desync-ttl` + `md5sig` + exclude 列表）。
4. **旁路由 DHCP 必须关**（防全网抢地址）。
5. **网关+DNS 必须一起指旁路由**，fake-ip 要求 DNS 全走 OpenWrt。
6. **IPv6 会绕过旁路由直连**——手机/设备要关 IPv6。
7. **排除 OpenWrt 自身发往代理上游/NTP/主路由管理地址的流量**（防打环）。
8. **VM 快照可回滚**（配坏秒回滚），旁路由 IP 建议主路由 DHCP 静态绑定（MAC↔IP）。

---

## 7. 参考来源（证据）

- OpenWrt 官方 Wiki Smartphone USB tethering（nftables TTL 双向规则，22.03+ 已切 nftables）
- OpenWrt 论坛 Bypass Anti Tethering（`/etc/nftables.d/ttl64.nft`）/ Changing TTL on new OpenWrt
- bol-van/zapret（DPI 绕过，`openwrt-embedded`，`blockcheck.sh`/`install_easy.sh`）
- remittor/zapret-openwrt（OpenWrt 官方包 `zapret`+`luci-app-zapret`，x86_64）
- vernesong/OpenClash（透明代理/TUN/fake-ip/DNS 劫持）
- iStoreOS 官方旁路由教程（quickstart/网络向导/关 DHCP）
