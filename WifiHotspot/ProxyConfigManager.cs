using System;
using System.Collections.Generic;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Web.Script.Serialization;

namespace WifiHotspot
{
    public class ProxySettings
    {
        public bool Enabled { get; set; }
        public bool DeviceForgeEnabled { get; set; }
        public bool Headers { get; set; }
        public bool Udp { get; set; }
        public bool Dns { get; set; }
        public bool DnsEmbedded { get; set; }
        public string DnsUpstreamServers { get; set; }
        public bool DnsStripEdns { get; set; }
        public bool DnsForceTcp { get; set; }
        public int DnsMinTtl { get; set; }
        public int DnsMaxTtl { get; set; }
        public bool Ntp { get; set; }
        public bool Mdns { get; set; }
        public bool Dhcp { get; set; }
        public bool Captive { get; set; }
        public bool AutoStartProxy { get; set; }
        public bool NetworkEnabled { get; set; }
        public int NetworkTTL { get; set; }
        public bool NetworkIPID { get; set; }
        public bool NetworkTCPOptions { get; set; }
        public bool NetworkForward { get; set; }
        public bool MtuClampEnabled { get; set; }
        public int MssClamp { get; set; }
        public bool TunEnabled { get; set; }
        public string TunAdapter { get; set; }
        public string TunIP { get; set; }
        public string TunGatewayIP { get; set; }
        public int TunPrefixLen { get; set; }
        public bool TunRoute { get; set; }
        public string TunUpstreamInterface { get; set; }
        public string Mode { get; set; }
        public string Profile { get; set; }
        public string UAPreset { get; set; }
        public string UserAgentOverride { get; set; }
        public string IPv6Policy { get; set; }
        public bool IPv6GuardEnabled { get; set; }
        public bool PortalBlockEnabled { get; set; }
        public string PortalPrimaryIP { get; set; }
        public string PortalSecondaryIP { get; set; }
        public bool OutboundGuardEnabled { get; set; }
        public string OutboundPortsText { get; set; }
        public bool OutboundBlockBroadcast { get; set; }
        public bool OutboundBlockMulticast { get; set; }
        public bool MonitorEnabled { get; set; }
        public bool MonitorTtl { get; set; }
        public bool MonitorUa { get; set; }
        public bool MonitorTls { get; set; }
        public bool MonitorDns { get; set; }

        // 校园网自动认证（框架 + 插件，auth 段）
        public bool AuthEnabled { get; set; }
        public string AuthProvider { get; set; }
        public string AuthUsername { get; set; }
        public string AuthPassword { get; set; }
        public string AuthPasswordDPAPI { get; set; }   // Base64 DPAPI 密文；非空时优先于 AuthPassword
        public string AuthBindInterface { get; set; }
        public string AuthDnsAddress { get; set; }
        public string AuthDetectionURL { get; set; }
        public string AuthUserAgent { get; set; }
        public int AuthCheckInterval { get; set; }
        public int AuthRetryInterval { get; set; }
        public string AuthSessionsDir { get; set; }
    }

    public static class ProxyConfigManager
    {
        private static readonly int[] DefaultOutboundUDPPorts = new[] { 443, 137, 138, 5355, 3702, 853 };
        private static readonly int[] DefaultOutboundTCPPorts = new[] { 139, 445, 853 };

        public static string DefaultConfigPath
        {
            get { return Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "config.json"); }
        }

