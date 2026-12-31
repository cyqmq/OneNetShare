# OneNetShare 手机上网排查记录（2026-12-21）

> 本文件记录「手机经 OneNetShare 热点上网失败」的完整诊断路径、铁证、根因与修复方向，
> 避免以后重复试错。**每次改动前先读这里，不要重新踩坑。**

---

## 1. 目标（Objective）

让手机经 Windows 热点（OneNetShare）上网，**开箱即用**（用户不开 adb、不改手机设置）：
- Android captive 探测通过（判「已连接」）→ App 放行
- UDP（微信/游戏）走劫持转发、QUIC 能用

## 2. 硬性需求（Requirements）

- Windows 维护、管理员运行；WPF 冷青 Bento；`release-dev.ps1` 构建 x64/x86 上传 4 资产；离线 MaterialDesign。
- 更新 UI：点「下载更新」→按钮变灰→进度条跑→「重启以完成更新」亮起→点击自动替换+重启。
- 手机上网：**开箱即用，不依赖用户开 adb**（用户能开但别人不能，产品不能依赖）。
- adb **只能用于诊断**（用户已同意只读诊断），**不能作为产品方案**。

## 3. 已放弃的方案（不要再试）

| 方案 | 结果 | 原因 |
|---|---|---|
| **设 HTTP 代理** | ❌ 实测失败 | HTTP 代理承载不了 UDP；Android 设代理禁 QUIC → 微信/抖音废 |
| **adb 作为产品方案** | ❌ 放弃 | 用户能开但别人不能，产品不能依赖 |
| **仅靠 204 让探测过** | ❌ 不够 | `204` 是必要非充分；探测目标必须是公网 IP（`PRIVATE_IP` 判定） |
| **DNS 劫持 captive 域名** | 暂缓 | 见第 8 节——最终根因不是 DNS，是 ICS NAT 吞了手机单播 |

## 4. 关键发现时间线（铁证链）

按时间顺序，每一条都有日志/抓包为证：

### 4.1 手机探测 URL = hostname（不是网关 IP）—— 推翻「私网判定」
- `captive_portal_http_url = null` → MIUI 默认 `connect.rom.miui.com`
- logcat：`PROBE_HTTP http://connect.rom.miui.com/generate_204`，目标解析 **公网 IP**
  `connect.rom.miui.com/202.69.4.32:80`、`/220.181.104.183:443`
- 结论：探测目标是**公网 hostname**，不是网关 IP → 之前「探测目标私网」判断**错**。

### 4.2 手机探测超时（SocketTimeout）—— 不是门户、不是无路由的旧判断
- 18:12 logcat：`PROBE_HTTP/HTTPS ... SocketTimeoutException after 10000ms`
- 手机从 `192.168.137.169` 发 SYN 到 `202.69.4.32:80`，**收不到回包**。

### 4.3 手机默认路由在 table 1023（不生效）—— 曾误判为根因
- 早期 `ip route`（主表）只有 `192.168.137.0/24`，无 default → 曾以为手机无默认路由。
- **但后来** `ip route show table all` + `ip rule` 显示：
  - `default via 192.168.137.1 dev wlan0 table 1023`
  - `ip rule: 17000: from all iif lo oif wlan0 lookup 1023`
  - `ip route get 202.69.4.32` → `via 192.168.137.1 wlan0 table 1023`
- 结论：**默认路由其实有效**（table 1023 + 策略路由），不是根因。

### 4.4 WiFi ICMP 通、TCP 断 —— 真正的分水岭
- `adb shell ping -c 2 -I wlan0 202.69.4.32` → **2/2 成功**（src=192.168.137.169）
- `adb shell curl http://connect.rom.miui.com/generate_204` → `HTTP_CODE=000` 超时
- `adb shell nc 202.69.4.32 80` → **Timeout**
- `/proc/net/tcp` 铁证：`local A989A8C0:A738 → remote 200445CA:0050 st=02 (SYN_SENT) retrnsmt=1`
  → **手机确实发了 SYN（还重传），但收不到 SYN-ACK**
- 结论：**WiFi ICMP 通、TCP 断**。DNS 通（`PROBE_DNS` 54ms OK）、网关:80 通（portal 204）。

### 4.5 宿主 WinDivert 只抓组播、不抓单播 —— 关键疑点
- probe.log（18:55）：`capture: 捕获 src=192.168.137.169 dst=224.0.0.251:5353`（mDNS）
  **只有组播**，无手机公网单播。
- `[tun][stats] conns=0 dial_ok=0 dial_err=0`——TUN **从未建过 TCP 连接**。
- `[tun]` 非 stats 日志**空**。
- 过滤串：`(src∈192.168.137.0/24) and (dst∉子网) and (tcp|udp)` —— **理论上匹配手机单播**。

### 4.6 ICS 在运行、Get-NetNat 为空 —— 排除了「ICS NAT」的初步假设
- 宿主机：`Get-Service SharedAccess` = **Running**；`Get-NetNat` = **空**（无 NAT 映射）。
- 热点接口：`Microsoft Wi-Fi Direct Virtual Adapter #2`（ifIndex 21，MAC `62-FF-9E-90-37-BE`，
  IP `192.168.137.1`）——**正是手机连的 BSSID `62:ff:9e:90:37:be`**。
- 上游：以太网 `172.17.72.196/20`，网关 `172.17.64.1`（校园网）。
- 曾以为 ICS 没 NAT 就不是根因——**这个判断后来被 pktmon 推翻**（见 4.7）。

### 4.7 pktmon 抓包 —— 决定性铁证（根因确认）
宿主机 pktmon 抓手机 curl 202.69.4.32 期间的包，解析 ETL 得到：

```
192.168.137.169:35978 → 202.69.4.32:80  TCP SYN     ← 手机发 SYN（18 次）
172.17.72.196:61996   → 202.69.4.32:80  TCP SYN     ← ICS NAT 后（src 改宿主 IP，6 次）
202.69.4.32:80        → 172.17.72.196:61996 SYN+ACK ← SYN-ACK 回来（大量）
❌ 202.69.4.32 → 192.168.137.169          SYN+ACK    ← 没有！没 un-NAT 回手机！
```

**真正根因**：
1. 手机 SYN 到达宿主 ✅
2. **Windows ICS（SharedAccess）在 WinDivert 可见层之下，先把手机单播 NAT 处理掉**
   （src→172.17.72.196:61996）
3. SYN-ACK 回来到宿主 IP
4. **但 ICS 没有 un-NAT 回手机**（SYN-ACK 卡在 172.17.72.196:61996）→ 手机永远收不到
   → SYN_SENT 超时 → Android 判无网 → 拦 App

**为什么 WinDivert 抓组播不抓单播**：
- 组播 mDNS（224.0.0.251）**不被 ICS 处理** → 保留 src=192.168.137.169 → WinDivert 抓到 ✓
- 单播 TCP **被 ICS 先 NAT**（src→宿主 IP）→ WinDivert 过滤（`src∈192.168.137.0/24`）
  **不匹配 NAT 后的包** → 抓不到 ✗

---

## 5. 最终根因（Root Cause）

