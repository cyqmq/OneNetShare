using System;
using System.Collections.Generic;
using System.Collections.ObjectModel;
using System.ComponentModel;
using System.IO;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Media;

namespace WifiHotspot
{
    // 功能状态胶囊（Name + 状态文字 + 语义色）
    public class FeatureBadge
    {
        public string Name { get; set; }
        public string State { get; set; }
        public Brush Color { get; set; }
        public Brush Back { get; set; }
    }

    // 仪表盘 ViewModel：复刻 WinForms MainForm 的状态收集 / 启动 / 停止核心逻辑。
    public class DashboardViewModel : INotifyPropertyChanged
    {
        private static readonly Brush OkColor = B("#7FD8C0"), OkBack = B("#162E29");
        private static readonly Brush InfoColor = B("#BFD6FF"), InfoBack = B("#182234");
        private static readonly Brush WarnColor = B("#D4B56A"), WarnBack = B("#2C2514");
        private static readonly Brush DisColor = B("#8FA3A8"), DisBack = B("#1C2E33");
        private static readonly Brush HeroColorBrush = B("#142D4C");

        private readonly HotspotManager _manager = new HotspotManager();
        private readonly string _configPath;
        private volatile bool _refreshBusy;
        private volatile bool _opBusy;

        public ObservableCollection<FeatureBadge> Features { get; } = new ObservableCollection<FeatureBadge>();

        public DashboardViewModel()
        {
            _configPath = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "WifiHotspot", "config.ini");
            LoadConfig();
        }

        private static Brush B(string hex) { return new SolidColorBrush((Color)ColorConverter.ConvertFromString(hex)); }

        // ---- 配置 ----
        private string _ssid; public string Ssid { get { return _ssid; } private set { _ssid = value; OnPropertyChanged("Ssid"); } }
        public string Password { get; private set; }
        private string _topology = "自动（当前行为）"; public string Topology { get { return _topology; } private set { _topology = value; OnPropertyChanged("Topology"); } }

        // ---- 状态 ----
        private string _heroTitle = "热点状态检测中"; public string HeroTitle { get { return _heroTitle; } set { _heroTitle = value; OnPropertyChanged("HeroTitle"); } }
        private string _heroDetail = "正在检测热点、代理和监控状态..."; public string HeroDetail { get { return _heroDetail; } set { _heroDetail = value; OnPropertyChanged("HeroDetail"); } }
        private Brush _heroColor = HeroColorBrush; public Brush HeroColor { get { return _heroColor; } set { _heroColor = value; OnPropertyChanged("HeroColor"); } }
        private string _heroBadge = "检测中"; public string HeroBadge { get { return _heroBadge; } set { _heroBadge = value; OnPropertyChanged("HeroBadge"); } }
        private string _statusLine = ""; public string StatusLine { get { return _statusLine; } set { _statusLine = value; OnPropertyChanged("StatusLine"); } }
        private string _support = ""; public string Support { get { return _support; } set { _support = value; OnPropertyChanged("Support"); } }
        private bool _canStart; public bool CanStart { get { return _canStart; } set { _canStart = value; OnPropertyChanged("CanStart"); } }
        private bool _canStop; public bool CanStop { get { return _canStop; } set { _canStop = value; OnPropertyChanged("CanStop"); } }

        public event PropertyChangedEventHandler PropertyChanged;
        private void OnPropertyChanged(string n) { var h = PropertyChanged; if (h != null) h(this, new PropertyChangedEventArgs(n)); }

        private void LoadConfig()
        {
            try
            {
                if (!File.Exists(_configPath)) return;
                string content = HotspotManager.DecodeText(File.ReadAllBytes(_configPath));
                foreach (string line in content.Split(new[] { "\r\n", "\n", "\r" }, StringSplitOptions.None))
                {
                    if (string.IsNullOrWhiteSpace(line) || line.StartsWith("#")) continue;
                    string[] p = line.Split(new[] { '=' }, 2);
                    if (p.Length != 2) continue;
                    switch (p[0].Trim())
                    {
                        case "SSID": Ssid = p[1]; break;
                        case "Password": Password = p[1]; break;
                        case "TopologyMode": Topology = p[1] == "wired" ? "有线入口 → 无线热点" : "自动（当前行为）"; break;
                    }
                }
            }
            catch { }
        }

