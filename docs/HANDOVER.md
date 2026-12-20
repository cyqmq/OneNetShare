# OneNetShare 接手与维护指南

> 本文件是后续维护者的起点。它汇总了项目定位、架构、配置体系、构建方法、验证结果与已知边界。
> 最后更新：2026-12-18（移动热点 + 正向代理实证通过）。

## 1. 项目定位

OneNetShare 的目标是**让校园网检测不到「共享上网 / 代理」痕迹**：把 LAN 侧不同终端（手机、电脑）的出站流量收敛为**同一台设备的画像**，从而避免校园网按「多终端特征 / TTL 递减 / 代理特征」识别共享。

当前默认运行在「**校园网识别验证模式**」：只开启代理与只读监控，所有主动改写 / 封堵默认关闭。目的是先确认校园网是否能识别到共享，再逐项开启防护。**不要**一上来就全开。

技术形态是「Windows 原型验证 + OpenWrt/iStoreOS 最终部署」：

| 模块 | 技术栈 | 作用 |
|------|--------|------|
| `WifiHotspot/` | C# / WinForms，.NET Framework 4.8，x86 | Windows 10/11 创建热点 + ICS 共享 + 各防护模块的启动/停止/状态 UI |
| `proxy/` | Go 1.22，单文件二进制 | 透明/正向代理 + HTTP Header 归一化 + DeviceForge + 内嵌 DNS/NTP/mDNS/DHCP + TUN |
| `openwrt/` | Shell + nftables | OpenWrt/iStoreOS TTL/Hop Limit 出口归一化 |

`proxy/` 是核心：它同时服务 Windows（`forward` 正向代理 / `tun` Wintun 全局接管）与 OpenWrt/iStoreOS（`redirect`/`tproxy`/`tun` 透明接管）。

## 2. 流量路径（数据流）

### 2.1 OpenWrt REDIRECT 模式（默认）

```
手机/电脑 → 网关 LAN → iptables nat PREROUTING: HOTSPOT_PROXY 链
         → TCP 80/443, UDP 53/123/5353(显式端口) REDIRECT 到 18080/18443/18xxx
         → hotspot-proxy 读 SO_ORIGINAL_DST
         → 用 net.Dial 从网关内核【重新发起】TCP 连接 → 校园网
```

关键点：代理**不是**转发，而是每次 `net.Dial` 新建 socket。因此 WAN 侧看到的 TCP/IP 层参数（ISN、窗口、MSS、时间戳、源 IP、IPID）**天然是网关指纹**，不会透传下游终端特征。这正是「出口指纹统一」的根本机制。

### 2.2 OpenWrt TUN 模式

```
手机/电脑 → 网关 → TUN 虚拟网卡 (用户态)
         → hotspot-proxy 精简 TCP 状态机 (SYN/SYN-ACK/ACK/DATA/FIN/RST)
         → HTTP 80 按消息边界解析并应用 Header 画像
         → 出站仍由网关 net.Dial 发起
```

TUN 模式能接管**全端口 UDP**（REDIRECT 做不到），并统一 IPID/窗口等由我们自己生成的字段（模拟网关栈）。Windows 侧对应 Wintun 全局接管。

### 2.3 Windows ICS 模式（native）

```
有线入口网卡(ICS Public) → Windows ICS/NAT → 热点虚拟网卡(ICS Private) → 手机
```

Windows 原生 ICS 占用 UDP:53。内嵌 DNS 需开全局 TUN 才能接手。有线入口模式下，WinDivert 网络层归一化被跳过，IPv6/Portal/出站封堵只作用于热点接口 ifIdx，避免改写上游有线流量。

## 3. 模块架构

### 3.1 proxy (Go)

```
proxy/
├── cmd/hotspot-proxy/main.go        # 入口：加载配置、启动代理/TUN/监控/状态服务、信号处理
├── internal/
│   ├── config/                      # Config 模型、内置画像、UA 预设、一致性自检、配置加载器(热重载)
│   │   ├── config.go                #   Config/Loader/默认值/域名匹配
│   │   ├── presets.go               #   内置浏览器画像 (Chrome/Edge/Firefox/Safari/curl) 与 UA 构建
│   │   ├── ua_catalog.go            #   UA 预设库
│   │   ├── consistency.go           #   画像一致性自检 (identity=ok|warn)
│   │   └── captive.go               #   Captive 域名/路径匹配
│   ├── headers/rewrite.go           # HTTP Header 解析/重写引擎（含 TUN 等长写回）
│   ├── proxy/server.go              # 透明/正向代理、CONNECT 盲隧道、Captive 代答
│   ├── redirect/                    # SO_ORIGINAL_DST (Linux) / IP_TRANSPARENT
│   ├── deviceforge/                 # UDP/DNS/NTP/mDNS/DHCP 指纹收敛 + Captive
│   ├── tun/                         # TUN + TCP/UDP 状态机 (water 库, Windows Wintun)
│   ├── monitor/                     # TLS ClientHello 被动解析 (SNI/JA3)、UA 记录、统计
│   ├── outboundguard/               # 出站封堵 (QUIC/DoT/LLMNR/WS-D/广播/组播)
│   ├── netutil/                     # 出口绑定 (Linux/windows)
│   └── routes/                      # Windows 管理路由账本 (managedroutes.json)
├── configs/config.json              # 规则配置示例
├── configs/managedroutes.json       # Windows 管理路由策略示例
├── ipk/                             # opkg/IPK + LuCI 打包模板
└── scripts/                         # 部署/构建/看门狗/探测脚本
```

### 3.2 WifiHotspot (C#)

```
WifiHotspot/
├── Program.cs                       # 入口
├── MainForm.cs                      # 主窗体：仪表盘/配置/功能开关/运行监控/代理设置/环境检测
├── HotspotManager.cs                # 热点核心：移动热点 API + netsh 承载网络、ICS、WLAN 服务恢复
├── IcsManager.cs                    # ICS COM (HNetCfg.HNetShare)、DNS/DHCP 读写
├── MobileHotspotManager.cs          # Windows 移动热点 API (WinRT)
├── ProxyConfigManager.cs            # proxy/config.json 读写 (JavaScriptSerializer)
├── ProxyProcessManager.cs           # hotspot-proxy.exe 启停 + /status /shutdown
├── ProxyDiagnostics.cs              # 代理启动失败自动诊断
├── NetworkNormalizer.cs             # WinDivert 网络层 TTL/IPID/TCP 归一化
├── TrafficMonitor.cs                # WinDivert SNIFF 只读 TTL 监控
├── DnsMonitor.cs                    # WinDivert SNIFF 只读 UDP:53 监控
├── IPv6Guard.cs / PortalGuard.cs / OutboundGuard.cs   # 防护模块
├── ProxySettingsForm.cs             # 代理功能开关窗口
└── DiagnosisForm.cs / HotspotDiagnosis.cs             # 诊断
```

## 4. 配置体系

有三套配置，互不同构，需注意同步：

