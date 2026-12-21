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
