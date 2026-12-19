# OneNetShare — 校园网 WiFi 共享 / 代理指纹归一化

把手机、电脑连到**本机移动热点**，出站流量统一经**本机代理**转成「一台设备」的出口指纹，让校园网认不出共享上网 / 多设备 / 代理特征。

- **Windows x86/x64**：创建移动热点 + 正向代理 + 指纹归一化（WPF 冷青控制台；`WifiHotspot.exe` 为旧版 WinForms 原型）
- **OpenWrt / iStoreOS**：TTL / Hop Limit 出口归一化（最终部署目标）
- **默认「校园网识别验证模式」**：只开代理与只读监控，主动改写 / 封堵默认关闭

## 快速开始（Windows）

1. **管理员运行** `WpfHotspot.exe`（app.manifest 自动请求 UAC 提权）。
2. 填 **SSID / 密码**（≥8 位），选**上网网卡**，点**启动热点**。
3. 手机连上热点，把**手机 Wi-Fi 代理**设为 `192.168.137.1:18080`（**必须**，见 FAQ「为什么用代理」——热点 Wi-Fi Direct 做不了 NAT）。
4. 手机浏览器访问任意网站即可上网。

> 手机配好代理后，网页走 PC 出口；`192.168.137.1:53` 是内置 DNS（转发到 `223.5.5.5`，手机 DNS 若拿不到可手动填 `192.168.137.1`，见 FAQ）。

## 分支说明

- **`main`**：稳定发布分支（GitHub Release 从 `main` 打 tag）。
- **`dev`**：测试/开发分支。**未实测、未验证的改动先提交到 `dev`**，真实环境验证通过后再合并回 `main`。
- dev 每次更新发测试 Release（Windows x86/x64，pre-release）：
  ```sh
  powershell -ExecutionPolicy Bypass -File scripts\release-dev.ps1
  ```
  自动构建 Go（proxy + auth-test）+ C# GUI → 从 `release-v111` 模板组装 → 打 `dev-<时间>-<sha>` tag → 创建 GitHub pre-release → 上传 zip/RELEASE_NOTES/SHA256SUMS。需 token 于 `%USERPROFILE%\Documents\token.txt`。可加 `-Tag 自定义` / `-Notes "说明"`。

## Windows 与 OpenWrt / iStoreOS 功能差异

| 能力 | Windows x86 | OpenWrt / iStoreOS |
|------|-------------|---------|
| WinForms 热点/ICS 原型 | ✅ | ❌ |
| HTTP Header 画像 | ✅（forward 代理） | ✅（透明代理） |
| HTTPS CONNECT 盲隧道 | ✅ | ✅ |
| Captive HTTP 代答/Drop | ✅ | ✅ |
| REDIRECT / TPROXY / TUN 接管 | ✅（Wintun 全局 TUN） | ✅ |
| TCP/IP 出口指纹统一 | ✅（Wintun TUN / WinDivert） | ✅（网关重建连接） |
| UDP 全量接管 | ✅（Wintun TUN） | ✅（TUN/TPROXY） |
| DNS / NTP / mDNS / DHCP 归一化 | ✅（Wintun TUN） | ✅ |
| Captive DNS 代答/Drop | ✅（Wintun TUN） | ✅ |
| TTL / Hop Limit 归一化 | ✅（Wintun IPv4 TUN / WinDivert） | ✅ |
| TLS JA3/JA4 统一 | ❌ | ❌ |

## 架构流程

```mermaid
flowchart LR
    subgraph CLIENT["客户端设备（手机 / 平板 / 笔记本）"]
        C1["连接到热点 SSID<br/>192.168.137.x"]
    end

    subgraph HOST["Windows 本机（热点 + 代理）"]
        direction TB
        H1["热点虚拟网卡<br/>192.168.137.1"]
        H2["代理与指纹归一化<br/>HTTP Header / TTL / DNS / UDP / TLS SNI 记录"]
        H3["IPv6 / Portal / 出站封堵<br/>WinDivert / Wintun TUN"]
    end

    subgraph CAMPUS["校园网（广东天翼）"]
        direction TB
        N1["物理出口网卡<br/>172.17.x.x"]
        N2["认证 AC<br/>218.19.237.230"]
        N3["认证门户<br/>index_gz.jsp"]
        N4["Internet"]
    end

    C1 --> H1
    H1 --> H2
    H2 --> H3
    H3 --> N1
    N1 --> N2
    N2 <-->|"重定向 / CCTP 配置"| N3
    N2 --> N4
```

### 校园网自动认证（可选，框架 + 插件，广东天翼 CCTP 客户端协议）

