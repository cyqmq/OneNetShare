using System;
using System.Collections.Generic;
using System.Collections.ObjectModel;
using System.ComponentModel;
using System.Net.NetworkInformation;
using System.Threading.Tasks;
using System.Windows;

namespace WifiHotspot
{
    // 设置窗体 ViewModel：5 Tab（代理/网络层/安全/监控/认证）全部字段。
    // Load/Collect/Save 复刻 ProxySettingsForm.Collect + Apply* 逻辑。
    public class SettingsViewModel : INotifyPropertyChanged
    {
        private readonly HotspotManager _manager = new HotspotManager();
        private volatile bool _busy;

        // ---- 列表数据源（只读）----
        public List<string> Profiles { get; private set; }
        public List<KeyValuePair<string, string>> UAPresets { get; private set; }
        public List<KeyValuePair<string, string>> IPv6Policies { get; private set; }
        public ObservableCollection<string> UpstreamInterfaces { get; } = new ObservableCollection<string>();

        // ---- bool 字段（带通知，用于联动禁用）----
        private bool _proxyEnabled; public bool ProxyEnabled { get { return _proxyEnabled; } set { if (_proxyEnabled != value) { _proxyEnabled = value; OnPropertyChanged("ProxyEnabled"); } } }
        private bool _deviceForge; public bool DeviceForge { get { return _deviceForge; } set { if (_deviceForge != value) { _deviceForge = value; OnPropertyChanged("DeviceForge"); } } }
        private bool _headers; public bool Headers { get { return _headers; } set { if (_headers != value) { _headers = value; OnPropertyChanged("Headers"); } } }
        private bool _captive; public bool Captive { get { return _captive; } set { if (_captive != value) { _captive = value; OnPropertyChanged("Captive"); } } }
        private bool _autoStart; public bool AutoStart { get { return _autoStart; } set { if (_autoStart != value) { _autoStart = value; OnPropertyChanged("AutoStart"); } } }
        private bool _udp; public bool Udp { get { return _udp; } set { if (_udp != value) { _udp = value; OnPropertyChanged("Udp"); } } }
        private bool _dns; public bool Dns { get { return _dns; } set { if (_dns != value) { _dns = value; OnPropertyChanged("Dns"); } } }
        private bool _dnsStripEdns; public bool DnsStripEdns { get { return _dnsStripEdns; } set { if (_dnsStripEdns != value) { _dnsStripEdns = value; OnPropertyChanged("DnsStripEdns"); } } }
        private bool _dnsForceTcp; public bool DnsForceTcp { get { return _dnsForceTcp; } set { if (_dnsForceTcp != value) { _dnsForceTcp = value; OnPropertyChanged("DnsForceTcp"); } } }
        private bool _ntp; public bool Ntp { get { return _ntp; } set { if (_ntp != value) { _ntp = value; OnPropertyChanged("Ntp"); } } }
        private bool _mdns; public bool Mdns { get { return _mdns; } set { if (_mdns != value) { _mdns = value; OnPropertyChanged("Mdns"); } } }
        private bool _dhcp; public bool Dhcp { get { return _dhcp; } set { if (_dhcp != value) { _dhcp = value; OnPropertyChanged("Dhcp"); } } }
        private bool _networkEnabled; public bool NetworkEnabled { get { return _networkEnabled; } set { if (_networkEnabled != value) { _networkEnabled = value; OnPropertyChanged("NetworkEnabled"); } } }
        private bool _networkIPID; public bool NetworkIPID { get { return _networkIPID; } set { if (_networkIPID != value) { _networkIPID = value; OnPropertyChanged("NetworkIPID"); } } }
        private bool _networkTCPOptions; public bool NetworkTCPOptions { get { return _networkTCPOptions; } set { if (_networkTCPOptions != value) { _networkTCPOptions = value; OnPropertyChanged("NetworkTCPOptions"); } } }
        private bool _networkForward; public bool NetworkForward { get { return _networkForward; } set { if (_networkForward != value) { _networkForward = value; OnPropertyChanged("NetworkForward"); } } }
        private bool _mtuClamp; public bool MtuClamp { get { return _mtuClamp; } set { if (_mtuClamp != value) { _mtuClamp = value; OnPropertyChanged("MtuClamp"); } } }
        private bool _tunEnabled; public bool TunEnabled { get { return _tunEnabled; } set { if (_tunEnabled != value) { _tunEnabled = value; OnPropertyChanged("TunEnabled"); } } }
        private bool _tunRoute; public bool TunRoute { get { return _tunRoute; } set { if (_tunRoute != value) { _tunRoute = value; OnPropertyChanged("TunRoute"); } } }
        private bool _ipv6GuardEnabled; public bool IPv6GuardEnabled { get { return _ipv6GuardEnabled; } set { if (_ipv6GuardEnabled != value) { _ipv6GuardEnabled = value; OnPropertyChanged("IPv6GuardEnabled"); } } }
        private bool _portalBlockEnabled; public bool PortalBlockEnabled { get { return _portalBlockEnabled; } set { if (_portalBlockEnabled != value) { _portalBlockEnabled = value; OnPropertyChanged("PortalBlockEnabled"); } } }
        private bool _outboundGuardEnabled; public bool OutboundGuardEnabled { get { return _outboundGuardEnabled; } set { if (_outboundGuardEnabled != value) { _outboundGuardEnabled = value; OnPropertyChanged("OutboundGuardEnabled"); } } }
        private bool _monitorEnabled; public bool MonitorEnabled { get { return _monitorEnabled; } set { if (_monitorEnabled != value) { _monitorEnabled = value; OnPropertyChanged("MonitorEnabled"); } } }
        private bool _monitorTtl; public bool MonitorTtl { get { return _monitorTtl; } set { if (_monitorTtl != value) { _monitorTtl = value; OnPropertyChanged("MonitorTtl"); } } }
        private bool _monitorUa; public bool MonitorUa { get { return _monitorUa; } set { if (_monitorUa != value) { _monitorUa = value; OnPropertyChanged("MonitorUa"); } } }
        private bool _monitorTls; public bool MonitorTls { get { return _monitorTls; } set { if (_monitorTls != value) { _monitorTls = value; OnPropertyChanged("MonitorTls"); } } }
        private bool _monitorDns; public bool MonitorDns { get { return _monitorDns; } set { if (_monitorDns != value) { _monitorDns = value; OnPropertyChanged("MonitorDns"); } } }
        private bool _dnsEmbedded; public bool DnsEmbedded { get { return _dnsEmbedded; } set { if (_dnsEmbedded != value) { _dnsEmbedded = value; OnPropertyChanged("DnsEmbedded"); } } }
        private bool _authEnabled; public bool AuthEnabled { get { return _authEnabled; } set { if (_authEnabled != value) { _authEnabled = value; OnPropertyChanged("AuthEnabled"); } } }