        // ---- 状态轮询（后台收集，Dispatcher 应用）----
        public void Refresh()
        {
            if (_refreshBusy) return;
            _refreshBusy = true;
            Task.Run(delegate
            {
                var snap = new Snapshot();
                try
                {
                    string detail;
                    snap.Status = _manager.GetStatus(out detail);
                    snap.Detail = detail;
                    snap.Support = _manager.CheckSupport().Message;
                    snap.Settings = ProxyConfigManager.Load();
                    snap.Admin = HotspotManager.IsAdministrator();
                    snap.ProxyRunning = ProxyProcessManager.IsRunning();
                    snap.NetworkRunning = NetworkNormalizer.Shared.IsRunning;
                    snap.NetworkMessage = NetworkNormalizer.Shared.LastMessage ?? string.Empty;
                    snap.MonitorRunning = TrafficMonitor.Shared.IsRunning;
                    snap.DnsRunning = DnsMonitor.Shared.IsRunning;
                    snap.IPv6Running = IPv6Guard.IsRunning;
                    snap.PortalRunning = PortalGuard.IsRunning;
                    snap.OutboundRunning = OutboundGuard.IsRunning;
                }
                catch
                {
                    snap.Status = HotspotStatus.Error;
                    snap.Detail = "状态检测失败，可尝试启动/停止";
                    snap.Settings = new ProxySettings();
                }
                try
                {
                    Application.Current.Dispatcher.BeginInvoke(new Action(delegate { Apply(snap); }));
                }
                catch { }
                _refreshBusy = false;
            });
        }

        private void Apply(Snapshot snap)
        {
            bool running = snap.Status == HotspotStatus.Running;
            bool stopped = snap.Status == HotspotStatus.Stopped;

            HeroTitle = running ? "热点运行中" : stopped ? "热点已停止" : "热点状态异常";
            HeroBadge = running ? "运行中" : stopped ? "已停止" : "异常";
            HeroDetail = "状态: " + snap.Detail + "    SSID: " + (string.IsNullOrWhiteSpace(Ssid) ? "—" : Ssid)
                + "    拓扑: " + Topology;
            Support = snap.Support;
            CanStart = snap.Admin && !running;
            CanStop = snap.Admin && !stopped;

            // 功能状态胶囊
            Features.Clear();
            AddFeature("代理", snap.ProxyRunning ? "运行中" : snap.Settings.Enabled ? "待启动" : "已关闭",
                snap.ProxyRunning ? OkColor : snap.Settings.Enabled ? InfoColor : DisColor,
                snap.ProxyRunning ? OkBack : snap.Settings.Enabled ? InfoBack : DisBack);
            string netState;
            if (snap.NetworkRunning) netState = "运行中";
            else if (snap.NetworkMessage.Contains("未启用")) netState = "未启用";
            else if (snap.NetworkMessage.Contains("WinDivert")) netState = "缺 WinDivert";
            else if (snap.NetworkMessage.Contains("管理员")) netState = "需管理员";
            else netState = snap.Settings.NetworkEnabled ? "未运行" : "已关闭";
            AddFeature("网络层", netState, snap.NetworkRunning ? OkColor : netState == "已关闭" ? DisColor : WarnColor,
                snap.NetworkRunning ? OkBack : netState == "已关闭" ? DisBack : WarnBack);
            AddFeature("TTL 监控", snap.MonitorRunning ? "运行中" : !snap.Settings.MonitorEnabled || !snap.Settings.MonitorTtl ? "已关闭" : "未运行",
                snap.MonitorRunning ? OkColor : !snap.Settings.MonitorEnabled || !snap.Settings.MonitorTtl ? DisColor : WarnColor,
                snap.MonitorRunning ? OkBack : !snap.Settings.MonitorEnabled || !snap.Settings.MonitorTtl ? DisBack : WarnBack);
            AddFeature("DNS 监控", snap.DnsRunning ? "运行中" : !snap.Settings.MonitorEnabled || !snap.Settings.MonitorDns ? "已关闭" : "未运行",
                snap.DnsRunning ? OkColor : !snap.Settings.MonitorEnabled || !snap.Settings.MonitorDns ? DisColor : WarnColor,
                snap.DnsRunning ? OkBack : !snap.Settings.MonitorEnabled || !snap.Settings.MonitorDns ? DisBack : WarnBack);
            AddFeature("IPv6 封禁", !snap.Settings.IPv6GuardEnabled ? "已关闭" : snap.IPv6Running ? "运行中" : "待启动",
                !snap.Settings.IPv6GuardEnabled ? DisColor : snap.IPv6Running ? OkColor : InfoColor,
                !snap.Settings.IPv6GuardEnabled ? DisBack : snap.IPv6Running ? OkBack : InfoBack);
            AddFeature("Portal 封堵", !snap.Settings.PortalBlockEnabled ? "已关闭" : snap.PortalRunning ? "运行中" : "待启动",
                !snap.Settings.PortalBlockEnabled ? DisColor : snap.PortalRunning ? OkColor : InfoColor,
                !snap.Settings.PortalBlockEnabled ? DisBack : snap.PortalRunning ? OkBack : InfoBack);
            AddFeature("出站封堵", !snap.Settings.OutboundGuardEnabled ? "已关闭" : snap.Settings.TunEnabled ? "由 TUN 执行" : snap.OutboundRunning ? "运行中" : "待启动",
                !snap.Settings.OutboundGuardEnabled ? DisColor : snap.Settings.TunEnabled ? InfoColor : snap.OutboundRunning ? OkColor : InfoColor,
                !snap.Settings.OutboundGuardEnabled ? DisBack : snap.Settings.TunEnabled ? InfoBack : snap.OutboundRunning ? OkBack : InfoBack);
        }

