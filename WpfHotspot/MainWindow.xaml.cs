using System;
using System.Windows;
using System.Windows.Input;
using System.Windows.Threading;

namespace WifiHotspot
{
    public partial class MainWindow : Window
    {
        private readonly DashboardViewModel _vm = new DashboardViewModel();
        private readonly DispatcherTimer _timer;

        public MainWindow()
        {
            InitializeComponent();
            DataContext = _vm;
            _timer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(2) };
            _timer.Tick += delegate { _vm.Refresh(); };
            Loaded += delegate { _vm.Refresh(); _timer.Start(); };
            Closed += delegate { _timer.Stop(); };
        }

        // 标题栏按下：拖拽移动窗口（无系统标题栏时自绘标题栏需 DragMove）
        private void TitleBar_MouseDown(object sender, MouseButtonEventArgs e)
        {
            if (e.ChangedButton == MouseButton.Left && e.ButtonState == MouseButtonState.Pressed)
            {
                try { DragMove(); }
                catch { /* 拖拽过程中被系统接管时忽略 */ }
            }
        }

        private void MinButton_Click(object sender, RoutedEventArgs e)
        {
            WindowState = WindowState.Minimized;
        }

        private void CloseButton_Click(object sender, RoutedEventArgs e)
        {
            Close();
        }

        private void Start_Click(object sender, RoutedEventArgs e)
        {
            _vm.StartHotspot();
        }

        private void Stop_Click(object sender, RoutedEventArgs e)
        {
            _vm.StopHotspot();
        }

        private void Refresh_Click(object sender, RoutedEventArgs e)
        {
            _vm.Refresh();
        }
    }
}
