using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Threading.Tasks;
using System.Windows;

namespace WifiHotspot
{
    // 功能开关页 ViewModel：代理 / 设备伪造 / 网络层 / TUN / IPv6 / Portal / 出站 / 监控开关。
    // 保存逻辑复刻 WinForms MainForm.btnFeatureSave_Click + ApplyFeatureRuntime。
    public class FeatureSwitchViewModel : INotifyPropertyChanged
    {
        private readonly HotspotManager _manager = new HotspotManager();
        private volatile bool _busy;

        // ---- 开关字段（与 ProxySettings 一一对应）----
        private bool _proxyEnabled;
        public bool ProxyEnabled { get { return _proxyEnabled; } set { _proxyEnabled = value; OnPropertyChanged("ProxyEnabled"); } }
        private bool _headers;
        public bool Headers { get { return _headers; } set { _headers = value; OnPropertyChanged("Headers"); } }
        private bool _deviceForge;
        public bool DeviceForge { get { return _deviceForge; } set { _deviceForge = value; OnPropertyChanged("DeviceForge"); } }
        private bool _networkNormalizer;
        public bool NetworkNormalizer { get { return _networkNormalizer; } set { _networkNormalizer = value; OnPropertyChanged("NetworkNormalizer"); } }
        private bool _tun;
        public bool Tun { get { return _tun; } set { _tun = value; OnPropertyChanged("Tun"); OnPropertyChanged("NetworkNormalizer"); } }
        private bool _ipv6Guard;
        public bool IPv6Guard { get { return _ipv6Guard; } set { _ipv6Guard = value; OnPropertyChanged("IPv6Guard"); } }
        private bool _portalBlock;
        public bool PortalBlock { get { return _portalBlock; } set { _portalBlock = value; OnPropertyChanged("PortalBlock"); } }
        private bool _outboundGuard;
        public bool OutboundGuard { get { return _outboundGuard; } set { _outboundGuard = value; OnPropertyChanged("OutboundGuard"); } }
        private bool _monitorTtl;
        public bool MonitorTtl { get { return _monitorTtl; } set { _monitorTtl = value; OnPropertyChanged("MonitorTtl"); } }
        private bool _monitorDns;
        public bool MonitorDns { get { return _monitorDns; } set { _monitorDns = value; OnPropertyChanged("MonitorDns"); } }

        // ---- 状态 / 可用性 ----
        private string _status = ""; public string Status { get { return _status; } set { _status = value; OnPropertyChanged("Status"); } }
        public bool IsBusy { get { return _busy; } }

        public event PropertyChangedEventHandler PropertyChanged;
        private void OnPropertyChanged(string n) { var h = PropertyChanged; if (h != null) h(this, new PropertyChangedEventArgs(n)); }

        public FeatureSwitchViewModel()
        {
            Load();
        }

        // 从 config.json 加载当前设置到开关
        public void Load()
        {
            try
            {
                ProxySettings s = ProxyConfigManager.Load();
                ProxyEnabled = s.Enabled && s.AutoStartProxy;
                Headers = s.Headers;
                DeviceForge = s.DeviceForgeEnabled;
                NetworkNormalizer = s.NetworkEnabled;
                Tun = s.TunEnabled;
                IPv6Guard = s.IPv6GuardEnabled;
                PortalBlock = s.PortalBlockEnabled;
                OutboundGuard = s.OutboundGuardEnabled;
                MonitorTtl = s.MonitorTtl;
                MonitorDns = s.MonitorDns;
                Status = "";
            }
            catch (Exception ex) { Status = "加载设置失败: " + ex.Message; }
        }

