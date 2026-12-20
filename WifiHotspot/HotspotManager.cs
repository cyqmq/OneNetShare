using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Net.NetworkInformation;
using Microsoft.Win32;
using System.Security.Principal;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Threading.Tasks;

namespace WifiHotspot
{
    public enum HotspotStatus
    {
        Stopped,
        Starting,
        Running,
        Stopping,
        Error,
        Unsupported
    }

    public class HotspotResult
    {
        public bool Success { get; set; }
        public string Message { get; set; }
    }

    internal enum HostedNetworkState
    {
        Stopped,
        Started,
        Unknown
    }

    internal enum ServiceRuntimeState
    {
        Stopped,
        Running,
        Transition,
        Unknown
    }

    public class HotspotManager
    {
        private readonly IcsManager _ics = new IcsManager();
        private readonly DnsForwarder _dnsForwarder = new DnsForwarder();
        private string[] _forwardUpstreamDns;
        private string _activeUpstreamId;
        private string _activePrivateId;
        // 程序是否真的调用过 EnableSharing（传统承载网络路径）。移动热点路径不再手动
        // EnableSharing（TetheringManager 自带 ICS），Stop 时不应误关系统共享。
        private bool _sharedByProgram;
        // 共享（各 ViewModel 各自 new HotspotManager()，导出需读取实际运行实例的状态）。
        private static string _icsRefreshMessage;
        private IcsManager.NetworkAdapterInfo _dnsAdapter;
        private IcsManager.AdapterDnsState _dnsRestore;
        private static int _wlanServiceTouched;
        private static int _wirelessRadioTouched;
        private const string WirelessClassKey = @"SYSTEM\CurrentControlSet\Control\Class\{4d36e972-e325-11ce-bfc1-08002be10318}";
        private const string SoftwareRadioOffValue = "SoftwareRadioOff";

        // 认证后 ICS 重配结果（校园网场景），供监控页/仪表盘显示。
        public string IcsRefreshMessage { get { return _icsRefreshMessage ?? string.Empty; } }

        public static bool IsAdministrator()
        {
            using (var identity = WindowsIdentity.GetCurrent())
            {
                var principal = new WindowsPrincipal(identity);
                return principal.IsInRole(WindowsBuiltInRole.Administrator);
            }
        }

        public static bool WintunAvailable()
        {
            string appDir = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "wintun.dll");
            string systemDir = Path.Combine(Environment.SystemDirectory, "wintun.dll");
            return File.Exists(appDir) || File.Exists(systemDir);
        }

        public static string DecodeText(byte[] bytes)
        {
            if (bytes == null || bytes.Length == 0) return string.Empty;

            var strictUtf8 = new UTF8Encoding(false, true);
            try
            {
                string utf8 = strictUtf8.GetString(bytes).TrimStart('\uFEFF');
                if (!HasHighByte(bytes) || ContainsCjk(utf8))
                {
                    if (ScoreText(utf8) >= 0) return utf8;
                }
            }
            catch (DecoderFallbackException) { }

            var candidates = new List<Encoding>();
            foreach (int codePage in new[] { 936, 54936, 950, System.Globalization.CultureInfo.CurrentCulture.TextInfo.OEMCodePage, Encoding.Default.CodePage })
            {
                try { candidates.Add(Encoding.GetEncoding(codePage)); }
                catch { }
            }

            string best = string.Empty;
            int bestScore = int.MinValue;
            foreach (var encoding in candidates)
            {
                try
                {
                    string decoded = encoding.GetString(bytes).TrimStart('\uFEFF');
                    int score = ScoreText(decoded);
                    if (score > bestScore)
                    {
                        bestScore = score;
                        best = decoded;
                    }
                }
                catch (DecoderFallbackException) { }
            }
            return best;
        }

        private static bool HasHighByte(byte[] bytes)
        {
            foreach (byte b in bytes)
            {
                if (b >= 0x80) return true;
            }
            return false;
        }

        private static bool ContainsCjk(string text)
        {
            foreach (char c in text)
            {
                if ((c >= 0x3400 && c <= 0x4DBF) || (c >= 0x4E00 && c <= 0x9FFF) || (c >= 0xF900 && c <= 0xFAFF))
                    return true;
            }
            return false;
        }

        private static int ScoreText(string text)
        {
            int score = 0;
            foreach (char c in text)
            {
                if (c == '\uFFFD') score -= 100;
                else if ((c >= 0x3400 && c <= 0x4DBF) || (c >= 0x4E00 && c <= 0x9FFF) || (c >= 0xF900 && c <= 0xFAFF)) score += 10;
                else if (char.IsControl(c) && c != '\r' && c != '\n' && c != '\t') score -= 5;
            }
            return score;
        }

        private static HotspotResult RunCommand(string fileName, string arguments, int timeoutMs = 15000)
        {
            try
            {
                var psi = new ProcessStartInfo(fileName, arguments)
                {
                    UseShellExecute = false,
                    CreateNoWindow = true,
                    RedirectStandardOutput = true,
                    RedirectStandardError = true
                };

                using (var process = Process.Start(psi))
                {
                    if (process == null)
                        return new HotspotResult { Success = false, Message = "无法启动进程: " + fileName };

                    using (var stdoutBuffer = new MemoryStream())
                    using (var stderrBuffer = new MemoryStream())
                    {
                        Task stdoutTask = process.StandardOutput.BaseStream.CopyToAsync(stdoutBuffer);
                        Task stderrTask = process.StandardError.BaseStream.CopyToAsync(stderrBuffer);

                        bool exited = process.WaitForExit(timeoutMs);
                        if (!exited)
                        {
                            try { process.Kill(); } catch { }
                            exited = process.WaitForExit(1000);
                        }
                        Task.WaitAll(stdoutTask, stderrTask);

                        string stdout = DecodeText(stdoutBuffer.ToArray());
                        string stderr = DecodeText(stderrBuffer.ToArray());
                        string output = (stdout + "\n" + stderr).Trim();
                        int exitCode = -1;
                        try { if (exited) exitCode = process.ExitCode; }
                        catch { }
                        bool ok = exited && exitCode == 0;
                        return new HotspotResult
                        {
                            Success = ok,
                            Message = string.IsNullOrWhiteSpace(output) ? (ok ? "成功" : "命令执行失败") : output
                        };
                    }
                }
            }
            catch (Exception ex)
            {
                return new HotspotResult { Success = false, Message = ex.Message };
            }
        }

        public HotspotResult CheckSupport()
        {
            if (MobileHotspotManager.IsAvailable)
            {
                string mobileDetail;
                MobileHotspotState mobileState = MobileHotspotManager.GetState(out mobileDetail);
                if (mobileState == MobileHotspotState.On || mobileState == MobileHotspotState.Off || mobileState == MobileHotspotState.InTransition)
                    return new HotspotResult { Success = true, Message = "检测到 Windows 移动热点 API (WinRT)，将优先使用。\n" + mobileDetail };
            }

            var r = RunCommand("netsh", "wlan show drivers");
            if (!r.Success)
                return new HotspotResult { Success = false, Message = "无法读取无线网卡驱动信息。请确认已安装无线网卡且服务正常。" };

            string output = r.Message;
            if (Regex.IsMatch(output, @"Hosted\s*network\s*supported\s*:\s*Yes", RegexOptions.IgnoreCase) ||
                output.Contains("承载网络") && output.Contains("是"))
            {
                return new HotspotResult { Success = true, Message = "无线网卡支持承载网络。" };
            }

            if (Regex.IsMatch(output, @"Hosted\s*network\s*supported\s*:\s*No", RegexOptions.IgnoreCase) ||
                output.Contains("承载网络") && output.Contains("否"))
            {
                return new HotspotResult { Success = false, Message = "当前无线网卡不支持承载网络 (Hosted Network)。\n" +
                    "Windows 10/11 部分较新网卡已移除此功能，建议:\n" +
                    "1. 更新无线网卡驱动到最新版\n" +
                    "2. 或使用 Windows 设置 → 网络和 Internet → 移动热点 手动创建\n" +
                    "3. 或使用支持 AP 模式的 USB 无线网卡" };
            }

            return new HotspotResult { Success = false, Message = "未找到承载网络支持信息。\n驱动输出:\n" + output };
        }