| 配置 | 位置 | 说明 |
|------|------|------|
| Windows GUI | `%AppData%\WifiHotspot\config.ini` | SSID/密码/拓扑/网卡 ID |
| 代理配置 | `proxy.exe` 同目录 `config.json` | 代理/DeviceForge/监控/TUN/出站封堵/画像 |
| 管理路由 | `config.json` 同目录 `managedroutes.json` | Windows 精确 IPv4 路由账本 |
| OpenWrt UCI | `/etc/config/hotspot-proxy` | 服务骨架 + Portal 白名单 + 自动认证 |

GUI 的 `ProxyConfigManager` 用 `JavaScriptSerializer` 读写 `config.json`，通过 `gui_generation` 让 Go 侧感知配置变更并热重载。

**配置项速查**（完整见 `proxy/README.md` 与 `config.go`）：
- `enabled` 全局代理开关；`mode` = `redirect`(OpenWrt 默认) / `forward`(Windows 默认) / `tproxy` / `tun`
- `deviceforge.*`：`enabled` 总开关；`headers`/`udp`/`dns`/`ntp`/`mdns`/`dhcp`/`captive` 子开关
- `monitor.*`：只读监控（ttl/ua/tls/dns）
- `network.*`：WinDivert 网络层归一化（ttl/ipid/tcp_options/mtu_clamp）
- `tun.*`：Wintun/用户态 TUN 接管
- `outbound_guard.*`：出站封堵
- `default_profile`/`ua_preset`：设备画像
- `ipv6_policy`/`ipv6_guard_enabled`、`portal_*`：IPv6/Portal 封堵（Windows GUI 侧执行）

## 5. 构建与工具链

### 5.1 Go (proxy)

- 需要 Go ≥ 1.22（`go.mod` 声明 `go 1.22`）。
- 依赖：`golang.org/x/sys`、`github.com/songgao/water`（TUN）。
- 模块代理：本项目开发机在无法直连 `proxy.golang.org` 时使用 `goproxy.cn`：
  ```sh
  go env -w GOPROXY="https://goproxy.cn,direct"
  ```

### 5.2 交叉编译目标

```sh
cd proxy
GOOS=linux  GOARCH=386    go build -o build/hotspot-proxy-openwrt-x86     ./cmd/hotspot-proxy
GOOS=linux  GOARCH=amd64  go build -o build/hotspot-proxy-openwrt-x64     ./cmd/hotspot-proxy
GOOS=linux  GOARCH=arm  GOARM=5 go build -o build/hotspot-proxy-openwrt-armv5  ./cmd/hotspot-proxy
GOOS=linux  GOARCH=arm  GOARM=7 go build -o build/hotspot-proxy-openwrt-armv7  ./cmd/hotspot-proxy
GOOS=linux  GOARCH=arm64  go build -o build/hotspot-proxy-openwrt-arm64  ./cmd/hotspot-proxy
GOOS=linux  GOARCH=mipsle go build -o build/hotspot-proxy-openwrt-mipsle ./cmd/hotspot-proxy
GOOS=windows GOARCH=386  go build -o build/hotspot-proxy-win-x86.exe    ./cmd/hotspot-proxy
GOOS=windows GOARCH=amd64 go build -o build/hotspot-proxy-win-x64.exe   ./cmd/hotspot-proxy
```

### 5.3 C# (WifiHotspot)

- 老式（非 SDK 风格）csproj，`ToolsVersion="15.0"`，目标 `.NET Framework v4.8`，平台 x86。
- 正确工具链：**Visual Studio 2022 Build Tools**，需组件：
  - `Microsoft.VisualStudio.Workload.ManagedDesktopBuildTools`（含 MSBuild 17.x、C# 编译器、.NET Framework 4.8 目标包）
  - `Microsoft.Net.Component.4.8.TargetingPack`
- 安装（无人值守）：
  ```sh
  vs_BuildTools.exe --quiet --wait --norestart --installPath C:\BuildTools --add Microsoft.VisualStudio.Workload.ManagedDesktopBuildTools --includeRecommended
  ```
- 构建：
  ```sh
  "C:\BuildTools\MSBuild\Current\Bin\MSBuild.exe" WifiHotspot.sln /p:Configuration=Release /p:Platform=x86
  ```

> ⚠️ 机器上自带的 `C:\Windows\Microsoft.NET\Framework64\v4.0.30319\MSBuild.exe` 也能跑，但会因缺 v4.8 参考程序集而降级用 .NET 4.0 引用集编译，产出的 exe **不是**可靠的 4.8 构建，切勿用它发布。

## 6. 验证结果（2026-12-16）

### 6.1 Go 侧：全部通过

| 检查 | 结果 |
|------|------|
| `go build` (windows/amd64) | ✅ |
| `go vet ./...` | ✅ |
| `go test ./...` | ✅ 全部包通过（config/deviceforge/headers/monitor/outboundguard/routes/tun） |
| 交叉编译 x86/x64/armv5/armv7/arm64/mipsle/win-x86/win-x64 | ✅ 全部成功 |

### 6.2 C# 侧：通过

- 工具链：Visual Studio 2022 Build Tools（MSBuild 17.14.60）+ .NET Framework 4.8 目标包。
- 构建命令：
  ```sh
  "C:\BuildTools\MSBuild\Current\Bin\MSBuild.exe" WifiHotspot.sln /p:Configuration=Release /p:Platform=x86
  ```
- 结果：`WifiHotspot\bin\x86\Release\WifiHotspot.exe`（约 201KB，TargetFramework v4.8）✅，无警告。
- 注意：需管理员权限运行；运行时需 `hotspot-proxy.exe`、`config.json`、WinDivert.dll/32.sys/64.sys（启用网络层归一化时）、`wintun.dll`（启用 TUN 时）同在程序目录。

## 7. 已知边界与未实现项

| 项 | 状态 | 位置 |
|----|------|------|
| TLS JA3/JA4 统一 | ❌ 未实现，客户端原始指纹透传 | `ProxySettingsForm.cs` 标注「未实现」 |
| WebRTC 本地 IP 防泄漏 | ❌ 未实现 | 同上 |
| STUN MESSAGE-INTEGRITY 重算 | ❌ 未实现 | 同上 |
| HTTPS 不解密，Captive HTTPS 探测只能断开、不能代答 | 设计限制 | `proxy/README.md` |
| REDIRECT 不支持全端口 UDP | 设计限制（用 TUN/TPROXY） | 同上 |
| DHCP 广播改写主要在 TUN 路径生效 | 设计限制 | 同上 |
| 校园网自动认证强耦合广东电信 ESurfingClient | 外部依赖 | 同上 |
| Windows 移动热点 NAT 反向翻译 | ❌ Wi-Fi Direct 虚拟网卡与 NetNat 不兼容（手动 NAT 反向静默丢、系统 ICS 不建 NAT）；用 forward 代理，手机显式配代理 | 见 §9 |

## 8. 后续工作（TODO）

