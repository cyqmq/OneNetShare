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
        private readonly DispatcherTimer _timer;
        private readonly List<Button> _navButtons = new List<Button>();

        public MainWindow()
        {
            InitializeComponent();
            Dash = new DashboardViewModel();
            Config = new ConfigViewModel();
            Feat = new FeatureSwitchViewModel();
            Dash.Config = Config;
            DataContext = this;

            _navButtons.Add(NavDashboard);
            _navButtons.Add(NavConfig);
            _timer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(2) };
            _timer.Tick += delegate { Dash.Refresh(); };

            Loaded += delegate
            {
                PasswordInput.Password = Config.Password ?? "";
                Dash.Refresh();
                Config.RefreshAdapters();
                _timer.Start();
                ShowPage("dashboard");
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
            PageDashboard.Visibility = key == "dashboard" ? Visibility.Visible : Visibility.Collapsed;
            PageConfig.Visibility = key == "config" ? Visibility.Visible : Visibility.Collapsed;
            PageFeatures.Visibility = key == "features" ? Visibility.Visible : Visibility.Collapsed;
            bool known = key == "dashboard" || key == "config" || key == "features";
            PagePlaceholder.Visibility = known ? Visibility.Collapsed : Visibility.Visible;
            if (PagePlaceholder.Visibility == Visibility.Visible)
                PlaceholderTitle.Text = "「" + PlaceholderTitleFor(key) + "」待迁移";
            if (key == "features") Feat.Load();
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

        // ---- 仪表盘 ----
        private void Start_Click(object sender, RoutedEventArgs e) { Dash.StartHotspot(); }
        private void Stop_Click(object sender, RoutedEventArgs e) { Dash.StopHotspot(); }
        private void Refresh_Click(object sender, RoutedEventArgs e) { Dash.Refresh(); }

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
    }
}
