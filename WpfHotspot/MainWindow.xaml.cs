using System;
using System.Collections.Generic;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Threading;

namespace WifiHotspot
{
    public partial class MainWindow : Window
    {
        public DashboardViewModel Dash { get; private set; }
        public ConfigViewModel Config { get; private set; }
        public FeatureSwitchViewModel Feat { get; private set; }
        public SettingsViewModel S { get; private set; }
        public MonitorViewModel Mon { get; private set; }
        public EnvironmentViewModel Env { get; private set; }
        public AboutViewModel About { get; private set; }
        private string _currentPage = "dashboard";
        private readonly DispatcherTimer _timer;
        private readonly List<Button> _navButtons = new List<Button>();

        public MainWindow()
        {
            InitializeComponent();
            Dash = new DashboardViewModel();
            Config = new ConfigViewModel();
            Feat = new FeatureSwitchViewModel();
            S = new SettingsViewModel();
            Mon = new MonitorViewModel();
            Env = new EnvironmentViewModel();
            About = new AboutViewModel();
            Dash.Config = Config;
            DataContext = this;

            _navButtons.Add(NavDashboard);
            _navButtons.Add(NavConfig);
            _timer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(2) };
            _timer.Tick += delegate { Dash.Refresh(); if (_currentPage == "monitor") Mon.Refresh(); };

            Loaded += delegate
            {
                PasswordInput.Password = Config.Password ?? "";
                AuthPasswordInput.Password = S.AuthPassword ?? "";
                Dash.Refresh();
                Config.RefreshAdapters();
                _timer.Start();
                ShowPage("dashboard");
                // 一键更新后自动启动热点（更新脚本写 .auto-start 标志）
                try
                {
                    string autoStart = System.IO.Path.Combine(AppDomain.CurrentDomain.BaseDirectory, ".auto-start");
                    if (System.IO.File.Exists(autoStart))
                    {
                        System.IO.File.Delete(autoStart);
                        Dispatcher.BeginInvoke(new Action(delegate { Dash.StartHotspot(); }));
                    }
                }
                catch { }
            };
            Closed += delegate { _timer.Stop(); };
        }

        // ---- 导航 ----
        private void Nav_Click(object sender, RoutedEventArgs e)
        {
            ShowPage((string)((Button)sender).Tag);
        }

        private void ShowPage(string key)
        {
            _currentPage = key;
            PageDashboard.Visibility = key == "dashboard" ? Visibility.Visible : Visibility.Collapsed;
            PageConfig.Visibility = key == "config" ? Visibility.Visible : Visibility.Collapsed;
            PageFeatures.Visibility = key == "features" ? Visibility.Visible : Visibility.Collapsed;
            PageSettings.Visibility = key == "proxy" ? Visibility.Visible : Visibility.Collapsed;
            PageMonitor.Visibility = key == "monitor" ? Visibility.Visible : Visibility.Collapsed;
            PageEnv.Visibility = key == "env" ? Visibility.Visible : Visibility.Collapsed;
            PageAbout.Visibility = key == "about" ? Visibility.Visible : Visibility.Collapsed;
            bool known = key == "dashboard" || key == "config" || key == "features" || key == "proxy" || key == "monitor" || key == "env" || key == "about";
            PagePlaceholder.Visibility = known ? Visibility.Collapsed : Visibility.Visible;
            if (PagePlaceholder.Visibility == Visibility.Visible)
                PlaceholderTitle.Text = "「" + PlaceholderTitleFor(key) + "」待迁移";
            if (key == "features") Feat.Load();
            if (key == "proxy") { S.Load(); AuthPasswordInput.Password = S.AuthPassword ?? ""; }
            if (key == "monitor") Mon.Refresh();
            if (key == "env") Env.Report = "点击「开始检测」生成环境报告。";
            foreach (Button b in _navButtons)
            {
                bool sel = (string)b.Tag == key;
                b.Background = sel ? new SolidColorBrush(Color.FromRgb(0x1C, 0x2E, 0x33)) : Brushes.Transparent;
                b.Foreground = (Brush)new BrushConverter().ConvertFromString(sel ? "#F0F6F8" : "#8FA3A8");
                b.FontWeight = sel ? FontWeights.SemiBold : FontWeights.Normal;
            }
        }

        private static string PlaceholderTitleFor(string key)
        {
            switch (key)
            {
                case "features": return "功能开关";
                case "monitor": return "运行监控";
                case "proxy": return "代理设置";
                case "env": return "环境检测";
                default: return "页面";
            }
        }

