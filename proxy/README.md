# 透明代理 + Header 归一化 (hotspot-proxy)

Go 单文件二进制，双端部署：OpenWrt 网关透明劫持（REDIRECT 模式）+ Windows 本地正向代理（forward 模式）。

> 默认配置为“校园网识别验证模式”：代理与只读 `monitor` 开启，DeviceForge、Header 规则、Captive 处置、IPv6/Portal/出站封堵、TTL/IPID/TCP 归一化与 TUN 均默认关闭。先观察校园网是否能识别到共享/代理，确认后再手动开启对应防护。

## 核心能力

- **HTTP（80）明文改写**：识别请求后按规则重写 `User-Agent` / `Accept-*` / `Referer` / `Origin` / `sec-ch-ua*` / `Sec-Fetch-*` 等；TUN 模式按原始 Header 长度等长写回，避免包长变化。等长模式只改写已有 Header；新增画像头仅在删除头留下的空间足够时写入，不足时优先保持包长不变
- **HTTPS（443）盲转发**：不解密，由网关协议栈重新发起 TCP 连接，WAN 口看到的 TCP 指纹（ISN/窗口/MSS/时间戳）统一
- **画像系统**：8 个内置预设（Chrome/Edge/Firefox/Safari × Win11/Win10/Android/iOS/macOS）+ 完全自定义
- **规则引擎**：按域名（精确/通配/后缀）+ 路径前缀匹配，支持开关、设置/删除/添加 Header
- **热重载**：配置文件变更自动重载；SIGHUP、`/reload` HTTP 端点均可触发
- **状态端点**：`http://127.0.0.1:18089/status`
- **DeviceForge**：总开关式终端特征收敛，统一 Header / UDP / DNS / NTP / mDNS / DHCP 指纹
- **核心监控（只读）**：`monitor` 开关记录原始/改写后的 HTTP User-Agent；HTTPS 不解密，仅在 CONNECT/透明转发入口被动解析首个 ClientHello 的 SNI 与 JA3；90 秒内手机 UA 与电脑流量混杂且随后断开时写入 `[probe][监控证据]`
- **内嵌 DNS 服务+缓存**：`deviceforge.dns.embedded=true` 时手机 UDP:53 查询先查本地缓存，未命中经出口网卡配置的 DNS 上游查询；支持 TTL 递减、负缓存、EDNS 清理与 TCP 上游
- **Windows 管理路由账本**：读取配置目录旁的 `managedroutes.json`，启动前全量预检冲突，只添加并清理自己写入的精确 IPv4 路由，不删除 VPN/代理或其他接口的路由，不修改全局网卡跃点
- **Windows 有线入口拓扑**：GUI 可选 `有线入口 → 无线热点`，强制用有线以太网卡作为 ICS 公共端、指定无线网卡作为热点端；该模式跳过全局网络层归一化，IPv6/Portal 封禁只作用于热点接口 `ifIdx`
- **Captive 探测处置**：由路由器代答或 Drop，避免 Apple/Windows/Android/Firefox 探测外泄
- **画像一致性自检**：启动/重载时检查默认画像的 UA、Client Hints、目标 OS、TUN TTL、DHCP Vendor Class；`identity=ok|warn` 与逐条 `identity_issue` 写入 `/status`
- **可选出站封堵**：默认关闭；TUN 模式在 IPv4 用户态按端口/广播/组播丢弃，Windows ICS 模式由 GUI 的 WinDivert 转发层执行，状态输出 `outbound_guard` 与丢弃计数

## 底层指纹统一原理（重要）

代理**不是**简单转发，而是作为真正的客户端用 `net.Dial` 从网关内核重新发起 TCP 连接（`internal/proxy/server.go:113`）。因此 WAN 口看到的：

| 参数 | 来源 | 是否统一 |
|------|------|----------|
| IPID 递增 | 网关内核 | ✅ |
| TCP ISN | 网关内核 | ✅ |
| 窗口大小 / 缩放 | 网关内核 | ✅ |
| MSS / TCP options | 网关内核 | ✅ |
| 时间戳 | 网关内核 | ✅ |
| 源 IP | 网关 | ✅ |
| TLS ClientHello (JA3/JA4) | 客户端原样透传 | ❌ |

**关键区别**：若用 netfilter 纯 DNAT/FORWARD（不新建 socket），下游设备的底层参数原样透传；我们的代理层每次都 `net.Dial` 新建连接，所以 TCP/IP 层天然是网关指纹。

TLS 指纹统一需 MITM 解密后用 uTLS 重构 ClientHello，本版本按需求保留盲转发。

## DeviceForge

DeviceForge 是终端特征收敛功能名，目标是把 LAN 侧不同终端收敛为同一 OS/设备画像。

