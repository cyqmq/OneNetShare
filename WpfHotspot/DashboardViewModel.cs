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
    // 功能状态胶囊（功能名 + 副说明 + 状态文字 + 语义色）
    public class FeatureBadge
    {
        public string Name { get; set; }
        public string Subtitle { get; set; }
        public string State { get; set; }
        public Brush Color { get; set; }
        public Brush Back { get; set; }
    }

    // 设备胶囊（IP 加粗 + MAC 弱化大写 + 完整文本 Tooltip）
    public class DeviceInfo
    {
        public string IP { get; set; }
        public string Mac { get; set; }
        public string Tooltip { get; set; }
    }

    // 仪表盘 ViewModel：复刻 WinForms MainForm 状态收集 / 启动 / 停止核心逻辑。
    // 视觉：Bento 极简 Hero（左上小胶囊 + 超大主状态 + 右侧图标）+ 顶栏胶囊 + 4 列功能网格 + 设备摘要。
    public class DashboardViewModel : INotifyPropertyChanged
    {
        // Tonal 低饱和语义色
        private static readonly Brush OkColor = B("#7FD8C0"), OkBack = B("#162E29");        // 正常 柔绿
        private static readonly Brush InfoColor = B("#BFD6FF"), InfoBack = B("#1E3A5C");    // 待启动 浅冰蓝
        private static readonly Brush WarnColor = B("#D4B56A"), WarnBack = B("#2C2514");    // 未运行 低饱和琥珀
        private static readonly Brush DisColor = B("#94A3B8"), DisBack = B("#1E293B");      // 已关闭 灰蓝
        private static readonly Brush ErrColor = B("#FFB4AB"), ErrBack = B("#4A1F1C");      // 异常 柔红（仅真正故障）
        private static readonly Brush HeroDark = B("#142D4C");

        private readonly HotspotManager _manager = new HotspotManager();
        private readonly string _configPath;
        private volatile bool _refreshBusy;
        private volatile bool _opBusy;
        private bool _companionSyncDone;
        private int _lastClientCount;

        // 热点配置页（共享 SSID/网卡选择）；由 MainWindow 注入
        public ConfigViewModel Config { get; set; }

        public ObservableCollection<FeatureBadge> Features { get; } = new ObservableCollection<FeatureBadge>();
        public ObservableCollection<DeviceInfo> Devices { get; } = new ObservableCollection<DeviceInfo>();

        public DashboardViewModel()
        {
            _configPath = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "WifiHotspot", "config.ini");
            LoadConfig();
        }

        private static Brush B(string hex) { return new SolidColorBrush((Color)ColorConverter.ConvertFromString(hex)); }

        // ---- 配置 ----
        private string _ssid; public string Ssid { get { return _ssid; } private set { _ssid = value; OnPropertyChanged("Ssid"); } }
        public string Password { get; private set; }
        private string _topology = "自动"; public string Topology { get { return _topology; } private set { _topology = value; OnPropertyChanged("Topology"); } }

        // ---- Hero（极简）----
        private string _heroChip = "承载网络未配置"; public string HeroChip { get { return _heroChip; } set { _heroChip = value; OnPropertyChanged("HeroChip"); } }
        private string _heroMain = "待配置"; public string HeroMain { get { return _heroMain; } set { _heroMain = value; OnPropertyChanged("HeroMain"); } }
        private string _heroMode = "自动"; public string HeroMode { get { return _heroMode; } set { _heroMode = value; OnPropertyChanged("HeroMode"); } }
        private string _heroSsid = "SSID 未设置"; public string HeroSsid { get { return _heroSsid; } set { _heroSsid = value; OnPropertyChanged("HeroSsid"); } }
        private string _heroClients = "0 台设备"; public string HeroClients { get { return _heroClients; } set { _heroClients = value; OnPropertyChanged("HeroClients"); } }
        private bool _heroRunning; public bool HeroRunning { get { return _heroRunning; } set { _heroRunning = value; OnPropertyChanged("HeroRunning"); OnPropertyChanged("HeroWaiting"); } }
        public bool HeroWaiting { get { return !_heroRunning; } }
        private Brush _heroIconColor = DisColor; public Brush HeroIconColor { get { return _heroIconColor; } set { _heroIconColor = value; OnPropertyChanged("HeroIconColor"); } }

        // ---- 顶栏胶囊 ----
        private string _adminChip = "检查中"; public string AdminChip { get { return _adminChip; } set { _adminChip = value; OnPropertyChanged("AdminChip"); } }
        private string _proxyChip = "代理 —"; public string ProxyChip { get { return _proxyChip; } set { _proxyChip = value; OnPropertyChanged("ProxyChip"); } }
        private string _monitorChip = "监控 —"; public string MonitorChip { get { return _monitorChip; } set { _monitorChip = value; OnPropertyChanged("MonitorChip"); } }
        private string _lastRefresh = "—"; public string LastRefresh { get { return _lastRefresh; } set { _lastRefresh = value; OnPropertyChanged("LastRefresh"); } }

        // ---- 状态行 / 按钮 ----
        private string _statusLine = ""; public string StatusLine { get { return _statusLine; } set { _statusLine = value; OnPropertyChanged("StatusLine"); OnPropertyChanged("HasStatus"); } }
        public bool HasStatus { get { return !string.IsNullOrWhiteSpace(_statusLine); } }
        private string _deviceSubtitle = "自动发现客户端中"; public string DeviceSubtitle { get { return _deviceSubtitle; } set { _deviceSubtitle = value; OnPropertyChanged("DeviceSubtitle"); } }
        private bool _canStart; public bool CanStart { get { return _canStart; } set { _canStart = value; OnPropertyChanged("CanStart"); } }
        private bool _canStop; public bool CanStop { get { return _canStop; } set { _canStop = value; OnPropertyChanged("CanStop"); } }

        // ---- 错误卡（紧凑 Tonal，不再裸放多行日志）----
        private bool _hasError; public bool HasError { get { return _hasError; } set { _hasError = value; OnPropertyChanged("HasError"); OnPropertyChanged("HeroError"); } }
        private string _errorTitle = ""; public string ErrorTitle { get { return _errorTitle; } set { _errorTitle = value; OnPropertyChanged("ErrorTitle"); } }
        private string _errorSummary = ""; public string ErrorSummary { get { return _errorSummary; } set { _errorSummary = value; OnPropertyChanged("ErrorSummary"); } }
        private string _errorDetail = ""; public string ErrorDetail { get { return _errorDetail; } set { _errorDetail = value; OnPropertyChanged("ErrorDetail"); } }
        // Hero 是否处于错误态（供胶囊/图标切换）
        public bool HeroError { get { return _hasError; } }

        // 设置错误（标题 + 完整日志），摘要取第一非空有意义的行
        private void SetError(string title, string fullText)
        {
            ErrorTitle = string.IsNullOrEmpty(title) ? "操作失败" : title;
            ErrorDetail = fullText ?? "";
            ErrorSummary = Summarize(fullText);
            HasError = true;
        }
        private void ClearError()
        {
            HasError = false; ErrorTitle = ""; ErrorSummary = ""; ErrorDetail = "";
        }
        private static string Summarize(string fullText)
        {
            if (string.IsNullOrWhiteSpace(fullText)) return "发生异常，请展开查看详情。";
            foreach (string raw in fullText.Split(new[] { "\r\n", "\n", "\r" }, StringSplitOptions.RemoveEmptyEntries))
            {
                string line = raw.Trim();
                if (line.Length == 0) continue;
                if (line.Replace("-", "").Length == 0) continue;      // 跳过 ASCII 虚线
                if (line.StartsWith("---") || line.StartsWith("==")) continue;
                return line.Length > 96 ? line.Substring(0, 96) + "…" : line;
            }
            return "发生异常，请展开查看详情。";
        }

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
                        case "TopologyMode": Topology = p[1] == "wired" ? "有线入口" : "自动"; break;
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
                    if (snap.Status == HotspotStatus.Running)
                    {
                        try { snap.Clients = _manager.GetConnectedClients(); } catch { snap.Clients = null; }
                    }
                }
                catch
                {
                    snap.Status = HotspotStatus.Error;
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
            bool transitioning = snap.Status == HotspotStatus.Starting || snap.Status == HotspotStatus.Stopping;
            bool configured = !string.IsNullOrWhiteSpace(Ssid) && Password != null && Password.Length >= 8;

            // 配套模块自动同步：热点运行中但配套模块未运行（外部/遗留热点，或程序启动时漏启）
            // → 每个运行会话只补启动一次，避免每 2 秒轮询重复尝试。
            if (!running) _companionSyncDone = false;
            else if (!_companionSyncDone) { _companionSyncDone = true; SyncCompanions(); }

            // Hero 主状态（仅真正故障用异常；其余统一待配置/待启动/状态未知/运行中）
            // 启动/停止失败时优先同步为「启动失败」错误态（不再停留在状态未知）
            string main, chip;
            if (running) { main = "运行中"; chip = "热点运行中"; if (HasError) ClearError(); }
            else if (transitioning) { main = "状态切换中"; chip = "正在启动 / 停止"; }
            else if (HasError) { main = "启动失败"; chip = ErrorTitle; }
            else if (snap.Status == HotspotStatus.Unsupported) { main = "不支持"; chip = "系统不支持承载网络"; }
            else if (snap.Status == HotspotStatus.Error) { main = "状态未知"; chip = "状态检测未就绪"; }
            else if (configured) { main = "待启动"; chip = "承载网络已配置"; }
            else { main = "待配置"; chip = "承载网络未配置"; }

            HeroChip = chip;
            HeroMain = main;
            HeroMode = Topology;
            HeroSsid = string.IsNullOrWhiteSpace(Ssid) ? "SSID 未设置" : Ssid;
            HeroRunning = running;
            HeroIconColor = running ? OkColor : HasError ? ErrColor : snap.Status == HotspotStatus.Error ? WarnColor : DisColor;

            var clientList = FilterClients(snap.Clients);
            int clients = clientList.Count;
            HeroClients = clients.ToString() + " 台设备";
            _lastClientCount = clients;
            DeviceSubtitle = running ? "已连接 " + clients + " 台客户端" : "自动发现客户端中";

            AdminChip = snap.Admin ? "管理员已获取" : "需管理员";
            ProxyChip = snap.ProxyRunning ? "代理 运行中" : snap.Settings.Enabled ? "代理 待启动" : "代理 已关闭";
            MonitorChip = snap.MonitorRunning ? "监控 运行中" : snap.Settings.MonitorEnabled ? "监控 待启动" : "监控 已关闭";
            LastRefresh = "刷新 " + DateTime.Now.ToString("HH:mm:ss");
            CanStart = snap.Admin && !running && !transitioning;
            CanStop = snap.Admin && running;

            // 功能状态（4 列网格，副说明 + 语义色）
            Features.Clear();
            AddFeature("代理", "代理服务", snap.ProxyRunning ? "运行中" : snap.Settings.Enabled ? "待启动" : "已关闭",
                snap.ProxyRunning ? OkColor : snap.Settings.Enabled ? InfoColor : DisColor,
                snap.ProxyRunning ? OkBack : snap.Settings.Enabled ? InfoBack : DisBack);
            AddFeature("Header 画像", "HTTP Header 指纹统一",
                !snap.Settings.Headers ? "已关闭" : snap.ProxyRunning ? "运行中" : "待启动",
                !snap.Settings.Headers ? DisColor : snap.ProxyRunning ? OkColor : InfoColor,
                !snap.Settings.Headers ? DisBack : snap.ProxyRunning ? OkBack : InfoBack);
            string netState;
            string netMsg = snap.NetworkMessage ?? string.Empty;
            if (snap.NetworkRunning) netState = "运行中";
            else if (netMsg.Contains("未启用")) netState = "已关闭";
            else if (netMsg.Contains("WinDivert")) netState = "缺 WinDivert";
            else if (netMsg.Contains("管理员")) netState = "需管理员";
            else netState = snap.Settings.NetworkEnabled ? "未运行" : "已关闭";
            AddFeature("网络层", "转发归一化", netState, netState == "运行中" ? OkColor : netState == "已关闭" ? DisColor : WarnColor,
                netState == "运行中" ? OkBack : netState == "已关闭" ? DisBack : WarnBack);
            bool ttlOff = !snap.Settings.MonitorEnabled || !snap.Settings.MonitorTtl;
            AddFeature("TTL 监控", "TTL 校验", snap.MonitorRunning ? "运行中" : ttlOff ? "已关闭" : "未运行",
                snap.MonitorRunning ? OkColor : ttlOff ? DisColor : WarnColor,
                snap.MonitorRunning ? OkBack : ttlOff ? DisBack : WarnBack);
            bool dnsOff = !snap.Settings.MonitorEnabled || !snap.Settings.MonitorDns;
            AddFeature("DNS 监控", "DNS 校验", snap.DnsRunning ? "运行中" : dnsOff ? "已关闭" : "未运行",
                snap.DnsRunning ? OkColor : dnsOff ? DisColor : WarnColor,
                snap.DnsRunning ? OkBack : dnsOff ? DisBack : WarnBack);
            AddFeature("IPv6 封禁", "IPv6 转发封禁", !snap.Settings.IPv6GuardEnabled ? "已关闭" : snap.IPv6Running ? "运行中" : "待启动",
                !snap.Settings.IPv6GuardEnabled ? DisColor : snap.IPv6Running ? OkColor : InfoColor,
                !snap.Settings.IPv6GuardEnabled ? DisBack : snap.IPv6Running ? OkBack : InfoBack);
            bool portalNoCfg = string.IsNullOrWhiteSpace(snap.Settings.PortalPrimaryIP) && string.IsNullOrWhiteSpace(snap.Settings.PortalSecondaryIP);
            AddFeature("Portal 封堵", "门户 IP 封堵",
                !snap.Settings.PortalBlockEnabled ? "已关闭" : portalNoCfg ? "未配置" : snap.PortalRunning ? "运行中" : "待启动",
                !snap.Settings.PortalBlockEnabled ? DisColor : portalNoCfg ? WarnColor : snap.PortalRunning ? OkColor : InfoColor,
                !snap.Settings.PortalBlockEnabled ? DisBack : portalNoCfg ? WarnBack : snap.PortalRunning ? OkBack : InfoBack);
            AddFeature("出站封堵", "出站连接封堵", !snap.Settings.OutboundGuardEnabled ? "已关闭" : snap.Settings.TunEnabled ? "由 TUN 执行" : snap.OutboundRunning ? "运行中" : "待启动",
                !snap.Settings.OutboundGuardEnabled ? DisColor : snap.Settings.TunEnabled ? InfoColor : snap.OutboundRunning ? OkColor : InfoColor,
                !snap.Settings.OutboundGuardEnabled ? DisBack : snap.Settings.TunEnabled ? InfoBack : snap.OutboundRunning ? OkBack : InfoBack);

            // 设备摘要（过滤广播/组播地址，IP 加粗 + MAC 弱化大写）
            Devices.Clear();
            foreach (var c in clientList) Devices.Add(ToDevice(c));
        }

        private void AddFeature(string name, string subtitle, string state, Brush color, Brush back)
        {
            Features.Add(new FeatureBadge { Name = name, Subtitle = subtitle, State = state, Color = color, Back = back });
        }

        // ---- 启动 / 停止（后台执行，复刻 MainForm StartHotspotWorker / StopRuntimeComponents）----
        public void StartHotspot()
        {
            if (_opBusy) return;
            if (string.IsNullOrWhiteSpace(Ssid)) { StatusLine = "请输入网络名称 (SSID)。"; return; }
            if (Password == null || Password.Length < 8) { StatusLine = "密码长度必须至少 8 位。"; return; }
            _opBusy = true; CanStart = false; CanStop = false;
            string ssid = Ssid, pw = Password;
            // 从配置页读取网卡/拓扑（注入则用之，否则默认）
            ConfigViewModel cfg = Config;
            IcsManager.NetworkAdapterInfo upstream = null, wireless = null;
            bool wired = cfg != null && cfg.IsWiredMode;
            if (cfg != null)
            {
                if (cfg.SelectedUpstream != null) upstream = cfg.SelectedUpstream.Adapter;
                if (cfg.SelectedWireless != null) wireless = cfg.SelectedWireless.Adapter;
            }
            StatusLine = "正在启动热点，请稍候...";
            Task.Run(delegate
            {
                var msgs = new List<string>();
                bool ok = false;
                bool proxyStarted = false;
                try
                {
                    var s = ProxyConfigManager.Load();
                    // ① 先起代理（手机连上热点即可用，避免连接后等待/无网空窗）
                    if (s.AutoStartProxy && !ProxyProcessManager.IsRunning())
                    {
                        msgs.Add("代理: " + ProxyProcessManager.Start(ProxyConfigManager.DefaultConfigPath));
                        proxyStarted = ProxyProcessManager.IsRunning();
                    }
                    // ② 再起热点
                    var result = wired ? _manager.StartWiredWifi(upstream, wireless, ssid, pw)
                                       : _manager.Start(upstream, ssid, pw);
                    ok = result.Success;
                    if (result.Success)
                    {
                        msgs.Add(Summarize(result.Message));
                        try
                        {
                            // ③ 配套模块（网络层归一化 / IPv6 / Portal / 出站 / 监控）
                            if (s.NetworkEnabled && !s.TunEnabled && !wired)
                            { var r = WifiHotspot.NetworkNormalizer.Shared.Start(s); msgs.Add(r.Message); }
                            if (s.IPv6GuardEnabled) { var r = IPv6Guard.Start("block", 0); msgs.Add(r.Message); }
                            if (s.PortalBlockEnabled) { var r = PortalGuard.Start(s.PortalPrimaryIP, s.PortalSecondaryIP, 0); msgs.Add(r.Message); }
                            if (s.OutboundGuardEnabled && !s.TunEnabled) { var r = OutboundGuard.Start(s, 0); msgs.Add(r.Message); }
                            if (s.MonitorEnabled && (s.MonitorTtl || s.MonitorDns)) { var r = TrafficMonitor.Shared.Start(s); msgs.Add(r.Message); }
                        }
                        catch (Exception ex) { msgs.Add("自动启动异常: " + ex.Message); }
                    }
                    else
                    {
                        // 热点启动失败：回滚刚起的代理，避免遗留孤立进程
                        if (proxyStarted) { try { ProxyProcessManager.Stop(); } catch { } }
                        SetError("热点启动失败", result.Message);
                    }
                }
                catch (Exception ex)
                {
                    SetError("热点启动失败", "启动热点时发生异常: " + ex.Message);
                }
                string summary = ok && msgs.Count > 0 ? msgs[0] : (ok ? "热点已启动。" : "启动失败，详情见错误卡。");
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate { StatusLine = summary; _opBusy = false; Refresh(); }));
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
                bool ok = false;
                try { var r = _manager.Stop(); ok = r.Success; if (ok) msgs.Add(Summarize(r.Message)); else SetError("停止热点失败", r.Message); }
                catch (Exception ex) { SetError("停止热点失败", "热点停止失败: " + ex.Message); }
                try { msgs.Add(ProxyProcessManager.Stop()); } catch (Exception ex) { msgs.Add("代理停止失败: " + ex.Message); }
                try { msgs.Add(IPv6Guard.Stop().Message); } catch (Exception ex) { msgs.Add("IPv6 封禁停止失败: " + ex.Message); }
                try { msgs.Add(PortalGuard.Stop().Message); } catch (Exception ex) { msgs.Add("Portal 封堵停止失败: " + ex.Message); }
                try { msgs.Add(OutboundGuard.Stop().Message); } catch (Exception ex) { msgs.Add("出站封堵停止失败: " + ex.Message); }
                try { msgs.Add(TrafficMonitor.Shared.Stop().Message); } catch (Exception ex) { msgs.Add("核心监控停止失败: " + ex.Message); }
                try { msgs.Add(DnsMonitor.Shared.Stop().Message); } catch (Exception ex) { msgs.Add("DNS 监控停止失败: " + ex.Message); }
                try { msgs.Add(NetworkNormalizer.Shared.Stop().Message); } catch (Exception ex) { msgs.Add("网络层归一化停止失败: " + ex.Message); }
                string summary = ok ? "热点已停止。" : "停止失败，详情见错误卡。";
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate { StatusLine = summary; _opBusy = false; Refresh(); }));
            });
        }

        // ---- 配套模块自动同步（热点运行中但模块缺失时补启动）----
        private void SyncCompanions()
        {
            Task.Run(delegate
            {
                try
                {
                    ProxySettings s = ProxyConfigManager.Load();
                    bool wired = Config != null && Config.IsWiredMode;
                    var msgs = new List<string>();
                    bool wantNetwork = s.NetworkEnabled && !s.TunEnabled && !wired;
                    if (wantNetwork && !WifiHotspot.NetworkNormalizer.Shared.IsRunning)
                        msgs.Add(WifiHotspot.NetworkNormalizer.Shared.Start(s).Message);
                    bool wantMonitor = s.MonitorEnabled && (s.MonitorTtl || s.MonitorDns);
                    if (wantMonitor && !WifiHotspot.TrafficMonitor.Shared.IsRunning)
                        msgs.Add(WifiHotspot.TrafficMonitor.Shared.Start(s).Message);
                    if (s.IPv6GuardEnabled && !WifiHotspot.IPv6Guard.IsRunning)
                    {
                        if (ProxyDiagnostics.FindHotspotGlobalIPv6().Count > 0)
                            msgs.Add(WifiHotspot.IPv6Guard.Start(s.IPv6Policy, ResolveHotspotInterfaceIndex()).Message);
                        else
                            msgs.Add("未检测到公网 IPv6，IPv6 封禁按设计暂不启用。");
                    }
                    if (s.PortalBlockEnabled && !WifiHotspot.PortalGuard.IsRunning)
                    {
                        if (string.IsNullOrWhiteSpace(s.PortalPrimaryIP) && string.IsNullOrWhiteSpace(s.PortalSecondaryIP))
                            msgs.Add("Portal 封堵已开启但未配置主/备 IP，请在高级代理设置中填写。");
                        else
                            msgs.Add(WifiHotspot.PortalGuard.Start(s.PortalPrimaryIP, s.PortalSecondaryIP, ResolveHotspotInterfaceIndex()).Message);
                    }
                    if (s.OutboundGuardEnabled && !WifiHotspot.OutboundGuard.IsRunning)
                    {
                        if (s.TunEnabled)
                            msgs.Add("全局 TUN 模式由代理层执行出站封堵。");
                        else
                            msgs.Add(WifiHotspot.OutboundGuard.Start(s, ResolveHotspotInterfaceIndex()).Message);
                    }
                    if (msgs.Count > 0)
                        Application.Current.Dispatcher.BeginInvoke(new Action(delegate { StatusLine = string.Join(" · ", msgs.ToArray()); Refresh(); }));
                }
                catch (Exception ex)
                {
                    Application.Current.Dispatcher.BeginInvoke(new Action(delegate { StatusLine = "配套模块同步失败: " + ex.Message; }));
                }
            });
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

        // 过滤子网广播/组播（如 192.168.137.255 ff-ff-ff-ff-ff-ff），只保留真实客户端
        private static List<string> FilterClients(List<string> clients)
        {
            var result = new List<string>();
            if (clients == null) return result;
            foreach (var c in clients)
            {
                var p = (c ?? "").Split(new[] { ' ', '\t' }, StringSplitOptions.RemoveEmptyEntries);
                string ip = p.Length > 0 ? p[0] : "";
                string mac = p.Length > 1 ? p[1] : "";
                if (IsBroadcastOrMulticast(ip, mac)) continue;
                result.Add(c);
            }
            return result;
        }
        private static bool IsBroadcastOrMulticast(string ip, string mac)
        {
            if (mac != null && mac.Replace("-", "").Replace(":", "").Equals("ffffffffffff", StringComparison.OrdinalIgnoreCase)) return true;
            if (string.IsNullOrEmpty(ip)) return false;
            if (ip.EndsWith(".255")) return true;             // IPv4 子网广播
            if (ip.StartsWith("224.") || ip.StartsWith("239.")) return true; // IPv4 组播
            return false;
        }
        private static DeviceInfo ToDevice(string raw)
        {
            var p = (raw ?? "").Split(new[] { ' ', '\t' }, StringSplitOptions.RemoveEmptyEntries);
            string ip = p.Length > 0 ? p[0] : "";
            string mac = p.Length > 1 ? p[1].ToUpperInvariant() : "";
            return new DeviceInfo { IP = ip, Mac = mac, Tooltip = (ip + "  " + mac).Trim() };
        }

        private class Snapshot
        {
            public HotspotStatus Status;
            public string Detail;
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
            public List<string> Clients;
        }
    }
}