**Windows ICS（SharedAccess / 移动热点）的 NAT 是半坏的**：
- 手机单播被 ICS 在 WinDivert 可见层之下 NAT 处理（转发出向）→ WinDivert 抓不到
- SYN-ACK 回来到宿主 IP，但 **ICS 不 un-NAT 回手机**（返回路径断）→ 手机超时

**这解释了所有现象**：
| 现象 | 解释 |
|---|---|
| WiFi ICMP ping 通 | ICMP 走宿主 IP 转发（WinDivert 不抓 ICMP）|
| WiFi DNS 通 | 手机查网关:53 → proxy Windows 栈 DNS 应答 |
| 网关:80 通 | 手机连网关:80 → proxy portal 回 204 |
| WiFi TCP 公网断 | ICS NAT 吞了 SYN（不 un-NAT SYN-ACK）|
| WinDivert 抓 mDNS | 组播不被 ICS 处理 |
| WinDivert 不抓单播 | 单播被 ICS 先 NAT（filter 不匹配）|

## 6. 为什么之前一直试错

1. **把「手机无默认路由」当根因**——早期 `ip route` 只显示主表，漏了 table 1023 的策略路由。
   后来 `ip route show table all` + `ip rule` 才看清。
2. **把「探测目标私网」当根因**——实际 `captive_portal_http_url=null`（用默认 hostname），
   探测目标解析为公网 IP。
3. **误信「手机没发公网包」**——18:18 probe.log 显示 conns=0，以为手机没发。但那是**早期
   手机默认路由未生效**；后来路由生效了，手机 SYN 发出了（`/proc/net/tcp` SYN_SENT 铁证）。
4. **误判 ICS 不是根因**——`Get-NetNat` 为空以为 ICS 没 NAT。但 pktmon 证明 ICS **确实**在
   NAT（Get-NetNat 只在无活跃连接时为空，不代表没 NAT）。

## 7. 修复方向（方案 A：停 ICS + proxy 自备 DHCP）

用户已选 **A**。

### 原理
- **停 ICS（SharedAccess）**：让手机单播不再被 ICS NAT，到达 WinDivert → proxy 转发
- **proxy 自备 DHCP**：ICS 停止后手机拿 IP（ICS 提供 DHCP 也没了）
- proxy 继续提供 DNS（:53）、portal（:80）、WinDivert→TUN 转发

### 代码改动（已完成）
1. ✅ `proxy/internal/deviceforge/dhcp_server.go`（新建）：DHCP server
   - 监听 `gateway:67`，应答 DISCOVER→OFFER、REQUEST→ACK
   - 地址池 `192.168.137.100-200`，网关/DNS=192.168.137.1，掩码 255.255.255.0，租约 24h
   - 广播回包（DHCP 客户端拿到 IP 前监听 255.255.255.255:68）
2. ✅ `proxy/internal/config/config.go`：`TUNConfig` 加 `StopICS *bool`（默认 true）+ `ShouldStopICS()`
3. ✅ `proxy/cmd/hotspot-proxy/main.go`：
   - `stopWindowsICS(gatewayIP)`：`sc stop SharedAccess`，2s 后检查网关 IP 是否在（AP 掉则自动重启回退）
   - 接线：停 ICS → 启动 DHCP server → portal（:80）→ proxy
   - `hasLocalIPv4(ip)`：检查本地 IP 是否绑定
4. ⏳ 构建 x64/x86 → push → 发布 dev

### 关键发现（决定方案 A 可行性）
**`icssvc` 和 `SharedAccess` 是两个独立服务**：
- `icssvc`（Windows Mobile Hotspot Service）= **AP 载体**（Wi-Fi Direct 虚拟适配器 RF）
- `SharedAccess`（Internet Connection Sharing）= **NAT + DHCP + DNS 转发**

停 `SharedAccess` → **AP 由 `icssvc` 保持，设备仍能连**（只是无 NAT/DHCP，正是我们想要的）。
这就是方案 A 可行的基础：proxy 接管 DHCP/DNS/转发，`icssvc` 保 AP。

### 先导测试建议（成本 1 分钟，可能直接解决）
`Fix-Hotspot` 项目描述**同类症状**（客户端连上、拿到 IP、但「Connected, no internet」）：
**根因是 ICS 运行实例状态损坏（DNS proxy 停听 192.168.137.1:53 / NAT 表坏）**，
`Restart-Service SharedAccess` + 重新开关热点可修复。

**部署方案 A 前，先在宿主试**：
```powershell
Restart-Service SharedAccess -Force
# 设置里关闭再打开移动热点
# 手机重连，看能否直接上网（ICS NAT 修复则通，无需 proxy 改动）
```
- 若通 → **根因是 ICS 实例损坏**，修复极简（无需方案 A）
- 若仍不通 → 部署方案 A（ICS NAT 是半坏的，停掉让 proxy 接管）

### 风险 / 待验证
- **停 ICS 可能把热点 AP 拉掉**（资料冲突：多数说 AP 由 icssvc 保持，个别说停 SharedAccess 会停热点）。
  已做自动回退（网关 IP 丢则重启 SharedAccess）。若 AP 仍掉，转方案 B。
- **DHCP server 绑定 gateway:67 可能失败**（Wi-Fi Direct 枚举问题），已做退化到 0.0.0.0:67。
- 手机拿新 IP 后，`SetGateway`/`HotspotSubnet` 等需对得上。

### 方案 A 首次实测（21:07，dev-20261221-194646-1f53199）—— 发现问题与修复

用户部署后导出诊断（`OneNetShare-diagnostics.txt` + `probe.log`，21:08）：

**启动序列（probe.log）**：
```
21:07:32 [ics] SharedAccess 已停止                    ← 停 ICS 成功 ✓
21:07:34 [ics] 警告：热点网关 192.168.137.1 丢失 → 重启 SharedAccess 回退  ← ❌ 误触发
21:07:34 [dhcp] 服务器已启动 192.168.137.1:67
21:07:49 [dhcp] TYPE0 00:ab:00:00:00:00 ...           ← 手机 DHCP 解析失败
21:08:19 [dhcp] DISCOVER b0:25:aa:84:00:10 requested=172.17.72.196  ← ❌ 以太网 DHCP 被应答
```
诊断（21:08:26）：`SharedAccess RUNNING`（回退重启了）、`手机查询=0`、`conns=0`。

**两个 bug**：
1. **回退误触发**：停 ICS 后热点适配器**短暂重建**（网关 IP 丢 2 秒），`hasLocalIPv4` 立即检测到丢失
   → 误判 AP 掉 → 重启 SharedAccess → **ICS NAT 又回来** → 单播又被 NAT → `conns=0`（回到原点）。
   **网关 IP 只是短暂丢失（AP 重建过渡），不是永久掉**——回退反而破坏了方案 A。
2. **DHCP server 干扰上游**：绑 `gw:67` 失败（网关 IP 丢失期）→ 退化 `0.0.0.0:67`
   → 收到**宿主以太网**（MAC `b0:25:aa:84:00:10`）的 DHCP 续租 → 应答上游接口（危险）。
   且 `0.0.0.0:67` 回包源 IP 可能是上游 IP（非网关），手机可能丢弃。