- [x] C# 侧用 Build Tools 验证构建（已通过）
- [x] Go 代码审查（已确认若干问题，见附录 A）
- [x] 修复 forward 模式绝对 URI → origin-form 转换（`headers/rewrite.go`）
- [x] 修复 `IcsManager.RunCommand` 管道死锁风险（异步读）
- [ ] 评估并修复 `tun.go` 每包独立 goroutine 导致的 TCP 顺序/竞态（见附录 A 项 1）
- [ ] 在真实 WinDivert/TUN 环境做回归测试后，再合并涉及网络层的改动

## 9. Windows 移动热点部署实证（2026-12-18）

> 结论：这台物理机（校园网 `172.17.78.191/20`，以太网 Motorcomm YT6801）上，**Windows 移动热点的 Wi-Fi Direct 虚拟网卡无法做 NAT 反向翻译**（手动 NetNat 与系统 ICS 均失败）；**可靠且已验证的路径是「移动热点 + app 正向代理」**：手机配 Wi-Fi 代理 `192.168.137.1:18080`，流量经 PC socket 出网。已实测通过。

### 9.1 成功链路（已实测）

```
手机(Xiaomi, Android 17)
  → Wi-Fi 热点 11111223 (Microsoft Wi-Fi Direct Virtual Adapter #2, 192.168.137.1/24, BSSID 62-FF-9E-90-37-BE)
  → 手机 Wi-Fi 代理 = 192.168.137.1:18080   (HTTP/HTTPS 均走 forward 代理)
  → hotspot-proxy (Mode=forward) 用 PC socket net.Dial 连目标
  → 以太网 (172.17.78.191/20) → 校园网 172.17.64.1 → 公网
```

- 手机拿到 IP `192.168.137.169/24`、网关 `.1`、DNS `.1`（app 内嵌 DNS 转发器 `192.168.137.1:53 → 223.5.5.5`，手机 DNS 已通）。
- 手机浏览器访问 `https://www.baidu.com` **成功**。

### 9.2 为什么不用 NAT（根因）

pktmon 抓包（20:35 / 21:38）证据链：

| 步骤 | 证据 | 状态 |
|---|---|---|
| 手机 SYN 到公网 | `192.168.137.169.49104 > 113.105.155.52.443 [S]`（热点网卡） | ✅ |
| 手动 NAT 转发出去 | `172.17.78.191.59896 > 113.105.155.52.443 [S]` **同一序号**（以太网） | ✅ |
| 服务器回 SYN-ACK | `113.105.155.52.443 > 172.17.78.191.59896 [S.]`（以太网，校园网没拦） | ✅ |
| 反向 NAT 回手机 | 热点网卡上**只有 DNS，无 SYN-ACK**、无 RST | ❌ **静默丢** |

- 手动 `New-NetNat -Name OneNetShare`（内部 `192.168.137.0/24`）：**正向 SNAT 正常，反向 DNAT 静默丢弃**（无 RST）。
- 系统 ICS（设置 → 移动热点 → 「共享我的 Internet 连接从」= 以太网）：`Get-NetNat` **空**，**ICS 根本没建 NAT**。
- 防火墙关闭（`netsh advfirewall set allprofiles state off`）期间仍不通 → **排除防火墙**。
- 结论：**Wi-Fi Direct 虚拟网卡与 NetNat 反向翻译在这台机器上不兼容**；校园网不拦 TCP/53、PC 本身可上网（`Test-NetConnection 223.5.5.5:53`/`8.8.8.8:53`/`baidu:80` = True）。

### 9.3 为什么 app 用 forward 代理

- `config.go` 在 `GOOS==windows` 强制 `mode=forward`（`fa6f6cc`）：透明重定向（redirect/tproxy）是 Linux-only，Windows 上每连接「获取原始目标失败」（`redirect/originaldst_other.go` 返回错误）。
- forward 模式从 HTTP 请求 / CONNECT 取目标，`net.Dial` 从 PC 出网；监听 `0.0.0.0:18080`，手机可达（8ms）。
- 验证：PC `curl.exe -x http://127.0.0.1:18080 https://www.baidu.com` → 200；手机浏览器经代理 → 打开成功。

### 9.4 操作要点（后续维护者）

1. **热点不依赖 NAT**：保持 `Get-NetNat` 为空（干净），**不要**加手动 NAT（`OneNetShare` 反向坏，反而无用）。
2. **手机必须显式配代理**：手机 Wi-Fi → 网络详情 → 代理 = 手动 → 主机 `192.168.137.1`、端口 `18080`。
3. **测手机用浏览器**，不要用裸 TCP 客户端（裸 socket 不走 HTTP 代理，测不出来）。
4. app 启动热点后会自动跑 `EnsureMobileHotspotSharing` 与 `ScheduleIcsRefresh`（10s DNS 健康检查）；这些在无 NAT 环境下不影响 forward 代理路径。

### 9.5 TUN 默认路由自环 → WinDivert 热点口捕获（2026-12-19，dev）

> **根因（实锤，probe.log 全量统计）**：Windows 按目标地址做路由选择。TUN 模式把默认路由 `0.0.0.0/0` 指到 Wintun（metric 6）后，**代理自己的上游 dial 也匹配这条默认路由**（源=物理网卡 IP `172.17.76.67`），SYN 进 TUN → `handleSYN` 再拦截 → 再 dial → **无限自环**。全日志：`dial_ok=10`、`dial_err=27339`（27208 个 `i/o timeout` + 245 `WSAENOBUFS`）、`down_bytes` 最高仅 2040 → 缓冲区耗尽（WSAENOBUFS 洪泛）→ **PC 断网**。
>
> `IP_UNICAST_IF` 在 Windows 只影响源地址选择、**不强制出接口路由**，绕不开竞争默认路由（此前在无 TUN 路由竞争的 VM 上测的结论不可迁移）。手机流量（经热点 NAT 成 `src=10.66.0.1`）与代理 dial（`src=172.17.76.67`）的**目标都是公网**，Windows 无法按源区分 → 单路由表下 TUN 默认路由 + OS 上游 dial **架构性冲突**。

**修法（`54daae1`，发布 `dev-20261219-161606-856ad79`）**：

1. `addDefaultRoute` **不再添加默认路由**（杜绝自环，PC 立即恢复）。
2. 新增 `internal/capture`：WinDivert 在**热点接口**捕获手机 TCP/UDP（`src=192.168.137.0/24`，NAT 前），经 `Device.Feed` 喂给用户态 TCP 栈（`handleSYN`/`handlePacket`）。不再依赖 TUN 默认路由回读手机流量。
3. `Device.SetEgress`：用户态栈响应包经 `WinDivertSend(Outbound=1)` 注入——WinDivert 把它当**本地发送**，OS 按目标地址路由出热点接口（`192.168.137.0/24` on-link），直接到手机；**不依赖 TUN→热点转发**（那需要 IP 转发且可能被 ICS NAT 丢弃）。
4. 上游 dial 走物理网卡默认路由（校园网），不再进 TUN，**无环**。
5. 手机配置不变：全 TUN = 代理「无」+ DNS 公网（如 `223.5.5.5`）。