        public HotspotDiagnosis Diagnose(string rawError, IcsManager.NetworkAdapterInfo internetAdapter, string ssid, string password, IcsManager.NetworkAdapterInfo wirelessAdapter = null)
        {
            var diagnosis = new HotspotDiagnosis { RawMessage = rawError ?? string.Empty };

            if (!IsAdministrator())
                AddIssue(diagnosis, "未以管理员权限运行", "程序检测到当前进程没有管理员权限，无法配置网络共享。",
                    "右键 WifiHotspot.exe → 以管理员身份运行；或让程序请求管理员权限后重新启动。", string.Empty);

            try
            {
                ProxySettings proxySettings = ProxyConfigManager.Load();
                if (proxySettings.NetworkEnabled && !NetworkNormalizer.DriverAvailable())
                    AddIssue(diagnosis, "网络层归一化缺少 WinDivert", "已启用网络层指纹归一化，但程序目录缺少 WinDivert.dll 或 WinDivert32.sys/WinDivert64.sys 驱动。",
                        "把 WinDivert 2.x 的 WinDivert.dll、WinDivert32.sys、WinDivert64.sys 放到程序目录，并以管理员运行；或在“代理功能”窗口关闭网络层归一化。", string.Empty);

                if (proxySettings.TunEnabled)
                {
                    if (!WintunAvailable())
                        AddIssue(diagnosis, "全局 TUN 接管缺少 Wintun.dll", "已启用 Wintun 全局 TUN 接管，但程序目录和系统目录都没有 wintun.dll。",
                            "把官方 Wintun 0.14.1 的 x86 wintun.dll 放到程序目录，并以管理员运行；或在“代理功能”窗口关闭全局 TUN 接管。", string.Empty);
                    if (!IsAdministrator())
                        AddIssue(diagnosis, "全局 TUN 接管需要管理员权限", "创建 Wintun 虚拟网卡、修改默认路由和 DNS 需要管理员权限。",
                            "右键 WifiHotspot.exe → 以管理员身份运行。", string.Empty);
                    if (!proxySettings.DeviceForgeEnabled || !proxySettings.Udp)
                        AddIssue(diagnosis, "全局 TUN 接管未启用 UDP 伪装", "Wintun 已接管流量，但 DeviceForge 或 UDP 子开关关闭，DNS/NTP/mDNS 不会重建会话。",
                            "打开“代理功能”→勾选“设备伪装模块总开关”和“UDP 会话重建”，保存并重启代理。", string.Empty);
                }
            }
            catch { }

            if (string.IsNullOrWhiteSpace(ssid))
                AddIssue(diagnosis, "网络名称为空", "SSID 不能为空。",
                    "程序窗口 → 网络名称 (SSID) → 填写名称后重试。", string.Empty);

            if (string.IsNullOrEmpty(password) || password.Length < 8)
                AddIssue(diagnosis, "密码不符合要求", "密码长度必须至少 8 位。",
                    "程序窗口 → 密码 → 填写至少 8 位后重试。", string.Empty);

            if (internetAdapter == null && !MobileHotspotManager.IsAvailable)
                AddIssue(diagnosis, "未选择上网网卡", "传统承载网络需要指定正在连接互联网的网卡。",
                    "程序窗口 → 上网网卡 → 选择当前正在上网的网卡。", string.Empty);

            bool mobileEnabled;
            string capability = MobileHotspotManager.GetCapability(out mobileEnabled);
            if (!MobileHotspotManager.IsAvailable)
            {
                AddIssue(diagnosis, "程序未能调用 Windows 移动热点 API", capability,
                    "程序已尝试命名空间程序集和 Windows 元数据程序集两种加载方式。请确认已安装 .NET Framework 4.8 和 Windows 更新，并使用最新版程序；旧系统只能使用传统承载网络。", "ms-settings:windowsupdate");
            }
            else
            {
                string mobileDetail;
                MobileHotspotState mobileState = MobileHotspotManager.GetState(out mobileDetail);
                if (mobileState == MobileHotspotState.Unavailable)
                    AddIssue(diagnosis, "没有可用的互联网连接", mobileDetail,
                        "设置 → 网络和 Internet → 状态；先连接可用 Wi-Fi、插入网线或启用移动宽带。", "ms-settings:network-status");
                else if (mobileState == MobileHotspotState.Error)
                    AddIssue(diagnosis, "移动热点状态读取失败", mobileDetail,
                        "设置 → 网络和 Internet → 移动热点 → 确认页面可正常打开。", "ms-settings:network-mobilehotspot");

                if (mobileState == MobileHotspotState.On || mobileState == MobileHotspotState.InTransition)
                    AddIssue(diagnosis, "系统移动热点占用无线网卡", mobileDetail + "；传统承载网络需要独占无线网卡。",
                        "设置 → 网络和 Internet → 移动热点 → 关闭系统移动热点；或退出正在使用热点的其他软件后重试。", "ms-settings:network-mobilehotspot");

                if (!mobileEnabled)
                    AddIssue(diagnosis, "移动热点能力被禁用", capability,
                        "设置 → 网络和 Internet → 移动热点；如由单位策略禁用，需要管理员在组策略中放开。", "ms-settings:network-mobilehotspot");
            }

            string wlanServiceOutput;
            ServiceRuntimeState wlanServiceState = GetServiceRuntimeState("WlanSvc", out wlanServiceOutput);
            if (wlanServiceState == ServiceRuntimeState.Transition)
                AddIssue(diagnosis, "WLAN AutoConfig 服务处于过渡状态", "WlanSvc 未稳定在运行或已停止状态。\n" + wlanServiceOutput,
                    "重启电脑后重试；若反复出现，services.msc → WLAN AutoConfig → 检查启动类型和依赖服务。", "services.msc");
            else if (wlanServiceState != ServiceRuntimeState.Running)
                AddIssue(diagnosis, "WLAN AutoConfig 服务未运行", "sc query WlanSvc 未显示正在运行。\n" + wlanServiceOutput,
                    "services.msc → WLAN AutoConfig → 启动，并将启动类型设为自动。", "services.msc");

            if (!IsServiceRunning("icssvc"))
                AddIssue(diagnosis, "Internet Connection Sharing 服务未运行", "sc query icssvc 未显示正在运行。",
                    "services.msc → Internet Connection Sharing (ICS) → 启动，并将启动类型设为手动或自动。", "services.msc");

            bool selectedWirelessReady = wirelessAdapter == null || string.IsNullOrEmpty(wirelessAdapter.Id) ||
                IsWirelessAdapterAdminEnabled(wirelessAdapter);
            if (!selectedWirelessReady || !HasEnabledWirelessAdapter())
                AddIssue(diagnosis, "没有启用的无线网卡", "程序未找到管理状态为已启用的 Wireless80211 网卡；未连接 Wi-Fi 不代表网卡被禁用。",
                    "设备管理器 → 网络适配器 → 右键无线网卡 → 启用设备；或在设置 → 网络和 Internet → Wi-Fi 中打开 Wi-Fi。", "ms-settings:network-wifi");

            bool legacyRelevant = !MobileHotspotManager.IsAvailable ||
                (rawError ?? string.Empty).IndexOf("承载网络", StringComparison.OrdinalIgnoreCase) >= 0 ||
                (rawError ?? string.Empty).IndexOf("Hosted network", StringComparison.OrdinalIgnoreCase) >= 0;
            if (legacyRelevant)
            {
                var support = CheckSupport();
                if (!support.Success)
                    AddIssue(diagnosis, "传统承载网络不可用", support.Message,
                        "设备管理器 → 网络适配器 → 更新无线网卡驱动；或 Windows 更新 → 可选更新；也可使用支持 AP 模式的 USB 无线网卡。", "ms-settings:windowsupdate");
            }

            AddIssuesFromError(diagnosis, rawError ?? string.Empty);
            return diagnosis;
        }

        private static void AddIssue(HotspotDiagnosis diagnosis, string title, string detail, string fixPath, string settingsUri)
        {
            diagnosis.Issues.Add(new HotspotIssue
            {
                Title = title,
                Detail = detail,
                FixPath = fixPath,
                SettingsUri = settingsUri
            });
        }

        private static bool IsServiceRunning(string serviceName)
        {
            var r = RunCommand("sc", "query " + serviceName);
            return r.Success && IsWlanServiceRunning(r.Message);
        }

        private static ServiceRuntimeState GetServiceRuntimeState(string serviceName, out string output)
        {
            var r = RunCommand("sc", "query " + serviceName);
            output = r.Message;
            return r.Success ? GetServiceRuntimeStateFromOutput(output) : ServiceRuntimeState.Unknown;
        }

        private static ServiceRuntimeState GetServiceRuntimeStateFromOutput(string output)
        {
            if (string.IsNullOrEmpty(output)) return ServiceRuntimeState.Unknown;

            Match state = Regex.Match(output, @"(?:STATE|状态)\s*[:：]\s*(\d+)\s+([A-Za-z_]+)", RegexOptions.IgnoreCase);
            if (state.Success)
            {
                int code;
                if (int.TryParse(state.Groups[1].Value, out code))
                {
                    if (code == 1) return ServiceRuntimeState.Stopped;
                    if (code == 4) return ServiceRuntimeState.Running;
                    if (code == 2 || code == 3 || code == 5 || code == 6 || code == 7) return ServiceRuntimeState.Transition;
                }
            }

            if (Regex.IsMatch(output, @"STATE\s*:\s*4\s+RUNNING", RegexOptions.IgnoreCase) ||
                Regex.IsMatch(output, @"状态\s*[:：]\s*4\s*正在运行") || output.Contains("正在运行"))
                return ServiceRuntimeState.Running;
            if (Regex.IsMatch(output, @"STATE\s*:\s*1\s+STOPPED", RegexOptions.IgnoreCase) ||
                Regex.IsMatch(output, @"状态\s*[:：]\s*1\s*已停止") || output.Contains("已停止"))
                return ServiceRuntimeState.Stopped;
            if (Regex.IsMatch(output, @"START_PENDING|STOP_PENDING|CONTINUE_PENDING|PAUSE_PENDING|PAUSED|正在启动|正在停止|已暂停", RegexOptions.IgnoreCase))
                return ServiceRuntimeState.Transition;
            return ServiceRuntimeState.Unknown;
        }