| 子模块 | 开关 | 行为 |
|--------|------|------|
| `headers` | `deviceforge.headers` | HTTP Header 套用统一画像，关闭后保留客户端原始 Header |
| `udp` | `deviceforge.udp.enabled` | UDP 由网关重新创建 socket；全端口需 TUN/TPROXY |
| `dns` | `deviceforge.dns.enabled` | 去 EDNS、清 AD/CD、TC 重试、TTL 钳制；`upstream_servers` 设置 Wintun 虚拟网卡的上游 DNS |
| `ntp` | `deviceforge.ntp.enabled` | 固定版本/模式/poll，统一 RefID/Stratum，可改上游 NTP |
| `mdns` | `deviceforge.mdns.enabled` | 本地伪造统一 hostname/service 的 PTR/SRV/TXT/A 响应 |
| `dhcp` | `deviceforge.dhcp.enabled` | 重写 Option 55/60/61，统一 Vendor Class/参数列表/Client ID |
| `captive` | `deviceforge.captive.enabled` | DNS/HTTP 探测由网关代答或直接 Drop，模式 `reply` / `drop` |

总开关为 `deviceforge.enabled`；关闭时所有子模块停止。TLS JA3/JA4 不在本版本内，仍为客户端原始指纹。

DNS/NTP/QUIC/游戏等 UDP 由 `net.DialUDP` 从网关新建 socket，WAN 侧 UDP 源 IP、端口行为、超时行为均来自网关协议栈。REDIRECT 模式仅能按显式端口接管；要真正接管全部 UDP，用 TUN 或 TPROXY。

### Captive 探测

`deviceforge.captive.mode`：

- `reply`：DNS 查询匹配 `dns_domains` 时返回 `reply_ip`（默认网关 IP）的 A 记录；HTTP 请求匹配 `domains` + `paths` 时由网关直接返回 `http_code` / `http_body`。
- `drop`：DNS 查询静默丢弃；HTTP 探测直接断开；HTTPS CONNECT 按 Host 匹配时直接断开。

HTTPS Captive 探测无法在不解密的情况下伪造 HTTP 响应；本版本对匹配 Host 的 CONNECT 采用断开处理，避免探测到达 WAN。HTTP 探测还会清除 `Referer`、`Origin`、`Accept*`、`Sec-Fetch-*`、`Priority`、`Upgrade-Insecure-Requests`，避免本机探针 header 泄露到 WAN；非探测流量的 `Accept` 与画像同源归一。

### 画像一致性自检与出站封堵

`config.CheckIdentity` 在代理启动和配置重载时运行，检查默认画像是否同时满足：UA 可解析、`sec-ch-ua-platform` / `sec-ch-ua-mobile` / 版本与 UA 同源、`deviceforge.target_os` 与 UA 平台同族、开启 TUN 时 TTL 与平台匹配（Windows 128，其他 64）、开启 DHCP 伪造时 Vendor Class 与平台匹配。`/status` 示例：

```text
runtime=uptime_seconds=42 start_time=2026-11-27T21:23:02+08:00 config_reloads=1 last_reload_age_seconds=5
identity=ok ua_browser=chrome ua_platform=Windows ua_target=windows-11 tun_ttl=128 identity_issues=0
header_plane=local=1 forward=0 captive_scrub=0 leak_scrub=1
outbound_guard=enabled=false udp=[443,137,138,5355,3702,853] tcp=[139,445,853] broadcast=true multicast=true dropped=0 ...
```

`header_plane` 把本机 `127.0.0.1` 代理探针与 LAN/TUN 转发请求分开计数；转发面为 0 时需用手机实际访问网页产生样本，不能只靠 GUI 回显判断。`runtime` 提供代理在线秒数、启动时间、配置重载次数与最近重载年龄。

`outbound_guard.enabled=true` 时，如果规则全为空会自动填入 QUIC/DoT/LLMNR/WS-D/NetBIOS 端口与广播/组播规则。TUN 模式下 Go 代理在 IPv4 包进入状态机前丢弃匹配包并计数；Windows ICS 模式下由 GUI 的 `OutboundGuard` 在 WinDivert `NETWORK_FORWARD` 层丢弃并统计。两种模式都先观测计数，再决定是否长期启用；不要默认套用外部项目的固定阈值。

## 三种接管方式

| 模式 | 机制 | 特点 |
|------|------|------|
| `redirect`（默认） | iptables nat REDIRECT + SO_ORIGINAL_DST | 最成熟，出口 TCP 已由网关内核发起 |
| `tproxy` | iptables mangle TPROXY + IP_TRANSPARENT | 可保留/伪造源 IP，策略路由更灵活 |
| `tun` | 用户态 TUN + 精简 TCP 状态机 | 跨平台性最好，IPID/窗口等由我们生成（模拟网关栈） |