**WinDivert 要点**（`internal/capture/capture_windows.go`）：
- 过滤器（已验证 `WinDivertHelperCompileFilter`）：`((ip.SrcAddr >= 192.168.137.0) and (ip.SrcAddr <= 192.168.137.255) and (ip.SrcAddr != 192.168.137.1)) and (((ip.DstAddr < 192.168.137.0) or (ip.DstAddr > 192.168.137.255) or (ip.DstAddr == 192.168.137.1)) and (ip.DstAddr != 255.255.255.255)) and (tcp or (udp and (udp.DstPort != 67) and (udp.DstPort != 68)))`——捕获手机上行 TCP/UDP（dst 公网 **或 dst=热点网关**），排除 DHCP(67/68)、受限广播与 `src=网关`（防捕获 PC 自己从热点接口发包）。
- `WINDIVERT_ADDRESS` 在 x64 是 **80 字节**（16 头 + 64 联合体），结构体过小会写越界（此前误用 24 字节）。
- 注入用 `Outbound=1`（位域 bit 17），`Layer=NETWORK`、`Event=NETWORK_PACKET`；x86 下地址布局相同（80 字节）。

**第二根因（实锤，2026-12-20 probe.log）——手机 DNS 目标=网关被过滤器排除**：

- **现象**：`capture: 已捕获 221 包，已注入 0 包`、`[tun][stats] conns=0 dial_ok=0 dial_err=0`、DNS 监控 `手机查询=0 返回手机=0`；捕获的 221 包**全是 UDP 137/27036（NetBIOS/UPnP 广播类），无 DNS(53)、无 TCP**。
- **根因**：Windows 移动热点 ICS 的 DHCP 默认给手机分配 **DNS=网关 IP `192.168.137.1`**（不是公网 DNS）。手机 DNS 查询目标是 `192.168.137.1:53`。但上述过滤器原版用 `(ip.DstAddr < 192.168.137.0) or (ip.DstAddr > 192.168.137.255)` 只捕获「dst 不在热点子网」的包——`dst=192.168.137.1` 在子网内 → **手机 DNS 查询被过滤器排除，永不进用户态栈** → DNS 转发器（监听 `192.168.137.1:53`）收不到 → 手机解析失败 → Android 判定无网络 → 只发本地广播（137/27036）不发 TCP → **手机用不了，PC 没问题**。
- **修复**：过滤器改为允许 `dst == 192.168.137.1`（热点网关，从接口 IP 动态取），手机发往网关的 DNS(53)/代理(:18080)/TCP 全部捕获喂用户态栈；同时排除 `src == 192.168.137.1`，避免捕获 PC 自己从热点接口发出的包（响应/上游）造成干扰或自环。`findHotspotInterface` 改为返回 `(ifIdx, 网关IP)`。
- **假设**：手机 DNS 确为热点网关 `192.168.137.1`（Windows 热点 DHCP 默认）。若用户手机手动设了公网 DNS（如 `223.5.5.5`），查询 dst 在子网外、原过滤器本应捕获到 53 端口——但日志 `手机查询=0` 且无 53 捕获，证明手机实际用的是网关 DNS（DHCP 覆盖了手动设置）。

**第三根因（实锤，2026-12-20 18:39 probe.log）——热点接口 IP 枚举失败，网关退化为 nil**：

- **现象**：`capture: WinDivert 过滤=旧过滤器(无 dst==网关)... 热点接口索引=0 网关=<nil>`；`[probe][TTL监控] 入站 src=192.168.137.169 dst=192.168.137.1:53`——**TTL 只读 sniff 能看到手机 DNS 发往网关，但捕获（拦截）抓不到**；`手机查询=0`、`conns=0`。
- **根因**：`findHotspotInterface` 用 Go `net.Interfaces()+iface.Addrs()`，对「移动热点 / Microsoft Wi-Fi Direct 虚拟适配器」**枚举不到 IPv4**（诊断 `ipconfig` 可见 `192.168.137.1`，但 Go API 返回空）→ 返回 `(0, nil)` → `gwIP=nil` → `phoneFilter` **退化为旧版**（无 `dst==网关`、无 `src!=网关`）→ 手机 DNS 到网关仍被排除 → 手机用不了。
- **修复（`18c6c90`）**：① 枚举失败回退**网关 = 子网网络地址 + 1**（Windows 热点默认 `.1`），保证 `dst==网关` 条件始终生效；② `recv` 循环从实际捕获包的 `IfIdx` **学习真实热点接口索引**（自愈 `ifIdx=0`，保证 Outbound 注入正确路由出热点口）。`recv` 改为返回 `(n, ifIdx, err)`。
- **劫持任何 DNS 已覆盖**：手机 DNS=网关（`dst==gw` 捕获）或公网（`dst` 不在子网，捕获）都进用户态栈处理。

**第四根因（实锤，2026-12-20 18:55 probe.log）——发往网关的 TCP 被 dial 上游超时**：

- **现象**：`网关=192.168.137.1`（回退生效）、`手机查询>0`、`[probe][DNS代理] source=上游`（手机 DNS 解析成功）、`已捕获 219 包 已注入 143 包`（捕获/注入都通），但 `conns=0 dial_ok=0 dial_err=10 closed=10`。
- **根因**：`[tun] dial 192.168.137.1:80: dial tcp 172.17.70.100:0->192.168.137.1:80: i/o timeout`——手机发 TCP SYN 到网关 `192.168.137.1:80`（Android 网络验证探测），用户态栈 `handleSYN` 用**物理网卡源**去 dial 上游 `192.168.137.1:80`，从校园网路由**到不了热点网关**（目标是本机热点 IP，不是公网）→ timeout → 手机卡在 captive portal 检测，**永远不走公网 TCP**（`conns=0`、`down_bytes=0`）。
- **修复（`e58c828`）**：过滤器改为 **`dst=网关` 仅捕获 UDP:53（DNS）**，**不捕获发往网关的 TCP**——手机发往网关的 TCP（:80 探测、:443、代理 :18080）走 Windows 正常栈，由**本机服务**响应（代理 :18080）或 Windows 回 **RST**（无监听 :80），手机就能继续 captive portal 检测到**公网 TCP**（dst 公网 → 捕获 → 用户态栈 → dial 校园网 → 通）。

- **待实机验证**：① 修复后 `dial_ok>0`、`down_bytes>0`、`conns>0`（手机连公网成功）；② 日志 `dial <公网IP>:80` 而非 `dial 192.168.137.1:80`；③ 若仍 `dial_err` 高，检查上游 dial 是否仍进 TUN（默认路由应只有校园网）或校园网限制；④ 若 `已注入>0` 但手机仍无数据，则 Outbound 注入被拦，可试 `Outbound=0` 或改用 TUN 写并确保 IP 转发。

**第五根因（实锤，2026-12-20 19:40 probe.log）——手机 captive portal 探测到网关:80 无监听收 RST → Android 判"无网络"**：