        // 保存并应用运行时（复刻 btnFeatureSave_Click）。wired 由 ConfigViewModel 提供。
        public void Save(ConfigViewModel config)
        {
            if (_busy) return;
            _busy = true; OnPropertyChanged("IsBusy");
            Status = "正在保存并应用...";
            ProxySettings before = ProxyConfigManager.Load();
            ProxySettings settings = ProxyConfigManager.Load();
            // 代理必开（手机上网依赖它）：强制保持开启，关闭请求被覆盖并提示。
            bool proxyOff = !ProxyEnabled;
            settings.Enabled = true;
            settings.AutoStartProxy = true;
            settings.Headers = Headers;
            settings.DeviceForgeEnabled = DeviceForge;
            settings.NetworkEnabled = NetworkNormalizer;
            settings.TunEnabled = Tun;
            if (settings.TunEnabled) settings.NetworkEnabled = false;
            settings.IPv6GuardEnabled = IPv6Guard;
            settings.PortalBlockEnabled = PortalBlock;
            settings.OutboundGuardEnabled = OutboundGuard;
            settings.MonitorTtl = MonitorTtl;
            settings.MonitorDns = MonitorDns;
            settings.MonitorEnabled = MonitorTtl || MonitorDns;
            bool wired = config != null && config.IsWiredMode;

            Task.Run(delegate
            {
                var msgs = new List<string>();
                try
                {
                    ProxyConfigManager.Save(settings);
                    msgs.Add(ApplyFeatureRuntime(settings, before, wired));
                    if (proxyOff) msgs.Add("代理必开（手机上网依赖它，见 README FAQ），已强制保持开启。");
                }
                catch (Exception ex) { msgs.Add("保存功能开关失败: " + ex.Message); }
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate
                {
                    Load();
                    Status = string.Join("\n", msgs.ToArray());
                    if (Status.Length == 0) Status = "功能开关已保存。";
                    _busy = false; OnPropertyChanged("IsBusy");
                }));
            });
        }

        // 复刻 MainForm.ApplyFeatureRuntime（去掉 UI 消息框，返回文本）
        private string ApplyFeatureRuntime(ProxySettings settings, ProxySettings before, bool wired)
        {
            var messages = new List<string>();
            string detail;
            HotspotStatus hotspotStatus = _manager.GetStatus(out detail);
            bool hotspotRunning = hotspotStatus == HotspotStatus.Running;
            bool proxyRunning = ProxyProcessManager.IsRunning();

            if (settings.Enabled && proxyRunning)
            {
                messages.Add(ProxyProcessManager.Stop());
                messages.Add(ProxyProcessManager.Start(ProxyConfigManager.DefaultConfigPath));
            }
            else if (!settings.Enabled && proxyRunning)
            {
                messages.Add(ProxyProcessManager.Stop());
            }

            bool wantNetwork = settings.NetworkEnabled && !settings.TunEnabled && !wired;
            if (wantNetwork && !WifiHotspot.NetworkNormalizer.Shared.IsRunning)
                messages.Add(WifiHotspot.NetworkNormalizer.Shared.Start(settings).Message);
            else if (!wantNetwork && WifiHotspot.NetworkNormalizer.Shared.IsRunning)
                messages.Add(WifiHotspot.NetworkNormalizer.Shared.Stop().Message);

            bool wantMonitor = settings.MonitorEnabled && (settings.MonitorTtl || settings.MonitorDns);
            if (!wantMonitor && (WifiHotspot.TrafficMonitor.Shared.IsRunning || WifiHotspot.DnsMonitor.Shared.IsRunning))
                messages.Add(WifiHotspot.TrafficMonitor.Shared.Stop().Message);
            else if (wantMonitor && hotspotRunning && !WifiHotspot.TrafficMonitor.Shared.IsRunning)
                messages.Add(WifiHotspot.TrafficMonitor.Shared.Start(settings).Message);

            if (!settings.IPv6GuardEnabled && WifiHotspot.IPv6Guard.IsRunning)
                messages.Add(WifiHotspot.IPv6Guard.Stop().Message);
            else if (settings.IPv6GuardEnabled && hotspotRunning && !WifiHotspot.IPv6Guard.IsRunning)
            {
                if (ProxyDiagnostics.FindHotspotGlobalIPv6().Count > 0)
                    messages.Add(WifiHotspot.IPv6Guard.Start(settings.IPv6Policy, ResolveHotspotInterfaceIndex()).Message);
                else
                    messages.Add("未检测到公网 IPv6，IPv6 封禁按设计暂不启用。");
            }

            if (!settings.PortalBlockEnabled && WifiHotspot.PortalGuard.IsRunning)
                messages.Add(WifiHotspot.PortalGuard.Stop().Message);
            else if (settings.PortalBlockEnabled && hotspotRunning && !WifiHotspot.PortalGuard.IsRunning)
            {
                if (string.IsNullOrWhiteSpace(settings.PortalPrimaryIP) && string.IsNullOrWhiteSpace(settings.PortalSecondaryIP))
                    messages.Add("Portal 封堵已开启但未配置主/备 IP，请在高级代理设置中填写。");
                else
                    messages.Add(WifiHotspot.PortalGuard.Start(settings.PortalPrimaryIP, settings.PortalSecondaryIP, ResolveHotspotInterfaceIndex()).Message);
            }

            if (!settings.OutboundGuardEnabled && WifiHotspot.OutboundGuard.IsRunning)
                messages.Add(WifiHotspot.OutboundGuard.Stop().Message);
            else if (settings.OutboundGuardEnabled && hotspotRunning && !WifiHotspot.OutboundGuard.IsRunning)
            {
                if (settings.TunEnabled)
                    messages.Add("全局 TUN 模式由代理层执行出站封堵。");
                else
                    messages.Add(WifiHotspot.OutboundGuard.Start(settings, ResolveHotspotInterfaceIndex()).Message);
            }

            if (before == null) messages.Add("配置已更新。");
            return string.Join("\n", messages.ToArray());
        }

        private int ResolveHotspotInterfaceIndex()
        {
            try
            {
                var hotspot = _manager.GetHostedNetworkAdapter();
                if (hotspot == null) return 0;
                return IcsManager.GetInterfaceIndex(hotspot.Id, hotspot.Name, hotspot.Description);
            }
            catch { return 0; }
        }
    }
}