```mermaid
flowchart TD
    S(["启动（auth.enabled + 凭据）"]) --> D["探测 captive 门户<br/>generate_204 或 IP 直连探针"]
    D -->|"未认证（302 劫持）"| P["跟随重定向 → 门户页"]
    P --> C{"门户含 CCTP 配置块？"}
    C -->|"否"| U["portal page unusable<br/>该门户非 CCTP，需网页表单方案"]
    C -->|"是"| W["提取 TicketURL / AuthURL<br/>解析 wlanacip / wlanuserip"]
    W --> Z["ZSM 握手（POST TicketURL）<br/>获取 Algo-ID 与 Ticket"]
    Z --> A{"Algo-ID 在算法池内？"}
    A -->|"否"| UN["未知算法<br/>反馈 GUID 以扩展支持"]
    A -->|"是"| L["加密登录 → AC 下发会话<br/>user_ip 绑定"]
    L --> K["心跳保活（约 900s）<br/>会话丢失自动重认证"]
    K -->|"会话过期"| D
    K -->|"退出"| T["发送 term 下线请求"]
```

## 核心功能

- **一键创建 WiFi 热点**（优先 Windows 移动热点 API，失败回退 `netsh wlan hostednetwork`）
- **正向 HTTP/HTTPS 代理**（Windows `mode=forward`）+ **设备指纹归一化**（UA / Client Hints / TTL / IPID / TCP 选项 / DNS / NTP / mDNS / DHCP）
- **内嵌 DNS 服务**：`192.168.137.1:53` → 上游，带缓存、TTL 递减、负缓存
- **网络层指纹归一化**（WinDivert）：IPv4 TTL/IPID、IPv6 Hop Limit/Flow Label、TCP SYN 选项与 timestamp
- **Wintun 全局 TUN 接管**（可选）：用户态重建 UDP/DNS/NTP 会话，统一出口包指纹
- **核心只读监控**：TTL 变化、HTTP UA、TLS SNI/JA3、UDP:53 到达/转发验证
- **可选出站封堵**（QUIC / DoT / LLMNR / WS-D / 组播）与 **IPv6 转发封禁**
- **校园网自动认证**（框架 + 插件，广东天翼 CCTP 客户端协议，见上流程图）
- **自动诊断**：热点失败原因、代理启动失败、环境检测
- 完整特性 / 配置 / 构建细节见 [docs/HANDOVER.md](docs/HANDOVER.md) 与 [proxy/README.md](proxy/README.md)

## 功能开关一览

> **代理服务必开**：手机上网靠它——Windows 移动热点 Wi-Fi Direct 做不了 NAT（见 FAQ），唯一能出网的路径是手机走 `192.168.137.1:18080` 正向代理。若只想热点用于局域网（手机不上公网），才可关。

### 仪表盘「功能开关」页

| 开关 | 作用 | 依赖 / 默认 |
|---|---|---|
| 代理服务 | 启动/停止 hotspot-proxy 正向代理；手机所有流量经它出网 | 核心，默认开 |
| 请求头注入 | HTTP Header 指纹统一（UA/Client Hints 改到预设画像，如 Chrome Win11） | 需代理开 |
| 设备伪造 | 设备伪装总开关（UDP/DNS/NTP/mDNS/DHCP 会话重建 + Captive 代答） | 需代理 + Wintun 全生效 |
| 网络层归一化 | WinDivert 转发层改 TTL/IPID/TCP 选项/timestamp | 与 TUN 互斥，开 TUN 自动关 |
| 全局 TUN 模式 | Wintun 虚拟网卡接管默认路由/DNS，用户态重建会话，统一出口指纹 | 需 wintun.dll + 管理员 |
| IPv6 封禁 | 丢弃转发 IPv6，防手机绕过 IPv4 代理裸奔 | 仅检测到公网 IPv6 才启 |
| Portal 封堵 | 丢包到认证门户主/备 IP（防手机后台弹认证窗） | 需填主/备 IP，否则「未配置」 |
| 出站封堵 | 丢 QUIC/DoT/LLMNR/WS-D/组播 | TUN 模式由代理层执行 |
| TTL 监控 | 只读监控手机→电脑 TTL 跳数（旁路，不改包） | 默认开 |
| DNS 监控 | 只读监控 UDP:53 到达/转发（验证手机发没发、电脑转没转） | 默认开 |

默认（验证模式）：**代理服务 + TTL/DNS 监控开**；其余（请求头注入、设备伪造、网络层、TUN、IPv6、Portal、出站）关。先跑通再逐项开。

### 代理设置窗口细分