TUN 模式通过 `water` 库创建 `/dev/net/tun`，自己处理 SYN/SYN-ACK/ACK/数据/FIN，出站连接仍由网关 `net.Dial` 发起。TUN 模式会对 TCP 80 的 HTTP 请求按消息边界解析并应用 Header 画像，移除 XFF/Via 等泄露头；同时启动 `listen_http` 端口供显式 HTTP 代理测试使用。HTTPS 仍不解密。

## 目录结构

```
proxy/
├── go.mod / go.sum
├── cmd/hotspot-proxy/main.go       # 入口
├── internal/
│   ├── config/                     # 配置模型 / 预设 / 加载器
│   ├── headers/rewrite.go          # Header 重写引擎
│   ├── redirect/                   # SO_ORIGINAL_DST / IP_TRANSPARENT (Linux)
│   ├── deviceforge/                # UDP / DNS / NTP / mDNS / DHCP 指纹收敛
│   ├── proxy/server.go             # 透明代理 / 正向代理 / 盲隧道
│   ├── tun/                        # TUN + TCP/UDP 状态机
│   └── version/
├── configs/config.json             # 规则配置示例
├── configs/managedroutes.json      # Windows 管理路由策略示例（默认禁用）
├── ipk/                            # opkg/IPK 打包模板
├── scripts/
│   ├── build-ipk.sh                # 多架构 IPK 构建脚本
│   ├── setup-openwrt.sh
│   ├── setup-capture.sh
│   ├── portal-block.sh
│   ├── run-proxy.sh                # procd wrapper + log rotation
│   ├── probe.sh                    # UCI/路由/连通性探测
│   ├── watchdog.sh                 # 进程与 API 看门狗
│   ├── luci.sh                     # LuCI 操作入口
│   └── run-windows.bat
└── build/                          # 交叉编译产物
```

## 构建

```sh
export PATH=/path/to/go/bin:$PATH
cd proxy
# 当前平台
go build -o hotspot-proxy ./cmd/hotspot-proxy
# OpenWrt x86
GOOS=linux GOARCH=386 CGO_ENABLED=0 go build -o build/hotspot-proxy-openwrt-x86 ./cmd/hotspot-proxy
# OpenWrt / iStoreOS x86_64
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o build/hotspot-proxy-openwrt-x64 ./cmd/hotspot-proxy
# OpenWrt ARMv5 / ARMv7-A / ARM64
GOOS=linux GOARCH=arm GOARM=5 CGO_ENABLED=0 go build -o build/hotspot-proxy-openwrt-armv5 ./cmd/hotspot-proxy
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -o build/hotspot-proxy-openwrt-armv7 ./cmd/hotspot-proxy
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/hotspot-proxy-openwrt-arm64 ./cmd/hotspot-proxy
# OpenWrt MIPSLE (MT7621 等)
GOOS=linux GOARCH=mipsle CGO_ENABLED=0 go build -o build/hotspot-proxy-openwrt-mipsle ./cmd/hotspot-proxy
# Windows x86
GOOS=windows GOARCH=386 CGO_ENABLED=0 go build -o build/hotspot-proxy-win-x86.exe ./cmd/hotspot-proxy
```

生成 iStoreOS/OpenWrt opkg IPK：

```sh
bash scripts/build-ipk.sh build/ipk
```

脚本会生成 x86/x64/ARMv5/ARMv7-A/ARM64/MIPSLE 六个单文件 IPK，每个包都包含代理、procd 服务与看门狗、可选校园网自动认证服务、UCI 配置、探测/日志脚本、CLI 脚本和 LuCI 管理页面；架构字段使用常见 opkg 架构名，设备架构不一致时请用 `opkg print-architecture` 核对并调整模板。IPK 的自动认证服务依赖设备上的 `openssl-util` 与另行安装的 ESurfingClient 客户端。

OpenWrt 25.12+ 使用 `apk` 与 ADB v3 `.apk`；Release 当前提供 `aarch64_cortex-a53` 的 APK（`1.0.0-r3`），已内置 ESurfingClient v2.3.2-r1 二进制及 Apache-2.0 许可，离线安装/升级用 `apk add --allow-untrusted --no-cache --overwrite /tmp/<apk-file>`。24.10 及更早固件继续使用上面的 `.ipk`。构建 APK 需要 `apk-tools` 3.x（提供 `mkpkg`）与 `unshare` 或 root 权限，执行 `bash scripts/build-apk.sh <release-dir> <apk-tools-bin> aarch64_cortex-a53`。

