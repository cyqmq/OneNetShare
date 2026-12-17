using System.Windows;

namespace WifiHotspot
{
    public partial class App : Application
    {
        protected override void OnStartup(StartupEventArgs e)
        {
            DispatcherUnhandledException += delegate(object s, System.Windows.Threading.DispatcherUnhandledExceptionEventArgs ex)
            {
                try { System.IO.File.WriteAllText(System.IO.Path.Combine(System.IO.Path.GetTempPath(), "wpf-crash.log"), ex.Exception.ToString()); }
                catch { }
                // 不 Handle：保留崩溃以便捕获；日志已落盘
            };
            base.OnStartup(e);
        }
    }
}