- **代理**：运行模式（Windows 固定 `forward`）、设备指纹 / UA 预设、HTTP 代理总开关、设备伪装总开关、Header 指纹统一、Captive 门户检测处理、随热点自动启停代理
- **网络层**：UDP / DNS / NTP / mDNS / DHCP 规范化（需 Wintun）、网络层归一化（TTL / IPID / TCP 选项 / 接管转发）、MTU/MSS 钳制、全局 TUN 接管（虚拟网卡 / 出口网卡 / 默认路由 / DNS）
- **安全**：IPv6 转发封禁、封堵门户主/备 IP、内嵌 DNS 服务 + 缓存（手机 DNS `192.168.137.1` 来源）、出站封堵（端口可配）
- **监控**：核心监控总开关 + TTL 跳数变化 / HTTP UA / TLS SNI-JA3 / UDP:53（全部只读不改包）
- **认证**：校园网自动认证（esurfing 插件，广东天翼 CCTP）、绑定网卡、探测 URL、User-Agent

## 常见问题

**Q: 为什么手机要配代理（192.168.137.1:18080），不能直接通过热点上网？**
- 手机在热点里是**私有 IP**（`192.168.137.x`），要到公网必须由 PC 做 **NAT** 换成 PC 的地址（`172.17.x.x`）再出去，否则公网回包按私有地址发、永远回不到手机。
- 但实测（pktmon 抓包）这台机器的**移动热点 Wi-Fi Direct 虚拟网卡做不了 NAT 反向翻译**：手机 SYN 能被 NAT 成 PC 地址发到以太网（正向 OK），服务器回的 SYN-ACK 到了 PC 却被**静默丢弃**、不回手机（反向坏）；手动 `New-NetNat`、系统 ICS（共享=以太网）、防火墙关闭都试过，同样不通。
- 所以「直接连」被封死。**代理是显式转发**：手机把「我要访问 X」发给 `192.168.137.1:18080`，app 用 **PC 自己的网络栈** `net.Dial` 连 X 再回传，完全绕开 NAT；PC 网络栈是好的（PC 能上网），因此通。
- 这也是 app 的设计：Windows 上 `mode=forward` 是硬编码（Linux 的透明重定向/TPROXY 在 Windows 拿不到原始目标）。代理还承担设备指纹归一化。
- **全局 TUN 模式下例外：代理可以关（手机代理设为「无」）**。TUN 模式改用 WinDivert 在热点口直接捕获手机流量（`src=192.168.137.0/24`）喂给用户态 TCP 栈，**不再接管默认路由**——避免 Windows 按目标地址路由时 TUN 默认路由同时捕获代理自己的上游 dial，造成无限自环（dial 超时→WSAENOBUFS→PC 断网）。手机流量发给网关 `192.168.137.1` 后在热点口被捕获、用户态重建发出，比代理更彻底（微信/App 直连也走）。两种模式手机配置：纯代理=手机代理 `192.168.137.1:18080` + DNS `.1`；全 TUN=手机代理「无」+ DNS 公网（如 `223.5.5.5`）。
- 详见 [`docs/HANDOVER.md`](docs/HANDOVER.md) §9。**测手机必须用浏览器**（裸 TCP socket 不走 HTTP 代理，测不出来）。

**Q: 手机连上热点，为什么 DHCP 有时没下发 DNS？手机还需要 DNS 吗？可以不要 DNS 吗？**
- **为什么没下发**：DHCP 的 DNS 选项（option 6）由 Windows 移动热点/ICS 栈下发，依赖「共享连接」的 DNS 配置；这台机器热点 ICS 不建 NAT（共享没真正生效），DHCP 的 DNS 选项就会缺失或为空。app 的 DnsForwarder 在 `192.168.137.1:53` 提供解析（转发到 `223.5.5.5`），但前提是手机知道「去 `.1` 查 DNS」——这靠 DHCP 下发，没下发就空。
- **手机还需要 DNS 吗**：走代理的 HTTP/HTTPS **不需要**手机自己解析域名（代理在 PC 侧解析）；但**不走代理的流量**（裸 TCP/UDP、部分 App、系统网络检测/captive、NTP、厂商服务）需要手机解析域名，没有 DNS 会表现为「网页能开但某 App 连不上 / 提示无网络 / 系统检测异常」。
- **可以直接用 DHCP 不要 DNS 吗**：技术上可以（DHCP 只发 IP/网关），代理浏览大概率仍能跑；但**不推荐**——很多功能会因域名解析失败而异常。正确做法是**让手机拿到 DNS=192.168.137.1**（DHCP 下发，或手机侧把该网络 DNS 手动固定为 `192.168.137.1`）。
- **全局 TUN 模式下例外**：此时手机 DNS 请**手动设为公网地址**（如 `223.5.5.5` 或 `114.114.114.114`；**不要用 `1.1.1.1`**——部分校园网/运营商到 `1.1.1.1` 不通，DNS 会解析超时），由代理的 WinDivert 在热点口捕获手机 DNS 查询并经内嵌 DNS 透明代答——手机发往公网 `:53` 的查询在热点口被捕获并代答。**不要**用 `192.168.137.1`：那是热点直连子网、且该地址 `:53` 被 Windows ICS/SharedAccess 占用、ICS 未真正共享（不转发），手机查询会无应答。诊断中「DNS 转发器启动失败」即此原因（TUN 模式下 app 已自动跳过该转发器）。