        private void AddFeature(string name, string state, Brush color, Brush back)
        {
            Features.Add(new FeatureBadge { Name = name, State = state, Color = color, Back = back });
        }

        // ---- 启动 / 停止（后台执行，复刻 MainForm StartHotspotWorker / StopRuntimeComponents）----
        public void StartHotspot()
        {
            if (_opBusy) return;
            if (string.IsNullOrWhiteSpace(Ssid)) { StatusLine = "请输入网络名称 (SSID)。"; return; }
            if (Password == null || Password.Length < 8) { StatusLine = "密码长度必须至少 8 位。"; return; }
            _opBusy = true; CanStart = false; CanStop = false;
            string ssid = Ssid, pw = Password;
            StatusLine = "正在启动热点，请稍候...";
            Task.Run(delegate
            {
                var msgs = new List<string>();
                try
                {
                    var result = _manager.Start(null, ssid, pw);
                    msgs.Add(result.Message);
                    if (result.Success)
                    {
                        try
                        {
                            var s = ProxyConfigManager.Load();
                            if (s.AutoStartProxy)
                            {
                                msgs.Add(ProxyProcessManager.Start(ProxyConfigManager.DefaultConfigPath));
                            }
                            if (s.IPv6GuardEnabled)
                            {
                                var r = IPv6Guard.Start("block", 0); msgs.Add(r.Message);
                            }
                            if (s.PortalBlockEnabled)
                            {
                                var r = PortalGuard.Start(s.PortalPrimaryIP, s.PortalSecondaryIP, 0); msgs.Add(r.Message);
                            }
                            if (s.OutboundGuardEnabled && !s.TunEnabled)
                            {
                                var r = OutboundGuard.Start(s, 0); msgs.Add(r.Message);
                            }
                            if (s.MonitorEnabled && (s.MonitorTtl || s.MonitorDns))
                            {
                                var r = TrafficMonitor.Shared.Start(s); msgs.Add(r.Message);
                            }
                        }
                        catch (Exception ex) { msgs.Add("自动启动异常: " + ex.Message); }
                    }
                }
                catch (Exception ex) { msgs.Add("启动热点时发生异常: " + ex.Message); }
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate { StatusLine = string.Join("\n", msgs.ToArray()); _opBusy = false; Refresh(); }));
            });
        }

        public void StopHotspot()
        {
            if (_opBusy) return;
            _opBusy = true; CanStart = false; CanStop = false;
            StatusLine = "正在停止热点...";
            Task.Run(delegate
            {
                var msgs = new List<string>();
                try { var r = _manager.Stop(); msgs.Add(r.Success ? r.Message : "热点停止失败: " + r.Message); }
                catch (Exception ex) { msgs.Add("热点停止失败: " + ex.Message); }
                try { msgs.Add(ProxyProcessManager.Stop()); } catch (Exception ex) { msgs.Add("代理停止失败: " + ex.Message); }
                try { msgs.Add(IPv6Guard.Stop().Message); } catch (Exception ex) { msgs.Add("IPv6 封禁停止失败: " + ex.Message); }
                try { msgs.Add(PortalGuard.Stop().Message); } catch (Exception ex) { msgs.Add("Portal 封堵停止失败: " + ex.Message); }
                try { msgs.Add(OutboundGuard.Stop().Message); } catch (Exception ex) { msgs.Add("出站封堵停止失败: " + ex.Message); }
                try { msgs.Add(TrafficMonitor.Shared.Stop().Message); } catch (Exception ex) { msgs.Add("核心监控停止失败: " + ex.Message); }
                try { msgs.Add(DnsMonitor.Shared.Stop().Message); } catch (Exception ex) { msgs.Add("DNS 监控停止失败: " + ex.Message); }
                try { msgs.Add(NetworkNormalizer.Shared.Stop().Message); } catch (Exception ex) { msgs.Add("网络层归一化停止失败: " + ex.Message); }
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate { StatusLine = string.Join("\n", msgs.ToArray()); _opBusy = false; Refresh(); }));
            });
        }

        private class Snapshot
        {
            public HotspotStatus Status;
            public string Detail;
            public string Support;
            public ProxySettings Settings;
            public bool Admin;
            public bool ProxyRunning;
            public bool NetworkRunning;
            public string NetworkMessage;
            public bool MonitorRunning;
            public bool DnsRunning;
            public bool IPv6Running;
            public bool PortalRunning;
            public bool OutboundRunning;
        }
    }
}
