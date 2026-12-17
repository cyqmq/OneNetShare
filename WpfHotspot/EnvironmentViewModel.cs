using System;
using System.ComponentModel;
using System.Text;
using System.Threading.Tasks;
using System.Windows;

namespace WifiHotspot
{
    // 环境检测 ViewModel：Diagnose + CheckSupport + BuildEnvironmentReport 复刻
    public class EnvironmentViewModel : INotifyPropertyChanged
    {
        private readonly HotspotManager _manager = new HotspotManager();
        private volatile bool _busy;

        private string _report = "点击「开始检测」生成环境报告。";
        public string Report { get { return _report; } set { _report = value; OnPropertyChanged("Report"); OnPropertyChanged("HasReport"); } }
        public bool HasReport { get { return !string.IsNullOrEmpty(_report) && _report != "点击「开始检测」生成环境报告。"; } }
        private string _summary = "未检测";
        public string Summary { get { return _summary; } set { _summary = value; OnPropertyChanged("Summary"); } }
        public bool IsBusy { get { return _busy; } }

        public event PropertyChangedEventHandler PropertyChanged;
        private void OnPropertyChanged(string n) { var h = PropertyChanged; if (h != null) h(this, new PropertyChangedEventArgs(n)); }

        // 运行环境检测（后台）。ssid/password 由配置页提供。
        public void Run(string ssid, string password, string hotspotSummary)
        {
            if (_busy) return;
            _busy = true; OnPropertyChanged("IsBusy");
            Summary = "正在检测权限、服务、驱动支持与运行组件...";
            Report = "";
            Task.Run(delegate
            {
                HotspotDiagnosis diagnosis = null;
                HotspotResult support = null;
                string error = null;
                try { diagnosis = _manager.Diagnose(hotspotSummary ?? "", null, ssid ?? "", password ?? ""); }
                catch (Exception ex) { error = "环境检测失败: " + ex.Message; }
                try { support = _manager.CheckSupport(); }
                catch (Exception ex) { error = (error ?? "") + "\n承载网络支持检测失败: " + ex.Message; }

                string report, summary;
                try
                {
                    if (!string.IsNullOrEmpty(error)) { report = error; summary = "环境检测失败，请重试。"; }
                    else
                    {
                        report = BuildEnvironmentReport(diagnosis, support, hotspotSummary);
                        int count = diagnosis != null && diagnosis.Issues != null ? diagnosis.Issues.Count : 0;
                        summary = count == 0 ? "未发现环境问题。已启用功能状态正常。" : "发现 " + count + " 项环境问题，请按报告中的修改路径处理。";
                    }
                }
                catch (Exception ex) { report = "生成环境报告失败: " + ex.Message; summary = "环境检测失败，请重试。"; }

                Application.Current.Dispatcher.BeginInvoke(new Action(delegate
                {
                    Report = report;
                    Summary = summary;
                    _busy = false; OnPropertyChanged("IsBusy");
                }));
            });
        }

        // 复刻 MainForm.BuildEnvironmentReport（简化：传入 hotspotDetail 而非 StatusSnapshot）
        private static string BuildEnvironmentReport(HotspotDiagnosis diagnosis, HotspotResult support, string hotspotDetail)
        {
            var report = new StringBuilder();
            report.AppendLine("检测时间: " + DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss"));
            report.AppendLine("管理员权限: " + (HotspotManager.IsAdministrator() ? "已获取" : "缺失，需右键程序 → 以管理员身份运行"));
            report.AppendLine("操作系统: " + Environment.OSVersion.VersionString + (Environment.Is64BitOperatingSystem ? " / 64 位" : " / 32 位"));
            report.AppendLine("运行进程: " + (Environment.Is64BitProcess ? "64 位" : "32 位") + " / CLR " + Environment.Version);
            report.AppendLine();
            report.AppendLine("— 运行状态 —");
            report.AppendLine("热点状态: " + (string.IsNullOrEmpty(hotspotDetail) ? "尚未获取" : hotspotDetail));
            report.AppendLine("承载网络支持: " + (support == null ? "检测失败" : support.Success ? "可用" : "不可用") +
                              (support == null || string.IsNullOrEmpty(support.Message) ? string.Empty : " / " + Indent(support.Message)));
            ProxySettings settings = null;
            try { settings = ProxyConfigManager.Load(); } catch { }
            report.AppendLine("代理进程: " + (settings == null ? "尚未获取" : settings.Enabled ? (ProxyProcessManager.IsRunning() ? "运行中" : "已启用但未运行") : "已关闭"));
            report.AppendLine("网络层归一化: " + (NetworkNormalizer.Shared.IsRunning ? "运行中" : "未运行" +
                (string.IsNullOrEmpty(NetworkNormalizer.Shared.LastMessage) ? string.Empty : " / " + NetworkNormalizer.Shared.LastMessage)));
            report.AppendLine("TTL/DNS 监控: " + (TrafficMonitor.Shared.IsRunning ? "TTL 运行" : "TTL 未运行") + " / " + (DnsMonitor.Shared.IsRunning ? "DNS 运行" : "DNS 未运行"));
            report.AppendLine("WinDivert 出站封堵: " + (OutboundGuard.IsRunning ? "运行中" : "未运行"));
            report.AppendLine();
            report.AppendLine("— 环境问题 —");

            if (diagnosis == null || diagnosis.Issues == null || diagnosis.Issues.Count == 0)
                report.AppendLine("未发现问题。");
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
    }
}