- **现象**（DNS 改为 `192.168.137.1` 后）：`手机查询>0`（19:38:36 起，含 `connectivitycheck.gstatic.com`/`clients3.google.com`）、`[probe][DNS代理] source=上游/缓存`（手机 DNS 解析成功）、`已捕获 1615 包 已注入 1467 包`（注入恢复），但 **`conns=0 dial_ok=0 dial_err=0`**，`[probe][TTL监控] 入站 src=192.168.137.169 dst=192.168.137.1:80` **每 ~3 秒一次**、**无任何公网 TCP**。
- **根因**：手机（Android/Xiaomi）连通性检测**先探测网关 `192.168.137.1:80`**（captive portal / 网络验证）。此 TCP 走 Windows 正常栈（`e58c828` 后过滤器不捕获网关 TCP），**无监听 :80 → Windows 回 RST** → Android 判定"无网络"→ 手机**永远不走公网 TCP**（`conns=0`），DNS 虽解析成功但不用于公网。`已注入>0` 只说明 DNS 响应注入成功，不表示手机已连公网。
- **修复（`963ce7e`）**：新增 `startCaptivePortal` 在**热点网关 IP:80** 监听（`hotspotGatewayIP` 从子网算 `.1`），对任意请求返回 **HTTP 204 No Content**——Android 连通性检测通过 → 手机进入"可用"态 → 走公网 TCP（dst 公网 → 捕获 → 用户态栈 → dial 校园网）。仅监听网关 IP，不影响代理自身 :18080 与其它 :80 服务。
- **待实机验证**：① 日志见 `captive portal 已监听 192.168.137.1:80`；② `conns>0 dial_ok>0 down_bytes>0`、`dial <公网IP>`；③ 若手机仍 `conns=0` 且继续 `gateway:80`，则 DNS 响应注入虽计数但未达手机（Outbound 注入被拦/未路由出热点口），需查注入 ifIdx 或改用 Windows 栈 DNS 监听。

**第五根因（续，实锤 2026-12-20 20:14 probe.log）——`963ce7e` 的网关:80 真实监听绑定失败（WSAEADDRNOTAVAIL）**：

- **现象**：`captive portal 已监听 192.168.137.1:80` 后紧跟 `captive portal 监听 192.168.137.1:80 失败: bind: The requested address is not valid in its context.`；手机仍 `[probe][TTL监控] src=192.168.137.169 dst=192.168.137.1:80` 每 ~3s、`conns=0`。
- **根因**：热点网关 IP（`192.168.137.1`）在 Wi-Fi Direct 虚拟适配器上 **Windows 不认为是可绑定本地地址**（与 `findHotspotInterface` 用 Go `net.Interfaces()` 枚举不到它同源）→ `Listen("tcp", "192.168.137.1:80")` 报 `WSAEADDRNOTAVAIL` → 204 监听根本没起来 → 手机仍收 RST。**这也提示 DNS 注入包 `src=192.168.137.1` 可能同样被 OS 丢弃**（注入计数非交付证明）。
- **修复（`930916d`）**：改为**在用户态栈内处理网关:80**——过滤器新增 `dst=网关 and tcp and (tcp.DstPort == 80)`，`tun.Device.SetGateway` 记网关 IP，`handleSYN` 识别 `isCaptiveTarget` 后不 dial 上游、设 `connection.captive`，`handlePacket` 收到手机 HTTP 请求时 `sendCaptiveResponse` **本地回 HTTP 204 No Content + FIN**（`sendPacket` 注入 Outbound 出热点口）。`startCaptivePortal` 回退绑定 `0.0.0.0:80` 作兜底（若过滤器未拦截且 OS 投递通配监听）。
- **待实机验证**：① 日志见 `[tun] captive 探测 <手机IP>:<port> -> 网关:80 本地回 204`、`[tun] captive <手机IP>:<port> 回 204 (27 字节)`；② `conns>0 dial_ok>0 down_bytes>0`、`dial <公网IP>`（手机过检测后走公网 TCP）；③ 若仍 `conns=0` 且继续 `gateway:80`，说明**注入包（SYN-ACK/204）未达手机**（Outbound 注入被拦/未路由出热点口），需查注入 ifIdx/路由或改 DNS 走 Windows 栈真实监听；④ 若 `已注入` 不涨，说明捕获（拦截）未喂到用户态栈，查过滤器/喂包。

## 附录 A：代码审查发现（2026-12-16）

### 已修复

1. **`proxy/internal/headers/rewrite.go` — forward 模式绝对 URI 未转 origin-form**（低）
   - 现象：`GET http://host`（无路径）会以绝对形式原样发给源站，非标准；`http://host?x=1` 会产出 `?x=1`（缺根路径）。
   - 修复：`http://host`→`/`，`http://host?x=1`→`/?x=1`，`http://host/path`→`/path`。
   - 验证：新增 `TestRewriteForwardAbsoluteURIToOriginForm`（4 个用例，含回归边界）。

2. **`WifiHotspot/IcsManager.cs` — `RunCommand` 管道死锁风险**（低）
   - 现象：同步 `StandardOutput.ReadToEnd()` + `StandardError.ReadToEnd()` 再 `WaitForExit()`，若子进程输出较多（如某些 netsh/WMI 输出）可能因管道缓冲填满互相等待而死锁。
   - 修复：改为异步 `CopyToAsync` 读两个流后 `WaitAll`，与 `HotspotManager.RunCommand` 的既有正确模式一致。

### 建议后续处理（未改动，避免在无 TUN 实机时贸然改动）

3. **`proxy/internal/tun/tun.go` — 每包独立 goroutine，TCP 无按连接串行化**（高，需实机回归）
   - `Run()` 对每个包 `go d.handlePacket(pkt)`；同一 TCP 连接的多个段可能并发处理，导致：
     - 上游写入乱序（破坏 HTTP 流完整性）；
     - `c.tlsBuf` / `c.tlsInspected` / `c.ack` 无锁并发写（数据竞态，`go test -race` 可复现）。
   - 建议：为每个连接引入一个带缓冲 channel + 单消费者 goroutine，按到达顺序串行处理该连接的包；或至少对 payload 写与 TLS 缓冲加每连接互斥，并把 ack 更新改为原子/加锁。

### 观察（低，暂不改）

4. **`proxy/internal/deviceforge/deviceforge.go` `getOrCreateSession`**：`Load` 后 `Store` 非原子，同一 UDP key 并发首包可能建两个会话（泄漏一个）。可加 `LoadOrStore` 处理。
5. **`proxy/internal/tun/tun.go` `handlePacket`**：`c.upstream == nil` 时静默丢弃 payload；SYN-ACK 与上游 `Dial` 之间的窗口期丢数据。可在连接建立前缓存或让客户端重传。
6. **`proxy/internal/deviceforge/dns_resolver.go` `resolve`**：等待同一 key 挂起查询的协程，在上游失败时返回"未完成"而非缓存空结果；对同 key 高频并发查询可能反复触发上游。可加负缓存。
7. **`proxy/internal/tun/http_rewrite.go`**：chunked 请求体无法按长度切分，会按非请求数据继续缓冲解析；功能依赖 `looksLikeHTTPRequest` 兜底。属可接受的简化。

