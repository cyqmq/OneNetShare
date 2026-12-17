using System;
using System.Collections.Generic;
using System.Collections.ObjectModel;
using System.ComponentModel;
using System.IO;
using System.Net.NetworkInformation;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Media;

namespace WifiHotspot
{
    // 网卡下拉项（包装 NetworkAdapterInfo 供 ComboBox 显示）
    public class AdapterItem
    {
        public IcsManager.NetworkAdapterInfo Adapter { get; private set; }
        public string Display { get; private set; }
        public AdapterItem(IcsManager.NetworkAdapterInfo a)
        {
            Adapter = a;
            Display = a.Name + "  [" + a.StatusText + "]";
        }
        public override string ToString() { return Display; }
    }

    // 热点配置页 ViewModel：SSID/密码/拓扑 + 网卡枚举 + 保存（ini，与 WinForms 版同路径同格式）
    public class ConfigViewModel : INotifyPropertyChanged
    {
        private readonly HotspotManager _manager = new HotspotManager();
        private readonly string _configPath;
        private string _savedAdapterId = "", _savedWirelessId = "", _savedTopology = "auto";
        private List<IcsManager.NetworkAdapterInfo> _all = new List<IcsManager.NetworkAdapterInfo>();
        private List<IcsManager.NetworkAdapterInfo> _wired = new List<IcsManager.NetworkAdapterInfo>();
        private List<IcsManager.NetworkAdapterInfo> _wireless = new List<IcsManager.NetworkAdapterInfo>();
        private volatile bool _busy;
        private bool _suppressTopology;

        public ObservableCollection<AdapterItem> UpstreamAdapters { get; } = new ObservableCollection<AdapterItem>();
        public ObservableCollection<AdapterItem> WirelessAdapters { get; } = new ObservableCollection<AdapterItem>();

        public ConfigViewModel()
        {
            _configPath = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "WifiHotspot", "config.ini");
            LoadConfig();
        }

        // ---- 编辑字段 ----
        private string _ssid; public string Ssid { get { return _ssid; } set { _ssid = value; OnPropertyChanged("Ssid"); } }
        private string _password; public string Password { get { return _password; } set { _password = value; OnPropertyChanged("Password"); } }
        private int _topologyIndex;
        public int TopologyIndex
        {
            get { return _topologyIndex; }
            set
            {
                _topologyIndex = value; OnPropertyChanged("TopologyIndex"); OnPropertyChanged("IsWiredMode");
                if (!_suppressTopology) RebuildUpstream();
            }
        }
        public bool IsWiredMode { get { return _topologyIndex == 1; } }
        private string _status = ""; public string Status { get { return _status; } set { _status = value; OnPropertyChanged("Status"); } }

