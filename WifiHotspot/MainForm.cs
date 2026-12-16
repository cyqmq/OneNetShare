using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Drawing;
using System.IO;
using System.Net.NetworkInformation;
using System.Text;
using System.Threading;
using System.Windows.Forms;

namespace WifiHotspot
{
    public partial class MainForm : Form
    {
        private readonly HotspotManager _manager = new HotspotManager();
        private List<IcsManager.NetworkAdapterInfo> _adapters;
        private List<IcsManager.NetworkAdapterInfo> _adapterSource;
        private List<IcsManager.NetworkAdapterInfo> _wiredAdapters;
        private List<IcsManager.NetworkAdapterInfo> _wirelessAdapters;
        private string _configPath;
        private string _savedAdapterId;
        private string _savedTopologyMode = "auto";
        private string _savedWirelessAdapterId;
        private string _lastClientsKey;
        private string _lastDashboardClientsKey;
        private int _statusBusy;
        private int _clientsBusy;
        private int _adaptersBusy;
        private int _diagnosisBusy;
        private int _hotspotOperationBusy;
        private int _environmentBusy;
        private bool _applyingAdapters;
        private bool _shuttingDown;
        private StatusSnapshot _latestSnapshot;
        private ProxySettingsForm _proxyForm;
        private HotspotDiagnosis _environmentDiagnosis;
        private DateTime _lastStatusRefresh;

        private enum FeatureHealth
        {
            Ok,
            Warning,
            Error,
            Disabled,
            Info
        }

        private class AdapterSnapshot
        {
            public List<IcsManager.NetworkAdapterInfo> Adapters;
            public List<IcsManager.NetworkAdapterInfo> WiredAdapters;
            public List<IcsManager.NetworkAdapterInfo> WirelessAdapters;
        }

        private class StatusSnapshot
        {
            public HotspotStatus Status;
            public string Detail;
            public string Support;
            public string Text;
            public Color Color;
            public bool StartEnabled;
            public bool StopEnabled;
            public bool Running;
            public bool ClearClients;
            public bool Admin;
            public bool ProxyRunning;
            public bool NetworkRunning;
            public bool MonitorRunning;
            public bool DnsRunning;
            public bool IPv6Running;
            public bool PortalRunning;
            public bool OutboundRunning;
            public string NetworkMessage;
            public ProxySettings Settings;
            public List<string> Clients;
        }