        // ---- 标题栏 ----
        private void TitleBar_MouseDown(object sender, MouseButtonEventArgs e)
        {
            if (e.ChangedButton == MouseButton.Left && e.ButtonState == MouseButtonState.Pressed)
            {
                try { DragMove(); }
                catch { }
            }
        }
        private void MinButton_Click(object sender, RoutedEventArgs e) { WindowState = WindowState.Minimized; }
        private void CloseButton_Click(object sender, RoutedEventArgs e) { Close(); }
        private void MaxButton_Click(object sender, RoutedEventArgs e)
        {
            if (WindowState == WindowState.Maximized) WindowState = WindowState.Normal;
            else WindowState = WindowState.Maximized;
            UpdateMaxIcon();
        }
        private void UpdateMaxIcon()
        {
            if (MaxGlyph == null) return;
            MaxGlyph.Text = WindowState == WindowState.Maximized ? "\uE923" : "\uE922";
        }

        // ---- 仪表盘 ----
        private void Start_Click(object sender, RoutedEventArgs e) { Dash.StartHotspot(); }
        private void Stop_Click(object sender, RoutedEventArgs e)
        {
            MessageBoxResult r = MessageBox.Show(this, "确定停止热点吗？\n将停止热点、代理与所有防护模块，并恢复网络设置。", "停止热点", MessageBoxButton.YesNo, MessageBoxImage.Warning);
            if (r != MessageBoxResult.Yes) return;
            Dash.StopHotspot();
        }
        private void Refresh_Click(object sender, RoutedEventArgs e) { Dash.Refresh(); }
        private void CopyError_Click(object sender, RoutedEventArgs e)
        {
            try { Clipboard.SetText(Dash.ErrorDetail ?? ""); Dash.StatusLine = "错误日志已复制到剪贴板。"; }
            catch { }
        }
        private void ToggleError_Click(object sender, RoutedEventArgs e)
        {
            bool show = ErrorDetailPanel.Visibility != Visibility.Visible;
            ErrorDetailPanel.Visibility = show ? Visibility.Visible : Visibility.Collapsed;
            ToggleErrorBtn.Content = show ? "收起详情" : "展开详情";
        }

        // ---- 配置页 ----
        private void PasswordInput_PasswordChanged(object sender, RoutedEventArgs e)
        {
            Config.Password = PasswordInput.Password;
        }
        private void RefreshAdapters_Click(object sender, RoutedEventArgs e)
        {
            Config.RefreshAdapters();
        }
        private void SaveConfig_Click(object sender, RoutedEventArgs e)
        {
            Config.Save();
            Dash.Refresh();
        }

        // ---- 功能开关页 ----
        private void SaveFeatures_Click(object sender, RoutedEventArgs e)
        {
            Feat.Save(Config);
        }

        // ---- 设置页 ----
        private void AuthPassword_PasswordChanged(object sender, RoutedEventArgs e)
        {
            S.AuthPassword = AuthPasswordInput.Password;
        }
        private void SaveSettings_Click(object sender, RoutedEventArgs e)
        {
            S.Save(false);
        }
        private void SaveRestart_Click(object sender, RoutedEventArgs e)
        {
            S.Save(true);
        }
        private void ToggleProxy_Click(object sender, RoutedEventArgs e)
        {
            S.ToggleProxy();
        }
        private void ToggleNetwork_Click(object sender, RoutedEventArgs e)
        {
            S.ToggleNetwork();
        }

        // ---- 运行监控 / 环境检测 ----
        private void RefreshMonitor_Click(object sender, RoutedEventArgs e)
        {
            Mon.Refresh();
        }
        private void RunEnv_Click(object sender, RoutedEventArgs e)
        {
            Env.Run(Config.Ssid, Config.Password, Dash.HeroMain);
        }

        // ---- 关于 ----
        private void CheckUpdate_Click(object sender, RoutedEventArgs e)
        {
            About.CheckUpdate();
        }
        private void OpenDownload_Click(object sender, RoutedEventArgs e)
        {
            About.OpenDownload();
        }
        private void DownloadUpdate_Click(object sender, RoutedEventArgs e)
        {
            About.StartDownload();
        }
        private void RestartUpdate_Click(object sender, RoutedEventArgs e)
        {
            About.RestartAfterUpdate();
        }
        private void ExportDiagnostics_Click(object sender, RoutedEventArgs e)
        {
            About.ExportDiagnostics();
        }
        private void Uninstall_Click(object sender, RoutedEventArgs e)
        {
            MessageBoxResult r = MessageBox.Show(this, "确定卸载 OneNetShare？\n将停止热点/代理/驱动服务并删除程序目录。", "卸载确认", MessageBoxButton.YesNo, MessageBoxImage.Warning);
            if (r != MessageBoxResult.Yes) return;
            About.Uninstall();
        }
    }
}
