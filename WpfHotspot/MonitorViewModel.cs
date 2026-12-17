using System;
using System.Collections.Generic;
using System.Collections.ObjectModel;
using System.ComponentModel;
using System.IO;
using System.Text;
using System.Threading.Tasks;
using System.Windows;

namespace WifiHotspot
{
    // 运行监控 ViewModel：探针日志（尾部 160 行）+ 模块状态胶囊 + 设备列表
    public class MonitorViewModel : INotifyPropertyChanged
    {
        private readonly HotspotManager _manager = new HotspotManager();
        private volatile bool _busy;

        private string _logText = ""; public string LogText { get { return _logText; } set { _logText = value; OnPropertyChanged("LogText"); } }
        private string _moduleStatus = "代理 — / 网络层 — / TTL — / DNS —"; public string ModuleStatus { get { return _moduleStatus; } set { _moduleStatus = value; OnPropertyChanged("ModuleStatus"); } }
        private string _hotspotStatus = "尚未获取热点状态"; public string HotspotStatus { get { return _hotspotStatus; } set { _hotspotStatus = value; OnPropertyChanged("HotspotStatus"); } }
        public ObservableCollection<string> Devices { get; } = new ObservableCollection<string>();

        public event PropertyChangedEventHandler PropertyChanged;
        private void OnPropertyChanged(string n) { var h = PropertyChanged; if (h != null) h(this, new PropertyChangedEventArgs(n)); }

        public void Refresh()
        {
            if (_busy) return;
            _busy = true;
            Task.Run(delegate
            {
                string log, module, status;
                List<string> clients = null;
                try { log = ReadLogTail(); }
                catch { log = LogText; }
                try { module = ModuleStatusText(); }
                catch { module = ModuleStatus; }
                try
                {
                    string detail;
                    WifiHotspot.HotspotStatus hs = _manager.GetStatus(out detail);
                    status = hs == WifiHotspot.HotspotStatus.Running ? "热点运行中 / " + detail : (string.IsNullOrEmpty(detail) ? "热点未运行" : detail);
                    if (hs == WifiHotspot.HotspotStatus.Running)
                    {
                        try { clients = _manager.GetConnectedClients(); } catch { }
                    }
                }
                catch { status = HotspotStatus; }
                try
                {
                    Application.Current.Dispatcher.BeginInvoke(new Action(delegate
                    {
                        if (log != null) LogText = log;
                        ModuleStatus = module;
                        HotspotStatus = status;
                        Devices.Clear();
                        if (clients != null)
                            foreach (var c in clients) Devices.Add(c);
                        _busy = false;
                    }));
                }
                catch { _busy = false; }
            });
        }

        // 复刻 RefreshMonitorLog：读探针日志尾部 12000 字节，显示最后 160 行
        private string ReadLogTail()
        {
            string path = ProxyProcessManager.ProbeLogPath;
            if (!File.Exists(path)) return "";
            using (var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite))
            {
                long start = Math.Max(0L, stream.Length - 12000L);
                stream.Seek(start, SeekOrigin.Begin);
                byte[] buffer = new byte[stream.Length - start];
                int read = 0;
                while (read < buffer.Length)
                {
                    int count = stream.Read(buffer, read, buffer.Length - read);
                    if (count == 0) break;
                    read += count;
                }
                string text = Encoding.UTF8.GetString(buffer, 0, read);
                string[] lines = text.Split(new[] { "\r\n", "\n" }, StringSplitOptions.RemoveEmptyEntries);
                int from = Math.Max(0, lines.Length - 160);
                return string.Join(Environment.NewLine, lines, from, lines.Length - from);
            }
        }

        // 复刻 ModuleStatusText
        private static string ModuleStatusText()
        {
            string proxy = ProxyProcessManager.IsRunning() ? "运行" : "未运行";
            string network;
            if (NetworkNormalizer.Shared.IsRunning)
                network = "运行";
            else
            {
                string message = NetworkNormalizer.Shared.LastMessage ?? string.Empty;
                if (message.Contains("未启用")) network = "未运行(未启用)";
                else if (message.Contains("WinDivert")) network = "未运行(缺 WinDivert 文件)";
                else if (message.Contains("管理员")) network = "未运行(需管理员)";
                else if (message.Contains("初始化失败")) network = "未运行(初始化失败)";
                else network = "未运行";
            }
            string monitor = TrafficMonitor.Shared.IsRunning ? "TTL监控运行" : "TTL监控未运行";
            string dns = DnsMonitor.Shared.IsRunning ? "DNS监控运行" : "DNS监控未运行";
            return proxy + " / " + network + " / " + monitor + " / " + dns;
        }
    }
}