        public MainForm()
        {
            InitializeComponent();
            DarkenRecursive(this);
            _configPath = Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData),
                "WifiHotspot", "config.ini");
        }

        private void MainForm_Load(object sender, EventArgs e)
        {
            if (!HotspotManager.IsAdministrator())
            {
                lblStatus.ForeColor = Theme.Err;
                lblStatus.Text = "警告：当前不是管理员权限，热点功能无法正常工作。\n请右键程序 → 以管理员身份运行。";
                SetHotspotButtons(false, false);
            }

            LoadConfig();
            WireDashboardClicks();
            RequestAdaptersRefresh();
            LoadFeatureSwitches();
            StartNetworkNormalizer();
            StartTrafficMonitorIfNeeded();
            CheckSupportAndStatus();
            RefreshMonitorLog();
            ShowPage(pageDashboard, navDashboard, "仪表盘", "一眼查看热点、代理、监控和异常");
            timerStatus.Start();
            timerMonitor.Start();
        }

        private void LoadConfig()
        {
            try
            {
                if (!File.Exists(_configPath)) return;
                string content = HotspotManager.DecodeText(File.ReadAllBytes(_configPath));
                foreach (string line in content.Split(new[] { "\r\n", "\n", "\r" }, StringSplitOptions.None))
                {
                    if (string.IsNullOrWhiteSpace(line) || line.StartsWith("#")) continue;
                    string[] parts = line.Split(new[] { '=' }, 2);
                    if (parts.Length != 2) continue;

                    switch (parts[0].Trim())
                    {
                        case "SSID": txtSsid.Text = parts[1]; break;
                        case "Password": txtPassword.Text = parts[1]; break;
                        case "AdapterId": _savedAdapterId = parts[1]; break;
                        case "TopologyMode": _savedTopologyMode = parts[1]; break;
                        case "WirelessAdapterId": _savedWirelessAdapterId = parts[1]; break;
                    }
                }
            }
            catch
            {
                // ignore config load errors
            }
        }

        private void SaveConfig()
        {
            try
            {
                string dir = Path.GetDirectoryName(_configPath);
                if (!Directory.Exists(dir)) Directory.CreateDirectory(dir);

                string upstreamId = string.Empty;
                if (cmbAdapter.SelectedIndex >= 0 && cmbAdapter.SelectedIndex < _adapterSource.Count)
                    upstreamId = _adapterSource[cmbAdapter.SelectedIndex].Id;
                string wirelessId = string.Empty;
                if (cmbWirelessAdapter.SelectedIndex >= 0 && cmbWirelessAdapter.SelectedIndex < _wirelessAdapters.Count)
                    wirelessId = _wirelessAdapters[cmbWirelessAdapter.SelectedIndex].Id;

                var lines = new[]
                {
                    "# WifiHotspot 配置文件",
                    "SSID=" + txtSsid.Text,
                    "Password=" + txtPassword.Text,
                    "TopologyMode=" + TopologyMode(),
                    "AdapterId=" + upstreamId,
                    "WirelessAdapterId=" + wirelessId
                };
                File.WriteAllLines(_configPath, lines, new UTF8Encoding(true));
                MessageBox.Show("设置已保存。", "提示", MessageBoxButtons.OK, MessageBoxIcon.Information);
            }
            catch (Exception ex)
            {
                MessageBox.Show("保存设置失败: " + ex.Message, "错误", MessageBoxButtons.OK, MessageBoxIcon.Error);
            }
        }

        private void RequestAdaptersRefresh()
        {
            if (_shuttingDown || IsDisposed) return;
            if (Interlocked.Exchange(ref _adaptersBusy, 1) != 0) return;
            ThreadPool.QueueUserWorkItem(delegate(object state)
            {
                AdapterSnapshot snapshot = null;
                try
                {
                    var adapters = _manager.GetInternetAdapters() ?? new List<IcsManager.NetworkAdapterInfo>();
                    var wired = new List<IcsManager.NetworkAdapterInfo>();
                    var wireless = new List<IcsManager.NetworkAdapterInfo>();
                    foreach (var adapter in adapters)
                    {
                        if (adapter.InterfaceType == NetworkInterfaceType.Ethernet)
                            wired.Add(adapter);
                        else if (adapter.InterfaceType == NetworkInterfaceType.Wireless80211)
                            wireless.Add(adapter);
                    }
                    if (wired.Count == 0)
                        wired.Add(new IcsManager.NetworkAdapterInfo { Name = "未检测到有线网卡", StatusText = "请先连接有线网络" });
                    if (wireless.Count == 0)
                        wireless.Add(new IcsManager.NetworkAdapterInfo { Name = "未检测到无线网卡", StatusText = "请启用无线网卡" });
                    snapshot = new AdapterSnapshot
                    {
                        Adapters = adapters,
                        WiredAdapters = wired,
                        WirelessAdapters = wireless
                    };
                }
                catch
                {
                    snapshot = new AdapterSnapshot
                    {
                        Adapters = new List<IcsManager.NetworkAdapterInfo>(),
                        WiredAdapters = new List<IcsManager.NetworkAdapterInfo> { new IcsManager.NetworkAdapterInfo { Name = "未检测到有线网卡", StatusText = "检测失败" } },
                        WirelessAdapters = new List<IcsManager.NetworkAdapterInfo> { new IcsManager.NetworkAdapterInfo { Name = "未检测到无线网卡", StatusText = "检测失败" } }
                    };
                }
                try
                {
                    BeginInvoke(new Action(() => ApplyAdapters(snapshot)));
                }
                catch { }
                finally
                {
                    Interlocked.Exchange(ref _adaptersBusy, 0);
                }
            });
        }

        private void ApplyAdapters(AdapterSnapshot snapshot)
        {
            if (_shuttingDown || snapshot == null || IsDisposed) return;
            _applyingAdapters = true;
            try
            {
                _adapters = snapshot.Adapters;
                _wiredAdapters = snapshot.WiredAdapters;
                _wirelessAdapters = snapshot.WirelessAdapters;
                SetTopologyCombo(_savedTopologyMode);
                _adapterSource = IsWiredWifiMode() ? _wiredAdapters : _adapters;
                FillAdapterCombo(cmbAdapter, _adapterSource, _savedAdapterId);
                FillAdapterCombo(cmbWirelessAdapter, _wirelessAdapters, _savedWirelessAdapterId);
                UpdateTopologyUi();
            }
            finally
            {
                _applyingAdapters = false;
            }
        }

        private static void FillAdapterCombo(ComboBox combo, List<IcsManager.NetworkAdapterInfo> adapters, string savedId)
        {
            combo.Items.Clear();
            int selectedIndex = -1;
            for (int i = 0; i < adapters.Count; i++)
            {
                var adapter = adapters[i];
                combo.Items.Add(adapter.ToString());
                if (!string.IsNullOrEmpty(savedId) &&
                    string.Equals(adapter.Id, savedId, StringComparison.OrdinalIgnoreCase))
                    selectedIndex = i;
            }
            combo.SelectedIndex = selectedIndex >= 0 ? selectedIndex : (combo.Items.Count > 0 ? 0 : -1);
        }

        private bool IsWiredWifiMode()
        {
            return TopologyMode() == "wired-wifi";
        }

        private string TopologyText()
        {
            return IsWiredWifiMode() ? "有线入口 → 无线热点" : "自动（当前行为）";
        }

        private string TopologyMode()
        {
            string text = cmbTopology != null && cmbTopology.SelectedIndex >= 0
                ? cmbTopology.SelectedItem.ToString()
                : string.Empty;
            return text.Contains("有线") ? "wired-wifi" : "auto";
        }

        private void SetTopologyCombo(string mode)
        {
            string wanted = string.Equals(mode, "wired-wifi", StringComparison.OrdinalIgnoreCase)
                ? "有线入口 → 无线热点"
                : "自动（当前行为）";
            for (int i = 0; i < cmbTopology.Items.Count; i++)
            {
                if (string.Equals(cmbTopology.Items[i].ToString(), wanted, StringComparison.Ordinal))
                {
                    cmbTopology.SelectedIndex = i;
                    return;
                }
            }
            if (cmbTopology.Items.Count > 0) cmbTopology.SelectedIndex = 0;
        }

        private void UpdateTopologyUi()
        {
            bool wired = IsWiredWifiMode();
            lblAdapter.Text = wired ? "有线入口网卡:" : "上行网卡:";
            lblWirelessAdapter.Visible = wired;
            cmbWirelessAdapter.Visible = wired;
            lblDirection.Visible = wired;
            lblDirection.Text = wired ? "流量方向: 有线入口 → 本机 ICS/NAT → 无线热点客户端" : string.Empty;
        }

        private void cmbTopology_SelectedIndexChanged(object sender, EventArgs e)
        {
            if (_applyingAdapters || _adapters == null) return;
            _savedTopologyMode = TopologyMode();
            RequestAdaptersRefresh();
        }

        private int ResolveHotspotInterfaceIndex()
        {
            var hotspot = _manager.GetHostedNetworkAdapter();
            if (hotspot == null) return 0;
            return IcsManager.GetInterfaceIndex(hotspot.Id, hotspot.Name, hotspot.Description);
        }

        private void CheckSupportAndStatus()
        {
            RequestStatusRefresh();
        }

        private void SetHotspotButtons(bool startEnabled, bool stopEnabled)
        {
            btnStart.Enabled = startEnabled;
            btnDashboardStart.Enabled = startEnabled;
            btnStop.Enabled = stopEnabled;
            btnDashboardStop.Enabled = stopEnabled;
        }

        private void ShowHotspotDiagnosis(string message, IcsManager.NetworkAdapterInfo adapter, IcsManager.NetworkAdapterInfo wirelessAdapter = null)
        {
            var diagnosis = _manager.Diagnose(message, adapter, txtSsid.Text, txtPassword.Text, wirelessAdapter);
            ShowHotspotDiagnosis(diagnosis);
        }

        private void ShowHotspotDiagnosis(HotspotDiagnosis diagnosis)
        {
            if (diagnosis == null) return;
            using (var form = new DiagnosisForm(diagnosis))
                form.ShowDialog(this);
        }

        private void ShowProxyDiagnosis(string message)
        {
            MessageBox.Show(this, message, "代理自动诊断", MessageBoxButtons.OK, MessageBoxIcon.Warning);
        }

        private void InvokeUI(Action action)
        {
            if (_shuttingDown || IsDisposed) return;
            try { BeginInvoke(action); }
            catch { }
        }

        private void RunHotspotOperation(Action operation)
        {
            var thread = new Thread(delegate()
            {
                try
                {
                    operation();
                }
                catch (Exception ex)
                {
                    InvokeUI(new Action(() => MessageBox.Show(this, "操作执行失败: " + ex.Message, "错误", MessageBoxButtons.OK, MessageBoxIcon.Error)));
                }
                finally
                {
                    Interlocked.Exchange(ref _hotspotOperationBusy, 0);
                }
            });
            thread.IsBackground = true;
            try { thread.SetApartmentState(ApartmentState.STA); }
            catch { }
            thread.Start();
        }

        private void RefreshClients()
        {
            if (_shuttingDown) return;
            if (Interlocked.Exchange(ref _clientsBusy, 1) != 0) return;
            ThreadPool.QueueUserWorkItem(delegate(object state)
            {
                List<string> clients = new List<string>();
                try
                {
                    clients = _manager.GetConnectedClients();
                }
                catch
                {
                    clients = new List<string>();
                }
                try
                {
                    BeginInvoke(new Action(() => ApplyClients(clients, true)));
                }
                catch { }
                finally
                {
                    Interlocked.Exchange(ref _clientsBusy, 0);
                }
            });
        }

        private void ApplyClients(List<string> clients, bool running)
        {
            if (_shuttingDown || IsDisposed) return;
            if (!running)
            {
                _lastClientsKey = null;
                if (lstClients.Items.Count > 0) lstClients.Items.Clear();
                return;
            }
            if (clients == null) return;
            string key = clients.Count == 0 ? "empty" : string.Join("\n", clients.ToArray());
            if (key == _lastClientsKey) return;
            _lastClientsKey = key;
            lstClients.BeginUpdate();
            try
            {
                lstClients.Items.Clear();
                if (clients.Count == 0)
                    lstClients.Items.Add("暂无已连接设备");
                else
                    foreach (var client in clients)
                        lstClients.Items.Add(client);
            }
            finally
            {
                lstClients.EndUpdate();
            }
        }

        private void ApplyDashboardClients(List<string> clients, bool running)
        {
            if (_shuttingDown || IsDisposed) return;
            string key = running && clients != null && clients.Count > 0
                ? string.Join("\n", clients.ToArray())
                : "empty";
            if (key == _lastDashboardClientsKey) return;
            _lastDashboardClientsKey = key;
            lstDashboardClients.BeginUpdate();
            try
            {
                lstDashboardClients.Items.Clear();
                if (!running || clients == null || clients.Count == 0)
                    lstDashboardClients.Items.Add("暂无已连接设备");
                else
                    foreach (var client in clients)
                        lstDashboardClients.Items.Add(client);
            }
            finally
            {
                lstDashboardClients.EndUpdate();
            }
        }

        private void btnStart_Click(object sender, EventArgs e)
        {
            if (string.IsNullOrWhiteSpace(txtSsid.Text))
            {
                MessageBox.Show("请输入网络名称 (SSID)。", "提示", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                txtSsid.Focus();
                return;
            }
            if (txtPassword.Text.Length < 8)
            {
                MessageBox.Show("密码长度必须至少 8 位。", "提示", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                txtPassword.Focus();
                return;
            }
            if (Interlocked.Exchange(ref _hotspotOperationBusy, 1) != 0) return;

            string ssid = txtSsid.Text;
            string password = txtPassword.Text;
            bool wired = IsWiredWifiMode();
            IcsManager.NetworkAdapterInfo selected = null;
            if (cmbAdapter.SelectedIndex >= 0 && cmbAdapter.SelectedIndex < _adapterSource.Count)
                selected = _adapterSource[cmbAdapter.SelectedIndex];
            IcsManager.NetworkAdapterInfo selectedWireless = null;
            if (cmbWirelessAdapter.SelectedIndex >= 0 && cmbWirelessAdapter.SelectedIndex < _wirelessAdapters.Count)
                selectedWireless = _wirelessAdapters[cmbWirelessAdapter.SelectedIndex];

            SetHotspotButtons(false, false);
            lblStatus.ForeColor = Theme.Info;
            lblStatus.Text = "正在启动热点，请稍候...";
            lblStatus.Refresh();

            RunHotspotOperation(() => StartHotspotWorker(ssid, password, wired, selected, selectedWireless));
        }

        private void StartHotspotWorker(string ssid, string password, bool wired, IcsManager.NetworkAdapterInfo selected, IcsManager.NetworkAdapterInfo selectedWireless)
        {
            string proxyDiagnosis = null;
            string completionMessage = null;
            var diagnoses = new List<HotspotDiagnosis>();
            try
            {
                HotspotTiming.BeginStart();
                HotspotResult result = wired
                    ? _manager.StartWiredWifi(selected, selectedWireless, ssid, password)
                    : _manager.Start(selected, ssid, password);
                if (!result.Success)
                {
                    HotspotTiming.EndStart(false);
                    TryAddDiagnosis(diagnoses, result.Message, selected, ssid, password, selectedWireless);
                }
                else
                {
                    string proxyMessage = string.Empty;
                    try
                    {
                        ProxySettings settings = ProxyConfigManager.Load();
                        int hotspotIndex = wired ? ResolveHotspotInterfaceIndex() : 0;
                        if (settings.AutoStartProxy)
                        {
                            proxyMessage = "\n" + ProxyProcessManager.Start(ProxyConfigManager.DefaultConfigPath);
                            if (!ProxyProcessManager.IsRunning() && !string.IsNullOrEmpty(ProxyProcessManager.LastDiagnostic))
                                proxyDiagnosis = "热点启动后代理未就绪。\n" + ProxyProcessManager.LastDiagnostic;
                            else if (settings.TunEnabled && !ProxyProcessManager.IsRunning())
                                TryAddDiagnosis(diagnoses, "全局 TUN 代理启动失败：\n" + proxyMessage, selected, ssid, password, selectedWireless);
                        }
                        List<string> globalIPv6 = ProxyDiagnostics.FindHotspotGlobalIPv6();
                        bool needIPv6Guard = settings.IPv6GuardEnabled && globalIPv6.Count > 0;
                        if (needIPv6Guard)
                        {
                            string guardScope = hotspotIndex > 0 ? "热点接口转发封禁" : "全局转发封禁";
                            proxyMessage += "\n检测到热点网卡公网 IPv6 " + string.Join(", ", globalIPv6.ToArray()) + "，自动启用" + guardScope + "。";
                            var ipv6Result = IPv6Guard.Start("block", hotspotIndex);
                            proxyMessage += "\n" + ipv6Result.Message;
                            if (!ipv6Result.Success)
                            {
                                string hint = ipv6Result.Message.IndexOf("1450") >= 0
                                    ? "\n\n错误码 1450 (ERROR_NO_SYSTEM_RESOURCES): 可能是系统内核资源不足，或 WinDivert 驱动状态异常。建议：重启电脑后重试；确认无其他 WinDivert/Clash/TUN 工具占用同一驱动；必要时以管理员运行 `sc stop WinDivert`、`sc delete WinDivert` 后重启。"
                                    : "";
                                TryAddDiagnosis(diagnoses, "IPv6 转发封禁启动失败：\n" + ipv6Result.Message + hint, selected, ssid, password, selectedWireless);
                            }
                        }
                        else
                        {
                            proxyMessage += !settings.IPv6GuardEnabled
                                ? "\nIPv6 封禁开关已关闭，未启用 IPv6 转发封禁。"
                                : "\n未检测到热点网卡公网 IPv6（仅 ULA/Link-local），未启用 IPv6 封禁。";
                        }
                        if (settings.PortalBlockEnabled)
                        {
                            var portalResult = PortalGuard.Start(settings.PortalPrimaryIP, settings.PortalSecondaryIP, hotspotIndex);
                            proxyMessage += "\n" + portalResult.Message;
                            if (!portalResult.Success)
                                TryAddDiagnosis(diagnoses, "Portal 封堵启动失败：\n" + portalResult.Message, selected, ssid, password, selectedWireless);
                        }
                        if (settings.OutboundGuardEnabled)
                        {
                            if (settings.TunEnabled)
                                proxyMessage += "\n全局 TUN 模式由代理层执行出站封堵，跳过 WinDivert 出站封堵。";
                            else
                            {
                                var guardResult = OutboundGuard.Start(settings, hotspotIndex);
                                proxyMessage += "\n" + guardResult.Message;
                                if (!guardResult.Success)
                                    TryAddDiagnosis(diagnoses, "出站封堵启动失败：\n" + guardResult.Message, selected, ssid, password, selectedWireless);
                            }
                        }
                        if (settings.MonitorEnabled && (settings.MonitorTtl || settings.MonitorDns))
                        {
                            var monitorResult = TrafficMonitor.Shared.Start(settings);
                            proxyMessage += "\n" + monitorResult.Message;
                            if (!monitorResult.Success)
                                TryAddDiagnosis(diagnoses, "核心监控启动失败：\n" + monitorResult.Message, selected, ssid, password, selectedWireless);
                        }
                    }
                    catch (Exception ex)
                    {
                        proxyMessage = "\n代理自动启动失败: " + ex.Message;
                    }
                    HotspotTiming.EndStart(true);
                    completionMessage = result.Message + proxyMessage + "\n" + HotspotTiming.StatusText;
                }
            }
            catch (Exception ex)
            {
                HotspotTiming.EndStart(false);
                TryAddDiagnosis(diagnoses, "启动热点时发生异常: " + ex.Message, selected, ssid, password, selectedWireless);
            }

            InvokeUI(new Action(() =>
            {
                if (!string.IsNullOrEmpty(proxyDiagnosis)) ShowProxyDiagnosis(proxyDiagnosis);
                foreach (var diagnosis in diagnoses) ShowHotspotDiagnosis(diagnosis);
                if (!string.IsNullOrEmpty(completionMessage))
                    MessageBox.Show(this, completionMessage, "启动结果", MessageBoxButtons.OK, MessageBoxIcon.Information);
                CheckSupportAndStatus();
            }));
        }

        private void TryAddDiagnosis(List<HotspotDiagnosis> diagnoses, string message, IcsManager.NetworkAdapterInfo adapter, string ssid, string password, IcsManager.NetworkAdapterInfo wirelessAdapter)
        {
            try
            {
                var diagnosis = _manager.Diagnose(message, adapter, ssid, password, wirelessAdapter);
                if (diagnosis != null) diagnoses.Add(diagnosis);
            }
            catch { }
        }

        private void btnStop_Click(object sender, EventArgs e)
        {
            if (Interlocked.Exchange(ref _hotspotOperationBusy, 1) != 0) return;

            string ssid = txtSsid.Text;
            string password = txtPassword.Text;
            SetHotspotButtons(false, false);
            lblStatus.ForeColor = Theme.Info;
            lblStatus.Text = "正在停止热点...";
            lblStatus.Refresh();

            RunHotspotOperation(() => StopHotspotWorker(ssid, password));
        }

        private void StopHotspotWorker(string ssid, string password)
        {
            string cleanup = string.Empty;
            string completionMessage = null;
            HotspotDiagnosis diagnosis = null;
            try
            {
                cleanup = StopRuntimeComponents(true);
                HotspotTiming.EndSession();
                if (cleanup.IndexOf("失败", StringComparison.OrdinalIgnoreCase) < 0)
                    completionMessage = cleanup + "\n" + HotspotTiming.StatusText;
                else
                    diagnosis = _manager.Diagnose(cleanup, null, ssid, password);
            }
            catch (Exception ex)
            {
                diagnosis = _manager.Diagnose("停止热点时发生异常: " + ex.Message, null, ssid, password);
            }

            InvokeUI(new Action(() =>
            {
                if (diagnosis != null) ShowHotspotDiagnosis(diagnosis);
                else if (!string.IsNullOrEmpty(completionMessage))
                    MessageBox.Show(this, completionMessage, "停止结果", MessageBoxButtons.OK, MessageBoxIcon.Information);
                lstClients.Items.Clear();
                CheckSupportAndStatus();
            }));
        }

        private void btnRefresh_Click(object sender, EventArgs e)
        {
            RequestAdaptersRefresh();
            CheckSupportAndStatus();
        }

        private void btnProxy_Click(object sender, EventArgs e)
        {
            ShowProxyPage();
        }

        private void navDashboard_Click(object sender, EventArgs e)
        {
            ShowPage(pageDashboard, navDashboard, "仪表盘", "一眼查看热点、代理、监控和异常");
            RenderDashboard();
        }

        private void navConfig_Click(object sender, EventArgs e)
        {
            ShowPage(pageConfig, navConfig, "热点配置", "设置 SSID、密码、拓扑和上行网卡");
        }

        private void navFeatures_Click(object sender, EventArgs e)
        {
            ShowPage(pageFeatures, navFeatures, "功能开关", "查看并切换代理、防护和监控功能");
            LoadFeatureSwitches();
        }

        private void navMonitor_Click(object sender, EventArgs e)
        {
            ShowPage(pageMonitor, navMonitor, "运行监控", "连接设备、探针事件与详细运行状态");
            RefreshMonitorLog();
        }

        private void btnDashboardRefresh_Click(object sender, EventArgs e)
        {
            RequestAdaptersRefresh();
            RequestStatusRefresh();
            RefreshMonitorLog();
        }

        private void btnDashboardDiagnosis_Click(object sender, EventArgs e)
        {
            if (Interlocked.Exchange(ref _diagnosisBusy, 1) != 0) return;
            string ssid = txtSsid.Text;
            string password = txtPassword.Text;
            string summary = _latestSnapshot != null ? _latestSnapshot.Text : "正在检测...";
            ThreadPool.QueueUserWorkItem(delegate(object state)
            {
                try
                {
                    var diagnosis = _manager.Diagnose(summary, null, ssid, password);
                    BeginInvoke(new Action(() =>
                    {
                        try
                        {
                            using (var form = new DiagnosisForm(diagnosis))
                                form.ShowDialog(this);
                        }
                        finally
                        {
                            Interlocked.Exchange(ref _diagnosisBusy, 0);
                        }
                    }));
                }
                catch
                {
                    Interlocked.Exchange(ref _diagnosisBusy, 0);
                    BeginInvoke(new Action(() => MessageBox.Show(this, "生成诊断报告失败。", "错误", MessageBoxButtons.OK, MessageBoxIcon.Error)));
                }
            });
        }

        private void navProxy_Click(object sender, EventArgs e)
        {
            ShowProxyPage();
        }

        private void navEnvironment_Click(object sender, EventArgs e)
        {
            ShowPage(pageEnvironment, navEnvironment, "环境检测", "检查权限、服务、驱动支持与运行组件");
            RefreshEnvironmentPage();
        }

        private void btnEnvironmentRefresh_Click(object sender, EventArgs e)
        {
            RefreshEnvironmentPage();
        }

        private void btnEnvironmentDiagnosis_Click(object sender, EventArgs e)
        {
            if (_environmentDiagnosis == null)
                RefreshEnvironmentPage();
            else
                ShowHotspotDiagnosis(_environmentDiagnosis);
        }

        private void RefreshEnvironmentPage()
        {
            if (_shuttingDown || IsDisposed) return;
            if (Interlocked.Exchange(ref _environmentBusy, 1) != 0) return;

            lblEnvironmentSummary.Text = "正在检测权限、服务、驱动支持与运行组件...";
            btnEnvironmentRefresh.Enabled = false;
            string ssid = txtSsid.Text;
            string password = txtPassword.Text;
            string summary = _latestSnapshot != null ? _latestSnapshot.Text : "尚未获取热点状态。";

            ThreadPool.QueueUserWorkItem(delegate(object state)
            {
                HotspotDiagnosis diagnosis = null;
                HotspotResult support = null;
                string error = null;
                try
                {
                    diagnosis = _manager.Diagnose(summary, null, ssid, password);
                }
                catch (Exception ex)
                {
                    error = "环境检测失败: " + ex.Message;
                }
                try
                {
                    support = _manager.CheckSupport();
                }
                catch (Exception ex)
                {
                    error = (error ?? string.Empty) + "\n承载网络支持检测失败: " + ex.Message;
                }

                InvokeUI(new Action(() =>
                {
                    try
                    {
                        if (!string.IsNullOrEmpty(error))
                        {
                            _environmentDiagnosis = null;
                            txtEnvironmentReport.Text = error;
                            lblEnvironmentSummary.Text = "环境检测失败，请重试。";
                        }
                        else
                        {
                            _environmentDiagnosis = diagnosis;
                            txtEnvironmentReport.Text = BuildEnvironmentReport(diagnosis, support, _latestSnapshot);
                            int count = diagnosis != null && diagnosis.Issues != null ? diagnosis.Issues.Count : 0;
                            lblEnvironmentSummary.Text = count == 0
                                ? "未发现环境问题。已启用功能状态正常。"
                                : "发现 " + count + " 项环境问题，请按报告中的修改路径处理。";
                        }
                    }
                    catch (Exception ex)
                    {
                        _environmentDiagnosis = null;
                        txtEnvironmentReport.Text = "生成环境报告失败: " + ex.Message;
                        lblEnvironmentSummary.Text = "环境检测失败，请重试。";
                    }
                    finally
                    {
                        btnEnvironmentRefresh.Enabled = true;
                        Interlocked.Exchange(ref _environmentBusy, 0);
                    }
                }));
            });
        }

        private static string BuildEnvironmentReport(HotspotDiagnosis diagnosis, HotspotResult support, StatusSnapshot snapshot)
        {
            var report = new StringBuilder();
            report.AppendLine("检测时间: " + DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss"));
            report.AppendLine("管理员权限: " + (HotspotManager.IsAdministrator() ? "已获取" : "缺失，需右键程序 → 以管理员身份运行"));
            report.AppendLine("操作系统: " + Environment.OSVersion.VersionString + (Environment.Is64BitOperatingSystem ? " / 64 位" : " / 32 位"));
            report.AppendLine("运行进程: " + (Environment.Is64BitProcess ? "64 位" : "32 位") + " / CLR " + Environment.Version);
            report.AppendLine();
            report.AppendLine("— 运行状态 —");
            report.AppendLine("热点状态: " + (snapshot == null || string.IsNullOrEmpty(snapshot.Detail) ? "尚未获取" : snapshot.Detail));
            report.AppendLine("承载网络支持: " + (support == null ? "检测失败" : support.Success ? "可用" : "不可用") +
                              (support == null || string.IsNullOrEmpty(support.Message) ? string.Empty : " / " + Indent(support.Message)));
            report.AppendLine("代理进程: " + (snapshot == null || snapshot.Settings == null ? "尚未获取" : snapshot.Settings.Enabled ? (snapshot.ProxyRunning ? "运行中" : "已启用但未运行") : "已关闭"));
            report.AppendLine("网络层归一化: " + (snapshot == null ? "尚未获取" : snapshot.NetworkRunning ? "运行中" : "未运行" + (string.IsNullOrEmpty(snapshot.NetworkMessage) ? string.Empty : " / " + snapshot.NetworkMessage)));
            report.AppendLine("TTL/DNS 监控: " + (snapshot == null ? "尚未获取" : (snapshot.MonitorRunning ? "TTL 运行" : "TTL 未运行") + " / " + (snapshot.DnsRunning ? "DNS 运行" : "DNS 未运行")));
            report.AppendLine("WinDivert 出站封堵: " + (snapshot == null ? "尚未获取" : snapshot.OutboundRunning ? "运行中" : "未运行"));
            report.AppendLine();
            report.AppendLine("— 环境问题 —");

            if (diagnosis == null || diagnosis.Issues == null || diagnosis.Issues.Count == 0)
            {
                report.AppendLine("未发现问题。");
            }
            else
            {
                for (int i = 0; i < diagnosis.Issues.Count; i++)
                {
                    HotspotIssue issue = diagnosis.Issues[i];
                    report.AppendLine("[" + (i + 1) + "] " + issue.Title);
                    report.AppendLine("    现象: " + Indent(issue.Detail));
                    report.AppendLine("    修改路径: " + Indent(issue.FixPath));
                    report.AppendLine();
                }
            }

            if (diagnosis != null && !string.IsNullOrWhiteSpace(diagnosis.RawMessage))
            {
                report.AppendLine("— 原始信息 —");
                report.AppendLine(Indent(diagnosis.RawMessage));
            }
            return report.ToString();
        }

        private static string Indent(string value)
        {
            if (string.IsNullOrWhiteSpace(value)) return "—";
            return value.Replace("\r\n", "\n").Replace("\r", "\n").Replace("\n", "\n          ");
        }

        private void ShowProxyPage()
        {
            ShowPage(pageProxy, navProxy, "代理设置", "高级参数、测试与诊断");
            if (_proxyForm == null || _proxyForm.IsDisposed) CreateProxyPageControl();
        }

        private void CreateProxyPageControl()
        {
            if (_proxyForm != null)
            {
                pageProxy.Controls.Remove(_proxyForm);
                _proxyForm.Dispose();
                _proxyForm = null;
            }
            _proxyForm = new ProxySettingsForm(true);
            _proxyForm.TopLevel = false;
            _proxyForm.FormBorderStyle = FormBorderStyle.None;
            _proxyForm.StartPosition = FormStartPosition.Manual;
            _proxyForm.ShowInTaskbar = false;
            _proxyForm.Dock = DockStyle.Fill;
            pageProxy.Controls.Add(_proxyForm);
            _proxyForm.Show();
        }

        private void btnFeatureAdvanced_Click(object sender, EventArgs e)
        {
            btnProxy_Click(sender, e);
        }

        private void WireClick(Control control, EventHandler handler)
        {
            control.Cursor = Cursors.Hand;
            control.Click += handler;
            foreach (Control child in control.Controls)
            {
                child.Cursor = Cursors.Hand;
                child.Click += handler;
            }
        }

        private void WireDashboardClicks()
        {
            WireClick(cardMetricHotspot, navConfig_Click);
            WireClick(cardMetricProxy, navProxy_Click);
            WireClick(cardMetricMonitor, navMonitor_Click);
            WireClick(cardMetricClients, navMonitor_Click);
            WireClick(cardMetricIssues, navFeatures_Click);
            WireClick(lblAlerts, navFeatures_Click);
            WireClick(cardState, navFeatures_Click);
        }

        private void ShowPage(Panel page, Button active, string title, string subtitle)
        {
            pageDashboard.Visible = page == pageDashboard;
            pageConfig.Visible = page == pageConfig;
            pageFeatures.Visible = page == pageFeatures;
            pageMonitor.Visible = page == pageMonitor;
            pageProxy.Visible = page == pageProxy;
            pageEnvironment.Visible = page == pageEnvironment;
            page.BringToFront();
            lblHeaderTitle.Text = title;
            lblHeaderSubtitle.Text = subtitle;
            Button[] navButtons = { navDashboard, navConfig, navFeatures, navMonitor, navProxy, navEnvironment };
            foreach (Button button in navButtons)
            {
                bool selected = button == active;
                button.BackColor = selected ? Theme.AccentSoft : Theme.BgBase;
                button.ForeColor = selected ? Theme.TextPrimary : Theme.TextSecondary;
            }
        }

        private void LoadFeatureSwitches()
        {
            ProxySettings settings = ProxyConfigManager.Load();
            chkProxyEnabled.Checked = settings.Enabled && settings.AutoStartProxy;
            chkHeaders.Checked = settings.Headers;
            chkDeviceForge.Checked = settings.DeviceForgeEnabled;
            chkNetworkNormalizer.Checked = settings.NetworkEnabled;
            chkTun.Checked = settings.TunEnabled;
            chkIPv6Guard.Checked = settings.IPv6GuardEnabled;
            chkPortalBlock.Checked = settings.PortalBlockEnabled;
            chkOutboundGuard.Checked = settings.OutboundGuardEnabled;
            chkMonitorTtl.Checked = settings.MonitorTtl;
            chkMonitorDns.Checked = settings.MonitorDns;
            RenderDashboard();
        }

        private void btnFeatureSave_Click(object sender, EventArgs e)
        {
            ProxySettings before = ProxyConfigManager.Load();
            ProxySettings settings = ProxyConfigManager.Load();
            settings.Enabled = chkProxyEnabled.Checked;
            settings.AutoStartProxy = chkProxyEnabled.Checked;
            settings.Headers = chkHeaders.Checked;
            settings.DeviceForgeEnabled = chkDeviceForge.Checked;
            settings.NetworkEnabled = chkNetworkNormalizer.Checked;
            settings.TunEnabled = chkTun.Checked;
            if (settings.TunEnabled) settings.NetworkEnabled = false;
            settings.IPv6GuardEnabled = chkIPv6Guard.Checked;
            settings.PortalBlockEnabled = chkPortalBlock.Checked;
            settings.OutboundGuardEnabled = chkOutboundGuard.Checked;
            settings.MonitorTtl = chkMonitorTtl.Checked;
            settings.MonitorDns = chkMonitorDns.Checked;
            settings.MonitorEnabled = settings.MonitorTtl || settings.MonitorDns;
            ProxyConfigManager.Save(settings);
            string result = ApplyFeatureRuntime(settings, before);
            LoadFeatureSwitches();
            CheckSupportAndStatus();
            MessageBox.Show(this, "功能开关已保存。\n" + result, "功能开关", MessageBoxButtons.OK, MessageBoxIcon.Information);
        }

        private string ApplyFeatureRuntime(ProxySettings settings, ProxySettings before)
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

            bool wantNetwork = settings.NetworkEnabled && !settings.TunEnabled && !IsWiredWifiMode();
            if (wantNetwork && !NetworkNormalizer.Shared.IsRunning)
                messages.Add(NetworkNormalizer.Shared.Start(settings).Message);
            else if (!wantNetwork && NetworkNormalizer.Shared.IsRunning)
                messages.Add(NetworkNormalizer.Shared.Stop().Message);

            bool wantMonitor = settings.MonitorEnabled && (settings.MonitorTtl || settings.MonitorDns);
            if (!wantMonitor && (TrafficMonitor.Shared.IsRunning || DnsMonitor.Shared.IsRunning))
                messages.Add(TrafficMonitor.Shared.Stop().Message);
            else if (wantMonitor && hotspotRunning && !TrafficMonitor.Shared.IsRunning)
                messages.Add(TrafficMonitor.Shared.Start(settings).Message);

            if (!settings.IPv6GuardEnabled && IPv6Guard.IsRunning)
                messages.Add(IPv6Guard.Stop().Message);
            else if (settings.IPv6GuardEnabled && hotspotRunning && !IPv6Guard.IsRunning)
            {
                if (ProxyDiagnostics.FindHotspotGlobalIPv6().Count > 0)
                    messages.Add(IPv6Guard.Start(settings.IPv6Policy, ResolveHotspotInterfaceIndex()).Message);
                else
                    messages.Add("未检测到公网 IPv6，IPv6 封禁按设计暂不启用。");
            }

            if (!settings.PortalBlockEnabled && PortalGuard.IsRunning)
                messages.Add(PortalGuard.Stop().Message);
            else if (settings.PortalBlockEnabled && hotspotRunning && !PortalGuard.IsRunning)
            {
                if (string.IsNullOrWhiteSpace(settings.PortalPrimaryIP) && string.IsNullOrWhiteSpace(settings.PortalSecondaryIP))
                    messages.Add("Portal 封堵已开启但未配置主/备 IP，请在高级代理设置中填写。");
                else
                    messages.Add(PortalGuard.Start(settings.PortalPrimaryIP, settings.PortalSecondaryIP, ResolveHotspotInterfaceIndex()).Message);
            }

            if (!settings.OutboundGuardEnabled && OutboundGuard.IsRunning)
                messages.Add(OutboundGuard.Stop().Message);
            else if (settings.OutboundGuardEnabled && hotspotRunning && !OutboundGuard.IsRunning)
            {
                if (settings.TunEnabled)
                    messages.Add("全局 TUN 模式由代理层执行出站封堵。");
                else
                    messages.Add(OutboundGuard.Start(settings, ResolveHotspotInterfaceIndex()).Message);
            }

            if (before == null) messages.Add("配置已更新。");
            return string.Join("\n", messages.ToArray());
        }

        private void StartNetworkNormalizer()
        {
            try
            {
                if (IsWiredWifiMode())
                {
                    NetworkNormalizer.Shared.Stop();
                    return;
                }
                ProxySettings settings = ProxyConfigManager.Load();
                if (settings.TunEnabled || !settings.NetworkEnabled) return;
                var result = NetworkNormalizer.Shared.Start(settings);
                if (!result.Success) ShowHotspotDiagnosis("网络层归一化启动失败:\n" + result.Message, null);
            }
            catch (Exception ex)
            {
                ShowHotspotDiagnosis("网络层归一化启动失败:\n" + ex.Message, null);
            }
        }

        private void StartTrafficMonitorIfNeeded()
        {
            try
            {
                string detail;
                if (_manager.GetStatus(out detail) != HotspotStatus.Running) return;
                ProxySettings settings = ProxyConfigManager.Load();
                if (settings.MonitorEnabled && (settings.MonitorTtl || settings.MonitorDns))
                {
                    var result = TrafficMonitor.Shared.Start(settings);
                    if (!result.Success) ShowHotspotDiagnosis("核心监控启动失败:\n" + result.Message, null);
                }
            }
            catch (Exception ex)
            {
                ShowHotspotDiagnosis("核心监控启动失败:\n" + ex.Message, null);
            }
        }

        private void MainForm_FormClosing(object sender, FormClosingEventArgs e)
        {
            if (_shuttingDown) return;
            lblStatus.Text = "正在安全退出，等待后台操作完成...";
            lblStatus.Refresh();
            _shuttingDown = true;
            timerStatus.Stop();
            timerMonitor.Stop();
            for (int i = 0; i < 1800 && BackgroundWorkPending(); i++)
            {
                Thread.Sleep(50);
                if (i % 10 == 0) lblStatus.Refresh();
            }
            try
            {
                var restore = _manager.RestoreEnvironmentOnExit();
                if (!restore.Success) System.Diagnostics.Debug.WriteLine(restore.Message);
            }
            catch { }
            StopRuntimeComponents(true);
            HotspotTiming.EndSession();
        }

        private bool BackgroundWorkPending()
        {
            return Volatile.Read(ref _statusBusy) != 0 ||
                   Volatile.Read(ref _clientsBusy) != 0 ||
                   Volatile.Read(ref _adaptersBusy) != 0 ||
                   Volatile.Read(ref _diagnosisBusy) != 0 ||
                   Volatile.Read(ref _environmentBusy) != 0 ||
                   Volatile.Read(ref _hotspotOperationBusy) != 0;
        }

        private string StopRuntimeComponents(bool stopHotspot)
        {
            var messages = new List<string>();
            if (stopHotspot)
            {
                try
                {
                    var result = _manager.Stop();
                    messages.Add(result.Success ? result.Message : "热点停止失败: " + result.Message);
                }
                catch (Exception ex)
                {
                    messages.Add("热点停止失败: " + ex.Message);
                }
            }
            try { messages.Add(ProxyProcessManager.Stop()); }
            catch (Exception ex) { messages.Add("代理停止失败: " + ex.Message); }
            try { messages.Add(IPv6Guard.Stop().Message); }
            catch (Exception ex) { messages.Add("IPv6 封禁停止失败: " + ex.Message); }
            try { messages.Add(PortalGuard.Stop().Message); }
            catch (Exception ex) { messages.Add("Portal 封堵停止失败: " + ex.Message); }
            try { messages.Add(OutboundGuard.Stop().Message); }
            catch (Exception ex) { messages.Add("出站封堵停止失败: " + ex.Message); }
            try { messages.Add(TrafficMonitor.Shared.Stop().Message); }
            catch (Exception ex) { messages.Add("核心监控停止失败: " + ex.Message); }
            try { messages.Add(DnsMonitor.Shared.Stop().Message); }
            catch (Exception ex) { messages.Add("DNS 监控停止失败: " + ex.Message); }
            try { messages.Add(NetworkNormalizer.Shared.Stop().Message); }
            catch (Exception ex) { messages.Add("网络层归一化停止失败: " + ex.Message); }
            return string.Join("\n", messages.ToArray());
        }

        private void btnSave_Click(object sender, EventArgs e)
        {
            SaveConfig();
        }

        private void btnRefreshClients_Click(object sender, EventArgs e)
        {
            RefreshClients();
        }

        private void chkShowPassword_CheckedChanged(object sender, EventArgs e)
        {
            txtPassword.PasswordChar = chkShowPassword.Checked ? '\0' : '*';
        }

        private void RenderDashboard()
        {
            if (_shuttingDown || IsDisposed) return;
            StatusSnapshot snapshot = _latestSnapshot;
            if (snapshot == null || snapshot.Settings == null) return;

            ProxySettings settings = snapshot.Settings;
            HotspotStatus effective = snapshot.Status;
            bool running = snapshot.Running;
            var issues = new List<string>();
            RefreshFeatureStates(snapshot, issues);

            int clientCount = snapshot.Clients != null ? snapshot.Clients.Count : 0;
            lblHeroTitle.Text = running ? "热点运行中" : effective == HotspotStatus.Stopped ? "热点已停止" : "热点状态异常";
            // Hero 卡为冰蓝底，标题固定深色文字（用户要求）；状态由 lblHeroStatus 与总览 Badge 表达
            lblHeroTitle.ForeColor = Theme.HeroText;
            lblHeroStatus.Text = "状态: " + snapshot.Detail
                + "\nSSID: " + (string.IsNullOrWhiteSpace(txtSsid.Text) ? "—" : txtSsid.Text)
                + "    拓扑: " + TopologyText()
                + "    会话: " + HotspotTiming.StatusText
                + "    管理员权限: " + (snapshot.Admin ? "已获取" : "缺失");

            SetMetric(lblMetricHotspot, running ? "运行中" : effective == HotspotStatus.Stopped ? "已停止" : "异常",
                running ? FeatureHealth.Ok : effective == HotspotStatus.Stopped ? FeatureHealth.Warning : FeatureHealth.Error);
            SetMetric(lblMetricProxy, settings.Enabled ? (snapshot.ProxyRunning ? "运行中" : "待启动") : "已关闭",
                settings.Enabled ? (snapshot.ProxyRunning ? FeatureHealth.Ok : (running ? FeatureHealth.Error : FeatureHealth.Info)) : FeatureHealth.Disabled);
            bool monitorEnabled = settings.MonitorEnabled && (settings.MonitorTtl || settings.MonitorDns);
            bool monitorRunning = snapshot.MonitorRunning || snapshot.DnsRunning;
            SetMetric(lblMetricMonitor, !monitorEnabled ? "已关闭" : monitorRunning ? "运行中" : (running ? "未运行" : "待启动"),
                !monitorEnabled ? FeatureHealth.Disabled : monitorRunning ? FeatureHealth.Ok : (running ? FeatureHealth.Error : FeatureHealth.Info));
            SetMetric(lblMetricClients, running ? clientCount.ToString() : "—", running ? FeatureHealth.Info : FeatureHealth.Disabled);
            SetMetric(lblMetricIssues, issues.Count.ToString(), issues.Count == 0 ? FeatureHealth.Ok : FeatureHealth.Warning);

            lblHeaderStatus.Text = string.Format("管理员:{0}   热点:{1}   代理:{2}   监控:{3}   刷新:{4:HH:mm:ss}",
                snapshot.Admin ? "已获取" : "缺失",
                running ? "运行" : effective == HotspotStatus.Stopped ? "停止" : "异常",
                settings.Enabled ? (snapshot.ProxyRunning ? "运行" : "待启动") : "关闭",
                monitorRunning ? "运行" : "待启动",
                _lastStatusRefresh);
            lblHeaderStatus.ForeColor = issues.Count == 0 ? Theme.TextSecondary : Theme.Warn;

            ApplyDashboardClients(snapshot.Clients, running);

            lblAlerts.Text = issues.Count == 0
                ? "未发现异常。所有已启用的功能均在预期状态；未启用的功能不计入异常。"
                : string.Join("\n", issues.ToArray());
            lblAlerts.ForeColor = issues.Count == 0 ? Theme.TextSecondary : Theme.Warn;
            lblSidebarStatus.Text = "系统状态\n" + (issues.Count == 0 ? (running ? "运行正常" : "待启动热点") : issues.Count + " 项需要关注");
            lblSidebarStatus.ForeColor = issues.Count == 0 ? Theme.Ok : Theme.Warn;
        }

        private void RefreshFeatureStates(StatusSnapshot snapshot, List<string> issues)
        {
            ProxySettings settings = snapshot.Settings;
            bool admin = snapshot.Admin;
            bool hotspotRunning = snapshot.Status == HotspotStatus.Running;
            bool proxyRunning = snapshot.ProxyRunning;
            bool monitorRunning = snapshot.MonitorRunning;
            bool dnsRunning = snapshot.DnsRunning;

            if (!settings.Enabled)
                SetStatePair(lblProxyState, lblDashProxy, proxyRunning ? "运行中·开关已关" : "已关闭", proxyRunning ? FeatureHealth.Warning : FeatureHealth.Disabled, "代理: " + (proxyRunning ? "运行中(开关已关)" : "已关闭"));
            else if (!hotspotRunning && !proxyRunning)
                SetStatePair(lblProxyState, lblDashProxy, "待热点启动", FeatureHealth.Info, "代理: 待热点启动");
            else if (proxyRunning)
                SetStatePair(lblProxyState, lblDashProxy, "运行中", FeatureHealth.Ok, "代理: 运行中");
            else
            {
                SetStatePair(lblProxyState, lblDashProxy, "未运行", FeatureHealth.Error, "代理: 未运行");
                issues.Add("代理服务已启用但未运行。");
            }

            bool headerOn = settings.Enabled && settings.DeviceForgeEnabled && settings.Headers;
            SetStatePair(lblHeaderState, lblDashHeader, !headerOn ? "已关闭" : proxyRunning ? "已启用" : "已配置·待代理运行",
                !headerOn ? FeatureHealth.Disabled : proxyRunning ? FeatureHealth.Ok : FeatureHealth.Info,
                "Header 画像: " + (!headerOn ? "已关闭" : proxyRunning ? "已启用" : "待代理运行"));

            SetStatePair(lblDeviceForgeState, null, !settings.DeviceForgeEnabled ? "已关闭" : proxyRunning ? "已启用" : "已配置·待代理运行",
                !settings.DeviceForgeEnabled ? FeatureHealth.Disabled : proxyRunning ? FeatureHealth.Ok : FeatureHealth.Info);

            if (settings.TunEnabled)
                SetStatePair(lblNetworkState, lblDashNetwork, "由 TUN 接管", FeatureHealth.Info, "网络层: 由 TUN 接管");
            else if (IsWiredWifiMode())
                SetStatePair(lblNetworkState, lblDashNetwork, "有线模式跳过", FeatureHealth.Info, "网络层: 有线模式跳过");
            else if (!settings.NetworkEnabled)
                SetStatePair(lblNetworkState, lblDashNetwork, "已关闭", FeatureHealth.Disabled, "网络层: 已关闭");
            else if (snapshot.NetworkRunning)
                SetStatePair(lblNetworkState, lblDashNetwork, "运行中", FeatureHealth.Ok, "网络层: 运行中");
            else if (!admin)
            {
                SetStatePair(lblNetworkState, lblDashNetwork, "缺少管理员权限", FeatureHealth.Error, "网络层: 缺权限");
                issues.Add("网络层归一化缺少管理员权限。");
            }
            else
            {
                SetStatePair(lblNetworkState, lblDashNetwork, "未运行", FeatureHealth.Error, "网络层: 未运行");
                issues.Add("网络层归一化已启用但未运行。");
            }

            if (!settings.TunEnabled)
                SetStatePair(lblTunState, lblDashTun, "已关闭", FeatureHealth.Disabled, "全局 TUN: 已关闭");
            else if (!proxyRunning)
                SetStatePair(lblTunState, lblDashTun, "待代理运行", FeatureHealth.Info, "全局 TUN: 待代理运行");
            else
                SetStatePair(lblTunState, lblDashTun, "已启用", FeatureHealth.Ok, "全局 TUN: 已启用");

            if (!settings.IPv6GuardEnabled)
                SetStatePair(lblIPv6State, lblDashIPv6, "已关闭", FeatureHealth.Disabled, "IPv6 封禁: 已关闭");
            else if (snapshot.IPv6Running)
                SetStatePair(lblIPv6State, lblDashIPv6, "封禁运行中", FeatureHealth.Ok, "IPv6 封禁: 运行中");
            else if (hotspotRunning)
                SetStatePair(lblIPv6State, lblDashIPv6, "无需封禁", FeatureHealth.Info, "IPv6 封禁: 无需封禁");
            else
                SetStatePair(lblIPv6State, lblDashIPv6, "待热点检测", FeatureHealth.Info, "IPv6 封禁: 待热点检测");

            bool portalIpMissing = string.IsNullOrWhiteSpace(settings.PortalPrimaryIP) && string.IsNullOrWhiteSpace(settings.PortalSecondaryIP);
            if (!settings.PortalBlockEnabled)
                SetStatePair(lblPortalState, lblDashPortal, "已关闭", FeatureHealth.Disabled, "Portal 封堵: 已关闭");
            else if (portalIpMissing)
            {
                SetStatePair(lblPortalState, lblDashPortal, "缺少门户 IP", FeatureHealth.Error, "Portal 封堵: 缺少 IP");
                issues.Add("Portal 封堵已开启但未配置主/备 IP。");
            }
            else if (snapshot.PortalRunning)
                SetStatePair(lblPortalState, lblDashPortal, "封堵运行中", FeatureHealth.Ok, "Portal 封堵: 运行中");
            else if (hotspotRunning)
            {
                SetStatePair(lblPortalState, lblDashPortal, "未运行", FeatureHealth.Error, "Portal 封堵: 未运行");
                issues.Add("Portal 封堵已启用但未运行。");
            }
            else
                SetStatePair(lblPortalState, lblDashPortal, "待热点启动", FeatureHealth.Info, "Portal 封堵: 待启动");

            if (!settings.OutboundGuardEnabled)
                SetStatePair(lblOutboundState, lblDashOutbound, "已关闭", FeatureHealth.Disabled, "出站封堵: 已关闭");
            else if (settings.TunEnabled)
                SetStatePair(lblOutboundState, lblDashOutbound, "由 TUN 执行", FeatureHealth.Info, "出站封堵: 由 TUN 执行");
            else if (snapshot.OutboundRunning)
                SetStatePair(lblOutboundState, lblDashOutbound, "封堵运行中", FeatureHealth.Ok, "出站封堵: 运行中");
            else if (hotspotRunning)
            {
                SetStatePair(lblOutboundState, lblDashOutbound, "未运行", FeatureHealth.Error, "出站封堵: 未运行");
                issues.Add("出站封堵已启用但未运行。");
            }
            else
                SetStatePair(lblOutboundState, lblDashOutbound, "待热点启动", FeatureHealth.Info, "出站封堵: 待启动");

            if (!settings.MonitorEnabled || !settings.MonitorTtl)
                SetStatePair(lblMonitorTtlState, lblDashMonitorTtl, "已关闭", FeatureHealth.Disabled, "TTL 监控: 已关闭");
            else if (monitorRunning)
                SetStatePair(lblMonitorTtlState, lblDashMonitorTtl, "监控运行中", FeatureHealth.Ok, "TTL 监控: 运行中");
            else if (hotspotRunning)
            {
                SetStatePair(lblMonitorTtlState, lblDashMonitorTtl, "未运行", FeatureHealth.Error, "TTL 监控: 未运行");
                issues.Add("TTL 监控已启用但未运行。");
            }
            else
                SetStatePair(lblMonitorTtlState, lblDashMonitorTtl, "待热点启动", FeatureHealth.Info, "TTL 监控: 待启动");

            if (!settings.MonitorEnabled || !settings.MonitorDns)
                SetStatePair(lblMonitorDnsState, lblDashMonitorDns, "已关闭", FeatureHealth.Disabled, "DNS 监控: 已关闭");
            else if (dnsRunning)
                SetStatePair(lblMonitorDnsState, lblDashMonitorDns, "监控运行中", FeatureHealth.Ok, "DNS 监控: 运行中");
            else if (hotspotRunning)
            {
                SetStatePair(lblMonitorDnsState, lblDashMonitorDns, "未运行", FeatureHealth.Error, "DNS 监控: 未运行");
                issues.Add("DNS 监控已启用但未运行。");
            }
            else
                SetStatePair(lblMonitorDnsState, lblDashMonitorDns, "待热点启动", FeatureHealth.Info, "DNS 监控: 待启动");
        }

        private void SetStatePair(Label featureLabel, Label dashboardLabel, string text, FeatureHealth health)
        {
            SetState(featureLabel, text, health);
            if (dashboardLabel != null) SetState(dashboardLabel, text, health);
        }

        // dashboardText 允许总览行显示“功能名: 状态”，修复“总览缺功能名”
        private void SetStatePair(Label featureLabel, Label dashboardLabel, string text, FeatureHealth health, string dashboardText)
        {
            SetState(featureLabel, text, health);
            if (dashboardLabel != null) SetState(dashboardLabel, dashboardText ?? text, health);
        }

        private void SetState(Label label, string text, FeatureHealth health)
        {
            if (label == null) return;
            label.Text = text;
            Color fg, bg;
            switch (health)
            {
                case FeatureHealth.Ok: fg = Theme.Ok; bg = Theme.OkSoft; break;
                case FeatureHealth.Warning: fg = Theme.Warn; bg = Theme.WarnSoft; break;
                case FeatureHealth.Error: fg = Theme.Err; bg = Theme.ErrSoft; break;
                case FeatureHealth.Disabled: fg = Theme.Disabled; bg = Theme.DisabledSoft; break;
                default: fg = Theme.Info; bg = Theme.InfoSoft; break;
            }
            label.ForeColor = fg;
            var badge = label as BadgeLabel;
            if (badge != null) badge.SetHealth(text, fg, bg);
        }

        private void SetMetric(Label label, string text, FeatureHealth health)
        {
            if (label == null) return;
            label.Text = text;
            switch (health)
            {
                case FeatureHealth.Ok: label.ForeColor = Theme.Ok; break;
                case FeatureHealth.Warning: label.ForeColor = Theme.Warn; break;
                case FeatureHealth.Error: label.ForeColor = Theme.Err; break;
                case FeatureHealth.Disabled: label.ForeColor = Theme.Disabled; break;
                default: label.ForeColor = Theme.Info; break;
            }
        }

        // 递归深色化：仅处理仍为系统默认色（黑）的控件，避免覆盖已设主题色。
        private static void DarkenRecursive(Control c)
        {
            foreach (Control child in c.Controls)
            {
                if (child is Label lbl && lbl.ForeColor == SystemColors.ControlText)
                    lbl.ForeColor = Theme.TextPrimary;
                else if (child is ComboBox cb)
                {
                    if (cb.BackColor == SystemColors.Window) cb.BackColor = Theme.BgSunken;
                    if (cb.ForeColor == SystemColors.WindowText) cb.ForeColor = Theme.TextPrimary;
                    cb.FlatStyle = FlatStyle.Flat;
                }
                else if (child is TextBox tb)
                {
                    if (tb.BackColor == SystemColors.Window) tb.BackColor = Theme.BgSunken;
                    if (tb.ForeColor == SystemColors.WindowText) tb.ForeColor = Theme.TextPrimary;
                }
                else if (child is CheckBox chk)
                {
                    if (chk.ForeColor == SystemColors.ControlText) chk.ForeColor = Theme.TextPrimary;
                    if (chk.BackColor == SystemColors.Control) chk.BackColor = Color.Transparent;
                    chk.FlatStyle = FlatStyle.Flat;
                }
                else if (child is NumericUpDown nu)
                {
                    if (nu.BackColor == SystemColors.Window) nu.BackColor = Theme.BgSunken;
                    if (nu.ForeColor == SystemColors.WindowText) nu.ForeColor = Theme.TextPrimary;
                }
                DarkenRecursive(child);
            }
        }

        private void timerMonitor_Tick(object sender, EventArgs e)
        {
            if (_shuttingDown) return;
            RefreshMonitorLog();
        }

        private void RefreshMonitorLog()
        {
            if (_shuttingDown || IsDisposed) return;
            string path = ProxyProcessManager.ProbeLogPath;
            if (!File.Exists(path))
            {
                if (txtMonitorLog.Text.Length > 0) txtMonitorLog.Clear();
                return;
            }
            try
            {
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
                    string display = string.Join(Environment.NewLine, lines, from, lines.Length - from);
                    if (txtMonitorLog.Text == display) return;
                    bool atBottom = txtMonitorLog.SelectionStart >= txtMonitorLog.TextLength - 2;
                    txtMonitorLog.Text = display;
                    if (atBottom)
                    {
                        txtMonitorLog.SelectionStart = txtMonitorLog.TextLength;
                        txtMonitorLog.ScrollToCaret();
                    }
                }
            }
            catch { }
        }

        private static string ModuleStatusText()
        {
            string proxy = ProxyProcessManager.IsRunning() ? "运行" : "未运行";
            string network;
            if (NetworkNormalizer.Shared.IsRunning)
            {
                network = "运行";
            }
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

        private void timerStatus_Tick(object sender, EventArgs e)
        {
            RequestStatusRefresh();
        }

        private void RequestStatusRefresh()
        {
            if (_shuttingDown || IsDisposed) return;
            if (Interlocked.Exchange(ref _statusBusy, 1) != 0) return;
            string ssid = txtSsid.Text;
            string topology = TopologyText();
            ThreadPool.QueueUserWorkItem(delegate(object state)
            {
                var snapshot = new StatusSnapshot();
                try
                {
                    string detail;
                    snapshot.Status = _manager.GetStatus(out detail);
                    snapshot.Detail = detail;
                    snapshot.Support = _manager.CheckSupport().Message;
                    snapshot.Settings = ProxyConfigManager.Load();
                    snapshot.Admin = HotspotManager.IsAdministrator();
                    snapshot.ProxyRunning = ProxyProcessManager.IsRunning();
                    snapshot.NetworkRunning = NetworkNormalizer.Shared.IsRunning;
                    snapshot.NetworkMessage = NetworkNormalizer.Shared.LastMessage ?? string.Empty;
                    snapshot.MonitorRunning = TrafficMonitor.Shared.IsRunning;
                    snapshot.DnsRunning = DnsMonitor.Shared.IsRunning;
                    snapshot.IPv6Running = IPv6Guard.IsRunning;
                    snapshot.PortalRunning = PortalGuard.IsRunning;
                    snapshot.OutboundRunning = OutboundGuard.IsRunning;
                    snapshot.Running = snapshot.Status == HotspotStatus.Running;
                    snapshot.ClearClients = !snapshot.Running;
                    snapshot.Color = snapshot.Status == HotspotStatus.Running ? Theme.Ok
                        : snapshot.Status == HotspotStatus.Stopped ? Theme.Warn : Theme.Err;
                    string failure = snapshot.Status == HotspotStatus.Running || snapshot.Status == HotspotStatus.Stopped
                        ? string.Empty : "\n状态检测失败，可尝试启动/停止";
                    string ssidLine = snapshot.Status == HotspotStatus.Running ? "\nSSID: " + ssid : string.Empty;
                    string moduleState = BuildModuleStatusText(snapshot);
                    snapshot.Text = "热点状态: " + detail + ssidLine + "\n拓扑: " + topology
                        + "\n支持检测: " + snapshot.Support + failure + "\n代理/网络层/TTL/DNS: " + moduleState;
                    snapshot.StartEnabled = snapshot.Admin && snapshot.Status != HotspotStatus.Running;
                    snapshot.StopEnabled = snapshot.Admin && snapshot.Status != HotspotStatus.Stopped;
                    if (snapshot.Running) snapshot.Clients = _manager.GetConnectedClients();
                }
                catch
                {
                    snapshot.Status = HotspotStatus.Error;
                    snapshot.Detail = "状态检测失败，可尝试启动/停止";
                    snapshot.Support = "检测失败";
                    snapshot.Settings = new ProxySettings();
                    snapshot.Color = Theme.Err;
                    snapshot.Text = "热点状态: " + snapshot.Detail;
                    snapshot.StartEnabled = true;
                    snapshot.StopEnabled = true;
                    snapshot.ClearClients = true;
                }
                try
                {
                    BeginInvoke(new Action(() => ApplyStatusSnapshot(snapshot)));
                }
                catch { }
                finally
                {
                    Interlocked.Exchange(ref _statusBusy, 0);
                }
            });
        }

        private void ApplyStatusSnapshot(StatusSnapshot snapshot)
        {
            if (_shuttingDown || snapshot == null || IsDisposed) return;
            _latestSnapshot = snapshot;
            _lastStatusRefresh = DateTime.Now;
            lblStatus.ForeColor = snapshot.Color;
            if (lblStatus.Text != snapshot.Text) lblStatus.Text = snapshot.Text;
            SetHotspotButtons(snapshot.StartEnabled, snapshot.StopEnabled);
            RenderDashboard();
            ApplyClients(snapshot.Clients, snapshot.Running);
            if (snapshot.ClearClients) ApplyClients(null, false);
        }

        private static string BuildModuleStatusText(StatusSnapshot snapshot)
        {
            string proxy = snapshot.ProxyRunning ? "运行" : "未运行";
            string network;
            if (snapshot.NetworkRunning)
            {
                network = "运行";
            }
            else
            {
                string message = snapshot.NetworkMessage ?? string.Empty;
                if (message.Contains("未启用")) network = "未运行(未启用)";
                else if (message.Contains("WinDivert")) network = "未运行(缺 WinDivert 文件)";
                else if (message.Contains("管理员")) network = "未运行(需管理员)";
                else if (message.Contains("初始化失败")) network = "未运行(初始化失败)";
                else network = "未运行";
            }
            string monitor = snapshot.MonitorRunning ? "TTL监控运行" : "TTL监控未运行";
            string dns = snapshot.DnsRunning ? "DNS监控运行" : "DNS监控未运行";
            return proxy + " / " + network + " / " + monitor + " / " + dns;
        }
    }
}