LuCI 新增 `OneNetShare > 校园网识别` 页面，汇总 `[监控证据]`、`[DNS证据]`、`[TTL证据]`、画像一致性和 `[probe] 拦截`，输出“疑似已识别/暂未识别/证据不足”。该结论是启发式证据判断，不代表校园网主动广播识别结果；未命中只表示当前未观察到证据。校园网自动认证已拆分为独立页面 `OneNetShare > 校园网自动认证`，布局参考上游 ESurfingClient LuCI，分为常规/账号/日志，可编辑账号、加密保存凭据、启动/停止/重启自动认证并查看认证日志。

### OpenWrt UCI 参数

`/etc/config/hotspot-proxy` 的 `config global 'config'` 控制服务骨架，`config hotspot-proxy 'portal'` 仍保存 Portal 白名单：

- `dir`：JSON 配置目录，默认 `/etc/hotspot-proxy`；JSON 不放在 `/etc/config`，避免被 UCI 当配置文件解析。
- `log_dir`：运行日志目录，默认 `/var/log/hotspot-proxy`；`run.log` 启动/崩溃重启时按时间戳归档，最多保留 10 份。
- `enabled`：代理服务总开关，默认 `1`。
- `watchdog`：独立看门狗服务开关，默认 `1`；只检查代理进程与 `/status`，异常时重启代理，不改转发规则。
- `watchdog_interval`：看门狗检查间隔，默认 30 秒。
- `probe_hosts`：连通性探测目标，默认取自 ESurfingClient-CVersion 的两组 Portal 探测域名/IP；格式为 `域名|IP1,IP2`，多个目标空格分隔。

OpenWrt 骨架参考 `BadGhost520/ESurfingClient-CVersion`（Apache-2.0）的 UCI→JSON 目录、procd、日志归档与 LuCI 双栈 staging 思路实现。

`config campus_auth 'campus_auth'` 控制可选自动认证：`enabled` 默认 `0`；`credential_file` 默认 `/etc/hotspot-proxy/campus-auth.enc`；`client` 默认 `/usr/bin/esurfingclient`，但 APK 安装时由 postinst 自动指向 `/usr/lib/onenetshare/esurfingclient/esurfingclient`；`runtime_dir` 默认 `/var/run/onenetshare/campus-auth`。IPK 不分发 ESurfingClient 二进制，APK 内嵌 `aarch64_cortex-a53` 二进制，两者都由 OneNetShare 负责加密凭据保管、运行时解密与 procd 生命周期。

IPK 用户需在设备上安装对应架构的上游客户端并校验摘要。以 `aarch64_cortex-a53` 为例，opkg 设备使用 `esurfingclient_2.3.2-1_aarch64_cortex-a53.ipk`（`sha256:0e04cfe4bd635c954f8fa3763dca142f11096b669197d5a29be8252c6860dcd8`），来自 `https://github.com/BadGhost520/ESurfingClient-CVersion/releases/tag/v2.3.2-r1`。APK 无需此步骤；内置二进制源于同一上游 tag 的 `esurfingclient_2.3.2-1_aarch64_cortex-a53.apk`（`sha256:3af65d3ae81ec27a068c910bf8473bbb6258c8a050bade561e4ca14fa49a7188`），许可与示例配置随包安装在 `/usr/share/doc/onenetshare/esurfingclient/`。

写入凭据时可使用 ESurfingClient 的 JSON 格式，必须包含 `enabled: true` 与非空 `username`/`password`；`channel` 推荐 `3`（Android），`log_dir` 建议设为 `./`。LuCI 表单会把密码写入临时文件后调用 helper 加密，避免密码出现在命令行或 shell 历史；命令行等价写法如下：

```sh
printf '{"enabled":true,"log_dir":"./","accounts":[{"username":"账号","password":"密码","channel":3}]}' |
  sh /usr/lib/onenetshare/campus-auth.sh encrypt
uci set hotspot-proxy.campus_auth.enabled=1
uci commit hotspot-proxy
/etc/init.d/onenetshare-campus-auth enable
/etc/init.d/onenetshare-campus-auth start
sh /usr/lib/onenetshare/campus-auth.sh status
```

加密密钥由 `/etc/machine-id` 派生，凭据文件权限为 `0600`；明文仅在启动时写入 `/var/run/onenetshare/campus-auth/ESurfingClient.json`（tmpfs、`0600`），停止服务时删除，同时清理 `ESurfingClient.json.*.logout`。这是“防止配置文件明文泄漏”的静态保护，不是完整密钥隔离；拿到设备 root 的系统管理员仍可推导密钥。ESurfingClient 参考项目仅对广东电信校园网大概率可用，且会硬编码访问认证服务器与探测 IP，跨学校/跨省不保证兼容；启用前应关闭 UA2F/UA3F，避免破坏其 UA 获取认证配置流程。

## 配置说明