**修复（commit 进行中）**：
1. **回退改 20 秒观察**：停 ICS 后观察 20 秒，网关 IP 恢复→AP 重建成功；持续丢失→**仅警告**
   （不自动回退，避免掩盖 AP 掉 + 让 ICS NAT 回来）。用户可手动重开热点或 `stop_ics=false`。
2. **DHCP MAC 过滤**：`isLocalMAC(chaddr)` 忽略宿主任一接口的 DHCP（以太网续租等），
   只应答手机等外部客户端。
3. **DHCP 绑定轮询**：绑 `gw:67` 失败时**轮询 20 秒**等网关 IP 恢复再绑（源 IP=网关），
   最后才退化 `0.0.0.0:67`（配合 MAC 过滤安全）。

**关键待验（下次部署看）**：停 ICS（**不回退**）后——
- 网关 IP 是否**几秒内自然恢复**（AP 由 icssvc 保持，仅短暂重建）？
- 手机是否重连 + 走 proxy DHCP 拿 IP？
- **`[tun] conns>0`**（单播达 WinDivert = 方案 A 成功标志）？

**若网关 IP 持续丢失（AP 真掉）**→ 方案 A 死，转方案 B（LAYER_2）。

### 方案 A 第二次实测（21:20，dev-20261221-211550-b557ef0）—— 方案 A 判死

```
21:20:40 [ics] SharedAccess 已停止
21:21:00 [ics] 警告：热点网关 192.168.137.1 持续 20 秒丢失（热点 AP 可能掉线）
21:21:20 [dhcp] 服务器已启动（退化 0.0.0.0:67，网关 IP 丢失期）
```
诊断（21:22）：`手机查询=0`、`conns=0`、SharedAccess 被用户重开（恢复）。

**结论：停 `SharedAccess` = 移动热点 AP 永久掉线**（网关 `192.168.137.1` 持续 20 秒不恢复，
与 RIVET 来源「停 SharedAccess → 移动热点停止工作」一致）。**方案 A 不可行。**

**为何 21:07 v1 网关恢复了？** v1 有**自动回退**（2 秒后重启 SharedAccess）——是回退重启
服务把网关 IP 拉回来的，不是 AP 自然恢复。v2 不回退 → AP 真掉暴露。

**方案 B 重新评估**：WinDivert 是 **IP 层驱动（L3/L4），没有 LAYER_2（以太网帧）**，
抓不到 ICS NAT 之前的单播帧。**原「WinDivert LAYER_2」方案不可行。**

### 绕过方案研究（子代理 2，2026-12-21 晚）—— 重大突破，实证可行

**子代理深挖 WinDivert/ICS 冲突，推翻部分旧结论，找到实证可行的 Windows 方案：**

**关键区分（所有可行方案的基础）**：
- ❌ **block / 改包后回注同一路径** —— 与 NAT 竞争，不可靠（basil00 官方声明）。
- ✅ **capture（`NETWORK_FORWARD` 层抓）→ drop → 向本机注入改写副本（`NETWORK` 层）**
  —— **实践中大量项目成功**（ZEEload/EasyHotspot/CruiseShare/Captun/mitmproxy）。
  NAT 仍在跑，但你在 NAT 之前把包"偷走"、从本机栈"伪装成客户端"重新注入本地代理。

**`NETWORK_FORWARD` 层能抓到 NAT 前的原始包**（仍带 192.168.137.x 私有源地址）——
**我们之前以为 FORWARD 也抓不到，是错的**（basil00 #39 亲自给出双 handle 方法：
`handle1=FORWARD` 抓客户端出向包，`handle2=NETWORK` 注入改写副本到本机代理端口）。