        private AdapterItem _selectedUpstream; public AdapterItem SelectedUpstream { get { return _selectedUpstream; } set { _selectedUpstream = value; OnPropertyChanged("SelectedUpstream"); } }
        private AdapterItem _selectedWireless; public AdapterItem SelectedWireless { get { return _selectedWireless; } set { _selectedWireless = value; OnPropertyChanged("SelectedWireless"); } }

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
                        case "TopologyMode": _savedTopology = p[1]; break;
                        case "AdapterId": _savedAdapterId = p[1]; break;
                        case "WirelessAdapterId": _savedWirelessId = p[1]; break;
                    }
                }
            }
            catch { }
        }

        // ---- 网卡枚举（后台）----
        public void RefreshAdapters()
        {
            if (_busy) return;
            _busy = true;
            Status = "正在枚举网卡...";
            Task.Run(delegate
            {
                List<IcsManager.NetworkAdapterInfo> all, wired, wireless;
                try
                {
                    all = _manager.GetInternetAdapters() ?? new List<IcsManager.NetworkAdapterInfo>();
                    wired = new List<IcsManager.NetworkAdapterInfo>();
                    wireless = new List<IcsManager.NetworkAdapterInfo>();
                    foreach (var a in all)
                    {
                        if (a.InterfaceType == NetworkInterfaceType.Ethernet) wired.Add(a);
                        else if (a.InterfaceType == NetworkInterfaceType.Wireless80211) wireless.Add(a);
                    }
                }
                catch { all = new List<IcsManager.NetworkAdapterInfo>(); wired = new List<IcsManager.NetworkAdapterInfo>(); wireless = new List<IcsManager.NetworkAdapterInfo>(); }
                if (wired.Count == 0) wired.Add(new IcsManager.NetworkAdapterInfo { Name = "未检测到有线网卡", StatusText = "请先连接有线网络" });
                if (wireless.Count == 0) wireless.Add(new IcsManager.NetworkAdapterInfo { Name = "未检测到无线网卡", StatusText = "请启用无线网卡" });

                Application.Current.Dispatcher.BeginInvoke(new Action(delegate
                {
                    _all = all; _wired = wired; _wireless = wireless;
                    _suppressTopology = true;
                    TopologyIndex = _savedTopology == "wired-wifi" ? 1 : 0;
                    _suppressTopology = false;
                    RebuildUpstream();
                    Status = "网卡已刷新 (" + all.Count + " 个可用)";
                    _busy = false;
                }));
            });
        }

        private void RebuildUpstream()
        {
            var src = IsWiredMode ? _wired : _all;
            UpstreamAdapters.Clear();
            foreach (var a in src) UpstreamAdapters.Add(new AdapterItem(a));
            // 按保存 id 选中（有线模式回退到有线列表；auto 用共享适配器）
            string want = IsWiredMode ? _savedAdapterId : (_savedAdapterId.Length > 0 ? _savedAdapterId : "");
            int idx = -1;
            for (int i = 0; i < UpstreamAdapters.Count; i++)
                if (string.Equals(UpstreamAdapters[i].Adapter.Id, want, StringComparison.OrdinalIgnoreCase)) { idx = i; break; }
            SelectedUpstream = idx >= 0 ? UpstreamAdapters[idx] : (UpstreamAdapters.Count > 0 ? UpstreamAdapters[0] : null);

            WirelessAdapters.Clear();
            foreach (var a in _wireless) WirelessAdapters.Add(new AdapterItem(a));
            int wIdx = -1;
            for (int i = 0; i < WirelessAdapters.Count; i++)
                if (string.Equals(WirelessAdapters[i].Adapter.Id, _savedWirelessId, StringComparison.OrdinalIgnoreCase)) { wIdx = i; break; }
            SelectedWireless = wIdx >= 0 ? WirelessAdapters[wIdx] : (WirelessAdapters.Count > 0 ? WirelessAdapters[0] : null);
        }

        // ---- 保存（ini 同格式）----
        public void Save()
        {
            try
            {
                string dir = Path.GetDirectoryName(_configPath);
                if (!string.IsNullOrEmpty(dir) && !Directory.Exists(dir)) Directory.CreateDirectory(dir);
                string upstreamId = SelectedUpstream != null ? SelectedUpstream.Adapter.Id : "";
                string wirelessId = SelectedWireless != null ? SelectedWireless.Adapter.Id : "";
                string topology = IsWiredMode ? "wired-wifi" : "auto";
                var lines = new[]
                {
                    "# WifiHotspot 配置文件",
                    "SSID=" + Ssid,
                    "Password=" + (Password ?? ""),
                    "TopologyMode=" + topology,
                    "AdapterId=" + upstreamId,
                    "WirelessAdapterId=" + wirelessId
                };
                File.WriteAllLines(_configPath, lines, new System.Text.UTF8Encoding(true));
                _savedTopology = topology; _savedAdapterId = upstreamId; _savedWirelessId = wirelessId;
                Status = "配置已保存。";
            }
            catch (Exception ex) { Status = "保存失败: " + ex.Message; }
        }
    }
}