        // ---- string 字段（保存时读取，无需通知）----
        public string DnsServers { get; set; }
        public string TunAdapter { get; set; }
        public string TunIP { get; set; }
        public string TunGateway { get; set; }
        public string PortalPrimary { get; set; }
        public string PortalSecondary { get; set; }
        public string OutboundPorts { get; set; }
        public string AuthProvider { get; set; }
        public string AuthUsername { get; set; }
        public string AuthPassword { get; set; }
        public string AuthBind { get; set; }
        public string AuthDetect { get; set; }
        public string AuthUA { get; set; }

        // ---- 选中项 / 数值 ----
        public string SelectedProfile { get; set; }
        public string SelectedUAPresetKey { get; set; }
        public string SelectedIPv6PolicyKey { get; set; }
        public string SelectedUpstream { get; set; }
        public string DnsMinTtl { get; set; }
        public string DnsMaxTtl { get; set; }
        public string TTL { get; set; }
        public string MssClamp { get; set; }
        public string Prefix { get; set; }

        // ---- 状态 ----
        private string _status = ""; public string Status { get { return _status; } set { _status = value; OnPropertyChanged("Status"); } }
        public bool IsBusy { get { return _busy; } }

        public event PropertyChangedEventHandler PropertyChanged;
        private void OnPropertyChanged(string n) { var h = PropertyChanged; if (h != null) h(this, new PropertyChangedEventArgs(n)); }

        public SettingsViewModel()
        {
            Load();
        }