```json
{
  "enabled": true,              // 全局开关
  "mode": "redirect",           // redirect (OpenWrt) / forward (Windows)
  "listen_http": "0.0.0.0:18080",
  "listen_https": "0.0.0.0:18443",
  "monitor": {
    "enabled": true,           // 核心监控总开关
    "ttl": true,               // Windows 侧 WinDivert 只读 TTL 对比
    "ua": true,                // 记录原始/改写后 HTTP User-Agent
    "tls": true,               // 被动记录 ClientHello SNI/JA3
    "dns": true                // Windows 侧 WinDivert 只读 DNS:53 监控
  },
  "outbound_guard": {
    "enabled": false,          // 默认关闭；启用后按端口/广播/组播丢弃并计数
    "udp_ports": [443, 137, 138, 5355, 3702, 853],
    "tcp_ports": [139, 445, 853],
    "block_broadcast": true,
    "block_multicast": true
  },
  "network": {
    "enabled": false,
    "ttl": 128,
    "mtu_clamp_enabled": false,
    "mss_clamp": 1460
  },
  "tun": {
    "enabled": false,
    "name": "OneNetShare Tunnel",
    "ip": "10.66.0.1",
    "gateway_ip": "10.66.0.2",
    "prefix_len": 24,
    "route": true,
    "upstream_interface": "",
    "ttl": 128
  },
    "default_profile": "chrome-win11",
    "ua_preset": "chrome-158-windows",
    "user_agent_override": "",
    "ipv6_policy": "block",
    "ipv6_guard_enabled": false,
    "deviceforge": {
     "enabled": false,
     "target_os": "windows-11",
     "headers": false,
     "udp": {"enabled": false, "listen": "0.0.0.0:18500", "all_ports": true, "target_ports": [53, 123, 443, 5353]},
      "dns": {"enabled": false, "embedded": true, "cache_size": 4096, "strip_edns": true, "force_tcp": false, "min_ttl": 60, "max_ttl": 86400, "upstream_servers": ["1.1.1.1"]},
     "ntp": {"enabled": false, "server": "pool.ntp.org", "rewrite_refid": true},
     "mdns": {"enabled": false, "hostname": "gateway", "service": "_workstation._tcp.local"},
     "dhcp": {"enabled": false, "vendor_class": "MSFT 5.0", "client_id": ""},
     "captive": {
       "enabled": false,
       "mode": "reply",
       "dns_domains": ["captive.apple.com", "www.msftconnecttest.com", "connectivitycheck.gstatic.com"],
       "domains": ["captive.apple.com", "www.msftconnecttest.com", "www.google.com"],
       "paths": ["/generate_204", "/connecttest.txt", "/hotspot-detect.html"],
       "reply_ip": "",
       "ttl": 60,
       "http_code": 204,
       "http_body": ""
     }
   },
   "profiles": {
    "my-profile": {             // 自定义画像
      "description": "...",
      "headers": { "User-Agent": "...", "Accept-Language": "..." }
    }
  },
  "rules": [
    {
      "enabled": false,         // 默认关闭；验证完成后再开启
      "domains": ["*.example.com", "example.com"],
      "path_prefix": "/api",    // 可选
      "profile": "my-profile",  // 套用画像
      "set_headers": {},        // 覆盖（存在则替换，不存在则新增）
      "remove_headers": [],     // 删除
      "add_headers": {}         // 追加
    }
  ]
}
```

默认配置只保留代理与只读监控，所有主动改写/封堵开关均关闭：先验证校园网是否能识别到共享或代理，确认依据后再逐项开启防护。旧配置文件中已开启的开关不会被自动改写。

内置画像按“单一画像源”生成：UA、`sec-ch-ua`、`sec-ch-ua-full-version-list`、`sec-ch-ua-mobile` 与平台版本都来自同一浏览器版本/平台；Firefox 与 Safari 不携带 Chromium Client Hints。`ua_preset` 从内置 UA 库选择预设并自动套用完整 Header，不需要手输 UA；`user_agent_override` 仅保留给旧配置兼容。规则的 `profile: "default"` 会跟随 `default_profile`。`ipv6_guard_enabled` 是 Windows GUI 侧的 IPv6 转发封禁总开关，`ipv6_policy` 是封禁策略键：开关启用且检测到公网 IPv6 时，`block` 丢弃全部转发 IPv6，`ula-only` 仅允许 ULA/Link-local，`allow` 显式放弃该保护；`hotspot-proxy` 本身不实现 IPv6 转发封禁。`outbound_guard` 默认关闭，示例端口仅覆盖 QUIC、DoT、LLMNR、WS-D、NetBIOS 等旁路；全局 TUN 模式由代理层执行，Windows ICS 模式由 GUI 的 WinDivert 转发层执行，未在热点启动时启用时只影响配置，不改包。