## 附录 B：Windows 自动认证调研与集成方案（2026-12-16）

### B.1 结论

- **Windows 侧目前没有自动认证**：C# 侧只有 Portal 封堵（丢包到认证网关），无凭据保存/网关探测/表单提交/自动重登；登录是宿主电脑一次性用浏览器完成，再开热点分享。
- 自动认证目前只在 **OpenWrt/iStoreOS 侧**（`campus-auth.sh` + ESurfingClient），强耦合广东电信。

### B.2 开源候选调研（2026-12-16）

| 项目 | 语言 | 最后更新 | 协议 | Windows | 许可 | 状态 |
|------|------|---------|------|---------|------|------|
| **EchoPing07/Esurfing-go-webui** | Go | 2026-09-07 | 客户端 | ✅ | Apache-2.0 | 永久停维护，但算法全（24 个）+ 真实服务器验证数据；**选为移植源** |
| KindLittleTurtle/esurfing-uplink | Rust | 2026-12-15 | 客户端 | ✅ | MIT | 最新最完整（守护+网页面板+自动发现+DPAPI），独立工具 |
| moonkagariqaq/Lunagi | Go+WPF | 2026-12-14 | 客户端 | ✅ | 未定 | 发布暂停：Defender 误报 + 新核心未验收 |
| fotlim/campus-net | PowerShell | 2026-10-22 | 天翼预设走客户端 | ✅ | 未定 | 天翼链路仅假服务器验证，真实校园未实测 |
| Pandaft/ESurfingPy-CLI | Python | 2025-07-03 | **网页端** | ✅ | MIT | 唯一网页端实现，但需验证码 OCR、接口随学校变 |

> 背景：2021-10-20 广东天翼关停部分学校网页认证通道；2024-03-27 系统升级令旧客户端实现失效。故 2025-2026 活跃项目均转向**客户端协议**（CCTP：`/ticket.cgi` 握手 + `/auth.cgi` 登录 + Algo-ID 加密 + keep-alive）。

### B.3 认证通道 vs 共享检测（两层）

- **认证通道**（网页端 / 客户端协议）：决定能否登录、会话多严格、多易被指纹。客户端协议有状态会话 + 心跳 + 可指纹（version/UA 家族/Algo-ID），运营商有官方客户端参考行为，第三方须逐字节吻合；2024 升级即证明其在主动排除第三方。网页端绑定松散、无心跳，但多已关停、要验证码。
- **共享/多设备检测**（TTL / TCP 指纹 / 流量模式 / 并发连接 / 设备指纹）：是独立一层，正是本项目的 proxy + DeviceForge + TTL 归一化在对付的。
- **结论**：选客户端协议登录，登录动作更严格、更易被运营商指纹/踢线，但**不影响**本项目共享伪装（那是流量层的事）。客户端协议是当前唯一普遍可行 + 全自动路线。

### B.4 移植方案（Esurfing-go-webui → OneNetShare）

- **已验证**：克隆至 `C:\Users\Administrator\esurfing-go-webui`；安装 Go 1.26.12（`C:\go126`）；`go test ./...` 全绿（14.083s，KAT + mock e2e + UA 回退 + 会话恢复）。
- **拟抽为 `proxy/internal/esurfing` 包**：`client.go`、`auth.go`、`cipher*.go`、`xml.go`、`request.go`、`utils.go`、`session.go`、`config.go`（改 `package main`→`esurfing`，去掉 web/api/manager/loghub/main）。依赖仅 `emmansun/gmsm` + `google/uuid`，Windows 可移植（唯一 Linux 专属 `bindToDeviceFunc` 在 `utils_linux.go`，默认 nil）。
- **前置**：`proxy/go.mod` 需从 `go 1.22` bump 到 `go 1.26`（认证核心要求 ≥1.25.3）；bump 后需重验全部交叉编译目标。
- **接线**：`hotspot-proxy` 增加可选 auth worker（读 config，`CheckNetwork`→`Auth`→心跳保活，会话持久化/恢复），Windows 上随代理常驻。
- **许可**：OneNetShare 根目录**无 LICENSE**；并入 Apache-2.0 代码须保留其 LICENSE + 在改动文件加「已修改」声明。建议同时给 OneNetShare 定 LICENSE（Apache-2.0 或 GPL 均可容）。
- **未验证项**：真实校园网登录需在校园环境 + 有效账号实测（本机无校园网）；协议升级需持续跟进（参考源已停维护，需自己维护）。

### B.5 TODO 追加

- [x] 用 Go 1.26 交叉编译验证 `proxy` 全部目标（bump 后）
- [x] 移植 `internal/esurfing` 包并接线 auth worker
- [x] 保留 Apache-2.0 声明（LICENSE + NOTICE + doc.go）
- [x] 重构自动认证为框架 + 插件（`internal/auth` + `esurfing` 插件，见 B.7）
- [ ] 为 OneNetShare 定 LICENSE（并入 Apache-2.0 代码后建议统一）
- [ ] 在真实校园网 + 有效账号下验证自动认证（见 B.8 指引；本机无校园网）
- [ ] C# 侧增加 auth 配置 UI（可选，目前走 config.json）

### B.6 移植实施结果（2026-12-16）

- **新增 `proxy/internal/esurfing/`**（16 文件）：`client.go`、`auth.go`、`cipher*.go`、`xml.go`、`request.go`、`utils.go`、`utils_linux.go`、`session.go`、`config.go`、`worker.go`、`doc.go`、`LICENSE`、`NOTICE`。
- **config**：新增 `auth` 段（`AuthConfig`：enabled/username/password/bind_interface/dns_address/user_agent/check_interval/retry_interval/sessions_dir），含默认值 + `DefaultJSON` 模板。
- **接线**：`main.go` 在 `cfg := loader.Get()` 后，若 `auth.enabled` 且有凭据则启动 `esurfing.Worker`（会话持久化默认 `<config_dir>/esurfing_sessions`）；`/status` 增加 `auth_*` 行。
- **验证**：
  - Go 1.26.12（`C:\go126`）；`go vet ./...` ✅、`go test ./...` ✅（全部包）。
  - 交叉编译 8 目标（OpenWrt x86/x64/armv5/armv7/arm64/mipsle + Win x86/x64）✅。
  - 冒烟：auth 关闭 `/status` 正常（`auth_enabled=false`）；auth 启用（占位凭据）worker 启动并 `[auth] status=online`，代理不崩。
- **许可**：来源 `EchoPing07/Esurfing-go-webui`（Apache-2.0，2026-09 起永久停维护）；已保留 LICENSE + NOTICE + doc.go 归属，改动文件标注。

### B.7 框架 + 插件重构（2026-12-16，按用户「框架+插件」想法）