        // 从 config.json 加载全部字段
        public void Load()
        {
            try
            {
                ProxySettings s = ProxyConfigManager.Load();
                Profiles = ProxyConfigManager.GetProfiles();
                UAPresets = new List<KeyValuePair<string, string>>(ProxyConfigManager.GetUAPresets());
                IPv6Policies = new List<KeyValuePair<string, string>>(ProxyConfigManager.GetIPv6Policies());
                if (!Profiles.Contains(s.Profile)) Profiles.Add(s.Profile);
                OnPropertyChanged("Profiles");
                OnPropertyChanged("UAPresets");
                OnPropertyChanged("IPv6Policies");

                ProxyEnabled = s.Enabled;
                DeviceForge = s.DeviceForgeEnabled;
                Headers = s.Headers;
                Captive = s.Captive;
                AutoStart = s.AutoStartProxy;
                Udp = s.Udp;
                Dns = s.Dns;
                DnsStripEdns = s.DnsStripEdns;
                DnsForceTcp = s.DnsForceTcp;
                Ntp = s.Ntp;
                Mdns = s.Mdns;
                Dhcp = s.Dhcp;
                NetworkEnabled = s.NetworkEnabled;
                NetworkIPID = s.NetworkIPID;
                NetworkTCPOptions = s.NetworkTCPOptions;
                NetworkForward = s.NetworkForward;
                MtuClamp = s.MtuClampEnabled;
                TunEnabled = s.TunEnabled;
                TunRoute = s.TunRoute;
                IPv6GuardEnabled = s.IPv6GuardEnabled;
                PortalBlockEnabled = s.PortalBlockEnabled;
                OutboundGuardEnabled = s.OutboundGuardEnabled;
                MonitorEnabled = s.MonitorEnabled;
                MonitorTtl = s.MonitorTtl;
                MonitorUa = s.MonitorUa;
                MonitorTls = s.MonitorTls;
                MonitorDns = s.MonitorDns;
                DnsEmbedded = s.DnsEmbedded;
                AuthEnabled = s.AuthEnabled;

                DnsServers = s.DnsUpstreamServers ?? "";
                TunAdapter = s.TunAdapter ?? "";
                TunIP = s.TunIP ?? "";
                TunGateway = s.TunGatewayIP ?? "";
                PortalPrimary = s.PortalPrimaryIP ?? "";
                PortalSecondary = s.PortalSecondaryIP ?? "";
                OutboundPorts = s.OutboundPortsText ?? "";
                AuthProvider = string.IsNullOrEmpty(s.AuthProvider) ? "esurfing" : s.AuthProvider;
                AuthUsername = s.AuthUsername ?? "";
                AuthPassword = s.AuthPassword ?? "";
                AuthBind = s.AuthBindInterface ?? "";
                AuthDetect = s.AuthDetectionURL ?? "";
                AuthUA = s.AuthUserAgent ?? "";

                SelectedProfile = Profiles.Contains(s.Profile) ? s.Profile : "chrome-win11";
                SelectedUAPresetKey = ContainsKey(UAPresets, s.UAPreset) ? s.UAPreset : "chrome-158-windows";
                SelectedIPv6PolicyKey = ContainsKey(IPv6Policies, s.IPv6Policy) ? s.IPv6Policy : "block";
                DnsMinTtl = Math.Max(1, Math.Min(86400, s.DnsMinTtl <= 0 ? 60 : s.DnsMinTtl)).ToString();
                DnsMaxTtl = Math.Max(1, Math.Min(86400, s.DnsMaxTtl <= 0 ? 86400 : s.DnsMaxTtl)).ToString();
                TTL = ProxyConfigManager.RecommendedTTL(SelectedProfile).ToString();
                MssClamp = (s.MssClamp > 0 ? s.MssClamp : 1460).ToString();
                Prefix = (s.TunPrefixLen <= 0 ? 24 : s.TunPrefixLen).ToString();
                Status = "";
                OnPropertyChanged("SelectedProfile");
                OnPropertyChanged("SelectedUAPresetKey");
                OnPropertyChanged("SelectedIPv6PolicyKey");
                LoadUpstreamInterfaces(s.TunUpstreamInterface);
            }
            catch (Exception ex) { Status = "加载设置失败: " + ex.Message; }
        }

        private static bool ContainsKey(List<KeyValuePair<string, string>> list, string key)
        {
            if (string.IsNullOrEmpty(key)) return false;
            foreach (var kv in list)
                if (kv.Key == key) return true;
            return false;
        }

        // 出口网卡（可用上游），复刻 LoadUpstreamInterfaces + IsUsableUpstream
        private void LoadUpstreamInterfaces(string selected)
        {
            UpstreamInterfaces.Clear();
            try
            {
                var adapters = new IcsManager().GetNetworkAdapters();
                foreach (var a in adapters)
                {
                    if (a.IsActive && IsUsableUpstream(a) && !UpstreamInterfaces.Contains(a.Name))
                        UpstreamInterfaces.Add(a.Name);
                }
            }
            catch { }
            if (!string.IsNullOrEmpty(selected) && !UpstreamInterfaces.Contains(selected))
                UpstreamInterfaces.Add(selected);
            SelectedUpstream = string.IsNullOrEmpty(selected) && UpstreamInterfaces.Count > 0 ? UpstreamInterfaces[0] : selected;
            OnPropertyChanged("SelectedUpstream");
        }