        public static ProxySettings Load(string path = null)
        {
            string configPath = string.IsNullOrEmpty(path) ? DefaultConfigPath : path;
            if (!File.Exists(configPath)) File.WriteAllText(configPath, DefaultJson(), new UTF8Encoding(false));

            var serializer = new JavaScriptSerializer();
            object parsed = serializer.DeserializeObject(File.ReadAllText(configPath, Encoding.UTF8));
            IDictionary<string, object> root = parsed as IDictionary<string, object> ?? new Dictionary<string, object>();
            IDictionary<string, object> deviceforge = GetDict(root, "deviceforge");
            IDictionary<string, object> udp = GetDict(deviceforge, "udp");
            IDictionary<string, object> dns = GetDict(deviceforge, "dns");
            IDictionary<string, object> ntp = GetDict(deviceforge, "ntp");
            IDictionary<string, object> mdns = GetDict(deviceforge, "mdns");
            IDictionary<string, object> dhcp = GetDict(deviceforge, "dhcp");
            IDictionary<string, object> captive = GetDict(deviceforge, "captive");
            IDictionary<string, object> network = GetDict(root, "network");
            IDictionary<string, object> tun = GetDict(root, "tun");
            IDictionary<string, object> monitor = GetDict(root, "monitor");
            IDictionary<string, object> outboundGuard = GetDict(root, "outbound_guard");
            IDictionary<string, object> auth = GetDict(root, "auth");
            int[] outboundUDPPorts = GetIntArray(outboundGuard, "udp_ports", DefaultOutboundUDPPorts);
            int[] outboundTCPPorts = GetIntArray(outboundGuard, "tcp_ports", DefaultOutboundTCPPorts);
            string profile = GetString(root, "default_profile", "chrome-win11");

            return new ProxySettings
            {
                Enabled = GetBool(root, "enabled", true),
                DeviceForgeEnabled = GetBool(deviceforge, "enabled", false),
                Headers = GetBool(deviceforge, "headers", false),
                Udp = GetBool(udp, "enabled", false),
                Dns = GetBool(dns, "enabled", false),
                DnsEmbedded = GetBool(dns, "embedded", true),
                DnsUpstreamServers = GetDnsServers(dns),
                DnsStripEdns = GetBool(dns, "strip_edns", true),
                DnsForceTcp = GetBool(dns, "force_tcp", false),
                DnsMinTtl = GetInt(dns, "min_ttl", 60),
                DnsMaxTtl = GetInt(dns, "max_ttl", 86400),
                Ntp = GetBool(ntp, "enabled", false),
                Mdns = GetBool(mdns, "enabled", false),
                Dhcp = GetBool(dhcp, "enabled", false),
                Captive = GetBool(captive, "enabled", false),
                AutoStartProxy = GetBool(root, "gui_auto_start_proxy", true),
                NetworkEnabled = GetBool(network, "enabled", false),
                NetworkTTL = GetInt(network, "ttl", RecommendedTTL(profile)),
                NetworkIPID = GetBool(network, "ipid", true),
                NetworkTCPOptions = GetBool(network, "tcp_options", true),
                NetworkForward = GetBool(network, "forward", true),
                MtuClampEnabled = GetBool(network, "mtu_clamp_enabled", false),
                MssClamp = GetInt(network, "mss_clamp", 1460),
                TunEnabled = GetBool(tun, "enabled", false),
                TunAdapter = GetString(tun, "name", "OneNetShare Tunnel"),
                TunIP = GetString(tun, "ip", "10.66.0.1"),
                TunGatewayIP = GetString(tun, "gateway_ip", "10.66.0.2"),
                TunPrefixLen = GetInt(tun, "prefix_len", 24),
                TunRoute = GetBool(tun, "route", true),
                TunUpstreamInterface = GetString(tun, "upstream_interface", ""),
                Mode = GetString(root, "mode", "forward"),
                Profile = profile,
                UAPreset = GetString(root, "ua_preset", ""),
                UserAgentOverride = GetString(root, "user_agent_override", ""),
                IPv6Policy = GetString(root, "ipv6_policy", "block"),
                IPv6GuardEnabled = GetBool(root, "ipv6_guard_enabled", false),
                PortalBlockEnabled = GetBool(root, "portal_block_enabled", false),
                PortalPrimaryIP = GetString(root, "portal_primary_ip", ""),
                PortalSecondaryIP = GetString(root, "portal_secondary_ip", ""),
                OutboundGuardEnabled = GetBool(outboundGuard, "enabled", false),
                OutboundPortsText = BuildPortsText(outboundUDPPorts, outboundTCPPorts),
                OutboundBlockBroadcast = GetBool(outboundGuard, "block_broadcast", true),
                OutboundBlockMulticast = GetBool(outboundGuard, "block_multicast", true),
                MonitorEnabled = GetBool(monitor, "enabled", true),
                MonitorTtl = GetBool(monitor, "ttl", true),
                MonitorUa = GetBool(monitor, "ua", true),
                MonitorTls = GetBool(monitor, "tls", true),
                MonitorDns = GetBool(monitor, "dns", true),
                AuthEnabled = GetBool(auth, "enabled", false),
                AuthProvider = GetString(auth, "provider", "esurfing"),
                AuthUsername = GetString(auth, "username", ""),
                AuthPassword = DecryptPassword(GetString(auth, "password", ""), GetString(auth, "password_dpapi", "")),
                AuthPasswordDPAPI = GetString(auth, "password_dpapi", ""),
                AuthBindInterface = GetString(auth, "bind_interface", ""),
                AuthDnsAddress = GetString(auth, "dns_address", ""),
                AuthDetectionURL = GetString(auth, "detection_url", ""),
                AuthUserAgent = GetString(auth, "user_agent", "auto"),
                AuthCheckInterval = GetInt(auth, "check_interval", 10000),
                AuthRetryInterval = GetInt(auth, "retry_interval", 10000),
                AuthSessionsDir = GetString(auth, "sessions_dir", "")
            };
        }

