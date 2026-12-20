using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Diagnostics;
using System.IO;
using System.IO.Compression;
using System.Linq;
using System.Net;
using System.Reflection;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows;

namespace WifiHotspot
{
    public class AboutViewModel : INotifyPropertyChanged
    {
        public event PropertyChangedEventHandler PropertyChanged;
        private void OnPropertyChanged(string n) { var h = PropertyChanged; if (h != null) h(this, new PropertyChangedEventArgs(n)); }

        private const string Repo = "cyqmq/OneNetShare";
        private const string ApiBase = "https://api.github.com/repos/" + Repo;

        // 0 = 测试通道 (dev pre-release)，1 = 正式通道 (main release)
        private int _channel;
        public int Channel { get { return _channel; } set { _channel = value; OnPropertyChanged("Channel"); OnPropertyChanged("ChannelName"); } }
        public string ChannelName { get { return _channel == 0 ? "测试通道 (dev)" : "正式通道 (main)"; } }

        // 最近一次检查命中的发布（一键更新用）
        private ReleaseInfo _latest;
        private bool _busy;
        public bool Busy { get { return _busy; } set { _busy = value; OnPropertyChanged("Busy"); } }

        private string _status = "点击「检查更新」获取最新版本。";
        public string Status { get { return _status; } set { _status = value; OnPropertyChanged("Status"); } }

        private bool _updateAvailable;
        public bool UpdateAvailable { get { return _updateAvailable; } set { _updateAvailable = value; OnPropertyChanged("UpdateAvailable"); } }

        private bool _hasRelease;
        public bool HasRelease { get { return _hasRelease; } set { _hasRelease = value; OnPropertyChanged("HasRelease"); } }

        private string _latestVersion = "";
        public string LatestVersion { get { return _latestVersion; } set { _latestVersion = value; OnPropertyChanged("LatestVersion"); } }

        private string _releaseNotes = "";
        public string ReleaseNotes { get { return _releaseNotes; } set { _releaseNotes = value; OnPropertyChanged("ReleaseNotes"); } }

        private string _downloadUrl = "";
        public string DownloadUrl { get { return _downloadUrl; } set { _downloadUrl = value; OnPropertyChanged("DownloadUrl"); } }

        private string _currentVersion;
        public string CurrentVersion
        {
            get
            {
                if (_currentVersion == null)
                {
                    var v = Assembly.GetExecutingAssembly().GetName().Version;
                    _currentVersion = v == null ? "1.0.0" : string.Format("{0}.{1}.{2}", v.Major, v.Minor, v.Build);
                }
                return _currentVersion;
            }
        }

        public string BuildTimeText
        {
            get
            {
                try { return "构建时间 " + File.GetLastWriteTime(Assembly.GetExecutingAssembly().Location).ToString("yyyy-MM-dd HH:mm"); }
                catch { return ""; }
            }
        }