        private static bool IsUsableUpstream(IcsManager.NetworkAdapterInfo adapter)
        {
            string text = (adapter.Name + " " + adapter.Description).ToLowerInvariant();
            return !text.Contains("virtual") && !text.Contains("vmware") && !text.Contains("virtualbox") &&
                   !text.Contains("hyper-v") && !text.Contains("vswitch") && !text.Contains("wsl") &&
                   !text.Contains("docker") && !text.Contains("hosted network") && !text.Contains("loopback") &&
                   !text.Contains("wan miniport") && !text.Contains("onenetshare") && !text.Contains("tap") &&
                   !text.Contains("tun");
        }

        // 复刻 ProxySettingsForm.Collect
        private ProxySettings Collect()
        {
            bool tun = TunEnabled;
            ProxySettings current = ProxyConfigManager.Load();
            return new ProxySettings
            {
                Enabled = ProxyEnabled,
                DeviceForgeEnabled = tun || DeviceForge,
                Headers = Headers,
                Udp = tun || Udp,
                Dns = Dns,
                DnsEmbedded = DnsEmbedded,
                DnsUpstreamServers = (DnsServers ?? "").Trim(),
                DnsStripEdns = DnsStripEdns,
                DnsForceTcp = DnsForceTcp,
                DnsMinTtl = ParseInt(DnsMinTtl, 60),
                DnsMaxTtl = ParseInt(DnsMaxTtl, 86400),
                Ntp = Ntp,
                Mdns = Mdns,
                Dhcp = Dhcp,
                Captive = Captive,
                AutoStartProxy = AutoStart,
                NetworkEnabled = tun ? false : NetworkEnabled,
                NetworkTTL = ParseInt(TTL, 128),
                NetworkIPID = NetworkIPID,
                NetworkTCPOptions = NetworkTCPOptions,
                NetworkForward = NetworkForward,
                MtuClampEnabled = MtuClamp,
                MssClamp = ParseInt(MssClamp, 1460),
                TunEnabled = tun,
                TunAdapter = (TunAdapter ?? "").Trim(),
                TunIP = (TunIP ?? "").Trim(),
                TunGatewayIP = (TunGateway ?? "").Trim(),
                TunPrefixLen = ParseInt(Prefix, 24),
                TunRoute = TunRoute,
                TunUpstreamInterface = SelectedUpstream ?? "",
                Mode = "forward",
                Profile = string.IsNullOrEmpty(SelectedProfile) ? "chrome-win11" : SelectedProfile,
                UAPreset = SelectedUAPresetKey ?? "",
                UserAgentOverride = "",
                IPv6Policy = string.IsNullOrEmpty(SelectedIPv6PolicyKey) ? "block" : SelectedIPv6PolicyKey,
                IPv6GuardEnabled = IPv6GuardEnabled,
                PortalBlockEnabled = PortalBlockEnabled,
                PortalPrimaryIP = (PortalPrimary ?? "").Trim(),
                PortalSecondaryIP = (PortalSecondary ?? "").Trim(),
                OutboundGuardEnabled = OutboundGuardEnabled,
                OutboundPortsText = (OutboundPorts ?? "").Trim(),
                OutboundBlockBroadcast = current.OutboundBlockBroadcast,
                OutboundBlockMulticast = current.OutboundBlockMulticast,
                MonitorEnabled = MonitorEnabled,
                MonitorTtl = MonitorTtl,
                MonitorUa = MonitorUa,
                MonitorTls = MonitorTls,
                MonitorDns = MonitorDns,
                AuthEnabled = AuthEnabled,
                AuthProvider = string.IsNullOrEmpty(AuthProvider) ? "esurfing" : AuthProvider,
                AuthUsername = (AuthUsername ?? "").Trim(),
                AuthPassword = AuthPassword ?? "",
                AuthBindInterface = (AuthBind ?? "").Trim(),
                AuthDetectionURL = (AuthDetect ?? "").Trim(),
                AuthUserAgent = (AuthUA ?? "").Trim(),
                AuthDnsAddress = current.AuthDnsAddress,
                AuthCheckInterval = current.AuthCheckInterval,
                AuthRetryInterval = current.AuthRetryInterval,
                AuthSessionsDir = current.AuthSessionsDir
            };
        }

        private static int ParseInt(string text, int fallback)
        {
            int v;
            return int.TryParse(text, out v) ? v : fallback;
        }