- **目标**：把自动认证从「单一 esurfing 硬编码」重构为**可插拔认证框架**，使后续能挂其他协议/省份的认证插件（增量演进，而非每加一个协议就改核心）。
- **框架 `proxy/internal/auth/`**：`Provider` 接口（`Name`/`Description`/`Run`）+ 注册表（`Register`/`Get`/`Names`/`Resolve`）+ `Worker`（按 `auth.provider` 解析并运行）+ `Event`/`Sink`（provider → 宿主事件通道）。默认 provider 为 `esurfing`。
- **插件 `proxy/internal/esurfing/`**：实现 `auth.Provider`，`init()` 注册；`Run` 驱动既有 Client 流程（检测→认证→心跳→会话恢复），事件经 `Sink` 上抛。原 `worker.go` 移除，逻辑移入 `provider.go`。
- **插件机制**：**编译期注册**（`init()` 注册到注册表，非 Go `.so`），保证 Windows/OpenWrt 交叉编译不受影响；main.go 用 **blank import** `_ "hotspot-proxy/internal/esurfing"` 触发注册。若某 provider 未注册，`Resolve` 返回 `unknown auth provider`（可用列表在错误中）。
- **config**：`auth` 增加 `provider`（默认 `esurfing`）；框架把 `auth` 段 JSON 透传给 provider 的 `Options`（`map[string]any`），provider 自行解析（`configFromOptions`）。
- **`/status`**：`auth_*` 行增加 `provider` 与 `providers=[esurfing]`。
- **验证**：`go vet ./...` ✅、`go test ./...` ✅（新增 `internal/auth` 4 测试 + `internal/esurfing` provider 4 测试）、交叉编译 8 目标 ✅；冒烟 `providers=[esurfing]`、`[auth:info] 启动/status=online` 事件经 Sink 上抛。
- **Lunagi 参考**（`moonkagariqaq/Lunagi`，Go+WPF，2026-12-14）：认证核心基于 `xxmod/EsurfingGo`(MIT)，比 esurfing-go-webui 更完整（states 状态机、connectivity/portal 探测、Windows 网卡绑定、DPAPI 凭据、Windows 服务、故障恢复/重定向保护）。**可借鉴点**（未实施）：`network/connectivity.go` 门户探测与物理网卡绑定、states 状态机、DPAPI 存密码、`httptest` mock 门户做离线 e2e 测试。其发布因 Defender 误报暂停，且新 C# 核心未过真实认证验收。

### B.7.1 Lunagi 借鉴落地（2026-12-16）+ GUI 认证设置

- **已落地（`5e32d19`）**：
  - `internal/esurfing/utils_windows.go`：**Windows 物理网卡绑定**——`IP_UNICAST_IF`（socket 选项 0x1F=31，接口索引网络字节序），即 Linux `SO_BINDTODEVICE` 的 Windows 等价物。修复多 WAN / Wintun TUN 下仅绑源 IP 选错出接口导致的探测/心跳黑洞。移植自 Lunagi `iface_windows.go`。
  - `auth.detection_url`（`Config.DetectionURL`）：**门户探测 URL 可配置**（默认 `connect.rom.miui.com/generate_204`）。不同学校/运营商 captive 重定向入口不同，真实校园网测试需要。`/status` 报 `detect_url`。
- **已落地（`3a35ab0`）C# GUI**：`ProxySettingsForm` 新增「校园网自动认证」组——启用开关、协议插件下拉（esurfing）、用户名/密码（掩码）、绑定网卡、探测 URL、UA；`ProxyConfigManager` 增 `auth` 段读写（保留 check/retry/sessions/dns 不误清）。布局下移以容纳。x86/x64 构建通过。
- **未做（按需）**：SMS 验证码流程、CDC 头解析、心跳 2 连败→重连+15s 复确认、心跳 interval clamp 1..3600 fallback 180、DPAPI 存密码。Lunagi `states.go` 非真状态机，不借。

### B.7.2 独立认证测试 CLI（2026-12-16）

- **`proxy/cmd/hotspot-auth-test`**（提交 `a6680be`）：不启动热点/代理，直接跑认证插件生命周期（检测→认证→心跳→会话恢复），把 `[auth:*]` 事件打到控制台。与 proxy 共用编译期插件注册表，行为与生产一致。
- 用法：`hotspot-auth-test-win-x64.exe -username 学号 -password 密码`；或 `-config config.json` 读 auth 段（flag 覆盖 config）；`-once` 认证成功后退出、`-run-for` 时长后自动退出、`-list` 列插件；可选 `-detection-url/-bind-interface/-user-agent/-check-interval/-retry-interval`。
- 产物：`proxy/build/hotspot-auth-test-win-x64.exe`（amd64）/ `-win-x86.exe`。vet 干净。
- 用途：校园网 + 有效账号下单独验证认证链路，再接入整套 proxy。

### B.7.3 真实校园网实测成功（2026-12-16）+ logout 容错

- **WiFi 与有线均自动登录成功**（`hotspot-auth-test-win-x64.exe`，广东天翼 CCTP）：
  - WiFi：`[auth:ok] 认证成功 user_ip=172.17.71.5`，UA `CCTP/android11_64/2104`，Algo-ID `35101415-…`（池内），心跳 900s。
  - 有线：首试 `auth failed: EOF` → 重试成功（retry_interval=10s 生效）→ `认证成功 user_ip=172.17.66.84`，Algo-ID `D755A536-…`。
  - 结论：**该校园网（门户 `index_gz.jsp` + `wlanacip`/`wlanuserip`）与 CCTP 客户端协议兼容，无需改协议/加算法**。
- **logout 修复（`b041a80`）**：退出时 `send term failed: ciphertext length must be a multiple of the block size`——term 请求已发出但响应体非合法加密负载（空/非对齐/网关页），`Decrypt` 失败。新增 `sendTerm`：响应不可解密降级为 debug（尽力而为清理），仅加密/构造请求失败仍 warn。不影响认证/心跳。
- **备注**：有线首试 `EOF` 属瞬时网络抖动，重试自动恢复，无需处理；如高频出现再查。

### B.7.4 GUI 美化（2026-12-16，用户「开始 GUI 美化」）

- **设置窗体主题统一**（`1222903`）：浅色背景 `(245,247,251)` + 内容面板同色；所有 GroupBox 改白卡片；auth 组改两列网格（标签/输入 x 对齐、行距一致、灰色注释精简一行）。
- **扁平按钮**（`712791e` + `72a2241`）：`NewButton` 改扁平中性（白底 + 灰边 `(203,213,225)` + 深灰字 + hover），新增 `NewPrimaryButton`（蓝 `(37,99,235)` 强调）用于「保存并重启代理」「一键连通性测试」；`DiagnosisForm` 按钮同步扁平。主窗体已是卡片风，本次不触动。
- 构建：x86/x64 均干净。

### B.7.5 dev 分支：并发修复 + LICENSE + DPAPI + UI 简洁化（2026-12-16）

> 用户要求把暂缓项挪到 `dev` 分支做，并简化 UI。`main` 保持在 `d3c3e4e`，全部改动在 `dev`。