`monitor` 默认全部启用：`monitor.ua` 在 Header 改写前后记录原始 UA 与生效 UA；`monitor.tls` 只在 CONNECT/透明转发入口 `Peek` 首个 TLS record 并解析 SNI/JA3，不解密、不 MITM、不改变转发字节；解析超时（400ms）或非 TLS 首包会直接放行。`monitor.ttl` 由 Windows GUI 侧 `TrafficMonitor.cs` 使用 WinDivert `SNIFF` 只读捕获，按 `(协议, 目标 IP, 目标端口, 源端口)` 关联手机→电脑与 NAT 后电脑→网关的同流 TTL，按目标端点做 NAT 改端口兜底；同流 TTL 相差 1 时写入 `[probe][TTL证据]`。`monitor.dns` 由 Windows GUI 侧 `DnsMonitor.cs` 只读 sniff UDP:53：手机查询到达电脑但未见上行/回包时写 `[probe][DNS证据]` 判定代理未运行或拦截未生效；全局 TUN 模式仍运行该监控。DNS 与 TTL 共用 `TrafficMonitor.cs` 打开的一个 WinDivert `SNIFF` 句柄（TTL 在 TUN 模式下关闭但 DNS 继续），避免额外句柄在部分 Windows 上触发 `ERROR_NO_SYSTEM_RESOURCES(1450)`。若 `ip or ipv6` 过滤器打开失败（错误码 3/87），会先降级为 DNS-only UDP:53 监控；错误码 3 还会检查并自动清理指向旧路径的残留 WinDivert 服务后重试，仍失败时输出 `sc qc WinDivert` 路径与恢复步骤。90 秒内手机 UA≥3 且电脑 UA≥1，并在最后一次 UA 后 20 秒内出现断连时，代理写入 `[probe][监控证据]`；该结论仅作为诊断证据，不代表已经确认认证网关规则。

`deviceforge.dns.embedded=true` 时，普通 DNS 查询不再按原始目标地址透明转发，而是由代理先查缓存；缓存 key 包含完整问题段并忽略事务 ID，命中时按经过时间递减 TTL 并写回查询 ID。未命中时从 `upstream_servers` 轮换上游，默认 UDP:53，`force_tcp=true` 改为代理到上游使用 TCP（不再向手机返回 TC 要求重试）；上游响应经 `NormalizeDNSResponse` 清理 AD/CD、按 `strip_edns` 去 OPT、钳制 TTL 后入缓存。`cache_size` 限制缓存条目数，`min_ttl` 同时作为无 TTL 响应的兜底缓存时间。GUI 的“读取出口 DNS”会从所选出口网卡读取 IPv4 DNS 写入 `upstream_servers`；为空时回退 `1.1.1.1`。该内嵌 resolver 在 TUN/redirect 的 UDP:53 拦截路径生效；Windows ICS 原生模式下 UDP:53 由 ICS 占用，需开启全局 TUN 才能接手。

Windows 下 `tun.enabled=true` 使用 Wintun 全局接管：需把官方 x86 `wintun.dll` 放在 `hotspot-proxy.exe` 同目录并以管理员运行。GUI 会列出真实物理网卡供用户选择出口网卡；`upstream_interface` 留空时自动读取 IPv4 默认路由对应的物理网卡，代理上游 TCP/UDP 会绑定到该网卡，避免流量重新进入 TUN。退出时通过 `GET /shutdown` 或直接信号恢复路由。`tun.ttl` 与 GUI 的“强制 TTL”共用：Windows 画像推荐 128，Android/macOS/iOS/Linux 画像推荐 64，GUI 切换画像时会自动填入并显示防呆提示。`network.mtu_clamp_enabled=true` 时，WinDivert SYN MSS 与 Wintun 合成 SYN-ACK MSS 都会被钳制到 `mss_clamp`；遇到 TLS 握手卡住时可将 1460 降到 1360/1280。`deviceforge.dns.upstream_servers` 可填写最多 3 个 IPv4 DNS（逗号/分号/空格分隔，GUI 上游 DNS 输入框同样支持），Wintun 接管默认路由时会在虚拟网卡设置主/备 DNS，DNS 查询仍经代理统一归一化；退出时恢复 DHCP DNS。经 GUI 启动的代理会把 `[probe]` 事件写入程序目录 `probe.log`，供代理功能窗口滚动显示 Captive/DNS/未知 UDP 事件。

Windows 网络层归一化使用 WinDivert 2.x：Windows 发行包已附带官方 2.2.2 A 版 x86 `WinDivert.dll`、32 位驱动 `WinDivert32.sys` 与 64 位驱动 `WinDivert64.sys`，三者需与 `WifiHotspot.exe` 放在同一目录，并以管理员权限运行。WinDivert 2.x 驱动文件名不是 `WinDivert.sys`；32 位程序在 64 位 Windows 上需要同时保留两个 `.sys` 文件。启用 TCP 归一化时，SYN 选项统一 MSS/窗口缩放/SACK Permitted/Timestamp，并对所有出站 TCP Timestamp 覆盖 TSval、保留 TSecr，避免同一热点出现多个时钟斜率；这只收敛指纹，不等于加密或防 DPI。