        // ---- 检查更新 ----
        public void CheckUpdate()
        {
            Status = "正在检查更新...";
            Task.Run(delegate
            {
                string result;
                try
                {
                    List<ReleaseInfo> releases = FetchReleases();
                    result = _channel == 0 ? CheckTest(releases) : CheckStable(releases);
                }
                catch (Exception ex) { result = "检查更新失败: " + ex.Message; }
                string final = result;
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate { Status = final; }));
            });
        }

        private string CheckTest(List<ReleaseInfo> releases)
        {
            List<ReleaseInfo> dev = releases.Where(r => r.Prerelease && !r.Draft && r.Tag.StartsWith("dev-"))
                                            .OrderByDescending(r => r.PublishedAt).ToList();
            if (dev.Count == 0) { HasRelease = false; UpdateAvailable = false; LatestVersion = ""; DownloadUrl = ""; ReleaseNotes = ""; return "暂无测试版发布。"; }
            ReleaseInfo latest = dev[0];
            _latest = latest;
            HasRelease = true; LatestVersion = latest.Tag; DownloadUrl = latest.HtmlUrl; ReleaseNotes = latest.Body ?? "";
            DateTime tagTime = ParseDevTagTime(latest.Tag);
            DateTime buildTime = File.GetLastWriteTimeUtc(Assembly.GetExecutingAssembly().Location);
            UpdateAvailable = tagTime != DateTime.MinValue && tagTime > buildTime.AddMinutes(15);
            return UpdateAvailable ? "发现新测试版: " + latest.Tag : "已是最新测试版: " + latest.Tag;
        }

        private string CheckStable(List<ReleaseInfo> releases)
        {
            List<ReleaseInfo> stable = releases.Where(r => !r.Prerelease && !r.Draft && Regex.IsMatch(r.Tag, @"^v\d+\.\d+\.\d+$"))
                                               .OrderByDescending(r => r.PublishedAt).ToList();
            if (stable.Count == 0) { HasRelease = false; UpdateAvailable = false; LatestVersion = ""; DownloadUrl = ""; ReleaseNotes = ""; return "暂无正式版发布。"; }
            ReleaseInfo latest = stable[0];
            _latest = latest;
            HasRelease = true; LatestVersion = latest.Tag; DownloadUrl = latest.HtmlUrl; ReleaseNotes = latest.Body ?? "";
            Version latestV = ParseVer(latest.Tag);
            Version curV = Assembly.GetExecutingAssembly().GetName().Version;
            bool newer = latestV != null && curV != null &&
                         (latestV.Major > curV.Major ||
                          (latestV.Major == curV.Major && latestV.Minor > curV.Minor) ||
                          (latestV.Major == curV.Major && latestV.Minor == curV.Minor && latestV.Build > curV.Build));
            UpdateAvailable = newer;
            return newer ? "发现新正式版: " + latest.Tag : "已是最新正式版: " + latest.Tag;
        }

        private static List<ReleaseInfo> FetchReleases()
        {
            using (var wc = new WebClient())
            {
                wc.Headers[HttpRequestHeader.UserAgent] = "OneNetShare-Updater";
                wc.Encoding = Encoding.UTF8;
                string json = wc.DownloadString(ApiBase + "/releases?per_page=30");
                var list = new List<ReleaseInfo>();
                object[] arr = new JavaScriptSerializer().DeserializeObject(json) as object[];
                if (arr == null) return list;
                foreach (object o in arr)
                {
                    var d = o as Dictionary<string, object>;
                    if (d == null) continue;
                    string tag = Str(d, "tag_name");
                    if (string.IsNullOrEmpty(tag)) continue;
                    DateTime published;
                    DateTime.TryParse(Str(d, "published_at"), out published);
                    var assets = new List<AssetInfo>();
                    object[] arr2 = (d.ContainsKey("assets") && d["assets"] != null) ? d["assets"] as object[] : null;
                    if (arr2 != null)
                    {
                        foreach (object ao in arr2)
                        {
                            var ad = ao as Dictionary<string, object>;
                            if (ad == null) continue;
                            string an = Str(ad, "name");
                            if (string.IsNullOrEmpty(an)) continue;
                            assets.Add(new AssetInfo { Name = an, Url = Str(ad, "browser_download_url") });
                        }
                    }
                    list.Add(new ReleaseInfo
                    {
                        Tag = tag,
                        PublishedAt = published,
                        Prerelease = B(d, "prerelease"),
                        Draft = B(d, "draft"),
                        HtmlUrl = Str(d, "html_url"),
                        Body = Str(d, "body"),
                        Assets = assets
                    });
                }
                return list;
            }
        }

        private static string Str(Dictionary<string, object> d, string key)
        {
            object v;
            return d.TryGetValue(key, out v) && v != null ? v.ToString() : "";
        }
        private static bool B(Dictionary<string, object> d, string key)
        {
            object v;
            if (!d.TryGetValue(key, out v) || v == null) return false;
            if (v is bool) return (bool)v;
            bool r;
            return bool.TryParse(v.ToString(), out r) && r;
        }
        private static DateTime ParseDevTagTime(string tag)
        {
            // dev-20261217-150904-925d462
            try
            {
                int p1 = tag.IndexOf('-') + 1;
                if (p1 <= 0 || tag.Length < p1 + 14) return DateTime.MinValue;
                string stamp = tag.Substring(p1, 8) + tag.Substring(p1 + 9, 6);
                DateTime dt;
                if (DateTime.TryParseExact(stamp, "yyyyMMddHHmmss", null, System.Globalization.DateTimeStyles.None, out dt)) return dt;
            }
            catch { }
            return DateTime.MinValue;
        }
        private static Version ParseVer(string tag)
        {
            Match m = Regex.Match(tag ?? "", @"^v(\d+)\.(\d+)\.(\d+)");
            if (!m.Success) return null;
            int maj, min, bld;
            if (int.TryParse(m.Groups[1].Value, out maj) && int.TryParse(m.Groups[2].Value, out min) && int.TryParse(m.Groups[3].Value, out bld))
                return new Version(maj, min, bld);
            return null;
        }

        // ---- 打开下载页 ----
        public void OpenDownload()
        {
            try { if (!string.IsNullOrEmpty(DownloadUrl)) Process.Start(DownloadUrl); }
            catch { }
        }

        // ---- 一键更新：下载 zip → 解压 → 停代理 → 退出后替换 → 自动重启+启动热点 ----
        public void DownloadAndApply()
        {
            if (Busy) return;
            if (!HasRelease || _latest == null || string.IsNullOrEmpty(LatestVersion))
            {
                Status = "请先点击「检查更新」，再一键更新。";
                return;
            }
            Busy = true;
            Status = "准备一键更新...";
            Task.Run(delegate
            {
                string result;
                try { result = ApplyUpdate(); }
                catch (Exception ex) { result = "一键更新失败: " + ex.Message; }
                string final = result;
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate
                {
                    Status = final;
                    Busy = false;
                    if (final.StartsWith("更新已启动"))
                        Application.Current.Shutdown();
                }));
            });
        }

        private string ApplyUpdate()
        {
            string arch = Environment.Is64BitProcess ? "x64" : "x86";
            string assetName = "OneNetShare-windows-" + arch + "-" + LatestVersion + ".zip";
            string url = null;
            if (_latest.Assets != null)
                foreach (AssetInfo a in _latest.Assets)
                    if (a.Name == assetName) { url = a.Url; break; }
            if (string.IsNullOrEmpty(url)) return "未找到资产 " + assetName + "（发布页可能未传完，请稍后再试）。";

            string dir = Path.Combine(Path.GetTempPath(), "OneNetShare-update", LatestVersion);
            Directory.CreateDirectory(dir);
            string zipPath = Path.Combine(dir, assetName);
            Status = "正在下载更新包...";
            using (var wc = new WebClient())
            {
                wc.Headers[HttpRequestHeader.UserAgent] = "OneNetShare-Updater";
                wc.DownloadFile(url, zipPath);
            }

            Status = "正在解压更新包...";
            string extractDir = Path.Combine(dir, "extract");
            if (Directory.Exists(extractDir)) Directory.Delete(extractDir, true);
            ZipFile.ExtractToDirectory(zipPath, extractDir);
            string stage = Path.Combine(extractDir, arch);
            if (!Directory.Exists(stage)) return "解压后未找到 " + arch + " 目录，更新中止。";

            Status = "正在停止代理...";
            try { ProxyProcessManager.Stop(); } catch { }

            string appDir = AppDomain.CurrentDomain.BaseDirectory.TrimEnd('\\', '/');
            string cfgBak = Path.Combine(dir, "config.json");
            try { if (File.Exists(Path.Combine(appDir, "config.json"))) File.Copy(Path.Combine(appDir, "config.json"), cfgBak, true); } catch { }

            string bat = Path.Combine(Path.GetTempPath(), "OneNetShare-update.bat");
            string script =
                "@echo off\r\n" +
                "timeout /t 2 /nobreak >nul\r\n" +
                "taskkill /f /im WpfHotspot.exe >nul 2>&1\r\n" +
                "taskkill /f /im WifiHotspot.exe >nul 2>&1\r\n" +
                "taskkill /f /im hotspot-proxy.exe >nul 2>&1\r\n" +
                "taskkill /f /im hotspot-auth-test.exe >nul 2>&1\r\n" +
                "timeout /t 1 /nobreak >nul\r\n" +
                "set SRC=%~1\r\n" +
                "set DST=%~2\r\n" +
                "set CFG=%~3\r\n" +
                "if exist \"%DST%.bak\" rmdir /s /q \"%DST%.bak\"\r\n" +
                "move \"%DST%\" \"%DST%.bak\" >nul 2>&1\r\n" +
                "robocopy \"%SRC%\" \"%DST%\" /e /nfl /ndl /njh /njs /np >nul 2>&1\r\n" +
                "if exist \"%CFG%\" copy /y \"%CFG%\" \"%DST%\\config.json\" >nul 2>&1\r\n" +
                "echo 1 > \"%DST%\\.auto-start\"\r\n" +
                "start \"\" \"%DST%\\WpfHotspot.exe\"\r\n" +
                "del /f /q \"%~f0\" >nul 2>&1\r\n";
            File.WriteAllText(bat, script, Encoding.Default);
            var psi = new ProcessStartInfo(bat, "\"" + stage + "\" \"" + appDir + "\" \"" + cfgBak + "\"")
            {
                WindowStyle = ProcessWindowStyle.Hidden,
                UseShellExecute = true
            };
            Process.Start(psi);
            return "更新已启动，将自动替换程序并重启（重启后自动启动热点）。";
        }

        // ---- 导出设置/诊断（供排障，用户选择保存位置） ----
        public void ExportDiagnostics()
        {
            var dlg = new Microsoft.Win32.SaveFileDialog
            {
                Title = "导出设置 / 诊断",
                FileName = "OneNetShare-diagnostics.txt",
                Filter = "文本文件 (*.txt)|*.txt|所有文件 (*.*)|*.*",
                DefaultExt = ".txt",
                AddExtension = true
            };
            if (dlg.ShowDialog() != true) { Status = "已取消导出。"; return; }
            string file = dlg.FileName;
            Status = "正在导出设置...";
            Task.Run(delegate
            {
                string result;
                try
                {
                    string text = ProxyConfigManager.ExportDiagnostics();
                    File.WriteAllText(file, text, Encoding.UTF8);
                    result = "已导出设置: " + file + "\n（把内容发我）";
                }
                catch (Exception ex) { result = "导出失败: " + ex.Message; }
                string final = result;
                Application.Current.Dispatcher.BeginInvoke(new Action(delegate { Status = final; }));
            });
        }

        // ---- 卸载：停热点 + 停配套模块 + 停 WinDivert 服务 + 杀进程 + 删除目录 ----
        public void Uninstall()
        {
            Status = "正在卸载...";
            Task.Run(delegate
            {
                try { new HotspotManager().Stop(); } catch { }
                try { ProxyProcessManager.Stop(); } catch { }
                try { IPv6Guard.Stop(); } catch { }
                try { PortalGuard.Stop(); } catch { }
                try { OutboundGuard.Stop(); } catch { }
                try { TrafficMonitor.Shared.Stop(); } catch { }
                try { DnsMonitor.Shared.Stop(); } catch { }
                try { WifiHotspot.NetworkNormalizer.Shared.Stop(); } catch { }

                string appDir = AppDomain.CurrentDomain.BaseDirectory.TrimEnd('\\', '/');
                string batch = Path.Combine(Path.GetTempPath(), "OneNetShare-uninstall.bat");
                string script =
                    "@echo off\r\n" +
                    "timeout /t 2 /nobreak >nul\r\n" +
                    "taskkill /f /im WpfHotspot.exe >nul 2>&1\r\n" +
                    "taskkill /f /im WifiHotspot.exe >nul 2>&1\r\n" +
                    "taskkill /f /im hotspot-proxy.exe >nul 2>&1\r\n" +
                    "taskkill /f /im hotspot-auth-test.exe >nul 2>&1\r\n" +
                    "sc stop WinDivert >nul 2>&1\r\n" +
                    "sc delete WinDivert >nul 2>&1\r\n" +
                    "timeout /t 2 /nobreak >nul\r\n" +
                    "rd /s /q \"%~1\" >nul 2>&1\r\n" +
                    "del /f /q \"%~f0\" >nul 2>&1\r\n";
                try { File.WriteAllText(batch, script, Encoding.Default); } catch { }

                try
                {
                    var psi = new ProcessStartInfo(batch, "\"" + appDir + "\"")
                    {
                        WindowStyle = ProcessWindowStyle.Hidden,
                        UseShellExecute = true
                    };
                    Process.Start(psi);
                }
                catch { }

                Application.Current.Dispatcher.BeginInvoke(new Action(delegate { Application.Current.Shutdown(); }));
            });
        }

        private class ReleaseInfo
        {
            public string Tag;
            public DateTime PublishedAt;
            public bool Prerelease;
            public bool Draft;
            public string HtmlUrl;
            public string Body;
            public List<AssetInfo> Assets = new List<AssetInfo>();
        }

        private class AssetInfo
        {
            public string Name;
            public string Url;
        }
    }
}