        public static List<string> GetProfiles(string path = null)
        {
            string configPath = string.IsNullOrEmpty(path) ? DefaultConfigPath : path;
            var profiles = new List<string> { "chrome-win11", "chrome-win10", "edge-win11", "chrome-android", "safari-ios", "safari-macos", "firefox-win11", "curl-linux", "mobile-android", "mobile-ios" };
            if (!File.Exists(configPath)) return profiles;

            try
            {
                var serializer = new JavaScriptSerializer();
                object parsed = serializer.DeserializeObject(File.ReadAllText(configPath, Encoding.UTF8));
                IDictionary<string, object> root = parsed as IDictionary<string, object>;
                if (root == null || !root.ContainsKey("profiles")) return profiles;
                IDictionary<string, object> custom = root["profiles"] as IDictionary<string, object>;
                if (custom == null) return profiles;
                foreach (string key in custom.Keys)
                    if (!profiles.Contains(key)) profiles.Add(key);
            }
            catch { }
            return profiles;
        }

        public static string GetGeneration(string path = null)
        {
            string configPath = string.IsNullOrEmpty(path) ? DefaultConfigPath : path;
            if (!File.Exists(configPath)) return "";
            try
            {
                var serializer = new JavaScriptSerializer();
                object parsed = serializer.DeserializeObject(File.ReadAllText(configPath, Encoding.UTF8));
                IDictionary<string, object> root = parsed as IDictionary<string, object>;
                return root == null ? "" : GetString(root, "gui_generation", "");
            }
            catch { return ""; }
        }