- **`tun.go` 并发修复**（`19964b8`）：`Run()` 每包 `go handlePacket`，同连接段并发处理 → 上游写乱序（破坏 HTTP 流）+ `tlsBuf`/`tlsInspected`/`ack` 竞态（`-race` 可复现）。加每连接 `connMu` 串行化下游→上游路径；`lastSeen` 改 `atomic.Int64` 供 `StartCleanup` 并发读。vet/build/test 全绿（本机无 cgo，`-race` 需实机回归）。
- **根 LICENSE**（`fe18a0c`）：项目并入 Apache-2.0 代码（esurfing 源自 EchoPing07/Esurfing-go-webui），根目录统一 Apache-2.0（复制自 esurfing/LICENSE，含全文）。esurfing 子包已保留 LICENSE/NOTICE 归属与修改声明。
- **DPAPI 存密码**（`8e5ebb4`）：GUI 保存时 `ProtectedData.Protect`（CurrentUser）加密密码写 `auth.password_dpapi`，明文 `password` 置空；GUI 加载优先解密回显。Go `configFromOptions` 读 `password_dpapi`，Windows 用 `CryptUnprotectData`（`dpapi_windows.go`，crypt32.dll），非 Windows 报错提示用明文（`dpapi_other.go`）。**跨语言互操作已验证**（C# Protect → Go decrypt 还原 UTF-8 原文，含中文）。明文 `password` 保留为兼容回退。
- **UI 简洁化**（`3f61319`）：设置窗体从单滚动页（1390px）改 `TabControl` 5 页（代理/网络层/安全/监控/认证），每页白卡滚动；探针日志挪到认证 Tab 底部；未实现项合并进监控 Tab。字段名/事件不变，构建 x86/x64 干净。
- **dev 分支流程**：`dev`=测试/开发，`main`=稳定发布；README「分支说明」段说明切换与合并流程。

### B.7.6 Dark Tonal Console 主题重构（2026-12-16，用户「风格定调 + 换色」）
> 用户定调「Dark Tonal Console / 现代 Bento 仪表盘」，并指定**严格同源冷青体系**（页面 `#0B1214`、卡片 `#142226`、内嵌 `#1C2E33`、Hero 冰蓝 `#BFD6FF`/`#A2BEEB`、Hero 深字 `#142D4C`、主字 `#F0F6F8`、次字 `#8FA3A8`、弱字 `#758A90`、操作胶囊 `#284047`/`#D7E6EA`）；**取消大红**，异常/未知用冰蓝/灰蓝/低饱和琥珀。
- **`Theme.cs`（新）**：上述调色板统一收口，含字体、圆角常量（卡片 24 / 胶囊 12 / 按钮 12）。
- **`RoundedCard.cs`（新）**：`RoundedCard`（Region 圆角 + 自绘背景，无黑硬边框，层级靠明暗）+ `BadgeLabel`（胶囊状态：低饱和底 + 同色文字，`SetHealth` 设置语义色；继承 `Label` 以便与现有字段/`as` 转换兼容）。
- **主窗体**：sidebar/header/contentHost/页面/卡片/按钮全部冷青；`NewCard` 改 `RoundedCard`；`NewStateLabel` 改 `BadgeLabel`；新增**冰蓝 Hero 卡**（`cardHero`，承载 `lblHeroTitle`/`lblHeroStatus`，标题固定 `HeroText` 深色不随状态变色）；总览**每功能独立 BadgeLabel 行**（原 `lblDashGuards`/`lblDashMonitor` 被多功能复用导致**状态矛盾**，现拆为 IPv6/Portal/Outbound/TTL/DNS 独立行并加「功能名: 状态」前缀，修复**总览缺功能名**）；按钮扁平化（主 CTA 冷青、停止用低饱和琥珀、次级卡片底）；`DarkenRecursive` 递归深色化仍为系统默认色的控件。
- **设置窗体**：TabControl `OwnerDrawFixed` 深色 tab 头（选中高亮底）；`NewButton`/`NewPrimaryButton`/`NewCheck`/`NewText` 冷青；提示色改 `TextMuted`/`Ok`/`Warn`/`Info`；探针日志深色等宽；`ApplyDarkRecursive` 递归深色化。
- **诊断窗体**：`BackColor`/`TextBox`/按钮冷青。
- **去除大红**：`HealthColor`（红/橙/绿硬编码）删除，`SetState`/`SetMetric` 内联 `Theme` 语义色；`snapshot.Color` 与 hero/sidebar/header 状态色全部改用 `Theme.Ok/Warn/Err/Info/TextSecondary`（无 `Color.Red`/`Green`/`DarkRed` 等）。
- 构建 x86/x64 干净；GUI 启动冒烟无崩溃。


> 本机无校园网，需在校园环境实测。**前提**：广东天翼校园网 + 有效账号 + 已用浏览器登录过一次（获取 Portal 环境）。

**步骤**：
1. 生成配置（`auth.enabled=true`、填 `username`/`password`、`provider=esurfing`）：
   ```json
   "auth": {
     "enabled": true, "provider": "esurfing",
     "username": "你的账号", "password": "你的密码",
     "check_interval": 10000, "retry_interval": 10000,
     "user_agent": "auto", "sessions_dir": ""
   }
   ```
2. 运行：`hotspot-proxy.exe -config config.json`（需管理员权限）。日志出现 `[auth:info]` 事件序列。
3. **判读**（成功链路）：
   - `[auth:info] 启动（username_set=true ...）`
   - `[auth:ok] 认证成功 user_ip=<校园网 IP>`（核心确认）
   - `[auth:info] 心跳 interval=N s`（每 N 秒一次，保活正常）
   - 断网/被踢后自动重认证（`[auth:warn]`/`[auth:error]` 后重来）。
4. **失败判读**：
   - `unknown auth provider`：provider 未注册（正常不会，除非编译去插件）。
   - `Error-Code 3`：UA 被准入闸拒 → 改 `user_agent` 试 `2089`/`2093`/`1003`。
   - `Error-Code 1`：ZSM 握手被拒 → 重试；持续则学校/运营商协议已变，需更新核心。
   - 反复 `status=offline`：账号失效/欠费/短信验证码流程（本项目不支持短信）。
5. **会话恢复**：认证成功后 `esurfing_sessions/` 落盘；重启 hotspot-proxy 应见 `会话恢复成功`（免重认证）。
6. **回滚**：删除 `esurfing_sessions/` 并 `auth.enabled=false` 即回到纯共享检测模式。

**注意**：
- 认证与共享检测相互独立；开启认证不影响 DeviceForge/Portal 封堵，但认证动作更易被运营商指纹/踢线（B.3）。
- 协议升级需持续跟进（上游 esurfing-go-webui 已停维护）；Lunagi/EsurfingGo 核心可作升级参考。
- 密码明文存于 config.json（本项目现状）；如需加密可借鉴 Lunagi 的 DPAPI（Windows）。