        // 保存并应用运行时。restart=true 时重启代理（复刻 SaveOnly / SaveAndRestart）
        public void Save(bool restart)
        {
            if (_busy) return;
            _busy = true; OnPropertyChanged("IsBusy");
            Status = "正在保存设置...";
            ProxySettings settings = Collect();
            Task.Run(delegate
            {
                var parts = new List<string>();
                try
                {
                    ProxyConfigManager.Save(settings);
                    if (restart)
                        parts.Add(WifiHotspot.ProxyProcessManager.IsRunning()
                            ? WifiHotspot.ProxyProcessManager.Stop() + "；" + WifiHotspot.ProxyProcessManager.Start(ProxyConfigManager.DefaultConfigPath)
                            : WifiHotspot.ProxyProcessManager.Start(ProxyConfigManager.DefaultConfigPath));
                    parts.Add(ApplyNetwork(settings));
                    parts.Add(ApplyIPv6Guard(settings));
                    parts.Add(ApplyOutboundGuard(settings));
                    parts.Add(ApplyMonitor(settings));
                    parts.Add(TuneWarning(settings));
                }
                catch (Exception ex) { parts.Add("保存设置失败: " + ex.Message); }
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate
                {
                    string msg = string.Join("；", parts.ToArray()).Trim('；');
                    Status = msg.Length == 0 ? "设置已保存。" : msg;
                    _busy = false; OnPropertyChanged("IsBusy");
                }));
            });
        }

        // 复刻 ProxySettingsForm.Apply*（全限定避免属性遮蔽）
        private static string ApplyNetwork(ProxySettings settings)
        {
            return settings.TunEnabled ? string.Empty : (settings.NetworkEnabled ? WifiHotspot.NetworkNormalizer.Shared.Start(settings).Message : WifiHotspot.NetworkNormalizer.Shared.Stop().Message);
        }

        private static string ApplyIPv6Guard(ProxySettings settings)
        {
            if (!settings.IPv6GuardEnabled) return WifiHotspot.IPv6Guard.Stop().Message;
            if (ProxyDiagnostics.FindHotspotGlobalIPv6().Count == 0) return "IPv6 封禁已启用（当前无公网 IPv6，不启动）";
            return WifiHotspot.IPv6Guard.Start(settings.IPv6Policy).Message;
        }

        private static string ApplyOutboundGuard(ProxySettings settings)
        {
            if (!settings.OutboundGuardEnabled) return WifiHotspot.OutboundGuard.Stop().Message;
            if (settings.TunEnabled) return "全局 TUN 模式下出站封堵由代理层执行";
            return WifiHotspot.OutboundGuard.Start(settings).Message;
        }

        private static string ApplyMonitor(ProxySettings settings)
        {
            string stopped = WifiHotspot.TrafficMonitor.Shared.Stop().Message;
            if (!settings.MonitorEnabled || (!settings.MonitorTtl && !settings.MonitorDns))
                return stopped;
            return stopped + "；" + WifiHotspot.TrafficMonitor.Shared.Start(settings).Message;
        }

        private static string TuneWarning(ProxySettings settings)
        {
            if (!settings.TunEnabled) return string.Empty;
            if (!HotspotManager.WintunAvailable()) return "；未找到 wintun.dll，请放到程序目录";
            if (!HotspotManager.IsAdministrator()) return "；全局 TUN 接管需要管理员权限";
            if (string.IsNullOrEmpty(settings.TunUpstreamInterface) || settings.TunUpstreamInterface == "未检测到可用网卡") return "；请先选择实际出口网卡";
            return string.Empty;
        }

        // 启动/停止代理（复刻 ToggleProxy）
        public void ToggleProxy()
        {
            Task.Run(delegate
            {
                string result;
                try
                {
                    if (WifiHotspot.ProxyProcessManager.IsRunning())
                        result = WifiHotspot.ProxyProcessManager.Stop();
                    else
                        result = WifiHotspot.ProxyProcessManager.Start(ProxyConfigManager.DefaultConfigPath) + TuneWarning(Collect());
                }
                catch (Exception ex) { result = "代理切换失败: " + ex.Message; }
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate { Status = result; }));
            });
        }

        // 启动/停止网络层（复刻 ToggleNetwork）
        public void ToggleNetwork()
        {
            Task.Run(delegate
            {
                string result;
                try
                {
                    if (TunEnabled)
                        result = "全局 TUN 接管已启用，WinDivert 网络层归一化已禁用。";
                    else
                        result = WifiHotspot.NetworkNormalizer.Shared.IsRunning
                            ? WifiHotspot.NetworkNormalizer.Shared.Stop().Message
                            : ApplyNetwork(Collect());
                }
                catch (Exception ex) { result = "网络层切换失败: " + ex.Message; }
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate { Status = result; }));
            });
        }
    }
}