        private static bool HasEnabledWirelessAdapter()
        {
            Dictionary<string, bool> adminStates = GetInterfaceAdminStates();
            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                if (nic.NetworkInterfaceType != NetworkInterfaceType.Wireless80211) continue;
                if (nic.OperationalStatus == OperationalStatus.NotPresent) continue;
                bool enabled;
                if (adminStates.TryGetValue(nic.Name, out enabled) && !enabled) continue;
                return true;
            }
            return false;
        }

        private static bool IsWirelessAdapterAdminEnabled(IcsManager.NetworkAdapterInfo adapter)
        {
            if (adapter == null || string.IsNullOrEmpty(adapter.Name)) return true;

            Dictionary<string, bool> states = GetInterfaceAdminStates();
            bool enabled;
            if (states.TryGetValue(adapter.Name, out enabled)) return enabled;

            return true;
        }

        private static Dictionary<string, bool> GetInterfaceAdminStates()
        {
            var result = new Dictionary<string, bool>(StringComparer.OrdinalIgnoreCase);
            var r = RunCommand("netsh", "interface show interface");
            if (!r.Success || string.IsNullOrWhiteSpace(r.Message)) return result;

            string[] lines = r.Message.Split(new[] { '\r', '\n' }, StringSplitOptions.RemoveEmptyEntries);
            foreach (string nicName in GetWirelessAdapterNames())
            {
                foreach (string line in lines)
                {
                    if (line.IndexOf(nicName, StringComparison.OrdinalIgnoreCase) < 0) continue;
                    bool enabled;
                    if (TryParseInterfaceAdminState(line, out enabled))
                        result[nicName] = enabled;
                    break;
                }
            }
            return result;
        }

        private static List<string> GetWirelessAdapterNames()
        {
            var names = new List<string>();
            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                if (nic.NetworkInterfaceType != NetworkInterfaceType.Wireless80211) continue;
                if (!string.IsNullOrEmpty(nic.Name) &&
                    !names.Exists(n => string.Equals(n, nic.Name, StringComparison.OrdinalIgnoreCase)))
                    names.Add(nic.Name);
            }
            return names;
        }

        private static bool IsInterfaceAdminEnabled(string name, OperationalStatus status)
        {
            if (string.IsNullOrEmpty(name)) return status != OperationalStatus.NotPresent;

            Dictionary<string, bool> states = GetInterfaceAdminStates();
            bool enabled;
            if (states.TryGetValue(name, out enabled)) return enabled;
            return status != OperationalStatus.NotPresent;
        }

        private static bool TryParseInterfaceAdminState(string line, out bool enabled)
        {
            enabled = true;
            if (string.IsNullOrWhiteSpace(line)) return false;

            if (Regex.IsMatch(line, @"\bDisabled\b", RegexOptions.IgnoreCase) ||
                line.Contains("已禁用") || line.Contains("禁用") || line.Contains("未启用"))
            {
                enabled = false;
                return true;
            }

            if (Regex.IsMatch(line, @"\bEnabled\b", RegexOptions.IgnoreCase) ||
                line.Contains("已启用") || line.Contains("启用"))
            {
                enabled = true;
                return true;
            }
            return false;
        }

        private static void AddIssuesFromError(HotspotDiagnosis diagnosis, string message)
        {
            if (string.IsNullOrEmpty(message)) return;

            if (message.IndexOf("WlanRadioOff", StringComparison.OrdinalIgnoreCase) >= 0 ||
                message.Contains("无线射频关闭") ||
                message.Contains("飞行模式") ||
                message.IndexOf("airplane mode", StringComparison.OrdinalIgnoreCase) >= 0)
                AddIssue(diagnosis, "无线射频被关闭", "启动结果明确返回 WlanRadioOff 或飞行模式相关错误。",
                    "设置 → 网络和 Internet → Wi-Fi → 打开 Wi-Fi；同时关闭飞行模式和笔记本无线开关。", "ms-settings:network-wifi");

            if (message.IndexOf("InternetConnectionUnavailable", StringComparison.OrdinalIgnoreCase) >= 0 ||
                message.Contains("没有可用的互联网连接"))
                AddIssue(diagnosis, "没有可共享的互联网连接", "启动结果明确返回 InternetConnectionUnavailable。",
                    "设置 → 网络和 Internet → 状态 → 先让电脑连接可上网的网络。", "ms-settings:network-status");

            if (message.IndexOf("DeviceNotSupported", StringComparison.OrdinalIgnoreCase) >= 0 ||
                message.Contains("设备或驱动不支持") ||
                message.Contains("不支持承载网络"))
                AddIssue(diagnosis, "设备或驱动不支持移动热点", "启动结果明确返回 DeviceNotSupported 或 Hosted Network 不支持。",
                    "设备管理器 → 网络适配器 → 更新无线网卡驱动；或 Windows 更新 → 可选更新。", "ms-settings:windowsupdate");

            if (message.Contains("组或资源的状态不是执行请求操作的正确状态") ||
                message.IndexOf("group or resource is not in the correct state", StringComparison.OrdinalIgnoreCase) >= 0)
                AddIssue(diagnosis, "承载网络状态冲突", "Windows 承载网络处于不可启动状态，程序已尝试关闭系统移动热点、完整重置、重启 WLAN 服务并重启无线网卡，但仍失败。",
                    "设置 → 网络和 Internet → 移动热点 → 关闭系统移动热点；退出其他热点/虚拟网卡软件；设备管理器 → 网络适配器 → 右键无线网卡 → 禁用后再启用；仍失败时更新无线网卡驱动，或改用支持 AP 模式的 USB 无线网卡。", "ms-settings:network-mobilehotspot");

            if (message.Contains("WLAN AutoConfig 状态未稳定") ||
                message.Contains("WLAN AutoConfig 服务未能在") ||
                message.Contains("重启电脑后重试"))
                AddIssue(diagnosis, "WLAN AutoConfig 服务重启失败", "服务卡在 STOP_PENDING/STOPPED 过渡状态，继续重置承载网络无效。",
                    "先重启电脑，再以管理员运行软件；若反复出现，services.msc → WLAN AutoConfig → 启动类型设为自动并检查依赖服务。", "services.msc");
        }

        public HotspotStatus GetStatus(out string detail)
        {
            detail = string.Empty;

            string mobileDetail;
            MobileHotspotState mobileState = MobileHotspotManager.GetState(out mobileDetail);
            if (mobileState == MobileHotspotState.On)
            {
                detail = "移动热点运行中";
                return HotspotStatus.Running;
            }
            if (mobileState == MobileHotspotState.InTransition)
            {
                detail = mobileDetail;
                return HotspotStatus.Error;
            }

            var r = RunCommand("netsh", "wlan show hostednetwork");
            if (!r.Success)
            {
                detail = r.Message;
                return HotspotStatus.Error;
            }

            string output = r.Message;
            if (Regex.IsMatch(output, @"Status\s*:\s*Started", RegexOptions.IgnoreCase) ||
                Regex.IsMatch(output, @"状态\s*[:：]\s*已启动"))
            {
                detail = "热点运行中";
                return HotspotStatus.Running;
            }

            if (Regex.IsMatch(output, @"Status\s*:\s*Not\s*Started", RegexOptions.IgnoreCase) ||
                Regex.IsMatch(output, @"状态\s*[:：]\s*未启动"))
            {
                detail = "热点已停止";
                return HotspotStatus.Stopped;
            }

            detail = "状态未知\n" + output;
            return HotspotStatus.Error;
        }

        public HotspotResult Configure(string ssid, string password)
        {
            if (string.IsNullOrWhiteSpace(ssid))
                return new HotspotResult { Success = false, Message = "SSID 不能为空" };
            if (ssid.Length > 32)
                return new HotspotResult { Success = false, Message = "SSID 最长 32 个字符" };
            if (string.IsNullOrEmpty(password) || password.Length < 8)
                return new HotspotResult { Success = false, Message = "密码长度必须至少 8 位" };
            if (password.Length > 63)
                return new HotspotResult { Success = false, Message = "密码最长 63 个字符" };

            string args = string.Format("wlan set hostednetwork mode=allow ssid=\"{0}\" key=\"{1}\"",
                EscapeArgument(ssid), EscapeArgument(password));
            var r = RunCommand("netsh", args);
            if (r.Success)
                r.Message = "热点配置已保存";
            return r;
        }

        private static bool IsWlanServiceRunning(string output)
        {
            return Regex.IsMatch(output, @"STATE\s*:\s*4\s+RUNNING", RegexOptions.IgnoreCase) ||
                   Regex.IsMatch(output, @"状态\s*[:：]\s*4\s*正在运行") ||
                   output.Contains("正在运行");
        }

        private static bool IsHostedNetworkStateError(string message)
        {
            return message.Contains("未能启动承载网络") ||
                   message.Contains("无法启动承载网络") ||
                   message.Contains("Hosted network couldn't be started") ||
                   message.Contains("组或资源的状态不是执行请求操作的正确状态") ||
                   message.Contains("The group or resource is not in the correct state");
        }

        private static bool ReleaseSystemMobileHotspot(out string detail)
        {
            detail = string.Empty;
            if (!MobileHotspotManager.IsAvailable)
            {
                detail = "系统移动热点 API 不可用，跳过释放";
                return true;
            }

            string stateDetail;
            MobileHotspotState state = MobileHotspotManager.GetState(out stateDetail);
            if (state == MobileHotspotState.Off)
            {
                detail = "系统移动热点已关闭";
                return true;
            }
            if (state == MobileHotspotState.Unavailable)
            {
                detail = "系统移动热点无可用配置文件";
                return true;
            }

            var stop = MobileHotspotManager.Stop();
            var messages = new List<string>();
            messages.Add("系统移动热点关闭: " + stop.Message);

            for (int i = 0; i < 20; i++)
            {
                state = MobileHotspotManager.GetState(out stateDetail);
                if (state == MobileHotspotState.Off || state == MobileHotspotState.Unavailable)
                {
                    messages.Add(stateDetail);
                    detail = string.Join("\n", messages.ToArray());
                    return true;
                }
                if (state == MobileHotspotState.Error && !stop.Success)
                    break;
                Thread.Sleep(300);
            }

            messages.Add("最终状态: " + stateDetail);
            detail = string.Join("\n", messages.ToArray());
            return state != MobileHotspotState.On && state != MobileHotspotState.InTransition;
        }

        private static HostedNetworkState GetHostedNetworkState(out string output)
        {
            var r = RunCommand("netsh", "wlan show hostednetwork");
            output = r.Message;
            if (!r.Success) return HostedNetworkState.Unknown;

            if (Regex.IsMatch(output, @"Status\s*:\s*Started", RegexOptions.IgnoreCase) ||
                Regex.IsMatch(output, @"状态\s*[:：]\s*已启动"))
                return HostedNetworkState.Started;

            if (Regex.IsMatch(output, @"Status\s*:\s*Not\s*Started", RegexOptions.IgnoreCase) ||
                Regex.IsMatch(output, @"状态\s*[:：]\s*未启动"))
                return HostedNetworkState.Stopped;

            return HostedNetworkState.Unknown;
        }

        private static bool WaitHostedNetworkStopped(int timeoutMs, out string detail)
        {
            string output = string.Empty;
            int deadline = Environment.TickCount + timeoutMs;
            while (true)
            {
                HostedNetworkState state = GetHostedNetworkState(out output);
                if (state == HostedNetworkState.Stopped)
                {
                    detail = "承载网络已停止";
                    return true;
                }
                if (state == HostedNetworkState.Started)
                    RunCommand("netsh", "wlan stop hostednetwork");

                if (Environment.TickCount - deadline >= 0 || timeoutMs <= 0)
                {
                    detail = "等待承载网络停止超时\n" + output;
                    return false;
                }
                Thread.Sleep(300);
            }
        }

        private HotspotResult ResetHostedNetworkState(string ssid, string password)
        {
            var messages = new List<string>();

            var disallow = RunCommand("netsh", "wlan set hostednetwork mode=disallow");
            messages.Add("承载网络 mode=disallow: " + disallow.Message);
            RunCommand("netsh", "wlan stop hostednetwork");

            string waitDetail;
            if (!WaitHostedNetworkStopped(6000, out waitDetail))
                messages.Add(waitDetail);

            var cfg = Configure(ssid, password);
            messages.Add("承载网络重新配置: " + cfg.Message);
            if (!cfg.Success)
                return new HotspotResult { Success = false, Message = string.Join("\n", messages.ToArray()) };

            Thread.Sleep(300);
            return new HotspotResult { Success = true, Message = string.Join("\n", messages.ToArray()) };
        }

        private static bool WaitForWlanService(bool running, int timeoutMs, out string detail)
        {
            string output = string.Empty;
            ServiceRuntimeState desired = running ? ServiceRuntimeState.Running : ServiceRuntimeState.Stopped;
            int deadline = Environment.TickCount + timeoutMs;
            while (true)
            {
                ServiceRuntimeState state = GetServiceRuntimeState("WlanSvc", out output);
                if (state == desired)
                {
                    detail = running ? "WLAN AutoConfig 正在运行" : "WLAN AutoConfig 已停止";
                    return true;
                }
                if (Environment.TickCount - deadline >= 0 || timeoutMs <= 0)
                {
                    detail = (running ? "等待 WLAN AutoConfig 启动超时" : "等待 WLAN AutoConfig 停止超时") + "\n" + output;
                    return false;
                }
                Thread.Sleep(300);
            }
        }

        private static ServiceRuntimeState WaitForWlanServiceSettled(int timeoutMs, out string detail)
        {
            string output = string.Empty;
            int deadline = Environment.TickCount + timeoutMs;
            while (true)
            {
                ServiceRuntimeState state = GetServiceRuntimeState("WlanSvc", out output);
                if (state == ServiceRuntimeState.Running || state == ServiceRuntimeState.Stopped)
                {
                    detail = state == ServiceRuntimeState.Running ? "WLAN AutoConfig 正在运行" : "WLAN AutoConfig 已停止";
                    return state;
                }
                if (Environment.TickCount - deadline >= 0 || timeoutMs <= 0)
                {
                    detail = "WLAN AutoConfig 状态未稳定\n" + output;
                    return ServiceRuntimeState.Unknown;
                }
                Thread.Sleep(300);
            }
        }

        private static bool EnsureWlanServiceRunning(out string detail)
        {
            var messages = new List<string>();
            string waitDetail;
            ServiceRuntimeState state = WaitForWlanServiceSettled(70000, out waitDetail);
            if (state == ServiceRuntimeState.Running)
            {
                detail = waitDetail;
                return true;
            }
            if (state != ServiceRuntimeState.Stopped)
            {
                detail = "WLAN AutoConfig 状态未稳定，无法安全启动；请重启电脑后重试。\n" + waitDetail;
                return false;
            }

            var start = RunCommand("sc", "start WlanSvc");
            messages.Add("启动 WLAN AutoConfig: " + start.Message);
            state = WaitForWlanServiceSettled(20000, out waitDetail);
            messages.Add(waitDetail);
            if (state == ServiceRuntimeState.Running)
            {
                detail = string.Join("\n", messages.ToArray());
                return true;
            }

            detail = "WLAN AutoConfig 服务未能在启动后进入正在运行状态；请重启电脑后重试。\n" + string.Join("\n", messages.ToArray());
            return false;
        }

        private static bool RestartWlanService(out string detail)
        {
            var messages = new List<string>();
            string waitDetail;
            ServiceRuntimeState state = WaitForWlanServiceSettled(70000, out waitDetail);
            if (state == ServiceRuntimeState.Unknown)
            {
                detail = "WLAN AutoConfig 状态未稳定，未执行服务重启；请重启电脑后重试。\n" + waitDetail;
                return false;
            }

            Interlocked.Exchange(ref _wlanServiceTouched, 1);
            if (state == ServiceRuntimeState.Running)
            {
                var stop = RunCommand("sc", "stop WlanSvc");
                messages.Add("停止 WLAN AutoConfig: " + stop.Message);
                if (!WaitForWlanService(false, 70000, out waitDetail))
                {
                    messages.Add(waitDetail);
                    detail = "WLAN AutoConfig 服务未能在 70 秒内停止，仍处于过渡状态；请重启电脑后重试。\n" + string.Join("\n", messages.ToArray());
                    return false;
                }
                messages.Add(waitDetail);
            }
            else
            {
                messages.Add("停止 WLAN AutoConfig: 服务已停止");
            }

            string startDetail;
            if (!EnsureWlanServiceRunning(out startDetail))
            {
                messages.Add(startDetail);
                detail = "WLAN AutoConfig 服务重启失败；请重启电脑后重试。\n" + string.Join("\n", messages.ToArray());
                return false;
            }
            messages.Add(startDetail);

            Interlocked.Exchange(ref _wlanServiceTouched, 0);
            detail = string.Join("\n", messages.ToArray());
            return true;
        }

        private static List<string> GetRecoverableWirelessAdapterNames(IcsManager.NetworkAdapterInfo wirelessAdapter)
        {
            var names = new List<string>();
            if (wirelessAdapter != null)
            {
                if (!string.IsNullOrEmpty(wirelessAdapter.Id))
                {
                    foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
                    {
                        if (nic.NetworkInterfaceType != NetworkInterfaceType.Wireless80211) continue;
                        if (!string.Equals(nic.Id, wirelessAdapter.Id, StringComparison.OrdinalIgnoreCase)) continue;
                        if (string.IsNullOrEmpty(nic.Name)) continue;
                        if (!names.Exists(n => string.Equals(n, nic.Name, StringComparison.OrdinalIgnoreCase)))
                            names.Add(nic.Name);
                    }
                }
                if (names.Count == 0 && !string.IsNullOrEmpty(wirelessAdapter.Name))
                    names.Add(wirelessAdapter.Name);
                return names;
            }

            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                if (nic.NetworkInterfaceType != NetworkInterfaceType.Wireless80211) continue;
                if (nic.OperationalStatus == OperationalStatus.Up) continue;
                if (string.IsNullOrEmpty(nic.Name)) continue;
                if (!names.Exists(n => string.Equals(n, nic.Name, StringComparison.OrdinalIgnoreCase)))
                    names.Add(nic.Name);
            }
            return names;
        }

        private static bool IsInterfaceAdminEnabledByName(string name, Dictionary<string, bool> states)
        {
            bool enabled;
            if (states.TryGetValue(name, out enabled)) return enabled;

            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                if (!string.Equals(nic.Name, name, StringComparison.OrdinalIgnoreCase)) continue;
                return nic.OperationalStatus != OperationalStatus.NotPresent;
            }
            return false;
        }

        private static bool WaitForInterfaceAdminEnabled(string name, int timeoutMs, out string detail)
        {
            int deadline = Environment.TickCount + timeoutMs;
            while (true)
            {
                Dictionary<string, bool> states = GetInterfaceAdminStates();
                if (IsInterfaceAdminEnabledByName(name, states))
                {
                    detail = "无线网卡 " + name + " 已启用";
                    return true;
                }
                if (Environment.TickCount - deadline >= 0 || timeoutMs <= 0)
                {
                    detail = "等待无线网卡启用超时: " + name;
                    return false;
                }
                Thread.Sleep(300);
            }
        }

        private static bool CycleWirelessAdapters(IcsManager.NetworkAdapterInfo wirelessAdapter, out string detail)
        {
            List<string> names = GetRecoverableWirelessAdapterNames(wirelessAdapter);
            if (names.Count == 0)
            {
                detail = "没有可安全重启的无线网卡（跳过，避免断开当前上网连接）";
                return true;
            }

            var messages = new List<string>();
            bool allEnabled = true;
            foreach (string name in names)
            {
                Interlocked.Exchange(ref _wirelessRadioTouched, 1);
                var disable = RunCommand("netsh", string.Format("interface set interface \"{0}\" admin=DISABLED", EscapeArgument(name)));
                messages.Add("禁用无线网卡 " + name + ": " + disable.Message);
                Thread.Sleep(1200);

                var enable = RunCommand("netsh", string.Format("interface set interface \"{0}\" admin=ENABLED", EscapeArgument(name)));
                messages.Add("启用无线网卡 " + name + ": " + enable.Message);

                string waitDetail;
                if (!WaitForInterfaceAdminEnabled(name, 8000, out waitDetail))
                {
                    messages.Add(waitDetail);
                    allEnabled = false;
                }
                else
                    messages.Add(waitDetail);
            }

            detail = string.Join("\n", messages.ToArray());
            if (allEnabled) Interlocked.Exchange(ref _wirelessRadioTouched, 0);
            return allEnabled;
        }

        private HotspotResult DeepResetHostedNetworkState(string ssid, string password, IcsManager.NetworkAdapterInfo wirelessAdapter, IcsManager.NetworkAdapterInfo internetAdapter)
        {
            var messages = new List<string>();
            string waitDetail;

            RunCommand("netsh", "wlan stop hostednetwork");
            WaitHostedNetworkStopped(3000, out waitDetail);
            messages.Add("停止承载网络: " + waitDetail);

            var disallow = RunCommand("netsh", "wlan set hostednetwork mode=disallow");
            messages.Add("承载网络 mode=disallow: " + disallow.Message);
            RunCommand("netsh", "wlan stop hostednetwork");
            WaitHostedNetworkStopped(3000, out waitDetail);
            messages.Add("再次停止承载网络: " + waitDetail);

            string serviceDetail;
            bool serviceOk = true;
            if (internetAdapter != null && internetAdapter.InterfaceType == NetworkInterfaceType.Wireless80211)
            {
                serviceDetail = "跳过 WLAN 服务重启：当前上行网卡是无线网卡，避免断开互联网连接";
                messages.Add(serviceDetail);
            }
            else
            {
                serviceOk = RestartWlanService(out serviceDetail);
                messages.Add("WLAN 服务重启: " + serviceDetail);
                if (!serviceOk)
                    return new HotspotResult { Success = false, Message = "承载网络恢复失败：WLAN AutoConfig 服务未稳定，继续重置无效；请重启电脑后重试。\n" + string.Join("\n", messages.ToArray()) };
            }

            string adapterDetail;
            bool adapterOk = CycleWirelessAdapters(wirelessAdapter, out adapterDetail);
            messages.Add("无线网卡重启: " + adapterDetail);

            WaitHostedNetworkStopped(2000, out waitDetail);
            messages.Add("重启后承载网络状态: " + waitDetail);

            var cfg = Configure(ssid, password);
            messages.Add("承载网络重新配置: " + cfg.Message);
            if (!cfg.Success || !serviceOk || !adapterOk)
                return new HotspotResult { Success = false, Message = string.Join("\n", messages.ToArray()) };

            Thread.Sleep(500);
            return new HotspotResult { Success = true, Message = string.Join("\n", messages.ToArray()) };
        }

        private HotspotResult PrepareHostedNetwork(IcsManager.NetworkAdapterInfo wirelessAdapter = null)
        {
            string serviceDetail;
            if (!EnsureWlanServiceRunning(out serviceDetail))
                return new HotspotResult { Success = false, Message = "无法确认 WLAN AutoConfig 服务 (WlanSvc) 已运行。\n" + serviceDetail };

            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                if (nic.NetworkInterfaceType != NetworkInterfaceType.Wireless80211) continue;
                if (wirelessAdapter != null &&
                    !string.Equals(nic.Id, wirelessAdapter.Id, StringComparison.OrdinalIgnoreCase) &&
                    !string.Equals(nic.Name, wirelessAdapter.Name, StringComparison.OrdinalIgnoreCase))
                    continue;
                if (IsInterfaceAdminEnabled(nic.Name, nic.OperationalStatus)) continue;
                RunCommand("netsh", string.Format("interface set interface \"{0}\" admin=ENABLED", EscapeArgument(nic.Name)));
            }

            RunCommand("netsh", "wlan stop hostednetwork");
            string waitDetail;
            WaitHostedNetworkStopped(2000, out waitDetail);
            return new HotspotResult { Success = true, Message = "无线环境已准备" };
        }

        public HotspotResult Start(IcsManager.NetworkAdapterInfo internetAdapter, string ssid, string password)
        {
            // 优先 Windows 移动热点（Win10/11 现代功能）。若系统支持移动热点但启动失败，
            // 不再回退 netsh hostednetwork（Win10/11 常将承载网络 mode=disallow，回退只会
            // 产生冗长 netsh/服务日志并最终超时）。承载网络仅作为移动热点 API 不可用的兜底。
            if (MobileHotspotManager.IsAvailable)
            {
                var modern = MobileHotspotManager.Start(ssid, password);
                if (modern.Success)
                {
                    // 移动热点默认由系统「共享连接」设置下发 DHCP；程序主动强制 ICS，
                    // 确保客户端 DHCP 租约完整（IP+网关+DNS），不依赖系统手动设置。
                    var hotspot = FindMobileHotspotAdapter();
                    var ics = EnsureMobileHotspotSharing(internetAdapter, hotspot);
                    if (ics.Success && !string.IsNullOrEmpty(ics.Message))
                        modern.Message += "\n" + ics.Message;
                    else if (!ics.Success)
                        modern.Message += "\n" + ics.Message;
                    // 校园网认证需要时间：延迟重配 ICS，让认证后的上游 DNS 传播给手机。
                    if (internetAdapter != null && hotspot != null)
                        ScheduleIcsRefresh(internetAdapter, hotspot);
                    return modern;
                }
                string hint = string.IsNullOrWhiteSpace(modern.Message) || modern.Message.IndexOf("配置文件", StringComparison.OrdinalIgnoreCase) >= 0
                    ? "建议: 打开 设置 → 网络和 Internet → 移动热点，确认已选择共享的互联网连接，然后重试。"
                    : "建议: 检查 设置 → 网络和 Internet → 移动热点 的共享连接配置，然后重试。";
                return new HotspotResult
                {
                    Success = false,
                    Message = "Windows 移动热点启动失败: " + modern.Message +
                              "\n\n" + hint +
                              "\n(未回退传统承载网络：当前系统已支持移动热点，netsh hostednetwork 通常被系统禁用，回退无益。)"
                };
            }

            // 移动热点 API 不可用（无 WinRT 类型 / 精简系统）→ 传统承载网络
            return StartLegacy(internetAdapter, ssid, password);
        }

        private HotspotResult EnsureWiredUpstreamDns(IcsManager.NetworkAdapterInfo adapter, IcsManager.AdapterDnsState savedState = null)
        {
            _dnsAdapter = null;
            _dnsRestore = null;
            var state = savedState ?? IcsManager.GetDnsState(adapter);
            var servers = new List<string>();
            // 优先：用户配置的 DnsUpstreamServers（显式选择，如 223.5.5.5）；
            // 其次：公共 DNS（开热点后校园 DNS 202.96.128.86 不可达/多设备限流，公共更可靠）；
            // 最后：系统网卡 DHCP DNS（202.96.128.86，仅作兜底）。
            // 过滤无效值：0.0.0.0（ICS 未传播）、127.x（回环）、192.168.137.x（热点私有网段残留）。
            try
            {
                string configured = ProxyConfigManager.Load().DnsUpstreamServers;
                foreach (string part in (configured ?? string.Empty).Split(new[] { ',', ';', ' ', '\r', '\n', '\t' }, StringSplitOptions.RemoveEmptyEntries))
                {
                    if (servers.Count >= 3) break;
                    AddValidDns(servers, part);
                }
            }
            catch { }
            foreach (string c in new[] { "223.5.5.5", "114.114.114.114", "8.8.8.8", "1.1.1.1" })
            {
                if (servers.Count >= 3) break;
                AddValidDns(servers, c);
            }
            if (state.Servers != null)
            {
                foreach (string s in state.Servers)
                {
                    if (servers.Count >= 3) break;
                    AddValidDns(servers, s);
                }
            }
            if (servers.Count == 0) servers.Add("1.1.1.1");

            bool unchanged = state.Servers.Count == servers.Count;
            if (unchanged)
            {
                for (int i = 0; i < servers.Count; i++)
                {
                    if (!string.Equals(state.Servers[i], servers[i], StringComparison.OrdinalIgnoreCase))
                    {
                        unchanged = false;
                        break;
                    }
                }
            }
            // 共享后恢复场景（savedState 传入）：ICS 可能把上游 DNS 覆盖为 0.0.0.0，
            // 即使与保存值一致也要强制写回，确保电脑解析不被破坏。
            // 正常确保场景（savedState 为 null）：已一致则不重复设置。
            if (savedState == null && unchanged)
                return new HotspotResult { Success = true, Message = "上游 DNS 就绪: " + string.Join(", ", servers.ToArray()) };

            var result = IcsManager.SetDnsServers(adapter, servers);
            if (result.Success)
            {
                _dnsAdapter = adapter;
                _dnsRestore = state;
                result.Message = "已将上游 DNS 写入 " + adapter.Name + ": " + string.Join(", ", servers.ToArray()) + "；停止热点后自动恢复。";
            }
            return result;
        }

        private void RestoreWiredUpstreamDns()
        {
            if (_dnsAdapter != null && _dnsRestore != null)
                IcsManager.RestoreDnsServers(_dnsAdapter, _dnsRestore);
            _dnsAdapter = null;
            _dnsRestore = null;
        }

        public HotspotResult StartWiredWifi(IcsManager.NetworkAdapterInfo wiredAdapter, IcsManager.NetworkAdapterInfo wirelessAdapter, string ssid, string password)
        {
            if (wiredAdapter == null)
                return new HotspotResult { Success = false, Message = "有线入口模式未选择上游网卡" };
            if (wirelessAdapter == null)
                return new HotspotResult { Success = false, Message = "有线入口模式未选择无线热点网卡" };
            if (wiredAdapter.InterfaceType != NetworkInterfaceType.Ethernet)
                return new HotspotResult { Success = false, Message = "上游网卡不是有线以太网: " + wiredAdapter.Name };
            if (wirelessAdapter.InterfaceType != NetworkInterfaceType.Wireless80211)
                return new HotspotResult { Success = false, Message = "热点网卡不是无线网卡: " + wirelessAdapter.Name };
            if (string.Equals(wiredAdapter.Id, wirelessAdapter.Id, StringComparison.OrdinalIgnoreCase))
                return new HotspotResult { Success = false, Message = "上游网卡与热点网卡不能相同" };

            var dns = EnsureWiredUpstreamDns(wiredAdapter);
            if (!dns.Success)
                return new HotspotResult { Success = false, Message = "上游 DNS 下发失败:\n" + dns.Message };

            // 有线拓扑同样优先 Windows 移动热点（Win10/11 承载网络常被禁用）。
            // 移动热点共享连接由系统「移动热点」设置决定；失败时提示用户选择有线入口作为共享连接。
            if (MobileHotspotManager.IsAvailable)
            {
                var modern = MobileHotspotManager.Start(ssid, password);
                if (modern.Success)
                {
                    // 强制 ICS：公共=有线入口，专用=移动热点虚拟网卡（排除用户所选物理卡，避免误共享）。
                    var hotspot = FindMobileHotspotAdapter(wirelessAdapter) ?? wirelessAdapter;
                    var ics = EnsureMobileHotspotSharing(wiredAdapter, hotspot);
                    modern.Message = "有线入口 → 无线热点 已启动（Windows 移动热点）。\n上行: " + wiredAdapter.Name +
                                     "\n热点: " + wirelessAdapter.Name + "\n" + dns.Message + "\n" + modern.Message;
                    if (!ics.Success)
                        modern.Message += "\n" + ics.Message;
                    else if (!string.IsNullOrEmpty(ics.Message))
                        modern.Message += "\n" + ics.Message;
                    // 校园网认证需要时间：延迟重配 ICS，让认证后的上游 DNS 传播给手机。
                    ScheduleIcsRefresh(wiredAdapter, hotspot);
                    return modern;
                }
                return new HotspotResult
                {
                    Success = false,
                    Message = "Windows 移动热点启动失败: " + modern.Message +
                              "\n\n建议: 打开 设置 → 网络和 Internet → 移动热点，确保共享连接选择为「" + wiredAdapter.Name + "」(有线入口)，然后重试。" +
                              "\n(未回退传统承载网络：当前系统已支持移动热点，netsh hostednetwork 通常被系统禁用。)"
                };
            }

            var legacy = StartLegacy(wiredAdapter, ssid, password, wirelessAdapter, true);
            if (!legacy.Success)
            {
                RestoreWiredUpstreamDns();
                return new HotspotResult { Success = false, Message = "有线入口/无线热点启动失败:\n" + legacy.Message };
            }
            legacy.Message = "有线入口 → 无线热点 已启动。\n上行: " + wiredAdapter.Name +
                             "\n热点: " + wirelessAdapter.Name + "\n" + dns.Message + "\n" + legacy.Message;
            return legacy;
        }

        private HotspotResult StartLegacy(IcsManager.NetworkAdapterInfo internetAdapter, string ssid, string password, IcsManager.NetworkAdapterInfo wirelessAdapter = null, bool strictIcs = false)
        {
            string releaseDetail;
            if (!ReleaseSystemMobileHotspot(out releaseDetail))
                return new HotspotResult { Success = false, Message = "无法关闭系统移动热点，传统承载网络不能与它同时占用无线网卡。\n" + releaseDetail };

            var prepare = PrepareHostedNetwork(wirelessAdapter);
            if (!prepare.Success)
                return prepare;

            var cfg = Configure(ssid, password);
            if (!cfg.Success)
                return cfg;

            var startResult = RunCommand("netsh", "wlan start hostednetwork");
            string recoveryDetail = string.Empty;
            if (!startResult.Success && IsHostedNetworkStateError(startResult.Message))
            {
                var reset = ResetHostedNetworkState(ssid, password);
                recoveryDetail = "承载网络重置:\n" + reset.Message;
                if (!reset.Success)
                    return new HotspotResult { Success = false, Message = "承载网络状态冲突，软件已自动关闭系统移动热点并完整重置，但仍无法启动。\n\n" + recoveryDetail + "\n\n原始信息:\n" + startResult.Message };
                startResult = RunCommand("netsh", "wlan start hostednetwork");
            }

            if (!startResult.Success && IsHostedNetworkStateError(startResult.Message))
            {
                var deep = DeepResetHostedNetworkState(ssid, password, wirelessAdapter, internetAdapter);
                recoveryDetail += "\n\n高级恢复:\n" + deep.Message;
                if (!deep.Success)
                    return new HotspotResult { Success = false, Message = "承载网络状态冲突，软件已自动尝试重置承载网络、重启 WLAN 服务并重启无线网卡，但仍失败。建议先重启电脑后重试；如反复出现，请按诊断窗口路径检查无线网卡驱动/AP 支持。\n\n" + recoveryDetail + "\n\n原始信息:\n" + startResult.Message };
                startResult = RunCommand("netsh", "wlan start hostednetwork");
            }

            if (!startResult.Success)
            {
                string m = startResult.Message;
                if (IsHostedNetworkStateError(m))
                    return new HotspotResult { Success = false, Message = "无法启动热点。软件已自动尝试启动/重启 WLAN 服务、关闭系统移动热点、启用/重启无线网卡并完整重置承载网络，诊断结果将在窗口中显示。\n\n" + recoveryDetail + "\n\n原始信息:\n" + m };
                return startResult;
            }

            var virtualAdapter = GetHostedNetworkAdapter();
            if (virtualAdapter == null)
            {
                if (strictIcs) RunCommand("netsh", "wlan stop hostednetwork");
                return new HotspotResult
                {
                    Success = !strictIcs,
                    Message = strictIcs
                        ? "无法找到承载网络虚拟网卡，无法为客户端下发 DNS/网关；请检查 Hosted Network 驱动后重试。"
                        : "热点已启动，但未找到虚拟网卡，ICS 共享需手动设置。"
                };
            }

            if (internetAdapter != null)
            {
                var icsResult = _ics.EnableSharing(internetAdapter.Id, virtualAdapter.Id);
                if (icsResult.Success)
                {
                    _activeUpstreamId = internetAdapter.Id;
                    _activePrivateId = virtualAdapter.Id;
                    _sharedByProgram = true;
                }
                if (!icsResult.Success)
                {
                    if (strictIcs) RunCommand("netsh", "wlan stop hostednetwork");
                    return new HotspotResult
                    {
                        Success = !strictIcs,
                        Message = "ICS 共享设置失败: " + icsResult.Message +
                                  "\nICS 负责给手机下发网关与 DNS；未成功时客户端不会收到 DNS。" +
                                  "\n请到 控制面板 → 网络连接 → 右键当前上网网卡 → 属性 → 共享 中手动勾选共享。"
                    };
                }
            }

            return new HotspotResult { Success = true, Message = "热点已启动并开启网络共享。" };
        }

        public HotspotResult RestoreEnvironmentOnExit()
        {
            var messages = new List<string>();
            bool allOk = true;

            if (Volatile.Read(ref _wlanServiceTouched) != 0)
            {
                string serviceDetail;
                bool serviceOk = EnsureWlanServiceRunning(out serviceDetail);
                messages.Add(serviceOk ? "WLAN AutoConfig 已恢复: " + serviceDetail : "WLAN AutoConfig 恢复失败: " + serviceDetail);
                allOk = allOk && serviceOk;
                if (serviceOk) Interlocked.Exchange(ref _wlanServiceTouched, 0);
            }

            if (Volatile.Read(ref _wirelessRadioTouched) != 0)
            {
                string radioDetail;
                bool radioOk = RestoreSoftwareRadio(out radioDetail);
                messages.Add(radioOk ? "无线软开关已恢复: " + radioDetail : "无线软开关恢复失败: " + radioDetail);
                allOk = allOk && radioOk;
                if (radioOk) Interlocked.Exchange(ref _wirelessRadioTouched, 0);
            }

            if (messages.Count == 0)
                messages.Add("未改动 WLAN 服务或无线软开关，无需恢复。");
            return new HotspotResult { Success = allOk, Message = string.Join("\n", messages.ToArray()) };
        }

        private static bool RestoreSoftwareRadio(out string detail)
        {
            var messages = new List<string>();
            bool changed = false;
            bool allOk = true;
            try
            {
                using (RegistryKey root = Registry.LocalMachine.OpenSubKey(WirelessClassKey, true))
                {
                    if (root == null)
                    {
                        detail = "未找到无线网卡注册表类键。";
                        return false;
                    }
                    foreach (string name in root.GetSubKeyNames())
                    {
                        using (RegistryKey key = root.OpenSubKey(name, true))
                        {
                            if (key == null) continue;
                            object value = key.GetValue(SoftwareRadioOffValue);
                            int number;
                            if (value == null || !int.TryParse(value.ToString(), out number) || number != 1) continue;
                            key.SetValue(SoftwareRadioOffValue, 0, RegistryValueKind.DWord);
                            changed = true;
                            messages.Add("已恢复 " + name + " " + SoftwareRadioOffValue + "=0");
                        }
                    }
                }

                if (changed)
                {
                    string restartDetail;
                    if (!RestartWlanService(out restartDetail))
                    {
                        allOk = false;
                        messages.Add("重启 WLAN AutoConfig 以应用无线软开关失败: " + restartDetail);
                    }
                    else
                        messages.Add("重启 WLAN AutoConfig 以应用无线软开关: " + restartDetail);
                }

                foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
                {
                    if (nic.NetworkInterfaceType != NetworkInterfaceType.Wireless80211) continue;
                    if (string.IsNullOrEmpty(nic.Name)) continue;
                    var enable = RunCommand("netsh", string.Format("interface set interface \"{0}\" admin=ENABLED", EscapeArgument(nic.Name)));
                    messages.Add("启用无线网卡 " + nic.Name + ": " + enable.Message);
                    allOk = allOk && enable.Success;
                }
            }
            catch (Exception ex)
            {
                allOk = false;
                messages.Add("恢复无线软开关失败: " + ex.Message);
            }

            detail = changed || messages.Count > 0 ? string.Join("\n", messages.ToArray()) : "未发现 SoftwareRadioOff=1";
            return allOk;
        }

        public HotspotResult Stop()
        {
            var messages = new List<string>();
            bool stopped = false;

            // 停止 DNS 转发器（绕过 ICS DNS 传播的内置服务）。
            _dnsForwarder.Stop();

            if (MobileHotspotManager.IsAvailable)
            {
                var modern = MobileHotspotManager.Stop();
                messages.Add("Windows 移动热点: " + modern.Message);
                stopped = stopped || modern.Success;
            }

            var legacy = StopLegacy();
            messages.Add("传统承载网络: " + legacy.Message);
            stopped = stopped || legacy.Success;
            return new HotspotResult { Success = stopped, Message = string.Join("\n", messages) };
        }

        private HotspotResult StopLegacy()
        {
            // 仅当程序真的 EnableSharing 过（传统承载网络路径）才 DisableSharing；
            // 移动热点路径由系统（TetheringManager）管理共享，停移动热点后系统自动关闭，
            // 程序不应重复 DisableSharing（避免误关其他网卡共享）。
            if (_sharedByProgram && !string.IsNullOrEmpty(_activeUpstreamId))
                _ics.DisableSharing(_activeUpstreamId);
            _activeUpstreamId = null;
            _activePrivateId = null;
            _sharedByProgram = false;
            RestoreWiredUpstreamDns();

            var r = RunCommand("netsh", "wlan stop hostednetwork");
            if (r.Success)
                r.Message = "热点已停止，网络共享已关闭";
            return r;
        }

        public List<IcsManager.NetworkAdapterInfo> GetInternetAdapters()
        {
            return _ics.GetNetworkAdapters();
        }

        public IcsManager.NetworkAdapterInfo GetHostedNetworkAdapter()
        {
            foreach (var a in _ics.GetNetworkAdapters())
            {
                if (a.Description.IndexOf("Hosted Network", StringComparison.OrdinalIgnoreCase) >= 0 ||
                    a.Description.IndexOf("承载网络", StringComparison.OrdinalIgnoreCase) >= 0 ||
                    a.Name.StartsWith("Local Area Connection*", StringComparison.OrdinalIgnoreCase) ||
                    a.Name.StartsWith("本地连接*", StringComparison.OrdinalIgnoreCase))
                {
                    return a;
                }
            }
            return null;
        }

        // 移动热点的虚拟网卡（Windows 10/11 移动热点创建，区别于承载网络虚拟网卡）。
        // 移动热点启动后必须把它作为 ICS 专用侧共享，否则客户端 DHCP 租约缺网关/DNS。
        public IcsManager.NetworkAdapterInfo FindMobileHotspotAdapter(IcsManager.NetworkAdapterInfo exclude = null)
        {
            var adapters = _ics.GetNetworkAdapters();
            bool IsExcluded(IcsManager.NetworkAdapterInfo a)
            {
                if (exclude == null) return false;
                return (a.Id != null && string.Equals(a.Id, exclude.Id, StringComparison.OrdinalIgnoreCase)) ||
                       (a.Name != null && string.Equals(a.Name, exclude.Name, StringComparison.OrdinalIgnoreCase));
            }

            // 1) 优先找 ICS 网关 IP（Windows 移动热点默认 192.168.137.x / 192.168.173.x）
            foreach (var a in adapters)
            {
                if (IsExcluded(a)) continue;
                if (HasAdapterIp(a, "192.168.137.", "192.168.173.")) return a;
            }
            // 2) 描述含 Wi-Fi Direct / Hosted Network / 承载网络
            foreach (var a in adapters)
            {
                if (IsExcluded(a)) continue;
                if (a.Description.IndexOf("Wi-Fi Direct", StringComparison.OrdinalIgnoreCase) >= 0 ||
                    a.Description.IndexOf("Hosted Network", StringComparison.OrdinalIgnoreCase) >= 0 ||
                    a.Description.IndexOf("承载网络", StringComparison.OrdinalIgnoreCase) >= 0 ||
                    a.Description.IndexOf("Microsoft Wi-Fi", StringComparison.OrdinalIgnoreCase) >= 0)
                    return a;
            }
            // 3) 名称形如 "WLAN 2"/"WLAN 3"（物理卡 "WLAN" 之外的虚拟热点卡）
            foreach (var a in adapters)
            {
                if (IsExcluded(a)) continue;
                if (System.Text.RegularExpressions.Regex.IsMatch(a.Name ?? string.Empty, @"^WLAN\s*\d+", System.Text.RegularExpressions.RegexOptions.IgnoreCase))
                    return a;
            }
            // 4) Local Area Connection* / 本地连接*
            foreach (var a in adapters)
            {
                if (IsExcluded(a)) continue;
                if (a.Name.StartsWith("Local Area Connection*", StringComparison.OrdinalIgnoreCase) ||
                    a.Name.StartsWith("本地连接*", StringComparison.OrdinalIgnoreCase))
                    return a;
            }
            return null;
        }

        private static bool HasAdapterIp(IcsManager.NetworkAdapterInfo adapter, params string[] prefixes)
        {
            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                bool same = (!string.IsNullOrEmpty(adapter.Id) &&
                             string.Equals(nic.Id, adapter.Id, StringComparison.OrdinalIgnoreCase)) ||
                            string.Equals(nic.Name, adapter.Name, StringComparison.OrdinalIgnoreCase) ||
                            (!string.IsNullOrEmpty(adapter.Description) &&
                             string.Equals(nic.Description, adapter.Description, StringComparison.OrdinalIgnoreCase));
                if (!same) continue;
                foreach (var unicast in nic.GetIPProperties().UnicastAddresses)
                {
                    if (unicast.Address.AddressFamily != System.Net.Sockets.AddressFamily.InterNetwork) continue;
                    string ip = unicast.Address.ToString();
                    foreach (string p in prefixes)
                        if (ip.StartsWith(p, StringComparison.Ordinal)) return true;
                }
            }
            return false;
        }

        // 移动热点启动后强制 ICS 共享（公共=上游，专用=热点虚拟网卡），确保 DHCP 租约含网关+DNS。
        // 返回 null 表示无需/无法配置（已成功时 Message 为空，失败时给出原因）。
        private HotspotResult EnsureMobileHotspotSharing(IcsManager.NetworkAdapterInfo internetAdapter, IcsManager.NetworkAdapterInfo hotspotAdapter)
        {
            if (internetAdapter == null)
                return new HotspotResult { Success = true, Message = string.Empty };
            if (hotspotAdapter == null)
                return new HotspotResult { Success = false, Message = "未找到移动热点虚拟网卡，客户端 DHCP 可能不完整。" };

            // Windows 移动热点（NetworkOperatorTetheringManager）自带 ICS/NAT + DHCP，
            // 由系统「设置 → 网络和 Internet → 移动热点 → 共享连接」决定共享哪个上网网卡。
            // 程序【不再】手动 EnableSharing：重复调用会破坏系统自带 ICS——用户实测手机
            // DHCP 子网掩码/DNS=0.0.0.0、上游 DNS 超时（电脑断网）。仅检查共享状态并提示。
            _activeUpstreamId = internetAdapter.Id;
            _activePrivateId = hotspotAdapter.Id;
            // 不再手动 EnableSharing：Windows 移动热点（TetheringManager）自带 ICS。
            _sharedByProgram = false;
            string msg;
            var sharing = _ics.GetSharingAdapters();
            if (sharing != null && sharing.Contains(internetAdapter.Id))
                msg = "系统已配置 ICS 共享（" + internetAdapter.Name + " → " + hotspotAdapter.Name + "），复用现有配置（不再重复启用）。";
            else if (sharing != null && sharing.Count > 0)
                msg = "系统已共享网卡: " + string.Join(", ", sharing.ToArray()) +
                      "；如手机 DHCP 仍异常，请到 设置→网络和 Internet→移动热点 把共享连接选为「" + internetAdapter.Name + "」。";
            else
                msg = "未检测到系统 ICS 共享；Windows 移动热点自带 DHCP（不依赖程序）。" +
                      "如手机拿不到 IP/DNS，请到 设置→网络和 Internet→移动热点 把共享连接选为「" + internetAdapter.Name + "」。";
            return new HotspotResult { Success = true, Message = msg };
        }

        // 开热点后延迟处理：探测可达 DNS + 启动内置 DNS 转发器。
        // 用户实测：开热点后系统 DNS（202.96.128.86）不可达（nslookup 超时），但 223.5.5.5
        // （阿里）/114.114.114.114 可达（代理用它们解析成功）。因此：
        //   1) 探测候选 DNS，取可达的（系统 DNS 优先，公共 DNS 兜底）；
        //   2) 把上游网卡 DNS 设为可达 DNS —— 电脑自身解析恢复（不再用不可达的 202.96.128.86）；
        //   3) 启动 DNS 转发器（监听热点网卡 IP:53 → 可达 DNS）作为手机 DNS 兜底。
        // 不重启 ICS 服务、不重配 ICS 共享（避免断上游）。
        // 热点启动后周期性 DNS 健康检查。
        // 用户实测：开热点后校园网 DNS（202.96.128.86）不可达（多设备限流），但公共 DNS
        // （223.5.5.5/114.114.114.114）可达；且 ICS/DHCP 会周期性把上游 DNS 重置回 DHCP 值，
        // 导致电脑解析超时、手机 DHCP DNS=0.0.0.0。因此这里：
        //   1) 探测可达 DNS（配置→公共→系统 顺序）；
        //   2) 确保上游网卡 DNS = 可达 DNS（被回退/不可达就重新写入，电脑解析恢复）；
        //   3) 确保 DNS 转发器（监听热点网卡 IP:53 → 可达 DNS）运行，供手机使用。
        // 不重启 ICS 服务、不重配共享（避免断上游）。首次 3 秒（赶在手机连上前），之后每 30 秒。
        private void ScheduleIcsRefresh(IcsManager.NetworkAdapterInfo upstream, IcsManager.NetworkAdapterInfo hotspot, int delayMs = 3000)
        {
            var thread = new Thread(delegate()
            {
                try
                {
                    Thread.Sleep(delayMs);
                    if (upstream == null || hotspot == null) return;
                    string hotspotIp = GetAdapterIpv4(hotspot);
                    string lastMsg = string.Empty;
                    while (true)
                    {
                        // 热点已停止或切换上游 → 退出循环。
                        if (string.IsNullOrEmpty(_activeUpstreamId)) break;
                        if (!string.Equals(_activeUpstreamId, upstream.Id, StringComparison.OrdinalIgnoreCase)) break;
                        if (string.IsNullOrEmpty(_activePrivateId) || !string.Equals(_activePrivateId, hotspot.Id, StringComparison.OrdinalIgnoreCase)) break;

                        // 1) 探测可达 DNS。
                        var upstreamDns = ProbeReachableDns(upstream);
                        string dnsMsg = string.Empty;
                        if (upstreamDns.Count > 0)
                        {
                            _forwardUpstreamDns = upstreamDns.ToArray();
                            var current = IcsManager.GetDnsState(upstream);
                            if (!SameDnsList(current.Servers, upstreamDns))
                            {
                                // 首次才保存原状态（供 Stop 恢复 DHCP）；被 ICS/DHCP 回退时重写。
                                if (_dnsAdapter == null) { _dnsAdapter = upstream; _dnsRestore = current; }
                                var set = IcsManager.SetDnsServers(upstream, upstreamDns);
                                dnsMsg = set.Success
                                    ? "上游 DNS 已同步: " + string.Join(", ", upstreamDns.ToArray())
                                    : "上游 DNS 设置失败: " + set.Message;
                            }
                            else
                            {
                                dnsMsg = "上游 DNS 就绪: " + string.Join(", ", upstreamDns.ToArray());
                            }
                        }
                        else
                        {
                            dnsMsg = "未探测到可达 DNS";
                        }

                        // 2) 确保 DNS 转发器运行（监听热点网卡 IP:53 → 可达 DNS），纯旁路。
                        // 无论是否 TUN 都尝试：手机 DNS 设 192.168.137.1 时由其应答（绕过
                        // DHCP 不下发 DNS 的缺陷）。TUN 模式下若 53 被 Windows ICS 占用绑不上，
                        // 才提示手机改设公网地址（1.1.1.1）走代理内嵌 DNS 代答。
                        string fwdMsg = string.Empty;
                        bool tunActive = false;
                        try { tunActive = ProxyConfigManager.Load().TunEnabled; } catch { }
                        if (!string.IsNullOrEmpty(hotspotIp) && _forwardUpstreamDns != null && _forwardUpstreamDns.Length > 0)
                        {
                            if (tunActive)
                            {
                                // TUN 模式：手机 DNS 由 hotspot-proxy 内嵌服务（0.0.0.0:53
                                // 真实监听）应答，回包走 Windows 栈一定达手机。内置转发器绑
                                // 192.168.137.1:53 会抢占（特定 IP 优先于 0.0.0.0），导致 Go
                                // 收不到手机查询（双响应者混乱、手机卡 DNS 重试）。停掉内置
                                // 转发器，让 Go 独占 53。
                                if (_dnsForwarder.IsRunning)
                                {
                                    _dnsForwarder.Stop();
                                    fwdMsg = "TUN 模式：已停止内置 DNS 转发器（避免抢占 53），DNS 由 hotspot-proxy 应答";
                                }
                                else
                                {
                                    fwdMsg = "TUN 模式：DNS 由 hotspot-proxy 应答（0.0.0.0:53），内置转发器未启用";
                                }
                            }
                            else if (!_dnsForwarder.Matches(hotspotIp, _forwardUpstreamDns))
                            {
                                _dnsForwarder.Start(hotspotIp, _forwardUpstreamDns);
                                if (_dnsForwarder.IsRunning)
                                {
                                    fwdMsg = "DNS 转发器已启动: " + hotspotIp + ":53 → " + string.Join(", ", _forwardUpstreamDns);
                                }
                                else if (tunActive)
                                {
                                    fwdMsg = "DNS 转发器启动失败(" + _dnsForwarder.LastError + ")；TUN 模式手机 DNS 请改设公网地址(如 1.1.1.1)";
                                }
                                else
                                {
                                    fwdMsg = "DNS 转发器启动失败: " + _dnsForwarder.LastError;
                                }
                            }
                            else
                            {
                                fwdMsg = "DNS 转发器运行中: " + hotspotIp + ":53 → " + string.Join(", ", _forwardUpstreamDns);
                            }
                        }
                        else
                        {
                            fwdMsg = "未找到热点网卡 IPv4/上游 DNS，无法启动 DNS 转发器";
                        }

                        string msg = "DNS 健康检查:\n" + dnsMsg + "\n" + fwdMsg;
                        if (!string.Equals(msg, lastMsg, StringComparison.Ordinal))
                        {
                            lastMsg = msg;
                            _icsRefreshMessage = msg;
                        }
                        Thread.Sleep(10000);
                    }
                }
                catch { }
            });
            thread.IsBackground = true;
            thread.Start();
        }

        // 探测可达的 DNS 服务器。
        // 优先级：用户配置的 DnsUpstreamServers（显式选择）→ 公共 DNS（223.5.5.5/114.114.114.114/
        // 8.8.8.8/1.1.1.1，开热点后更可靠）→ 系统网卡 DHCP DNS（202.96.128.86，开热点后常不可达）。
        // 过滤 0.0.0.0/127.x/192.168.137.x；返回前 3 个可达的。
        private static List<string> ProbeReachableDns(IcsManager.NetworkAdapterInfo adapter)
        {
            var candidates = new List<string>();
            // 1) 用户配置。
            try
            {
                string configured = ProxyConfigManager.Load().DnsUpstreamServers;
                foreach (string part in (configured ?? string.Empty).Split(new[] { ',', ';', ' ', '\r', '\n', '\t' }, StringSplitOptions.RemoveEmptyEntries))
                    AddValidDns(candidates, part);
            }
            catch { }
            // 2) 公共 DNS。
            foreach (string c in new[] { "223.5.5.5", "114.114.114.114", "8.8.8.8", "1.1.1.1" })
                AddValidDns(candidates, c);
            // 3) 系统网卡 DNS（最后兜底）。
            if (adapter != null)
            {
                var state = IcsManager.GetDnsState(adapter);
                if (state.Servers != null)
                    foreach (string s in state.Servers)
                        AddValidDns(candidates, s);
            }

            var reachable = new List<string>();
            foreach (string c in candidates)
            {
                if (TestDnsReachable(c)) reachable.Add(c);
                if (reachable.Count == 3) break;
            }
            if (reachable.Count == 0) reachable = candidates; // 全部不可达 → 用原候选
            return reachable.GetRange(0, Math.Min(3, reachable.Count));
        }

        // 过滤并添加有效 IPv4 DNS（0.0.0.0/127.x/192.168.137.x 忽略，去重）。
        private static void AddValidDns(List<string> list, string raw)
        {
            if (list == null || string.IsNullOrEmpty(raw)) return;
            System.Net.IPAddress ip;
            if (!System.Net.IPAddress.TryParse(raw.Trim(), out ip)) return;
            if (ip.AddressFamily != System.Net.Sockets.AddressFamily.InterNetwork) return;
            byte[] b = ip.GetAddressBytes();
            if (b[0] == 0 || b[0] == 127) return;
            if (b[0] == 192 && b[1] == 168 && b[2] == 137) return;
            string value = ip.ToString();
            if (!list.Contains(value)) list.Add(value);
        }

        // 比较两个 DNS 服务器列表是否相同（集合比较，忽略顺序；避免探测顺序变化导致无谓重写）。
        private static bool SameDnsList(List<string> a, List<string> b)
        {
            if (a == null || b == null) return a == b;
            if (a.Count != b.Count) return false;
            foreach (string s in a)
                if (!b.Contains(s)) return false;
            return true;
        }

        // 向指定 DNS 发标准 A 查询，超时内收到响应则视为可达。
        private static bool TestDnsReachable(string dnsIp, int timeoutMs = 600)
        {
            try
            {
                var ip = System.Net.IPAddress.Parse(dnsIp);
                if (ip.AddressFamily != System.Net.Sockets.AddressFamily.InterNetwork) return false;
                using (var udp = new System.Net.Sockets.UdpClient(new System.Net.IPEndPoint(System.Net.IPAddress.Any, 0)))
                {
                    udp.Client.SendTimeout = timeoutMs;
                    udp.Client.ReceiveTimeout = timeoutMs;
                    byte[] query = BuildDnsQuery();
                    udp.Send(query, query.Length, dnsIp, 53);
                    var remote = new System.Net.IPEndPoint(System.Net.IPAddress.Any, 0);
                    byte[] resp = udp.Receive(ref remote);
                    return resp != null && resp.Length >= 12;
                }
            }
            catch { return false; }
        }

        // 构造标准 DNS A 查询：www.msftconnecttest.com
        private static byte[] BuildDnsQuery()
        {
            var q = new List<byte>();
            q.AddRange(new byte[] { 0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00 });
            foreach (string label in "www.msftconnecttest.com".Split('.'))
            {
                q.Add((byte)label.Length);
                q.AddRange(System.Text.Encoding.ASCII.GetBytes(label));
            }
            q.Add(0);
            q.AddRange(new byte[] { 0x00, 0x01, 0x00, 0x01 });
            return q.ToArray();
        }

        private static string GetAdapterIpv4(IcsManager.NetworkAdapterInfo adapter)
        {
            if (adapter == null) return null;
            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                bool same = (!string.IsNullOrEmpty(adapter.Id) &&
                             string.Equals(nic.Id, adapter.Id, StringComparison.OrdinalIgnoreCase)) ||
                            string.Equals(nic.Name, adapter.Name, StringComparison.OrdinalIgnoreCase) ||
                            (!string.IsNullOrEmpty(adapter.Description) &&
                             string.Equals(nic.Description, adapter.Description, StringComparison.OrdinalIgnoreCase));
                if (!same) continue;
                foreach (var unicast in nic.GetIPProperties().UnicastAddresses)
                {
                    if (unicast.Address.AddressFamily != System.Net.Sockets.AddressFamily.InterNetwork) continue;
                    string ip = unicast.Address.ToString();
                    if (ip.StartsWith("192.168.", StringComparison.Ordinal)) return ip;
                }
            }
            return null;
        }

        public List<string> GetConnectedClients()
        {
            var clients = new List<string>();
            var r = RunCommand("arp", "-a");
            if (!r.Success) return clients;

            foreach (string line in r.Message.Split(new[] { '\r', '\n' }, StringSplitOptions.RemoveEmptyEntries))
            {
                var m = Regex.Match(line, @"^\s*(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\s+([0-9a-fA-F-]{17})");
                if (m.Success)
                {
                    string ip = m.Groups[1].Value;
                    if (ip.StartsWith("192.168.137.") || ip.StartsWith("192.168.173."))
                        clients.Add(ip + "  " + m.Groups[2].Value);
                }
            }
            return clients;
        }

        private static string EscapeArgument(string s)
        {
            return s.Replace("\"", "\\\"");
        }
    }
}