### Windows 管理路由 `managedroutes.json`

默认读取配置文件同目录的 `managedroutes.json`，也可用 `--managed-routes <path>` 显式指定。文件不存在或 `enabled=false` 时不添加路由；状态账本写在同目录的 `managedroutes.state.json`，只记录本次实际写入的精确路由，退出、SIGHUP、`/reload` 和配置文件 2 秒轮询都会清理/差分重载。

```json
{
  "version": 1,
  "enabled": true,
  "policy": { "allow_default_route": false },
  "interfaces": {
    "campus": {
      "name": "Ethernet",
      "adapter_guid": "{xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx}",
      "index": 12,
      "subnet": "10.0.0.0/24"
    }
  },
  "routes": [
    {
      "id": "auth-server",
      "enabled": true,
      "source": { "interface": "campus", "subnet": "10.0.0.0/24" },
      "destination": "10.43.255.1/32",
      "via": "campus",
      "gateway": "10.0.0.1",
      "metric": 1,
      "layer": "auth"
    }
  ]
}
```

`gateway` 也可写 `next_hop`。Windows 路由表没有真正的“源地址 → 目标”四元组，`source` 与 `adapter_guid`、`index`、`subnet` 只用于配置约束、归属核对和诊断，不会变成 Windows 源策略路由。启动前会对所有目标前缀做全量预检：只要同前缀存在非本账本路由（包括 VPN、其他网卡、代理软件写入），就拒绝启动且不修改任何路由。只用 `netsh interface ipv4 add/delete route ... store=active` 操作精确 IPv4 路由，不做持久化写入，也不改全局网卡跃点。`0.0.0.0/0` 默认拒绝；确实要由 TUN 接管全部出口时，必须在该路由上或 `policy` 中显式设置 `allow_default_route=true`。`tun.route=true` 仍负责 Wintun 自己的默认路由，二者冲突时以后启动者失败为准。

内置画像名：
`chrome-win11`, `chrome-win10`, `edge-win11`, `chrome-android`, `safari-ios`, `safari-macos`, `firefox-win11`, `curl-linux`；兼容别名：`mobile-android`（等同 `chrome-android`）、`mobile-ios`（等同 `safari-ios`）。

用 `hotspot-proxy --dump-config` 输出完整模板。

## 部署

### OpenWrt

```sh
scp build/hotspot-proxy-openwrt-x86 root@192.168.1.1:/usr/bin/hotspot-proxy
scp scripts/setup-openwrt.sh scripts/setup-capture.sh scripts/portal-block.sh scripts/run-proxy.sh scripts/probe.sh scripts/watchdog.sh scripts/luci.sh configs/config.json root@192.168.1.1:/root/
ssh root@192.168.1.1 'PORTAL_PRIMARY_IP=10.0.0.1 PORTAL_SECONDARY_IP=10.0.0.2 sh /root/setup-openwrt.sh install'
# 或 TPROXY/TUN 模式：
ssh root@192.168.1.1 'PORTAL_PRIMARY_IP=10.0.0.1 PORTAL_SECONDARY_IP=10.0.0.2 sh /root/setup-capture.sh tproxy install'
```

脚本会：
1. 安装二进制到 `/usr/bin/hotspot-proxy`
2. 复制配置到 `/etc/hotspot-proxy/config.json`
3. 创建 `/etc/init.d/hotspot-proxy` 与 `/etc/init.d/hotspot-proxy-watchdog` 并 enable，使用 procd `respawn 60 5 5` 和独立进程/API 看门狗
4. 安装 iptables REDIRECT/TPROXY 规则（LAN 网段自动检测），所有 PREROUTING jump 与 UDP REDIRECT 均先 `-C` 再插入/追加，重复执行不会叠加
5. 在 nat/mangle 的 REDIRECT/TPROXY 前插入 portal IP `RETURN`，并在 `filter FORWARD` 安装 `HOTSPOT_PORTAL` DROP 链；portal IP 通过 `PORTAL_PRIMARY_IP` / `PORTAL_SECONDARY_IP` / `PORTAL_IPS` 或 UCI `hotspot-proxy.portal.*` 指定

验证：
```sh
/etc/init.d/hotspot-proxy status
sh /root/setup-openwrt.sh status
sh /root/setup-openwrt.sh reset-counters
curl http://127.0.0.1:18089/status
iptables -t nat -L HOTSPOT_PROXY -n -v -x
iptables -t filter -L HOTSPOT_PORTAL -n -v -x
```