**实证项目**：
- **[ZEEload `win_sideload.py`](https://github.com/jxza/Z/blob/main/windows/README.md)**：**Win10 21H2 + 移动热点真机跑通**，FORWARD 抓 + NETWORK 注入，含抓包诊断。
- **[EasyHotspot](https://github.com/RiversLee9312/EasyHotspot)**：**保留热点 + 仅关热点网卡 IPv4 转发**（`Set-NetIPInterface -Forwarding Disabled`）+ WinDivert+gVisor 自有栈，**OnePlus 13 实测**。
- CruiseShare / Captun / mitmproxy windows.py（mitmproxy 标注 flaky/deprecated）。

**关键：别停 `SharedAccess`（会连 AP+DHCP 一起拆）**，用 **`Set-NetIPInterface -Forwarding Disabled`**
只关热点网卡的 IPv4 转发（EasyHotspot 做法）→ AP + DHCP 保留，ICS NAT 转发路径消失 →
WinDivert 不再与 NAT 竞争。**这解决了我们「停 ICS 拆 AP」的失败根因。**

**推荐方案（Windows，工程量小–中）**：
1. **A：WinDivert `NETWORK_FORWARD` 抓 + `NETWORK` 注入本地代理**（参考 ZEEload，2–5 天跑通）
2. **叠加 B：`Set-NetIPInterface -Forwarding Disabled` 关热点网卡转发**（半天，把 ICS NAT 移出数据路径）
3. 过滤器限热点网段（`x.x.x.2-254`），防劫持代理自身上游成环；回程改回源地址；QUIC/UDP/443 丢弃逼回 TCP。

**已排除的路径**：standalone ICS（hostednetwork 在 Win10 1703+ 废弃，新驱动不支持，**方案 D 死**）；
TUN/clash（与网络共享死锁，Wi-Fi 7 更糟）；定制 WinDivert 驱动（需签名，不可行）；Npcap L2（只捕获）。

**下一步**：综合全部子代理结果（OpenWrt vs Windows 方案）后定方向。

### 同类项目研究（子代理 3）—— Captun 机制是核心答案

**找到专门解决此问题的公开实现 [Captun（SinaXhpm/captun）](https://github.com/SinaXhpm/captun)**：

**问题**：Windows 共享 NAT 驱动（ipnat.sys/WinNAT）会自己注入翻译后的副本，导致真实服务器回包
把代理建立的连接 RST 掉。**Captun 实测：169/174 条连接约 250ms 后被重置**。

**解法（impostor-drop）**：
- 手机流量在 WinDivert `NETWORK_FORWARD` 层抓（`NETWORK` 层看不到转发包，已确认）。
- WinDivert 把其它驱动注入的包标记为 **`impostor`**。开两个 **priority=3000** 句柄把 NAT 副本
  **直接丢弃**（FORWARD 层 + NETWORK 层各一）；引擎回包用 **priority=0** 注入，碰不到丢弃句柄。
- **加装后实测：80/80 连接正常关闭**（修好 169/174 被 RST）。

```
// FORWARD 层丢弃句柄（priority 3000，高于一切）
"impostor and ip and ip.SrcAddr != {网关}
    and (ip.SrcAddr in 设备子网 or ip.DstAddr < 224.0.0.0)"
// NETWORK 层丢弃句柄
"impostor and ip and outbound and ip.SrcAddr != {网关}
    and (ip.DstAddr in 设备子网 or (ip.TTL != {本机TTL} and ip.DstAddr < 224.0.0.0))"
```

**其他实证项目**：
- **[EasyHotspot](https://github.com/RiversLee9312/EasyHotspot)**：关热点网卡 IPv4 转发（`Set-NetIPInterface -Forwarding Disabled`）+ Go gVisor 栈。
- **[wifi2socks](https://github.com/liliBestCoder/wifi2socks)**：**WinPkFilter NDIS L2 抓包 + 自写 DHCP + 自开热点（彻底不用 ICS）**——最干净、工程量最大。
- **[CruiseShare](https://github.com/farfignugenx/CruiseShare)**：FORWARD 层归一化 TTL（Windows 防共享最小实现）。
- **[openGSWIFI](https://github.com/StarryKira/openGSWIFI) / [UA3F](https://github.com/SunBK201/UA3F)**：OpenWrt 防检测全维度归一化（TTL/IPID/UA/NTP/DSCP/源端口）。

**关键结论**：
- **卡点直接答案 = 移植 Captun impostor-drop**（FORWARD 预 NAT 抓 + priority=3000 丢 NAT 副本 + priority=0 注入回包）。
- **「Windows 热点 + 透明代理 + 防共享检测」全套目前还没有人做**（EasyHotspot 自己注明 campus device-limit 未验证）——
  **防检测逻辑成熟方案全在 OpenWrt 侧，需落到代理出口——OneNetShare 的差异化价值/创新点成立**。

### clash 机制研究（子代理 1）—— TUN 拓扑切换

- Clash TUN 默认抓不到手机经热点流量（TUN 只改本机路由表，手机流量在 ICS NAT 层之外）。
- **但 [clash-verge-rev #7739](https://github.com/clash-verge-rev/clash-verge-rev/issues/7739) 端到端验证**：
  **改 ICS 拓扑为「Mihomo TUN = ICS PUBLIC（上游）→ 移动热点 = ICS PRIVATE（下游）」**，
  手机流量能进入 Mihomo 并按规则分流（`AND,((IN-TYPE,TUN),(PROCESS-NAME-REGEX,^$)),DIRECT` 验证）。
- 三重冲突：WinDivert forward 与 NAT 不兼容（证实）；[mihomo #3186](https://github.com/MetaCubeX/mihomo/issues/3186)（热点开→动态启用转发→自回环）；[#8916](https://github.com/clash-verge-rev/clash-verge-rev/issues/8916)（Wi-Fi 7 虚拟网卡消失）。
- **可借鉴**：TUN 中间人分层、ICS 拓扑切换、fake-ip+DNS 劫持、**用户态改写 IP 包（TTL/IPID/UA，比 nft 灵活）**。
- **对比**：Captun impostor-drop（子代理 3）比 TUN 拓扑切换更直接（专解 ICS 冲突）。

**综合判断（当前）**：**Windows 优先**——Captun impostor-drop（解卡点，实测 80/80）+ EasyHotspot 关转发（加固）
+ 防检测逻辑从 OpenWrt 移植到代理出口（TTL/IPID/UA/NTP/IPv6 关/QUIC 逼 TCP）。**不用换 OpenWrt**（备选）。
工程量：2–5 天跑通，1–2 周到稳定（子代理 2 评估）。

### OpenWrt / iStoreOS 方案研究（子代理）—— 防共享检测明显更强

**核心**：OpenWrt 上**认证与共享检测在路由器 WAN 侧以单一身份完成，透明代理在内核 netfilter（TPROXY/REDIRECT）**，
**彻底绕开 Windows ICS full NAT + WinDivert 抓不到手机单播的卡点**。

**对比（决定方向）**：
| 维度 | Windows（Captun impostor-drop） | OpenWrt / iStoreOS |
|---|---|---|
| 手机流量捕获 | FORWARD 抓 + impostor-drop（可行但有坑） | **内核 netfilter TPROXY/REDIRECT，天然无旁路** |
| 校园网认证 | 宿主机认证，手机另需处理 | **路由器 WAN 单点认证**（mentohust/minieap/drcom/go-esurfing/Portal 脚本） |
| **防共享检测** | **弱**（手机流量特征仍暴露，难归一化） | **强**（代理加密出口 + UA3F 归一化 TTL/UA/时间戳/Desync） |
| 现有 proxy | Windows 构建 | **hotspot-proxy-openwrt-arm64/armv5/armv7/mipsle/x64/x86 直接可用** |
| 硬件 | 现有（不换） | x86 软路由（N100/低功耗）+ AP |

**防共享检测是关键差异**：Windows 上手机流量特征（TTL/UA/时间戳）仍暴露，归一化难；
OpenWrt 上**透明代理（加密出口）本身就在对抗 DPI/UA 检测**——LAN 侧多设备统一送进代理，
出 WAN 是单一加密流 + UA3F 归一化 UA/TTL/时间戳，校园网看到「一台加密上网的单设备」。
**这正是 OneNetShare 的核心价值，在 OpenWrt 上更能实现。**

**OpenWrt 方案要点**：
- 透明代理：自建 nftables/iptables TPROXY（首选，复用 Go proxy）；TPROXY 支持 UDP（QUIC），REDIRECT 不支持 UDP。
- WAN 认证：按学校类型（锐捷→mentohust/minieap；Dr.COM→dogcom；天翼→go-esurfing；Web Portal→Portal Loginer/cron 脚本）。
  统一用 `generate_204` 探针判断在线 + 指数退避。
- 防共享：**UA3F**（TTL+UA+时间戳+Desync），认证域名/内网段走 DIRECT，关 DNS 重绑定保护。
- 无线 AP：**MT7922 不做主力 AP**（3dBm 功率锁死、单频、带机少、6GHz 不可靠）——推荐**外挂成品 AP/二手硬路由**，
  或 **MT7915/MT7916（AP 级带功放）**；Intel AX 只能当客户端。
- 部署：主路由（推荐，全屋零配置）或旁路由（可回退）。
- iStoreOS 更适合非专业用户（界面友好、内置无线驱动、Docker），但商店**无 OpenClash/PassWall**（需手动装 ipk）。

**关键坑（防踩）**：
1. **认证 × 透明代理死循环**：认证域名/内网段必须排除出代理（DIRECT/绕过），探针用 `allow_redirects=False` 三重校验。
2. **DNS 重绑定保护必须关**（OpenWrt 默认开，会拒解析校园网认证内网域名→登录页打不开）。
3. 部分学校 DPI/时间戳检测升级：单靠 TTL/UA 不够，必须依赖代理加密 + UA3F Desync。

**方向判断（修正）**：**OpenWrt/iStoreOS 优先**（防共享检测是核心诉求，OpenWrt 天然更强；现有 Go proxy OpenWrt 产物可复用）；
**Windows（Captun impostor-drop）为「不换硬件的备选」**（能解抓包卡点，但防检测弱）。

### proxy 移植 OpenWrt（子代理）—— 改动点与工作量

**必须用 TPROXY**（支持 TCP+UDP/QUIC）；REDIRECT 仅 TCP（UDP 拿不到原始目的，QUIC 失效）。

**Go 实现 TPROXY**：
- TCP：`net.ListenConfig.Control` + `unix.SetsockoptInt(fd, SOL_IP, IP_TRANSPARENT, 1)`；原始目的=`conn.LocalAddr()`。
- UDP：加 `IP_RECVORIGDSTADDR`，`ReadMsgUDP` 的 OOB 解析原始目的；**回写伪装源**（`IP_TRANSPARENT`+`SO_REUSEADDR`，bind 原始目标地址）。
- 参考：sing-box `common/redir`、`imgk/go-tproxy`、`djylb/netx/transparent`（可直接引入）。
- 依赖：`golang.org/x/sys/unix`（不要用 syscall 常量，mipsle 交叉编译会缺）。

**防火墙规则（nft/iptables）**：
- `ip rule add fwmark 1 lookup 100` + `ip route add local default dev lo table 100`（TPROXY 必需）
- mangle PREROUTING：`-m socket -j DIVERT`（防循环）+ 排除内网/本地 + `-i br-lan -p tcp/udp -j TPROXY --on-port <proxy> --on-ip 127.0.0.1 --tproxy-mark 0x1/0x1`
- **必须关 flow offloading**（否则 TPROXY/TTL 被 fastpath 绕过——头号根因）
- OpenWrt 23.05+/24.10 用 nftables（fw4），`kmod-nft-tproxy`；勿装 `iptables-zz-legacy`。

**防检测（在出口统一）**：
- TTL：WAN postrouting `ip ttl set 64`（防火墙层，别交给 ua3f 只管代理流量）。
- UA：**OneNetShare proxy 现有 header 注入逻辑复用**（透明代理内改明文 HTTP）。
- 封 QUIC（`udp dport 443 reject`）、关 IPv6、NTP 本地收敛。

**认证（esurfing，Go 可复用 xxmod/EsurfingGo）**：**认证流量必须绕过透明代理**（否则死锁）——
`SO_BINDTODEVICE` 绑 WAN / iptables 排除认证目标 / 未认证先关代理，配合 `generate_204` 探针 + 指数退避。

**代码改动**：平台抽象（`capture` 拆 windows/linux build tag）+ Linux TPROXY listener（TCP/UDP）+ UDP 回写 + WAN 出口绑定。
**复用**：用户态栈（gvisor）、转发、设备伪造（UA/headers）、esurfing 认证核心。

**⚠️ 当前 build 目录的 OpenWrt 二进制不能直接用**（走 WinDivert 路径），**必须按 build tag 重新编译 Linux 透明分支**。

**工作量**：约 **7–11 人天**（TPROXY listener 2–4 天 + 防火墙 1 天 + 认证绑定 0.5–1 天 + 防检测 0.5 天 + 调试 3–5 天）。
**路线**：先 TCP+TPROXY+TTL+认证 → 再 UDP/QUIC → 最后防检测细化。

### 无 NAT 热点研究（子代理 5）—— hostednetwork 死，但有个零成本验证

- **hostednetwork standalone ICS 确实无 NAT**（子网 `192.168.173.0/24`，区别于 full ICS 的 `192.168.137.0/24`）。
- **但 MT7922 是 WDI 驱动模型，不支持 legacy SoftAP**——`netsh wlan hostednetwork` 在 MT7922 上
  **跑不起来**（`Hosted network supported: No`，MT7921 同族实测）。**改注册表/替换 ipnat.sys 无效**。
  → **「hostednetwork 无 NAT」方案（方案 D）在 MT7922 上死**。需另插旧芯片 USB 网卡（RTL8812 等），但未验证。
- **Wi-Fi Direct GO 本身无 NAT**（纯 L2），但 **Windows Mobile Hotspot = Wi-Fi Direct GO + ICS full NAT**（UI 开的热点必带 NAT）；纯 WFD GO 无 DHCP、无原生 UI。
- **GitHub 无「hostednetwork + 透明代理」组合项目**（空白领域）。

**⚠️ 零成本验证（子代理 5 建议，值得先做）**：
> 即便 Mobile Hotspot 是 ICS NAT，**手机原始单播（src=192.168.137.x）理论上也出现在 Wi-Fi Direct
> 虚拟适配器上**（子代理假设 NAT 发生在 WAN 侧）。**用 WinDivert 绑定「Microsoft Wi-Fi Direct Virtual
> Adapter」（ifIdx 21）试抓**——若抓到原始单播，**不需要无 NAT 热点，直接在移动热点上做透明代理（Captun）**。

**但注意**：pktmon 铁证显示手机 SYN 在宿主被 NAT（src→172.17.72.196），WinDivert（src filter）抓不到——
**子代理 5 的「NAT 在 WAN 侧」假设可能与 pktmon 矛盾**。零成本验证 1 分钟即可定真：抓到→Captun 直接可行；
抓不到→确认 NAT 在接口层之上，Windows 只能走 Captun impostor-drop（FORWARD 层抓 NAT 前）。

### OpenWrt 构建产物代际（用户关注，2026-12-21 晚）

`proxy/build/hotspot-proxy-openwrt-*`（约 **2026-12-16** 构建）vs 当前 Windows 构建
（`dev-20261221-211550-b557ef0`，**12/21**）——**落后多次迭代**。

**本地 git 核对：2026-12-16 19:00 后 dev 有 102 个 commit**——OpenWrt 产物落后 **102 代**
（好十几代迭代，用户判断准确）。代际子代理深挖功能差异中；新功能（DHCP server、stopICS、
DNS server、portal 204、防检测细化、认证更新等）OpenWrt 产物均缺。

子代理已确认：**现有 OpenWrt 二进制走 WinDivert 路径，不能直接用**——移植需按 build tag
重编 Linux 透明分支。**平台无关代码（proxy 转发 / esurfing 认证 / 防检测注入 / 用户态栈）
可直接搬，Windows 特有（WinDivert / capture / stopICS / DHCP）需替换。**

### WinDivert/WFP/TUN 技术研究（子代理 6）—— 最干净 Windows 方案

**WinDivert 任何层都看不到 ICS NAT 之前的包**（`NETWORK_FORWARD`=post-NAT，Issue #132 铁证：
看到 NAT 后地址 172.20.18.33，看不到客户端 192.168.100.2）——**与子代理 2/3（ZEEload/Captun
「FORWARD 抓 pre-NAT」实证）矛盾**，需实测分辨（可能移动热点 WinNAT 交互特殊）。

**唯一能拿 pre-NAT 的路径**：
- **① 改 WinDivert weight（推荐，工程量小）**：克隆 WinDivert，`sys/windivert.c` 的 forward 层
  `sublayer_weight` 从 `UINT16_MAX` 改成**大 UINT64**（压过 WinNAT 的 callout），重编译 `.sys`+
  重签名 → **WinDivert 用户态 API 直接看到 pre-NAT 手机包（src=手机IP:原始端口 齐全）** →
  用户态代理复刻 anyproxy/ZEELoad 模式：抓 SYN→改写 dst→本地代理→拨真实服务器→回程注入。
  **驱动 0.5–1 人日 + 代理 3–7 人日**。**签名是障碍**（需 test-sign 或证书）。
- **② 自写 WFP callout（正统）**：高 weight sublayer + `FWP_ACTION_BLOCK` + `FwpsInjectForward`/
  `FwpsPendPacket` + 回程 `FwpsInjectNetworkReceive`。**5–15 人日**，签名/蓝屏风险。
- **不可行**：WinDivert 任意层、TUN+路由（内置 ICS 照常 NAT）、WFP ALE 重定向（只拦本机 socket）。

**与 Captun（子代理 3，实测 80/80）关系**：Captun 用「FORWARD 抓 + 丢 impostor 副本」，若实测
确实拿不到原始 src（post-NAT），Captun 的 80/80 可能靠特殊处理；**改 WinDivert weight（①）能拿到
完整原始五元组，最干净**——但需重签名。**优先级：先零成本验证（WinDivert 绑 ifIdx 21 试抓）→
若不行，评估 Captun（免签名）vs 改 weight（需签名）vs OpenWrt（推荐）。**

### ⭐ 零成本验证结果（2026-12-21 22:2x）—— 决定性：**pre-NAT 可抓，Captun 可行**

**工具**：`proxy/cmd/windivert-probe`（WinDivert FORWARD + NETWORK 层对比抓手机单播）。
**实测**（宿主 60 秒，手机产生公网流量）：

```
[FORWARD/src] 192.168.137.169:59080 -> 180.153.201.124:80 TCP SYN ifIdx=17   ← 手机原始 src！
[FORWARD/src] 192.168.137.169:36464 -> 120.232.71.42:443 TCP SYN ifIdx=17
[FORWARD/src] 192.168.137.169:11401 -> 114.114.114.114:53 UDP ifIdx=17
[NETWORK/src] 192.168.137.169:31755 -> 192.168.137.1:53 UDP ifIdx=21        ← 只有 DNS/组播
```

**统计**：60 秒内 `FORWARD/src` 2138 条，其中 **2131 条 src=192.168.137.169（手机原始），0 条 src=172.17.x（NAT 后）**。

**结论（铁证）**：
1. **WinDivert `NETWORK_FORWARD` 层能抓到手机 pre-NAT 原始单播**（src=192.168.137.169，dst=公网）
   ——**子代理 2/3（ZEEload/Captun）正确，子代理 6（Issue #132 post-NAT）在此场景不适用**
   （移动热点 WinNAT 的 FORWARD 抓包点在 NAT 之前）。
2. **NETWORK 层只抓 DNS:53（→网关）和组播，抓不到公网单播**——印证现有 `capture_windows.go`
   用 NETWORK 层失败的根本原因（pktmon 铁证一致：NAT 发生在 FORWARD 之后、WAN 出口之前）。
3. **手机实际热点接口 ifIdx=17**（不是 21）；过滤用 src∈子网不依赖 ifIdx，故抓到。

**→ 方向定案：Windows Captun / ZEEload 方案（FORWARD 抓 + NETWORK 注入 + impostor-drop）直接可行**，
免签名、免驱动重编译、免 OpenWrt 硬件。**OpenWrt 降为备选**（防检测更强，但需额外硬件）。

**实现要点（下一阶段）**：
- `capture_windows.go` 改 **双句柄**：`handle1` = FORWARD 层抓手机 src∈子网（drop，不 reinject）；
  `handle2` = NETWORK 层注入改写副本到本机代理端口。
- 加 **impostor-drop**（Captun 实证）：priority=3000 两个句柄丢弃 NAT 注入副本
  （FORWARD + NETWORK），引擎回包 priority=0 注入，80/80 连接正常关闭（修 169/174 RST）。
- 防检测（TTL/UA/headers）在代理出口注入（现有代码逻辑直接复用）。
- **可选叠加**：`Set-NetIPInterface -Forwarding Disabled`（热点网卡，EasyHotspot 做法）——但
  Captun 方案已实测可行（NAT 照跑），非必需；**绝不停 SharedAccess**（拆 AP，已判死）。

**下一步**：实现双句柄 + impostor-drop → 构建 x64/x86 → push → 发布 dev → 宿主 35323 实测。

**下一步（按优先级）**：
1. **重启 ICS 测试**（1 分钟，成本极低）：`Restart-Service SharedAccess` + 关开热点 + 手机重连。
   Fix-Hotspot 表明这类「连上无网」常是 **ICS 运行实例状态损坏**，重启可修复 NAT 表/DNS proxy。
   - 若通 → **根因是 ICS 实例损坏**，修复极简，手机直接经 ICS 上网（无需 proxy 单播转发）。
2. 若不通 → 研究 **WFP（Windows Filtering Platform）** 是否能在 ICS NAT 之前拦截手机单播，
   或深挖 ICS NAT 半坏（SYN-ACK 不 un-NAT）的根因与修复。

## 8. 备选方案（B：WinDivert LAYER_2）—— 若 A 的 AP 掉线则考虑

- 用 WinDivert **LAYER_2** 抓手机单播（在 ICS NAT 之前），解析以太网帧喂 TUN
- ICS 保留（DHCP + AP 都不动）
- 代价大：L2 解析 + ARP 处理 + 需知道手机 MAC
- **只在方案 A 导致 AP 掉线且无法挽回时用**

## 9. 环境信息（勿改，只读）

| 项 | 值 |
|---|---|
| 手机 IP | `192.168.137.169`（WiFi wlan0），网关 `192.168.137.1` |
| 热点 | SSID `11111223`，Wi-Fi Direct #2（ifIndex 21，MAC `62-FF-9E-90-37-BE`）|
| 宿主上游 | 以太网 `172.17.72.196/20`，网关 `172.17.64.1`（校园网）|
| TUN | `10.66.0.1/24`，DNS `223.5.5.5` |
| 上游 DNS | `223.5.5.5`/`114.114.114.114`/`8.8.8.8` |
| 探测目标 | `connect.rom.miui.com`（`captive_portal_http_url=null` → MIUI 默认）|
| 上游可达性 | `connect.rom.miui.com:80/443`、`connectivitycheck.gstatic.com:80/443` **可达**；`clients3.google.com`/`1.1.1.1` **不可达**（校园网拦）|
| 手机工具 | `curl`/`nc`/`tcpdump` 可用（`tcpdump` 需 root，不可用）；`su` 无 |
| adb | `C:\Users\Administrator\Downloads\搞机工具箱10.1.0\搞机工具箱10.1.0\adb.exe` |
| Git | `C:\Program Files\Git\cmd\git.exe`；token `C:\Users\Administrator\Documents\token.txt` |
| Go | `C:\go126\bin`；MSBuild `C:\BuildTools\MSBuild\Current\Bin\MSBuild.exe` |
| 构建 | `scripts/release-dev.ps1` |

## 10. 诊断工具箱（后续排查用）

### 手机侧（adb，只读）
```powershell
# 手机路由/策略路由
adb shell ip route show table all
adb shell ip rule
adb shell ip route get 202.69.4.32

# 手机连通性（ICMP vs TCP 对比——关键）
adb shell ping -c 2 -I wlan0 202.69.4.32      # ICMP 通？
adb shell curl -m 5 http://202.69.4.32/       # TCP 通？(HTTP_CODE=000 超时)

# 手机 socket 状态（SYN_SENT=02 说明发了 SYN 没回包）
adb shell "curl -m 6 http://202.69.4.32/ >/dev/null 2>&1 & CPID=\$!; sleep 2; cat /proc/net/tcp | grep -iE '200445CA|local_address' | head; kill \$CPID 2>/dev/null"

# 手机网络验证状态
adb shell dumpsys connectivity | grep -iE 'VALIDATED|NetworkAgentInfo|handleNetworkValidationResult'

# 手机探测 logcat
adb logcat -d | findstr /i "ValidationProbeEvent NetworkMonitor PROBE_HTTP PROBE_HTTPS"
```

### 宿主侧（pktmon 抓包——决定性）
```powershell
pktmon filter remove -a
pktmon filter add -t tcp -i 202.69.4.32
pktmon start --etw -f C:\Users\35323\phone_cap.etl
# 手机 curl 期间抓包
pktmon stop
# 解析 ETL 用脚本提取 IP 包（见下）
```

### ETL 解析（PowerShell 脚本，提取 IP 头）
```powershell
$bytes = [System.IO.File]::ReadAllBytes("phone_cap.etl")
for ($i=0; $i -lt $bytes.Length-20; $i++) {
  if ($bytes[$i] -eq 0x45) {
    $s="$($bytes[$i+12]).$($bytes[$i+13]).$($bytes[$i+14]).$($bytes[$i+15])"
    $d="$($bytes[$i+16]).$($bytes[$i+17]).$($bytes[$i+18]).$($bytes[$i+19])"
    if ($s -eq "192.168.137.169" -or $d -eq "192.168.137.169" -or $d -eq "202.69.4.32" -or $s -eq "202.69.4.32") {
      $p=switch($bytes[$i+9]){6{"TCP"}17{"UDP"}1{"ICMP"}default{"?"}}
      "offset=$i $s -> $d proto=$p"
    }
  }
}
```
**关键看**：手机 SYN（192.168.137.169→202.69.4.32）出现 + 宿主 IP SYN（172.17.72.196→202.69.4.32）
出现 + **无** 202.69.4.32→192.168.137.169 的 SYN-ACK = ICS NAT 半坏（根因）。

## 11. 避坑清单（下次不要再踩）

- [ ] **手机默认路由要看 `ip route show table all` + `ip rule`**，不能只看 `ip route`（主表）。
- [ ] **`ping` 通 ≠ TCP 通**：必须分别测（ICMP 走宿主转发，TCP 走 WinDivert→TUN，路径不同）。
- [ ] **`Get-NetNat` 为空 ≠ ICS 没 NAT**：无活跃连接时为空，不代表没 NAT。用 pktmon 看真。
- [ ] **WinDivert 抓组播不抓单播** = 单播被更低层（ICS）处理了，不是 filter 问题。
- [ ] **`conns=0` 要先确认手机路由生效**：早期手机无默认路由时 conns=0 是假象。
- [ ] **`captive_portal_http_url=null` 用 MIUI 默认**，探测目标是 hostname 公网 IP，不是网关。
- [ ] **204 是必要非充分**：探测目标须公网 IP，`use_https=1` 时 HTTPS 失败→PARTIAL 不算验证。
- [ ] **adb 只能诊断**，产品不能依赖用户开 adb。
- [ ] **设代理方案已死**（HTTP 承载不了 UDP + Android 设代理禁 QUIC），不要再试。
- [ ] **停 ICS 后网关 IP 短暂丢失是正常过渡**（AP 重建），不是永久掉线——回退阈值要 ≥20 秒，别用 2 秒误判。
- [ ] **DHCP server 绑 `0.0.0.0:67` 会收上游以太网 DHCP**：必须 `isLocalMAC` 过滤本地接口 MAC。
- [ ] **DHCP 回包源 IP 必须=网关**（手机认 option 54 也看源 IP）：优先绑 `gw:67`，轮询等网关 IP 恢复。
- [ ] **停 SharedAccess = 移动热点 AP 永久掉线**（网关 IP 持续丢失>20s，21:20 实测铁证）——**方案 A 不可行，别再试**。
- [ ] **WinDivert 没有 LAYER_2**（它是 IP 层驱动，抓不到以太网帧）——原「方案 B：WinDivert L2」不可行。
- [ ] **ICS NAT 半坏（SYN-ACK 不 un-NAT）可能是 ICS 实例状态损坏**：先试 `Restart-Service SharedAccess` + 关开热点，修复则无需 proxy 单播转发。

---

## 12. 最小验证 v1→v6（2026-12-21 23:30，回包到达路径迭代）

**根因**：手机公网单播被 FORWARD 层抓（drop），用户态栈 dial 上游，但**回包到不了手机**。
- v1（NETWORK Outbound 注入）：src=公网非本机地址**被源校验拒** → down_bytes=0。
- v2（NETWORK Inbound 注入）：Inbound=本机接收语义，OS **不转发**到热点口 → down_bytes=0。
- v3（TUN 写回）：captive 204 达手机（本机直接路由 OK），但 TUN 写回（转发路径）不达；
etsh global forwarding 接口级不生效。
- v4（+Set-NetIPInterface 转发）：转发开成功，但 TUN **虚拟接口转发不可靠** → down_bytes=0。
- v5（FORWARD 注入 Outbound=0）：WinDivertSend 成功但 down_bytes=0 —— **对照 Captun 铁证两 bug**：
  1. **没设 Outbound 位（bit 17）**，方向错；
  2. **IfIdx 被 FORWARD 捕获覆盖成 WAN**（FORWARD 层 IfIdx 是 way out=WAN，非热点口）→ 回包发去公网。
- **v6（74cde6e）**：sendInjected = **Outbound=1（bit 17）+ IfIdx=热点口（枚举）**，独立 SEND-ONLY 句柄（filter="false"），FORWARD 优先回退 NETWORK，WinDivertHelperCalcChecksums 修校验和，**不从 FORWARD 捕获学 IfIdx**。

**Captun（SinaXhpm/captun）divert.rs 铁证**：FORWARD 注入用 Address::outbound（Outbound bit 17）+ 热点口 IfIdx；注入用独立 SEND-ONLY 句柄；IfIdx 只从 NETWORK inbound 学（FORWARD 是 way out）。**v6 已对齐**。

**v6 判读**：down_bytes>0 + 手机上网 = 通过；仍 0 = 发 proxy.log 查 IfIdx/方向/ICS 丢弃（下一步加 impostor-drop）。

### 12.1 v6.1（93fd019）—— 决定性：FORWARD 注入成功但被 ICS 丢

v6.1 加独立 FORWARD 失败日志 + 首次成功注入日志。实测（01:17）：`FORWARD 注入成功
#1/#2/#3（IfIdx=21，len=44）`、`FORWARD 捕获 IfIdx=17（way out=WAN）`、dial_ok=92、
captive 204 达手机，但 **down_bytes=0** → **FORWARD 注入成功但包被 ICS 坏掉的反向
NAT 丢弃**。

**决定性洞察**：captive 204（src=192.168.137.1 本机地址）达手机 = 本机直发不经转发
路径；注入回包（src=公网非本机）必须走转发路径 → 被 ICS 反向 NAT 丢。这解释 v1-v6
全败。WinDivert DLL 46KB=1.x 无 LAYER_2（2.x 才有）→ L2 注入排除。

### 12.2 v6.2（baa40ef）→ v6.3（21babe3）—— 照搬 EasyHotspot「绕过 ICS」三件套

子代理源码级分析（`EasyHotspot-reuse-report.md`，winspot EXPERIMENTS.md / Captun
ARCHITECTURE.md / windivert.h 铁证）：

- **只有 EasyHotspot「绕过 ICS」路线适配我们**：winspot-proxy-cli/Captun/CruiseShare/
  mihomo 都**依赖 ICS 反向 NAT 正常**，我们 ICS 坏 → 必失败，弃用。
- **0x10 = WINDIVERT_FLAG_NO_INSTALL**（标准 flag）；0x12=DROP，0x18=SEND_ONLY。
- **addr[10]=0xe2** = Outbound(bit17) + IP/TCP/UDP 校验和有效(bit21/22/23) = 32 位
  Flags **0xE20000**（v6 只设 Outbound，缺校验和位，驱动可能重算/拒）。

**v6.2 改动**：回包注入 FORWARD→**NETWORK 层**（layer=0，Outbound=1，**IfIdx=0** 按
dst 路由，本地投递 L2 绕过 ICS）；热点口转发启用→**禁用**（`Set-NetIPInterface
-InterfaceIndex <热点口> -Forwarding Disabled`，只禁热点口，ICS 保留 DHCP）。

**v6.3 改动**（补 P0-2 关键块）：
1. **抓包 FORWARD→NETWORK-INBOUND**（filter 加 `and inbound` + 组播排除
   `ip.DstAddr<224.0.0.0`，WinDivert 语法严禁 `not(...)`），消费不 reinject（flags=0
   =drop）→ ICS 拿不到原包（无 impostor 泄漏）。禁转发后 FORWARD 层抓不到手机包。
2. `sendInjected` Flags=layer|**0xE20000**（Outbound+三校验和位），CalcChecksums 传
   addr 大小。
3. main.go 退出时恢复热点口转发（defer，防测试迭代后手机断网）。

**v6.3 判读**：`NETWORK-INBOUND 捕获 IfIdx=21` + `NETWORK 层注入成功` + **down_bytes
增长** + 手机上网 = ✅ 通过；`已捕获 0 包` = 需换 ndisapi-go（WinPkFilter NDIS L2，
`FilterActionBlock` 消费，子代理 B 方案）；注入成功但 down_bytes=0 = 查 addr 位/源校验。

### 12.3 v6.3 实测（12/22 15:51）—— NETWORK-INBOUND 抓包 0 包，子代理风险 1 实锤

**结果**：`已捕获 0 包`、conns=0、dial_ok=0、down_bytes=0。captive 204 达手机
（client=192.168.137.169:60492），`已禁用热点口 IPv4 转发`（ifIdx=24）。

**诊断**：禁用热点口转发后手机公网单播**不再走 WinDivert 可见路径**（FORWARD 饿死，
NETWORK-INBOUND 也 0 包）→ **ICS 在 WinDivert 之前（NDIS/物理层）处理/吸收手机包**，
正是 EasyHotspot 注释：`NDIS receives the client's original packets before
ICS/NAT, which can absorb forwarded traffic before WinDivert's forward layer`。

**唯一铁证路线 = EasyHotspot：NDIS 物理层抓包（ICS 之前）+ 禁转发 + NETWORK 注入**。
- pktmon（root cause 已证）与 EasyHotspot ETW/NDIS 都能在 ICS 之前抓到手机包。
- Go 实现 = **`github.com/wiresock/ndisapi-go`**（WinPkFilter NDIS L2，
  `NewQueuedMultiInterfacePacketFilter`，`FilterActionBlock` 消费，解析
  Ethernet/802.11 MSDU + LLC/SNAP）。需装 WinPkFilter 驱动。
- 回包注入保留 v6.3 的 NETWORK 层 + 0xE20000 + IfIdx=0（EasyHotspot 铁证，已就位）。

### 12.4 根因引擎修正（12/22 子代理研究）：WinNAT 不是 ICS（重大）

现代 Win11 移动热点的 NAT 引擎是 **`winnat.sys`（WinNAT 内核驱动）**，不是
`SharedAccess`（两者互斥）。v6.3「禁转发后 WinDivert 抓不到包」真正原因 = **WinNAT 在
WFP FORWARD 层之前就完成 SNAT 并注入**；坏的是 **WinNAT 动态会话表反向 un-NAT**
（`Get-NetNatSession`）。`Add-NetNatStaticMapping` 是 DNAT 入站，救不了出向回包
un-NAT——排除。最佳方向 = **避开/修复 WAN NAT**，不是抓包重注入。

**零成本兜底**：重启 WinNAT（`net stop winnat; net start winnat` 重建会话表；绝不动
sharedaccess——21:20 已证会拆 AP）。若修好则手机直连即上网，无需透明代理。

**免驱动抓包备选（A）**：系统内置 ETW `Microsoft-Windows-NDIS-PacketCapture` +
`github.com/tekert/goetw` 实时消费（EasyHotspot 的 Go 版，免装驱动）。PowerShell 建
会话（内置）→ goetw FromTraces attach → DecodeNDIS（802.11 MSDU/以太→IPv4）→ 喂栈 +
20ms FLUSH。⚠️ GPL-3.0（闭源商用走裸 syscall 备选）。排除 WFP NDIS（需内核 callout）、
pktmon（非实时）、ndisapi-go（需装驱动）。

**OpenWrt 备选（C）**：iStoreOS x86_64 VM 旁路由（~40-60min，不刷机）+ 现成防检测
（nftables TTL + zapret + OpenClash/redsocks + nft 丢 UDP443）。坑：22.03+ 用 nft
（iptables TTL 不生效）；旁路由 DHCP 必须关；手机关 IPv6。

**下一步（零成本优先）**：① 重启 WinNAT（host 35323）→ 手机直连测；② 不行 →
New-NetNat 重建（Tailscale-WiFi-Bridge.ps1 思路）；③ 都不行 → A（ETW/goetw）或 C。

### 12.5 决策：转战 OpenWrt（12/22）

v6.3 实锤 WinDivert 抓不到手机包（WinNAT 在 FORWARD 前 SNAT），WinNAT 重启可能修但
**防检测必须在代理层做**（TTL/UA 需代理改）。决定**转战 OpenWrt**——把 TTL 归一化/
DPI 绕过/透明代理/关 IPv6/NTP/QUIC 逼 TCP 全换成 OpenWrt 现成组件，彻底绕开 WinNAT。

**选定路线**（子代理报告 `openwrt-quicktest.md`）：Windows 宿主跑 **iStoreOS x86_64
虚拟机（旁路由）**（~40-60min，不刷机）→ 手机连主路由 Wi-Fi，手动网关+DNS=旁路由 IP，
关手机 IPv6。**现成防检测**：nftables TTL 归一化（22.03+ 用 nft）、zapret（DPI 绕过）、
OpenClash/redsocks（透明代理）、关 IPv6/NTP、nft 丢 UDP 443（QUIC 逼 TCP）。

**配置脚本已入仓**：`openwrt/README.md`（完整执行指南）、`openwrt/ttl-normalize.nft`
（TTL 规则模板）、`openwrt/anti-detect-setup.sh`（一键防检测：TTL+关IPv6/NTP+丢UDP443）。

**坑**：① 22.03+ 用 nft 不用 iptables；② 旁路由 DHCP 必须关；③ 网关+DNS 一起指旁路由；
④ 手机关 IPv6；⑤ 25.x+ 包为 .apk 需 `apk add --allow-untrusted`。