**Q: 程序提示"当前无线网卡不支持承载网络"**
- Windows 10 2004+ / Windows 11 的部分无线网卡驱动已移除 Hosted Network 支持。
- 解决方案：更新无线网卡驱动；或使用系统自带的"移动热点"功能；或使用支持 AP 模式的 USB 无线网卡。

**Q: 诊断提示 WLAN AutoConfig/WlanSvc 处于过渡状态或重启失败**
- 服务卡在 `STOP_PENDING`/`STOPPED` 时，继续重置承载网络无效。
- 先重启电脑，再以管理员身份运行；若反复出现，`services.msc` → WLAN AutoConfig → 启动类型设为自动并检查依赖服务。

**Q: 热点启动但设备连接后无法上网**
- 检查"共享网络"下拉框是否选择了正确的、有网络的网卡。
- ICS 设置可能因系统策略失败，程序会提示手动设置：控制面板 → 网络连接 → 右键正在上网的网卡 → 属性 → 共享 → 勾选"允许其他网络用户通过此计算机的 Internet 连接来连接"。
- 若手动 ICS 仍不通（本机 Wi-Fi Direct 热点做不了 NAT），改用上方「手机配代理」方案。

**Q: 32 位程序在 64 位系统运行**
- 项目目标平台为 x86，在 x64 Windows 上以 WOW64 模式运行。
- ICS COM 调用在 Win10 1607 (Anniversary Update) 的 x64 系统上，32 位程序调用会触发访问冲突；如需在 x64 系统使用，建议将 Platform 改为 x64 编译。

## 目录结构

```
OneNetShare/
├── WifiHotspot.sln              # Visual Studio 解决方案（WinForms 旧版原型）
├── WpfHotspot/                  # WPF 冷青控制台（当前主界面）
├── WifiHotspot/                 # WinForms 旧版原型（热点核心逻辑复用）
├── proxy/                       # Go 正向/透明代理 + DeviceForge
│   ├── cmd/hotspot-proxy/       # 入口：加载配置、启动代理/TUN/监控/状态服务
│   ├── cmd/hotspot-auth-test/   # 认证链路独立测试 CLI
│   ├── internal/                # config/headers/proxy/deviceforge/tun/monitor/auth...
│   ├── configs/config.json      # 规则配置示例
│   └── README.md
├── openwrt/                     # OpenWrt/iStoreOS 目标方案（TTL 归一化）
├── docs/
│   ├── HANDOVER.md              # 接手/维护指南（架构、配置、构建、已知边界、实测）
│   └── 校园网防共享调研与验证.md
└── scripts/release-dev.ps1      # dev 测试包构建/发布
```

## 构建

### Go（proxy）
```sh
cd proxy
go env -w GOPROXY="https://goproxy.cn,direct"
GOOS=windows GOARCH=amd64 go build -o build/hotspot-proxy-win-x64.exe ./cmd/hotspot-proxy
GOOS=windows GOARCH=386   go build -o build/hotspot-proxy-win-x86.exe ./cmd/hotspot-proxy
```

### C#（WPF 主界面 / WinForms 原型）
```sh
"C:\BuildTools\MSBuild\Current\Bin\MSBuild.exe" WpfHotspot\WpfHotspot.csproj /p:Configuration=Release /p:Platform=x86
"C:\BuildTools\MSBuild\Current\Bin\MSBuild.exe" WifiHotspot.sln       /p:Configuration=Release /p:Platform=x86
```
需 Visual Studio 2022 Build Tools（含 .NET Framework 4.8 目标包）；x64 构建把 `/p:Platform` 改为 `x64`。运行时需 `hotspot-proxy.exe`、`config.json`、WinDivert（开启网络层归一化时）、`wintun.dll`（开启 TUN 时）同在程序目录。

## 详细文档

- [docs/HANDOVER.md](docs/HANDOVER.md)：接手/维护指南（架构、配置体系、工具链、已知边界、Windows 移动热点实测记录）
- [proxy/README.md](proxy/README.md)：代理模块说明
- [openwrt/README.md](openwrt/README.md)：OpenWrt/iStoreOS 部署
- [docs/校园网防共享调研与验证.md](docs/校园网防共享调研与验证.md)：校园网防共享调研与验证

## 许可证

仅供学习交流使用。