`setup-openwrt.sh status` 同时输出 nat/mangle/filter 计数器与 `HNAT/PPE` 检测；MTK HNAT 启用时若计数器长期为 0，应检查硬件转发绕过，而不是只增加规则。`reset-counters` 用 `-Z` 清零计数器，便于做一次可重复的客户端验证。

### iStoreOS

iStoreOS 可直接使用同一套脚本。先执行 `sh /root/setup-openwrt.sh platform` 查看系统、架构、fw3/fw4 与实际 `iptables` 命令。x86_64 镜像使用 Release 中的 `OneNetShare-openwrt-x64-v1.0.0.tar.gz`；ARMv5/ARMv7-A/ARM64 分别使用 `openwrt-armv5` / `openwrt-armv7` / `openwrt-arm64` 包；MT7621/MIPSLE 使用 mipsle 包。新版 iStoreOS 若为 fw4/nftables，优先 `sh /root/setup-capture.sh tun install`；TPROXY 不可用时可安装 `iptables-legacy` 并用 `IPTABLES_OVERRIDE=iptables-legacy` 重试。

`/status` 会输出 `version`、`revision`、`pid`、`exe`、`runtime`（`uptime_seconds` / `start_time` / `config_reloads` / `last_reload_age_seconds`）、`generation`、`identity` / `identity_issue`、当前 `ua_preset`、`header_plane`（`local` / `forward` / `captive_scrub` / `leak_scrub`）、`outbound_guard`，以及 `monitor=总开关/TTL/UA/TLS`（GUI 配置另有 `monitor.dns`）、`ua_phone`、`ua_desktop`、`tls`、`alerts`，以及 `dns_embedded`、`dns_cache`、`dns_queries`、`dns_hits`、`dns_misses`、`dns_upstream_ok`、`dns_upstream_err`、`managed_routes`；GUI 用 `generation` 判断 18080 上的进程是否仍是当前配置，不匹配会自动重启该进程。

### Windows 原型

将 `build/hotspot-proxy-win-x86.exe`、`config.json`（mode 改为 `forward`）、`scripts/run-windows.bat` 放同一目录，双击 bat。浏览器设置代理：
- HTTP: `127.0.0.1:18080`
- HTTPS: `127.0.0.1:18443`

## 热重载

```sh
kill -HUP $(pidof hotspot-proxy)      # OpenWrt
curl http://127.0.0.1:18089/reload    # 两者
```

## 验证记录

以下功能已在本地实测通过：
- HTTP Header 重写：`User-Agent`/`Accept-Language`/`sec-ch-ua` 等被画像值覆盖，`X-Forwarded-For` 被清除
- 全局开关 `enabled=false`：原始请求 Header 完整透传
- HTTPS CONNECT 盲隧道：返回 `200 Connection Established`，双向数据流正常
- DeviceForge 单元测试：DNS 去 EDNS / TC 重试 / TTL 钳制、NTP、DHCP、mDNS、Captive DNS/HTTP 匹配均通过
- 交叉编译：Windows x86 / OpenWrt x86 / OpenWrt MIPSLE 均构建成功

## 已知边界

- TLS ClientHello / JA3 / JA4 不在 DeviceForge 当前版本内，仍为客户端原始指纹。
- DHCP 广播在 REDIRECT/TPROXY 下通常由网关 dnsmasq 本地处理；Option 55/60/61 重写主要在 TUN 路径生效。
- REDIRECT 模式不支持全端口 UDP；全端口 UDP 请使用 TUN 或 TPROXY。
- mDNS 启用后由网关直接返回统一服务响应，真实局域网设备的 mDNS 响应会被抑制。
- Captive HTTPS 探测无法在不解密时代答 HTTP 内容，只能按 Host 断开。
- 校园网自动认证的 IPK 依赖外部 ESurfingClient 二进制，APK（aarch64_cortex-a53）已内置该二进制；其认证服务器、UA 与加密算法对该项目生态有强耦合，非广东电信校园网不保证可用。
- 加密凭据文件防止明文配置泄漏，不等同于硬件密钥或可信执行环境；设备被完全控制时无法阻止密钥推导与运行时明文读取。

## 排错

- 透明模式无法上网：确认 iptables REDIRECT 规则已安装、LAN 网段正确；检查 `log.file` 日志
- Header 未改写：确认 `enabled=true`、规则 `domains` 匹配；注意 HTTPS 请求无法改写（盲转发设计如此）
- 端口冲突：修改 `listen_http` / `listen_https`。Windows GUI 启动代理失败时会自动生成诊断报告，涵盖配置解析、HTTP/HTTPS/状态/UDP 端口占用、Windows 保留端口范围、退出码、进程输出与 `probe.log`；也可在“代理功能 → 探针日志 / 连通性测试”点击“自动诊断”。