        // 导出完整设置 + 系统网络诊断（供排障用，用户把内容发回即可定位问题）。
        // 不导出明文密码（只显示是否设置）。
        public static string ExportDiagnostics(string path = null)
        {
            var sb = new StringBuilder();
            sb.AppendLine("=== OneNetShare 设置/诊断导出 ===");
            sb.AppendLine("时间: " + DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss"));
            sb.AppendLine("程序目录: " + AppDomain.CurrentDomain.BaseDirectory);
            sb.AppendLine();
            try
            {
                var s = Load(path);
                sb.AppendLine("--- 配置 ---");
                sb.AppendLine("Enabled(代理): " + s.Enabled);
                sb.AppendLine("DeviceForge(设备伪造): " + s.DeviceForgeEnabled);
                sb.AppendLine("Headers(请求头注入): " + s.Headers);
                sb.AppendLine("Udp: " + s.Udp);
                sb.AppendLine("Dns(处理): " + s.Dns);
                sb.AppendLine("DnsEmbedded: " + s.DnsEmbedded);
                sb.AppendLine("DnsUpstreamServers: " + (string.IsNullOrEmpty(s.DnsUpstreamServers) ? "(空)" : s.DnsUpstreamServers));
                sb.AppendLine("DnsStripEdns: " + s.DnsStripEdns + " DnsForceTcp: " + s.DnsForceTcp);
                sb.AppendLine("DnsMinTtl: " + s.DnsMinTtl + " DnsMaxTtl: " + s.DnsMaxTtl);
                sb.AppendLine("Ntp: " + s.Ntp + " Mdns: " + s.Mdns + " Dhcp: " + s.Dhcp + " Captive: " + s.Captive);
                sb.AppendLine("AutoStartProxy: " + s.AutoStartProxy);
                sb.AppendLine("NetworkEnabled(网络层归一化): " + s.NetworkEnabled + " NetworkTTL: " + s.NetworkTTL + " NetworkIPID: " + s.NetworkIPID + " NetworkTCPOptions: " + s.NetworkTCPOptions + " NetworkForward: " + s.NetworkForward);
                sb.AppendLine("MtuClampEnabled: " + s.MtuClampEnabled + " MssClamp: " + s.MssClamp);
                sb.AppendLine("TunEnabled(全局TUN): " + s.TunEnabled + " TunIP: " + s.TunIP + " TunGatewayIP: " + s.TunGatewayIP + " TunPrefixLen: " + s.TunPrefixLen + " TunRoute: " + s.TunRoute + " TunUpstreamInterface: " + s.TunUpstreamInterface);
                sb.AppendLine("Mode: " + s.Mode + " Profile: " + s.Profile + " UAPreset: " + s.UAPreset + " UserAgentOverride: " + s.UserAgentOverride);
                sb.AppendLine("IPv6Policy: " + s.IPv6Policy + " IPv6GuardEnabled: " + s.IPv6GuardEnabled);
                sb.AppendLine("PortalBlockEnabled: " + s.PortalBlockEnabled + " PortalPrimaryIP: " + s.PortalPrimaryIP + " PortalSecondaryIP: " + s.PortalSecondaryIP);
                sb.AppendLine("OutboundGuardEnabled(出站封堵): " + s.OutboundGuardEnabled);
                sb.AppendLine("OutboundPortsText: " + (string.IsNullOrEmpty(s.OutboundPortsText) ? "(空)" : s.OutboundPortsText));
                sb.AppendLine("OutboundBlockBroadcast: " + s.OutboundBlockBroadcast + " OutboundBlockMulticast: " + s.OutboundBlockMulticast);
                sb.AppendLine("MonitorEnabled: " + s.MonitorEnabled + " Ttl: " + s.MonitorTtl + " Ua: " + s.MonitorUa + " Tls: " + s.MonitorTls + " Dns: " + s.MonitorDns);
                sb.AppendLine("AuthEnabled: " + s.AuthEnabled + " AuthProvider: " + s.AuthProvider + " AuthUsername: " + s.AuthUsername);
                sb.AppendLine("AuthPassword: " + (string.IsNullOrEmpty(s.AuthPasswordDPAPI) && string.IsNullOrEmpty(s.AuthPassword) ? "(空)" : "(已设置)"));
                sb.AppendLine("AuthBindInterface: " + s.AuthBindInterface + " AuthDnsAddress: " + s.AuthDnsAddress);
                sb.AppendLine("AuthDetectionURL: " + s.AuthDetectionURL + " AuthUserAgent: " + s.AuthUserAgent);
                sb.AppendLine("AuthCheckInterval: " + s.AuthCheckInterval + " AuthRetryInterval: " + s.AuthRetryInterval);
            }
            catch (Exception ex) { sb.AppendLine("读取配置失败: " + ex.Message); }

            sb.AppendLine();
            sb.AppendLine("--- 系统网络 ---");
            sb.AppendLine("[ipconfig /all]");
            sb.AppendLine(RunText("ipconfig", "/all"));
            sb.AppendLine();
            sb.AppendLine("[netsh interface ipv4 show dnsservers]");
            sb.AppendLine(RunText("netsh", "interface ipv4 show dnsservers"));
            sb.AppendLine();
            sb.AppendLine("[netsh wlan show hostednetwork]");
            sb.AppendLine(RunText("netsh", "wlan show hostednetwork"));
            sb.AppendLine();
            try
            {
                sb.AppendLine("[route print 0.0.0.0]");
                sb.AppendLine(RunText("route", "print 0.0.0.0"));
            }
            catch { }
            try
            {
                sb.AppendLine("[SharedAccess 服务]");
                sb.AppendLine(RunText("sc", "query sharedaccess"));
            }
            catch { }
            try
            {
                var ics = new IcsManager();
                var sharing = ics.GetSharingAdapters();
                sb.AppendLine("[ICS 共享适配器] " + (sharing != null && sharing.Count > 0 ? string.Join(", ", sharing.ToArray()) : "(无)"));
            }
            catch (Exception ex) { sb.AppendLine("[ICS 共享适配器] 读取失败: " + ex.Message); }
            try { sb.AppendLine("[WinDivert 驱动] " + (NetworkNormalizer.DriverAvailable() ? "可用" : "不可用")); } catch { }
            try
            {
                string dnsStatus = new HotspotManager().IcsRefreshMessage;
                sb.AppendLine("[DNS 健康检查] " + (string.IsNullOrEmpty(dnsStatus) ? "(未运行)" : dnsStatus.Replace("\n", " | ")));
            }
            catch { }
            try
            {
                sb.AppendLine();
                sb.AppendLine("--- 核心监控 / DNS 监控 ---");
                sb.AppendLine(ProxyDiagnostics.AnalyzeMonitorSection(null));
            }
            catch (Exception ex) { sb.AppendLine("核心监控分析失败: " + ex.Message); }

            return sb.ToString();
        }

        private static string RunText(string file, string arguments)
        {
            try
            {
                var psi = new System.Diagnostics.ProcessStartInfo(file, arguments)
                {
                    CreateNoWindow = true,
                    RedirectStandardOutput = true,
                    RedirectStandardError = true,
                    UseShellExecute = false,
                    StandardOutputEncoding = Encoding.UTF8,
                    StandardErrorEncoding = Encoding.UTF8
                };
                using (var p = System.Diagnostics.Process.Start(psi))
                {
                    string output = p.StandardOutput.ReadToEnd();
                    string err = p.StandardError.ReadToEnd();
                    if (!p.WaitForExit(8000)) { try { p.Kill(); } catch { } }
                    string text = (output + "\n" + err).Trim();
                    return string.IsNullOrEmpty(text) ? "(无输出)" : text;
                }
            }
            catch (Exception ex) { return "执行失败: " + ex.Message; }
        }

        public static Dictionary<string, string> GetUAPresets()
        {
            return new Dictionary<string, string>
            {
                { "chrome-158-windows", "Chrome 158 / Windows 11" },
                { "chrome-158-macos", "Chrome 158 / macOS" },
                { "chrome-158-linux", "Chrome 158 / Linux" },
                { "chrome-158-android", "Chrome 158 / Android" },
                { "chrome-158-ios", "Chrome 158 / iOS" },
                { "edge-158-windows", "Edge 158 / Windows 11" },
                { "firefox-148-windows", "Firefox 148 / Windows 11" },
                { "firefox-148-macos", "Firefox 148 / macOS" },
                { "firefox-148-linux", "Firefox 148 / Linux" },
                { "firefox-148-android", "Firefox 148 / Android" },
                { "safari-18-macos", "Safari 18 / macOS" },
                { "safari-18-ios", "Safari 18 / iOS" },
                { "curl-8.5-linux", "curl 8.5 / Linux" }
            };
        }

        public static Dictionary<string, string> GetIPv6Policies()
        {
            return new Dictionary<string, string>
            {
                { "block", "封禁全部 IPv6 转发（推荐）" },
                { "ula-only", "仅允许 ULA / Link-local" },
                { "allow", "允许 IPv6（不安全）" }
            };
        }

        public static int RecommendedTTL(string profile)
        {
            string name = (profile ?? string.Empty).ToLowerInvariant();
            return name.Contains("win") || name.Contains("windows") ? 128 : 64;
        }

        public static void Save(ProxySettings settings, string path = null)
        {
            string configPath = string.IsNullOrEmpty(path) ? DefaultConfigPath : path;
            if (!File.Exists(configPath)) File.WriteAllText(configPath, DefaultJson(), new UTF8Encoding(false));

            var serializer = new JavaScriptSerializer();
            object parsed = serializer.DeserializeObject(File.ReadAllText(configPath, Encoding.UTF8));
            IDictionary<string, object> root = parsed as IDictionary<string, object> ?? new Dictionary<string, object>();
            IDictionary<string, object> deviceforge = GetOrCreateDict(root, "deviceforge");

            SetBool(root, "enabled", settings.Enabled);
            SetString(root, "gui_generation", Guid.NewGuid().ToString("N"));
            SetString(root, "mode", string.IsNullOrEmpty(settings.Mode) ? "forward" : settings.Mode);
            SetString(root, "default_profile", string.IsNullOrEmpty(settings.Profile) ? "chrome-win11" : settings.Profile);
            SetString(root, "ua_preset", settings.UAPreset ?? "");
            SetString(root, "user_agent_override", settings.UserAgentOverride ?? "");
            SetString(root, "ipv6_policy", string.IsNullOrEmpty(settings.IPv6Policy) ? "block" : settings.IPv6Policy);
            SetBool(root, "ipv6_guard_enabled", settings.IPv6GuardEnabled);
            SetBool(root, "portal_block_enabled", settings.PortalBlockEnabled);
            SetString(root, "portal_primary_ip", settings.PortalPrimaryIP ?? "");
            SetString(root, "portal_secondary_ip", settings.PortalSecondaryIP ?? "");
            SetBool(root, "gui_auto_start_proxy", settings.AutoStartProxy);

            IDictionary<string, object> outboundGuard = GetOrCreateDict(root, "outbound_guard");
            int[] outboundUDPPorts;
            int[] outboundTCPPorts;
            ParsePortsText(settings.OutboundPortsText, out outboundUDPPorts, out outboundTCPPorts);
            SetBool(outboundGuard, "enabled", settings.OutboundGuardEnabled);
            outboundGuard["udp_ports"] = ToObjectArray(outboundUDPPorts);
            outboundGuard["tcp_ports"] = ToObjectArray(outboundTCPPorts);
            SetBool(outboundGuard, "block_broadcast", settings.OutboundBlockBroadcast);
            SetBool(outboundGuard, "block_multicast", settings.OutboundBlockMulticast);

            IDictionary<string, object> monitor = GetOrCreateDict(root, "monitor");
            SetBool(monitor, "enabled", settings.MonitorEnabled);
            SetBool(monitor, "ttl", settings.MonitorTtl);
            SetBool(monitor, "ua", settings.MonitorUa);
            SetBool(monitor, "tls", settings.MonitorTls);
            SetBool(monitor, "dns", settings.MonitorDns);

            IDictionary<string, object> auth = GetOrCreateDict(root, "auth");
            SetBool(auth, "enabled", settings.AuthEnabled);
            SetString(auth, "provider", string.IsNullOrEmpty(settings.AuthProvider) ? "esurfing" : settings.AuthProvider);
            SetString(auth, "username", settings.AuthUsername ?? "");
            // 密码不落明文：GUI 输入为明文，此处 DPAPI 加密写 password_dpapi，password 置空。
            // Go 侧读取时 password_dpapi 优先解密；password 保留仅作无 DPAPI 环境的兼容。
            SetString(auth, "password", "");
            SetString(auth, "password_dpapi", EncryptPassword(settings.AuthPassword ?? ""));
            SetString(auth, "bind_interface", settings.AuthBindInterface ?? "");
            SetString(auth, "dns_address", settings.AuthDnsAddress ?? "");
            SetString(auth, "detection_url", settings.AuthDetectionURL ?? "");
            SetString(auth, "user_agent", string.IsNullOrEmpty(settings.AuthUserAgent) ? "auto" : settings.AuthUserAgent);
            SetInt(auth, "check_interval", settings.AuthCheckInterval <= 0 ? 10000 : settings.AuthCheckInterval);
            SetInt(auth, "retry_interval", settings.AuthRetryInterval <= 0 ? 10000 : settings.AuthRetryInterval);
            SetString(auth, "sessions_dir", settings.AuthSessionsDir ?? "");

            IDictionary<string, object> network = GetOrCreateDict(root, "network");
            SetBool(network, "enabled", settings.NetworkEnabled);
            SetInt(network, "ttl", settings.NetworkTTL);
            SetBool(network, "ipid", settings.NetworkIPID);
            SetBool(network, "tcp_options", settings.NetworkTCPOptions);
            SetBool(network, "forward", settings.NetworkForward);
            SetBool(network, "mtu_clamp_enabled", settings.MtuClampEnabled);
            SetInt(network, "mss_clamp", settings.MssClamp <= 0 ? 1460 : settings.MssClamp);

            IDictionary<string, object> tun = GetOrCreateDict(root, "tun");
            SetBool(tun, "enabled", settings.TunEnabled);
            SetString(tun, "name", string.IsNullOrEmpty(settings.TunAdapter) ? "OneNetShare Tunnel" : settings.TunAdapter);
            SetString(tun, "ip", string.IsNullOrEmpty(settings.TunIP) ? "10.66.0.1" : settings.TunIP);
            SetString(tun, "gateway_ip", string.IsNullOrEmpty(settings.TunGatewayIP) ? "10.66.0.2" : settings.TunGatewayIP);
            SetInt(tun, "prefix_len", settings.TunPrefixLen <= 0 ? 24 : settings.TunPrefixLen);
            SetBool(tun, "route", settings.TunRoute);
            SetString(tun, "upstream_interface", settings.TunUpstreamInterface ?? string.Empty);
            SetInt(tun, "ttl", settings.NetworkTTL);

            // TUN 全局接管必须有 DeviceForge 处理 UDP/DNS（否则 HandleUDP 直接丢包，
            // 微信等需 UDP 信令的 App 不通、DNS 不代答）。TUN 开启时强制联动开启。
            SetBool(deviceforge, "enabled", settings.DeviceForgeEnabled || settings.TunEnabled);
            SetBool(deviceforge, "headers", settings.Headers);
            var udpDict = GetOrCreateDict(deviceforge, "udp");
            SetBool(udpDict, "enabled", settings.Udp || settings.TunEnabled);
            // TUN 全局接管时，DeviceForge 必须重建转发所有 UDP 会话（微信/抖音等 App 的
            // UDP 信令、QUIC、音视频不在 53/123/5353/67/68 白名单内，若不 all_ports 会被
            // allowed() 当「未知 UDP」丢弃，表现为浏览器(走 TCP 代理)正常但微信/抖音不通）。
            // 非 TUN 模式保持白名单（只重建 DNS/NTP/mDNS/DHCP），避免误拦其它 UDP。
            SetBool(udpDict, "all_ports", settings.TunEnabled);
            IDictionary<string, object> dnsSettings = GetOrCreateDict(deviceforge, "dns");
            SetBool(dnsSettings, "enabled", settings.Dns || settings.TunEnabled);
            SetBool(dnsSettings, "embedded", settings.DnsEmbedded);
            SetInt(dnsSettings, "cache_size", 4096);
            dnsSettings["upstream_servers"] = NormalizeDnsServerArray(settings.DnsUpstreamServers);
            SetBool(dnsSettings, "strip_edns", settings.DnsStripEdns);
            SetBool(dnsSettings, "force_tcp", settings.DnsForceTcp);
            SetInt(dnsSettings, "min_ttl", settings.DnsMinTtl <= 0 ? 60 : settings.DnsMinTtl);
            SetInt(dnsSettings, "max_ttl", settings.DnsMaxTtl <= 0 ? 86400 : settings.DnsMaxTtl);
            SetBool(GetOrCreateDict(deviceforge, "ntp"), "enabled", settings.Ntp);
            SetBool(GetOrCreateDict(deviceforge, "mdns"), "enabled", settings.Mdns);
            SetBool(GetOrCreateDict(deviceforge, "dhcp"), "enabled", settings.Dhcp);
            SetBool(GetOrCreateDict(deviceforge, "captive"), "enabled", settings.Captive);

            File.WriteAllText(configPath, serializer.Serialize(root), new UTF8Encoding(false));
        }

        private static int[] GetIntArray(IDictionary<string, object> dict, string key, int[] fallback)
        {
            object value;
            if (dict == null || !dict.TryGetValue(key, out value)) return fallback;
            var result = new List<int>();
            var items = value as object[];
            if (items != null)
            {
                foreach (object item in items) AddPort(result, Convert.ToString(item));
            }
            else
            {
                var list = value as System.Collections.ArrayList;
                if (list != null)
                {
                    foreach (object item in list) AddPort(result, Convert.ToString(item));
                }
                else
                {
                    foreach (string part in (Convert.ToString(value) ?? "").Split(new[] { ',', ';', ' ', '\t' }, StringSplitOptions.RemoveEmptyEntries)) AddPort(result, part);
                }
            }
            return result.Count == 0 ? fallback : result.ToArray();
        }

        private static void AddPort(List<int> result, string text)
        {
            int port;
            if (!int.TryParse((text ?? "").Trim(), out port) || port < 1 || port > 65535 || result.Contains(port)) return;
            result.Add(port);
        }

        private static string BuildPortsText(int[] udpPorts, int[] tcpPorts)
        {
            var parts = new List<string>();
            if (udpPorts != null && udpPorts.Length > 0) parts.Add("udp:" + string.Join(",", Array.ConvertAll(udpPorts, p => p.ToString())));
            if (tcpPorts != null && tcpPorts.Length > 0) parts.Add("tcp:" + string.Join(",", Array.ConvertAll(tcpPorts, p => p.ToString())));
            return string.Join(";", parts.ToArray());
        }

        public static void ParsePortsText(string text, out int[] udpPorts, out int[] tcpPorts)
        {
            var udp = new List<int>();
            var tcp = new List<int>();
            foreach (string group in (text ?? "").Split(new[] { ';' }, StringSplitOptions.RemoveEmptyEntries))
            {
                string value = group.Trim();
                if (value.StartsWith("udp:", StringComparison.OrdinalIgnoreCase))
                {
                    foreach (string part in value.Substring(4).Split(new[] { ',', ' ', '\t' }, StringSplitOptions.RemoveEmptyEntries)) AddPort(udp, part);
                }
                else if (value.StartsWith("tcp:", StringComparison.OrdinalIgnoreCase))
                {
                    foreach (string part in value.Substring(4).Split(new[] { ',', ' ', '\t' }, StringSplitOptions.RemoveEmptyEntries)) AddPort(tcp, part);
                }
            }
            udpPorts = udp.Count == 0 ? DefaultOutboundUDPPorts : udp.ToArray();
            tcpPorts = tcp.Count == 0 ? DefaultOutboundTCPPorts : tcp.ToArray();
        }

        private static object[] ToObjectArray(int[] values)
        {
            if (values == null) return new object[0];
            var result = new object[values.Length];
            for (int i = 0; i < values.Length; i++) result[i] = values[i];
            return result;
        }

        private static IDictionary<string, object> GetDict(IDictionary<string, object> parent, string key)
        {
            if (parent == null || !parent.ContainsKey(key)) return new Dictionary<string, object>();
            return parent[key] as IDictionary<string, object> ?? new Dictionary<string, object>();
        }

        private static IDictionary<string, object> GetOrCreateDict(IDictionary<string, object> parent, string key)
        {
            IDictionary<string, object> existing = GetDict(parent, key);
            if (parent.ContainsKey(key) && parent[key] is IDictionary<string, object>) return existing;
            parent[key] = existing;
            return existing;
        }

        private static bool GetBool(IDictionary<string, object> dict, string key, bool fallback)
        {
            object value;
            if (dict == null || !dict.TryGetValue(key, out value)) return fallback;
            if (value is bool) return (bool)value;
            bool parsed;
            return bool.TryParse(Convert.ToString(value), out parsed) ? parsed : fallback;
        }

        private static int GetInt(IDictionary<string, object> dict, string key, int fallback)
        {
            object value;
            if (dict == null || !dict.TryGetValue(key, out value)) return fallback;
            int parsed;
            if (value is int) return (int)value;
            return int.TryParse(Convert.ToString(value), out parsed) ? parsed : fallback;
        }

        private static string GetString(IDictionary<string, object> dict, string key, string fallback)
        {
            object value;
            if (dict == null || !dict.TryGetValue(key, out value)) return fallback;
            string text = Convert.ToString(value);
            return string.IsNullOrEmpty(text) ? fallback : text;
        }

        private static void SetBool(IDictionary<string, object> dict, string key, bool value)
        {
            dict[key] = value;
        }

        private static void SetInt(IDictionary<string, object> dict, string key, int value)
        {
            dict[key] = value;
        }

        private static void SetString(IDictionary<string, object> dict, string key, string value)
        {
            dict[key] = value;
        }

        // DPAPI（当前用户作用域）加密密码 → Base64；空密码返回空串。失败回退空串
        // （调用方已置 password 为空，宁可不保存也不落明文）。
        private static string EncryptPassword(string plain)
        {
            if (string.IsNullOrEmpty(plain)) return string.Empty;
            try
            {
                byte[] enc = ProtectedData.Protect(Encoding.UTF8.GetBytes(plain), null, DataProtectionScope.CurrentUser);
                return Convert.ToBase64String(enc);
            }
            catch
            {
                return string.Empty;
            }
        }

        // 优先 DPAPI 解密 password_dpapi；解密失败或无密文时回退明文 password。
        // 换机器/换用户后 DPAPI 密文不可解，此时若也无明文则返回空（GUI 显示空，重新输入）。
        private static string DecryptPassword(string plain, string dpapi)
        {
            if (!string.IsNullOrEmpty(dpapi))
            {
                try
                {
                    byte[] dec = ProtectedData.Unprotect(Convert.FromBase64String(dpapi), null, DataProtectionScope.CurrentUser);
                    return Encoding.UTF8.GetString(dec);
                }
                catch
                {
                    // 密文来自其他用户/机器，无法解密
                }
            }
            return plain ?? string.Empty;
        }

        private static string GetDnsServers(IDictionary<string, object> dns)
        {
            if (dns == null || !dns.ContainsKey("upstream_servers")) return "";
            object value = dns["upstream_servers"];
            if (value is object[])
            {
                var parts = new List<string>();
                foreach (object item in (object[])value)
                {
                    string server = Convert.ToString(item);
                    if (!string.IsNullOrWhiteSpace(server)) parts.Add(server.Trim());
                }
                return NormalizeDnsServers(string.Join(",", parts.ToArray()));
            }
            if (value is System.Collections.ArrayList)
            {
                var parts = new List<string>();
                foreach (object item in (System.Collections.ArrayList)value)
                {
                    string server = Convert.ToString(item);
                    if (!string.IsNullOrWhiteSpace(server)) parts.Add(server.Trim());
                }
                return NormalizeDnsServers(string.Join(",", parts.ToArray()));
            }
            return NormalizeDnsServers(Convert.ToString(value));
        }

        private static string[] NormalizeDnsServerArray(string raw)
        {
            var result = new List<string>();
            // null/空字符串 = 用户清空（使用系统 DHCP DNS），不强制 1.1.1.1。
            // 此前 `raw ?? "1.1.1.1"` + 末尾强制 Add("1.1.1.1") 导致清空永远无法保存为空。
            foreach (string part in (raw ?? string.Empty).Split(new[] { ',', ';', ' ', '\r', '\n', '\t' }, StringSplitOptions.RemoveEmptyEntries))
            {
                string server = part.Trim();
                System.Net.IPAddress ip;
                if (!System.Net.IPAddress.TryParse(server, out ip) || ip.AddressFamily != System.Net.Sockets.AddressFamily.InterNetwork) continue;
                string normalized = ip.ToString();
                if (result.Contains(normalized)) continue;
                result.Add(normalized);
                if (result.Count == 3) break;
            }
            return result.ToArray();
        }

        private static string NormalizeDnsServers(string raw)
        {
            return string.Join(",", NormalizeDnsServerArray(raw));
        }

        private static string DefaultJson()
        {
            return @"{
  ""enabled"": true,
  ""mode"": ""forward"",
  ""listen_http"": ""0.0.0.0:18080"",
  ""listen_https"": ""127.0.0.1:18443"",
  ""default_profile"": ""chrome-win11"",
  ""ua_preset"": ""chrome-158-windows"",
  ""user_agent_override"": """",
  ""ipv6_policy"": ""block"",
  ""ipv6_guard_enabled"": false,
  ""portal_block_enabled"": false,
  ""portal_primary_ip"": """",
  ""portal_secondary_ip"": """",
  ""auto_reload"": true,
  ""gui_auto_start_proxy"": true,

   ""monitor"": { ""enabled"": true, ""ttl"": true, ""ua"": true, ""tls"": true, ""dns"": true },
   ""outbound_guard"": {
     ""enabled"": false,
     ""udp_ports"": [443, 137, 138, 5355, 3702, 853],
     ""tcp_ports"": [139, 445, 853],
     ""block_broadcast"": true,
     ""block_multicast"": true
   },
   ""network"": { ""enabled"": false, ""ttl"": 128, ""ipid"": true, ""tcp_options"": true, ""forward"": true, ""mtu_clamp_enabled"": false, ""mss_clamp"": 1460 },
  ""tun"": { ""enabled"": false, ""name"": ""OneNetShare Tunnel"", ""ip"": ""10.66.0.1"", ""gateway_ip"": ""10.66.0.2"", ""prefix_len"": 24, ""route"": true, ""upstream_interface"": """", ""ttl"": 128 },
  ""log"": { ""level"": ""info"", ""file"": "" },
  ""deviceforge"": {
    ""enabled"": false,
    ""target_os"": ""windows-11"",
    ""headers"": false,
    ""udp"": { ""enabled"": false },
    ""dns"": { ""enabled"": false, ""embedded"": true, ""cache_size"": 4096, ""strip_edns"": true, ""force_tcp"": false, ""min_ttl"": 60, ""max_ttl"": 86400, ""upstream_servers"": [] },
    ""ntp"": { ""enabled"": false },
    ""mdns"": { ""enabled"": false },
    ""dhcp"": { ""enabled"": false },
    ""captive"": { ""enabled"": false, ""mode"": ""reply"" }
  },
  ""profiles"": {},
  ""rules"": []
}";
        }
    }
}
